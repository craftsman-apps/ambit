package capture

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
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

// logBuffer is a log destination that tests can read while the receiver writes.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *logBuffer) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }
func (l *logBuffer) lines() int {
	return strings.Count(strings.TrimSpace(l.String()), "\n") + btoi(l.String() != "")
}

// tlsRig is a receiver that checks client certificates against the CA file, with its metrics and its log.
type tlsRig struct {
	t       *testing.T
	caFile  string
	metrics *Metrics
	logs    *logBuffer
	addr    string
	roots   *x509.CertPool
	ctx     context.Context
}

// newTLSRig starts a receiver. serverCA signs its certificate; clientCAs is the content of the CA file for the client certificates.
func newTLSRig(t *testing.T, serverCA testCA, clientCAs []byte) *tlsRig {
	t.Helper()
	dir := t.TempDir()
	serverCert, serverKey, _ := serverCA.leaf(t, x509.ExtKeyUsageServerAuth, mtlsHost)
	_ = os.WriteFile(filepath.Join(dir, "tls.crt"), serverCert, 0o600)
	_ = os.WriteFile(filepath.Join(dir, "tls.key"), serverKey, 0o600)
	caFile := filepath.Join(dir, "ca.crt")
	_ = os.WriteFile(caFile, clientCAs, 0o600)
	logs := &logBuffer{}
	log := slog.New(slog.NewTextHandler(logs, nil))
	cfg := ServerTLSConfig(&ReloadingCert{CertFile: filepath.Join(dir, "tls.crt"), KeyFile: filepath.Join(dir, "tls.key")},
		&ReloadingCA{File: caFile, Every: 50 * time.Millisecond, Log: log})
	p, _ := newProc(t, "w1")
	m := NewMetrics(prometheus.NewRegistry())
	srv := &Server{Windows: fakeWindows{ws: []v1.CaptureWindow{}}, Processor: p, Sink: &memSink{}, Metrics: m, Log: log}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	srv.Start(ctx)
	t.Cleanup(srv.Close)
	lis, _ := net.Listen("tcp", "127.0.0.1:0")
	g := srv.GRPC(credentials.NewTLS(cfg))
	go g.Serve(lis)
	t.Cleanup(g.Stop)
	roots := x509.NewCertPool()
	roots.AddCert(serverCA.cert)
	return &tlsRig{t, caFile, m, logs, lis.Addr().String(), roots, ctx}
}

// try connects with the certificate (none: no certificate). The certificate is sent whatever CA the receiver asks for, as the gateway does
// (a Go client with Certificates sends a certificate only when it chains to a CA that the server named, and none otherwise).
func (h *tlsRig) try(certs ...tls.Certificate) error {
	h.t.Helper()
	cfg := &tls.Config{RootCAs: h.roots, ServerName: mtlsHost}
	if len(certs) > 0 {
		cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &certs[0], nil }
	}
	conn, err := grpc.NewClient(h.addr, grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
	if err != nil {
		return err
	}
	defer conn.Close()
	cctx, cancel := context.WithTimeout(h.ctx, 3*time.Second)
	defer cancel()
	_, err = collectortrace.NewTraceServiceClient(conn).Export(cctx, export(span(1, t0)))
	return err
}

