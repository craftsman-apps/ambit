package capture

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

const mtlsHost = "ambit-capture.ambit-system.svc.cluster.local"

type testCA struct {
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
	pem  []byte
}

func newTestCA(t *testing.T, name string) testCA {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return testCA{key, cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// leaf issues a certificate with the given use; the files are the PEM of the certificate and of its key.
func (ca testCA) leaf(t *testing.T, use x509.ExtKeyUsage, dns ...string) (certPEM, keyPEM []byte, pair tls.Certificate) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "leaf"}, DNSNames: dns, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{use}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	kd, _ := x509.MarshalECPrivateKey(key)
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd})
	pair, err = tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return certPEM, keyPEM, pair
}

// The receiver takes a connection only with a client certificate of its CA (#787): the right one is accepted, none is refused, one from another
// CA is refused, a certificate that is good for a server only is refused (the certificate of the receiver cannot stand in for the gateway),
// a new client certificate from the same CA works at once, and a new CA works after the receiver reads it.
func TestReceiverRequiresAClientCertificateOfItsCA(t *testing.T) {
	ca := newTestCA(t, "capture CA")
	dir := t.TempDir()
	serverCert, serverKey, _ := ca.leaf(t, x509.ExtKeyUsageServerAuth, mtlsHost)
	_ = os.WriteFile(filepath.Join(dir, "tls.crt"), serverCert, 0o600)
	_ = os.WriteFile(filepath.Join(dir, "tls.key"), serverKey, 0o600)
	caFile := filepath.Join(dir, "ca.crt")
	_ = os.WriteFile(caFile, ca.pem, 0o600)
	cfg := ServerTLSConfig(&ReloadingCert{CertFile: filepath.Join(dir, "tls.crt"), KeyFile: filepath.Join(dir, "tls.key")}, &ReloadingCA{File: caFile, Every: 50 * time.Millisecond})

	p, _ := newProc(t, "w1")
	srv := &Server{Windows: fakeWindows{ws: []v1.CaptureWindow{}}, Processor: p, Sink: &memSink{}, Metrics: NewMetrics(prometheus.NewRegistry())}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.Start(ctx)
	defer srv.Close()
	lis, _ := net.Listen("tcp", "127.0.0.1:0")
	g := srv.GRPC(credentials.NewTLS(cfg))
	go g.Serve(lis)
	defer g.Stop()

	roots := x509.NewCertPool()
	roots.AddCert(ca.cert)
	try := func(certs ...tls.Certificate) error {
		conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{RootCAs: roots, ServerName: mtlsHost, Certificates: certs})))
		if err != nil {
			return err
		}
		defer conn.Close()
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		_, err = collectortrace.NewTraceServiceClient(conn).Export(cctx, export(span(1, t0)))
		return err
	}

	_, _, gateway := ca.leaf(t, x509.ExtKeyUsageClientAuth)
	if err := try(gateway); err != nil {
		t.Fatalf("the right client certificate was refused: %v", err)
	}
	if err := try(); err == nil {
		t.Fatal("a connection without a client certificate was accepted")
	}
	other := newTestCA(t, "another CA")
	_, _, stranger := other.leaf(t, x509.ExtKeyUsageClientAuth)
	if err := try(stranger); err == nil {
		t.Fatal("a client certificate from another CA was accepted")
	}
	_, _, serverOnly := ca.leaf(t, x509.ExtKeyUsageServerAuth, mtlsHost)
	if err := try(serverOnly); err == nil {
		t.Fatal("a certificate that is good for a server was accepted as a client certificate")
	}

	// Rotation of the client certificate: a new one from the same CA needs nothing on the receiver.
	_, _, renewed := ca.leaf(t, x509.ExtKeyUsageClientAuth)
	if err := try(renewed); err != nil {
		t.Fatalf("a renewed client certificate was refused: %v", err)
	}
	if err := try(gateway); err != nil {
		t.Fatalf("the old client certificate stopped working before it ended: %v", err)
	}

	// Rotation of the CA: the receiver reads the new CA file without a restart; the certificate of the old CA is refused after that.
	next := newTestCA(t, "new capture CA")
	_ = os.WriteFile(caFile, next.pem, 0o600)
	_, _, fromNext := next.leaf(t, x509.ExtKeyUsageClientAuth)
	var err error
	for i := 0; i < 60; i++ {
		if err = try(fromNext); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("a client certificate of the new CA was refused after the CA file changed: %v", err)
	}
	if err := try(gateway); err == nil {
		t.Fatal("a client certificate of the old CA was accepted after the CA was replaced")
	}
}

// With no CA to check against, nothing is accepted (fail closed); a CA file that breaks later keeps the pool that was read.
func TestReloadingCAFailsClosedAndKeepsTheLastPool(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "ca.crt")
	r := &ReloadingCA{File: f, Every: time.Millisecond}
	if _, err := r.Pool(); err == nil {
		t.Fatal("a missing CA file gave a pool")
	}
	_ = os.WriteFile(f, []byte("not a certificate"), 0o600)
	if _, err := r.Pool(); err == nil {
		t.Fatal("a file without a certificate gave a pool")
	}
	ca := newTestCA(t, "capture CA")
	_ = os.WriteFile(f, ca.pem, 0o600)
	if p, err := r.Pool(); err != nil || p == nil {
		t.Fatalf("a good CA file: %v", err)
	}
	_ = os.WriteFile(f, []byte("damaged"), 0o600)
	time.Sleep(5 * time.Millisecond)
	if p, err := r.Pool(); err != nil || p == nil {
		t.Fatalf("a damaged file after a good read must keep the pool: %v", err)
	}
}
