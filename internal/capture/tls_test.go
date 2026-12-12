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
	"google.golang.org/grpc/credentials/insecure"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// The hop from the gateway: TLS with the chart's CA, checked against the Service's host name (sni). Without sni the name checked is the
// pod's IP address and the export fails; a plain-text client fails too.
func TestReceiverServesTLSAndTheNameMatters(t *testing.T) {
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, _ := x509.CreateCertificate(rand.Reader, caTpl, caTpl, &caKey.PublicKey, caKey)
	ca, _ := x509.ParseCertificate(caDER)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leafTpl := &x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: []string{"ambit-capture.ambit-system.svc.cluster.local"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	leafDER, _ := x509.CreateCertificate(rand.Reader, leafTpl, ca, &leafKey.PublicKey, caKey)
	kd, _ := x509.MarshalECPrivateKey(leafKey)
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "tls.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "tls.key"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}), 0o600)
	rc := &ReloadingCert{CertFile: filepath.Join(dir, "tls.crt"), KeyFile: filepath.Join(dir, "tls.key")}
	creds := credentials.NewTLS(&tls.Config{GetCertificate: rc.GetCertificate, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2"}})

	p, _ := newProc(t, "w1")
	srv := &Server{Windows: fakeWindows{ws: []v1.CaptureWindow{}}, Processor: p, Sink: &memSink{}, Metrics: NewMetrics(prometheus.NewRegistry())}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.Start(ctx)
	defer srv.Close()
	lis, _ := net.Listen("tcp", "127.0.0.1:0")
	g := srv.GRPC(creds)
	go g.Serve(lis)
	defer g.Stop()

	pool := x509.NewCertPool()
	pool.AddCert(ca)
	try := func(opts ...grpc.DialOption) error {
		conn, err := grpc.NewClient(lis.Addr().String(), opts...)
		if err != nil {
			return err
		}
		defer conn.Close()
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		_, err = collectortrace.NewTraceServiceClient(conn).Export(cctx, export(span(1, t0)))
		return err
	}
	good := credentials.NewTLS(&tls.Config{RootCAs: pool, ServerName: "ambit-capture.ambit-system.svc.cluster.local"})
	if err := try(grpc.WithTransportCredentials(good)); err != nil {
		t.Fatalf("TLS with the right name: %v", err)
	}
	// Without sni the gateway checks the address it connected to: 127.0.0.1 here, a pod IP there. The certificate has no IP.
	noSNI := credentials.NewTLS(&tls.Config{RootCAs: pool})
	if err := try(grpc.WithTransportCredentials(noSNI)); err == nil {
		t.Fatal("an export without the right server name was accepted")
	}
	other := credentials.NewTLS(&tls.Config{RootCAs: x509.NewCertPool(), ServerName: "ambit-capture.ambit-system.svc.cluster.local"})
	if err := try(grpc.WithTransportCredentials(other)); err == nil {
		t.Fatal("an export was accepted by a client that does not trust the CA")
	}
	if err := try(grpc.WithTransportCredentials(insecure.NewCredentials())); err == nil {
		t.Fatal("a plain-text export was accepted")
	}
}