// refused waits for the counter of a reason to reach want (the receiver sees the failed handshake a little after the client does).
func (h *tlsRig) refused(reason string, want float64) float64 {
	h.t.Helper()
	var got float64
	for i := 0; i < 100; i++ {
		if got = testutil.ToFloat64(h.metrics.ConnectionsRefused.WithLabelValues(reason)); got >= want {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return got
}

// expired is a client certificate of the CA that ended an hour ago.
func (ca testCA) expired(t *testing.T) tls.Certificate {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "old leaf"}, NotBefore: time.Now().Add(-48 * time.Hour),
		NotAfter: time.Now().Add(-time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// A client without a certificate, one from another CA and one with an expired certificate are counted, each with its reason, and logged with
// the address of the peer (#911). A good client is not counted.
func TestRefusedConnectionsAreCountedByReasonAndLogged(t *testing.T) {
	ca := newTestCA(t, "capture CA")
	h := newTLSRig(t, ca, ca.pem)
	_, _, good := ca.leaf(t, x509.ExtKeyUsageClientAuth)
	if err := h.try(good); err != nil {
		t.Fatal(err)
	}
	if err := h.try(); err == nil {
		t.Fatal("a client without a certificate was accepted")
	}
	if got := h.refused(RefusedNoCertificate, 1); got != 1 {
		t.Errorf("no certificate = %v, want 1", got)
	}
	_, _, stranger := newTestCA(t, "another CA").leaf(t, x509.ExtKeyUsageClientAuth)
	if err := h.try(stranger); err == nil {
		t.Fatal("a client of another CA was accepted")
	}
	if got := h.refused(RefusedUnknownCA, 1); got != 1 {
		t.Errorf("unknown CA = %v, want 1", got)
	}
	if err := h.try(ca.expired(t)); err == nil {
		t.Fatal("an expired client certificate was accepted")
	}
	if got := h.refused(RefusedExpired, 1); got != 1 {
		t.Errorf("expired = %v, want 1", got)
	}
	if got := testutil.ToFloat64(h.metrics.ConnectionsRefused.WithLabelValues(RefusedOther)); got != 0 {
		t.Errorf("other = %v, want 0: every refusal above has a reason of its own", got)
	}
	out := h.logs.String()
	for _, reason := range []string{RefusedNoCertificate, RefusedUnknownCA, RefusedExpired} {
		if !strings.Contains(out, `reason="`+reason+`"`) && !strings.Contains(out, `reason=`+reason+` `) { // the text handler quotes a value with a space
			t.Errorf("no log line with the reason %q:\n%s", reason, out)
		}
	}
	if !strings.Contains(out, "peer=127.0.0.1:") {
		t.Errorf("the log lines do not hold the address of the peer:\n%s", out)
	}
}

// Many refusals in a short time are all counted, and logged at most once for each reason in each interval; the next line says how many were left out.
func TestRefusalLogIsRateLimited(t *testing.T) {
	m := NewMetrics(prometheus.NewRegistry())
	logs := &logBuffer{}
	now := t0
	r := newRefusals(m, slog.New(slog.NewTextHandler(logs, nil)), 10*time.Second, func() time.Time { return now })
	peer := &net.TCPAddr{IP: net.IPv4(10, 1, 2, 3), Port: 40000}
	noCert := errors.New("tls: client didn't provide a certificate")
	for i := 0; i < 500; i++ { // all in one second
		now = t0.Add(time.Duration(i) * time.Millisecond * 2)
		r.refused(peer, noCert)
	}
	if got := testutil.ToFloat64(m.ConnectionsRefused.WithLabelValues(RefusedNoCertificate)); got != 500 {
		t.Errorf("counted %v refusals, want 500", got)
	}
	if n := logs.lines(); n != 1 {
		t.Fatalf("500 refusals in one second logged %d lines, want 1", n)
	}
	r.refused(peer, x509.UnknownAuthorityError{}) // another reason has its own line
	if n := logs.lines(); n != 2 {
		t.Fatalf("a refusal with another reason logged %d lines in all, want 2", n)
	}
	now = t0.Add(11 * time.Second)
	r.refused(peer, noCert)
	if n := logs.lines(); n != 3 || !strings.Contains(logs.String(), "alsoRefusedSinceTheLastLine=499") {
		t.Fatalf("after the interval: %d lines, want 3, with the 499 that were left out:\n%s", n, logs.String())
	}
}

// A name inside a certificate cannot make a refusal look like "no certificate": the reason comes from the type of the error.
func TestRefusalReasonDoesNotTrustTextFromThePeer(t *testing.T) {
	err := &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}
	if got := refusalReason(err); got != RefusedUnknownCA {
		t.Errorf("reason = %q", got)
	}
	if got := refusalReason(errors.New(`tls: failed to verify certificate: x509: certificate signed by unknown authority (possibly because of "x" while trying to verify candidate authority certificate "tls: client didn't provide a certificate")`)); got != RefusedOther {
		t.Errorf("a text that holds the words of another reason gave %q, want other", got)
	}
	if got := refusalReason(errors.New("tls: client didn't provide a certificate")); got != RefusedNoCertificate {
		t.Errorf("reason = %q", got)
	}
}

// A port check (connect and close, nothing sent) is not a refusal; bytes that are not TLS are (reason other).
func TestAPortCheckIsNotARefusal(t *testing.T) {
	ca := newTestCA(t, "capture CA")
	h := newTLSRig(t, ca, ca.pem)
	c, err := net.Dial("tcp", h.addr)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	time.Sleep(200 * time.Millisecond)
	if got := testutil.ToFloat64(h.metrics.ConnectionsRefused.WithLabelValues(RefusedOther)); got != 0 {
		t.Fatalf("a closed connection was counted: %v", got)
	}
	c, _ = net.Dial("tcp", h.addr)
	_, _ = c.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
	defer c.Close()
	if got := h.refused(RefusedOther, 1); got != 1 {
		t.Errorf("plain text on the TLS port: other = %v, want 1", got)
	}
}
