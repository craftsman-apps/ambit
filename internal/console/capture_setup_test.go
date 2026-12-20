package console

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestEnsureCaptureTLSMakesACertificateTheGatewayAccepts(t *testing.T) {
	kube := fake.NewSimpleClientset()
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	if err := EnsureCaptureTLS(context.Background(), kube, "ambit-system", now); err != nil {
		t.Fatal(err)
	}
	sec, err := kube.CoreV1().Secrets("ambit-system").Get(context.Background(), CaptureTLSSecret, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := sec.Data["ca.key"]; ok {
		t.Fatal("the CA key is in the secret that ambit-capture mounts")
	}
	if _, err := tls.X509KeyPair(sec.Data["tls.crt"], sec.Data["tls.key"]); err != nil {
		t.Fatal(err)
	}
	cm, _ := kube.CoreV1().ConfigMaps("ambit-system").Get(context.Background(), CaptureCAConfigMap, metav1.GetOptions{})
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(cm.Data["ca.crt"])) {
		t.Fatal("no CA in the ConfigMap")
	}
	b, _ := pem.Decode(sec.Data["tls.crt"])
	leaf, _ := x509.ParseCertificate(b.Bytes)
	// The check the gateway makes: the chart's CA and the name in sni.
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "ambit-capture.ambit-system.svc.cluster.local", CurrentTime: now.Add(time.Hour)}); err != nil {
		t.Fatalf("the gateway would refuse the certificate: %v", err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "10.1.2.3", CurrentTime: now.Add(time.Hour)}); err == nil {
		t.Fatal("the certificate is valid for an IP address: the check without sni would pass")
	}
	if _, err := kube.CoreV1().Secrets("ambit-system").Get(context.Background(), captureCAKeySecret, metav1.GetOptions{}); err != nil {
		t.Fatal("the CA key is not kept for renewal")
	}
}

func TestEnsureCaptureTLSIsIdempotentAndRenews(t *testing.T) {
	kube := fake.NewSimpleClientset()
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	must := func(at time.Time) []byte {
		t.Helper()
		if err := EnsureCaptureTLS(ctx, kube, "ambit-system", at); err != nil {
			t.Fatal(err)
		}
		s, _ := kube.CoreV1().Secrets("ambit-system").Get(ctx, CaptureTLSSecret, metav1.GetOptions{})
		return s.Data["tls.crt"]
	}
	first := must(now)
	if string(must(now.Add(24*time.Hour))) != string(first) {
		t.Fatal("a second call changed the certificate")
	}
	ca1, _ := kube.CoreV1().ConfigMaps("ambit-system").Get(ctx, CaptureCAConfigMap, metav1.GetOptions{})
	renewed := must(now.AddDate(0, 0, 340)) // 25 days left
	if string(renewed) == string(first) {
		t.Fatal("a certificate with 25 days left was not renewed")
	}
	ca2, _ := kube.CoreV1().ConfigMaps("ambit-system").Get(ctx, CaptureCAConfigMap, metav1.GetOptions{})
	if ca1.Data["ca.crt"] != ca2.Data["ca.crt"] {
		t.Fatal("renewing the certificate changed the CA")
	}
	// A new CA (the old one nearly expired) makes a new certificate that the new CA signed.
	farAway := now.AddDate(9, 11, 0)
	must(farAway)
	ca3, _ := kube.CoreV1().ConfigMaps("ambit-system").Get(ctx, CaptureCAConfigMap, metav1.GetOptions{})
	if ca3.Data["ca.crt"] == ca2.Data["ca.crt"] {
		t.Fatal("the CA was not replaced when it was about to expire")
	}
}

func TestEnsureCaptureTLSRepairsAMissingOrDamagedPiece(t *testing.T) {
	kube := fake.NewSimpleClientset()
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	_ = EnsureCaptureTLS(ctx, kube, "ambit-system", now)
	_ = kube.CoreV1().ConfigMaps("ambit-system").Delete(ctx, CaptureCAConfigMap, metav1.DeleteOptions{})
	if err := EnsureCaptureTLS(ctx, kube, "ambit-system", now); err != nil {
		t.Fatal(err)
	}
	cm, err := kube.CoreV1().ConfigMaps("ambit-system").Get(ctx, CaptureCAConfigMap, metav1.GetOptions{})
	sec, _ := kube.CoreV1().Secrets("ambit-system").Get(ctx, CaptureTLSSecret, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(cm.Data["ca.crt"]))
	b, _ := pem.Decode(sec.Data["tls.crt"])
	leaf, _ := x509.ParseCertificate(b.Bytes)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "ambit-capture.ambit-system.svc", CurrentTime: now.Add(time.Hour)}); err != nil {
		t.Fatalf("the certificate and the CA do not match after the repair: %v", err)
	}
}

func TestEnsureCaptureClickHousePasswordOnce(t *testing.T) {
	kube := fake.NewSimpleClientset()
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := EnsureCaptureClickHousePassword(ctx, kube, "ambit-system"); err != nil {
			t.Fatal(err)
		}
	}
	s1, _ := kube.CoreV1().Secrets("ambit-system").Get(ctx, CaptureClickHouseSecret, metav1.GetOptions{})
	_ = EnsureCaptureClickHousePassword(ctx, kube, "ambit-system")
	s2, _ := kube.CoreV1().Secrets("ambit-system").Get(ctx, CaptureClickHouseSecret, metav1.GetOptions{})
	if len(s1.Data["password"]) != 40 || string(s1.Data["password"]) != string(s2.Data["password"]) {
		t.Fatal("the password is not made once")
	}
}

// The gateway presents a client certificate from the same CA (#787): ambit-capture takes content from a client with such a certificate only.
func TestEnsureCaptureTLSMakesAClientCertificateOfTheSameCA(t *testing.T) {
	kube := fake.NewSimpleClientset()
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	if err := EnsureCaptureTLS(ctx, kube, "ambit-system", now); err != nil {
		t.Fatal(err)
	}
	cm, _ := kube.CoreV1().ConfigMaps("ambit-system").Get(ctx, CaptureCAConfigMap, metav1.GetOptions{})
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(cm.Data["ca.crt"]))
	client, err := kube.CoreV1().Secrets("ambit-system").Get(ctx, CaptureClientSecret, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("no client certificate: %v", err)
	}
	if _, ok := client.Data["ca.key"]; ok {
		t.Fatal("the CA key is in the client Secret")
	}
	if _, err := tls.X509KeyPair(client.Data["tls.crt"], client.Data["tls.key"]); err != nil {
		t.Fatal(err)
	}
	b, _ := pem.Decode(client.Data["tls.crt"])
	leaf, _ := x509.ParseCertificate(b.Bytes)
	at := now.Add(time.Hour)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: at, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatalf("not good for a client: %v", err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: at, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err == nil {
		t.Fatal("the client certificate is good for a server too")
	}
	// The server certificate is not good for a client: it cannot stand in for the gateway.
	srv, _ := kube.CoreV1().Secrets("ambit-system").Get(ctx, CaptureTLSSecret, metav1.GetOptions{})
	sb, _ := pem.Decode(srv.Data["tls.crt"])
	sl, _ := x509.ParseCertificate(sb.Bytes)
	if _, err := sl.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: at, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err == nil {
		t.Fatal("the certificate of the receiver is good for a client")
	}
}

// An install of 0.8.0 has the receiver certificate and no client certificate: the console adds it and leaves the receiver certificate and the CA as they are.
// The client certificate is made again 30 days before it ends and when the CA is replaced.
func TestEnsureCaptureTLSAddsRenewsAndReplacesTheClientCertificate(t *testing.T) {
	kube := fake.NewSimpleClientset()
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	get := func(name string) []byte {
		s, err := kube.CoreV1().Secrets("ambit-system").Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return s.Data["tls.crt"]
	}
	ensure := func(at time.Time) {
		t.Helper()
		if err := EnsureCaptureTLS(ctx, kube, "ambit-system", at); err != nil {
			t.Fatal(err)
		}
	}
	ensure(now)
	server0 := get(CaptureTLSSecret)
	ca0, _ := kube.CoreV1().ConfigMaps("ambit-system").Get(ctx, CaptureCAConfigMap, metav1.GetOptions{})

	// Upgrade from 0.8.0: no client Secret.
	_ = kube.CoreV1().Secrets("ambit-system").Delete(ctx, CaptureClientSecret, metav1.DeleteOptions{})
	ensure(now.Add(time.Hour))
	if string(get(CaptureTLSSecret)) != string(server0) {
		t.Fatal("adding the client certificate changed the receiver certificate")
	}
	client1 := get(CaptureClientSecret)
	ca1, _ := kube.CoreV1().ConfigMaps("ambit-system").Get(ctx, CaptureCAConfigMap, metav1.GetOptions{})
	if ca1.Data["ca.crt"] != ca0.Data["ca.crt"] || len(client1) == 0 {
		t.Fatal("the CA changed, or no client certificate was made")
	}
	ensure(now.Add(48 * time.Hour))
	if string(get(CaptureClientSecret)) != string(client1) {
		t.Fatal("a second call changed the client certificate")
	}
	// 25 days left: renewed, the same CA.
	ensure(now.AddDate(0, 0, 340))
	client2 := get(CaptureClientSecret)
	if string(client2) == string(client1) {
		t.Fatal("a client certificate with 25 days left was not renewed")
	}
	// A new CA: both certificates are made again and the new CA signed them.
	ensure(now.AddDate(9, 11, 0))
	cmNew, _ := kube.CoreV1().ConfigMaps("ambit-system").Get(ctx, CaptureCAConfigMap, metav1.GetOptions{})
	if cmNew.Data["ca.crt"] == ca0.Data["ca.crt"] || string(get(CaptureClientSecret)) == string(client2) {
		t.Fatal("a new CA did not make a new client certificate")
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(cmNew.Data["ca.crt"]))
	b, _ := pem.Decode(get(CaptureClientSecret))
	leaf, _ := x509.ParseCertificate(b.Bytes)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: now.AddDate(9, 11, 1), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatalf("the client certificate does not match the new CA: %v", err)
	}
}

// A new CA does not cut the export (#906): the ConfigMap holds the new and the old CA, the certificates stay with the old CA until both
// sides have had the time to read the bundle, then they move to the new CA, and the old CA leaves the bundle after the renewal period.
func TestNewCAIsAddedNextToTheOldOneAndTheCertificatesMoveLater(t *testing.T) {
	kube := fake.NewSimpleClientset()
	ctx := context.Background()
	const ns = "ambit-system"
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	ensure := func(at time.Time) {
		t.Helper()
		if err := EnsureCaptureTLS(ctx, kube, ns, at); err != nil {
			t.Fatal(err)
		}
	}
	leaf := func(name string) *x509.Certificate {
		t.Helper()
		s, err := kube.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := pem.Decode(s.Data["tls.crt"])
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	bundle := func() []*x509.Certificate {
		t.Helper()
		cm, err := kube.CoreV1().ConfigMaps(ns).Get(ctx, CaptureCAConfigMap, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return parseBundle([]byte(cm.Data["ca.crt"]))
	}
	// verifies: the check the gateway makes (server certificate, server use) and the receiver makes (client certificate, client use).
	verifies := func(c *x509.Certificate, certs []*x509.Certificate, use x509.ExtKeyUsage, at time.Time) bool {
		pool := x509.NewCertPool()
		for _, ca := range certs {
			pool.AddCert(ca)
		}
		_, err := c.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: at, KeyUsages: []x509.ExtKeyUsage{use}})
		return err == nil
	}

	ensure(now)
	first := bundle()
	if len(first) != 1 {
		t.Fatalf("a new install has %d CAs in the bundle, want 1", len(first))
	}
	server0, client0 := leaf(CaptureTLSSecret), leaf(CaptureClientSecret)

	// The CA key is lost: a new CA is made. The leaf certificates are still good, so they stay.
	if err := kube.CoreV1().Secrets(ns).Delete(ctx, captureCAKeySecret, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	at := now.Add(time.Hour)
	ensure(at)
	both := bundle()
	if len(both) != 2 || both[1].Equal(first[0]) == false || both[0].Equal(first[0]) {
		t.Fatalf("the bundle must hold the new CA first and the old one second: %d certificates", len(both))
	}
	if !leaf(CaptureTLSSecret).Equal(server0) || !leaf(CaptureClientSecret).Equal(client0) {
		t.Fatal("the certificates moved to the new CA before both sides could have the bundle")
	}
	// Whichever CA a side still holds, it verifies the certificates it meets: a leaf of each CA is accepted with the bundle.
	if !verifies(server0, both, x509.ExtKeyUsageServerAuth, at) || !verifies(client0, both, x509.ExtKeyUsageClientAuth, at) {
		t.Fatal("a certificate of the old CA is not accepted with the bundle")
	}

	// Calls inside the settle time change nothing.
	ensure(at.Add(captureBundleSettle - time.Minute))
	if !leaf(CaptureTLSSecret).Equal(server0) || len(bundle()) != 2 {
		t.Fatal("the certificates moved inside the settle time")
	}

	// After the settle time the certificates are of the new CA, and the bundle still holds both.
	ensure(at.Add(captureBundleSettle + time.Minute))
	server1, client1 := leaf(CaptureTLSSecret), leaf(CaptureClientSecret)
	if server1.Equal(server0) || client1.Equal(client0) {
		t.Fatal("the certificates did not move to the new CA after the settle time")
	}
	if len(bundle()) != 2 {
		t.Fatal("the old CA left the bundle before the renewal period ended")
	}
	if !verifies(server1, bundle()[:1], x509.ExtKeyUsageServerAuth, at.Add(2*time.Hour)) || !verifies(client1, bundle()[:1], x509.ExtKeyUsageClientAuth, at.Add(2*time.Hour)) {
		t.Fatal("the new certificates are not signed by the new CA")
	}
	if !verifies(server1, both, x509.ExtKeyUsageServerAuth, at.Add(2*time.Hour)) {
		t.Fatal("a side that still holds the whole bundle refuses the new certificate")
	}

	// After the renewal period the old CA is removed.
	ensure(at.Add(captureCAOverlap - time.Minute))
	if len(bundle()) != 2 {
		t.Fatal("the old CA left the bundle before the renewal period ended")
	}
	ensure(at.Add(captureCAOverlap + time.Minute))
	last := bundle()
	if len(last) != 1 || !last[0].Equal(both[0]) {
		t.Fatalf("after the renewal period the bundle holds %d certificates, want the new CA only", len(last))
	}
	if !leaf(CaptureTLSSecret).Equal(server1) || !leaf(CaptureClientSecret).Equal(client1) {
		t.Fatal("removing the old CA changed the certificates")
	}
}

// A console that restarts in the middle of the change finds the state in the bundle: it neither makes another CA nor moves the certificates early.
func TestNewCAChangeSurvivesARestartAndIsRepeatedSafely(t *testing.T) {
	kube := fake.NewSimpleClientset()
	ctx := context.Background()
	const ns = "ambit-system"
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	_ = EnsureCaptureTLS(ctx, kube, ns, now)
	_ = kube.CoreV1().Secrets(ns).Delete(ctx, captureCAKeySecret, metav1.DeleteOptions{})
	_ = EnsureCaptureTLS(ctx, kube, ns, now.Add(time.Hour))
	cm1, _ := kube.CoreV1().ConfigMaps(ns).Get(ctx, CaptureCAConfigMap, metav1.GetOptions{})
	for _, d := range []time.Duration{2 * time.Hour, 3 * time.Hour} { // later than the settle time, earlier than the overlap
		changing, err := ensureCaptureTLS(ctx, kube, ns, now.Add(d))
		if err != nil || !changing {
			t.Fatalf("changing = %v, err = %v: the old CA is still in the bundle", changing, err)
		}
	}
	cm2, _ := kube.CoreV1().ConfigMaps(ns).Get(ctx, CaptureCAConfigMap, metav1.GetOptions{})
	if cm1.Data["ca.crt"] != cm2.Data["ca.crt"] {
		t.Fatal("a later call changed the bundle before the renewal period ended")
	}
	if changing, err := ensureCaptureTLS(ctx, kube, ns, now.Add(time.Hour+captureCAOverlap+time.Minute)); err != nil || changing {
		t.Fatalf("changing = %v, err = %v after the renewal period", changing, err)
	}
}

// Fixture of the tests below: an install whose CA key is lost at "at", so that a new CA is made while the certificates are good.
func installWithNewCA(t *testing.T, now time.Time) (kube *fake.Clientset, at time.Time) {
	t.Helper()
	kube = fake.NewSimpleClientset()
	ctx := context.Background()
	_ = EnsureCaptureTLS(ctx, kube, "ambit-system", now)
	_ = kube.CoreV1().Secrets("ambit-system").Delete(ctx, captureCAKeySecret, metav1.DeleteOptions{})
	at = now.Add(time.Hour)
	if err := EnsureCaptureTLS(ctx, kube, "ambit-system", at); err != nil {
		t.Fatal(err)
	}
	return kube, at
}

func bundleOf(t *testing.T, kube *fake.Clientset) []*x509.Certificate {
	t.Helper()
	cm, err := kube.CoreV1().ConfigMaps("ambit-system").Get(context.Background(), CaptureCAConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return parseBundle([]byte(cm.Data["ca.crt"]))
}

func secretCrt(t *testing.T, kube *fake.Clientset, name string) string {
	t.Helper()
	s, err := kube.CoreV1().Secrets("ambit-system").Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return string(s.Data["tls.crt"])
}

// A certificate that is due for renewal (under 30 days left) stays with the old CA during the settle time: the renewal would use the new CA
// before both sides have the bundle. After the settle time it is renewed from the new CA.
func TestARenewalInTheSettleTimeWaitsForTheBundle(t *testing.T) {
	ctx, now := context.Background(), time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	kube := fake.NewSimpleClientset()
	_ = EnsureCaptureTLS(ctx, kube, "ambit-system", now)
	first := secretCrt(t, kube, CaptureTLSSecret)
	_ = kube.CoreV1().Secrets("ambit-system").Delete(ctx, captureCAKeySecret, metav1.DeleteOptions{})
	late := now.AddDate(0, 0, 345) // the certificates have 20 days left; the CA key is lost
	_ = EnsureCaptureTLS(ctx, kube, "ambit-system", late)
	if secretCrt(t, kube, CaptureTLSSecret) != first {
		t.Fatal("a certificate with 20 days left was renewed from the new CA in the settle time")
	}
	_ = EnsureCaptureTLS(ctx, kube, "ambit-system", late.Add(captureBundleSettle+time.Minute))
	if secretCrt(t, kube, CaptureTLSSecret) == first {
		t.Fatal("a certificate with 20 days left was not renewed after the settle time")
	}
}

// A console that was away past the renewal period makes the certificates in one pass and removes the old CA in a later one, after the settle time.
func TestALateConsoleDoesNotMoveTheCertificatesAndRemoveTheOldCAInOnePass(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	kube, at := installWithNewCA(t, now)
	server0 := secretCrt(t, kube, CaptureTLSSecret)
	ctx := context.Background()
	late := at.Add(3 * captureCAOverlap)
	if err := EnsureCaptureTLS(ctx, kube, "ambit-system", late); err != nil {
		t.Fatal(err)
	}
	if secretCrt(t, kube, CaptureTLSSecret) == server0 {
		t.Fatal("the certificate did not move to the new CA")
	}
	if len(bundleOf(t, kube)) != 2 {
		t.Fatal("the old CA was removed in the pass that made the certificates")
	}
	if err := EnsureCaptureTLS(ctx, kube, "ambit-system", late.Add(captureBundleSettle+time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(bundleOf(t, kube)) != 1 {
		t.Fatal("the old CA stayed after the settle time of the new certificates")
	}
}

// A second change of the CA inside the renewal period keeps the CA that signed until then, and drops the one before it when its own period is over.
func TestASecondCAChangeDoesNotKeepAnOldCAForEver(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	kube, at := installWithNewCA(t, now) // CAs: B, A
	ctx := context.Background()
	_ = EnsureCaptureTLS(ctx, kube, "ambit-system", at.Add(captureBundleSettle+time.Minute)) // the certificates move to B
	_ = kube.CoreV1().Secrets("ambit-system").Delete(ctx, captureCAKeySecret, metav1.DeleteOptions{})
	_ = EnsureCaptureTLS(ctx, kube, "ambit-system", at.Add(time.Hour)) // inside the period of B: C, B, A
	if n := len(bundleOf(t, kube)); n != 3 {
		t.Fatalf("a change inside the renewal period: %d CAs, want 3", n)
	}
	_ = EnsureCaptureTLS(ctx, kube, "ambit-system", at.Add(time.Hour+captureBundleSettle+time.Minute)) // the certificates move to C
	_ = kube.CoreV1().Secrets("ambit-system").Delete(ctx, captureCAKeySecret, metav1.DeleteOptions{})
	_ = EnsureCaptureTLS(ctx, kube, "ambit-system", at.Add(2*captureCAOverlap)) // B's period is over, and no certificate is of B or A: D, C
	if n := len(bundleOf(t, kube)); n != 2 {
		t.Fatalf("after the period of the older CAs: %d CAs, want 2 (the new one and the one before)", n)
	}
}

// A failure between the key and the bundle (the key was written, the ConfigMap was not) is repaired by the next pass: the leaf certificates were not touched.
func TestAFailedBundleWriteIsRepairedByTheNextPass(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	kube := fake.NewSimpleClientset()
	ctx := context.Background()
	const ns = "ambit-system"
	_ = EnsureCaptureTLS(ctx, kube, ns, now)
	server0 := secretCrt(t, kube, CaptureTLSSecret)
	_ = kube.CoreV1().Secrets(ns).Delete(ctx, captureCAKeySecret, metav1.DeleteOptions{})
	kube.PrependReactor("update", "configmaps", func(k2 clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("the API server did not answer")
	})
	if err := EnsureCaptureTLS(ctx, kube, ns, now.Add(time.Hour)); err == nil {
		t.Fatal("a failed write of the bundle was not reported")
	}
	kube.ReactionChain = kube.ReactionChain[1:]
	if err := EnsureCaptureTLS(ctx, kube, ns, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n := len(bundleOf(t, kube)); n != 2 || secretCrt(t, kube, CaptureTLSSecret) != server0 {
		t.Fatalf("after the repair: %d CAs (want 2), certificate changed: %v", n, secretCrt(t, kube, CaptureTLSSecret) != server0)
	}
}

// A CA that still signs a certificate in a Secret stays in the bundle at a second change, even when its renewal period is over (the console was away).
func TestASecondCAChangeKeepsTheCAOfACertificateInUse(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	kube, at := installWithNewCA(t, now) // CAs: B, A; the certificates are of A
	ctx := context.Background()
	_ = kube.CoreV1().Secrets("ambit-system").Delete(ctx, captureCAKeySecret, metav1.DeleteOptions{})
	_ = EnsureCaptureTLS(ctx, kube, "ambit-system", at.Add(3*captureCAOverlap)) // B's period is long over, the certificates are still of A
	if n := len(bundleOf(t, kube)); n != 3 {
		t.Fatalf("%d CAs in the bundle, want 3: A still signs the certificates in use", n)
	}
}

// A failed read of a certificate Secret in the pass that makes a new CA fails the pass, and nothing is written: the next pass keeps the CA
// that signs the certificate in use.
func TestAFailedReadOfACertificateSecretDoesNotDropACAInUse(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	kube, at := installWithNewCA(t, now) // CAs: B, A; the certificates are of A
	ctx := context.Background()
	_ = kube.CoreV1().Secrets("ambit-system").Delete(ctx, captureCAKeySecret, metav1.DeleteOptions{})
	bundle0 := bundleOf(t, kube)
	fail := true
	kube.PrependReactor("get", "secrets", func(a clienttesting.Action) (bool, runtime.Object, error) {
		if fail && a.(clienttesting.GetAction).GetName() == CaptureClientSecret {
			return true, nil, errors.New("the API server did not answer")
		}
		return false, nil, nil
	})
	late := at.Add(3 * captureCAOverlap) // B's period is over: only the certificates in use keep A
	if err := EnsureCaptureTLS(ctx, kube, "ambit-system", late); err == nil {
		t.Fatal("a failed read of the client certificate Secret was not reported")
	}
	if got := bundleOf(t, kube); len(got) != len(bundle0) || !got[0].Equal(bundle0[0]) {
		t.Fatal("the bundle changed in a pass that failed")
	}
	fail = false
	if err := EnsureCaptureTLS(ctx, kube, "ambit-system", late.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n := len(bundleOf(t, kube)); n != 3 {
		t.Fatalf("%d CAs after the retry, want 3: A still signs the certificates in use", n)
	}
}

// A cluster admin replaces the CA at once by deleting the key Secret and the ConfigMap together: one CA in the bundle, and both certificates
// are made again from it in the same pass (the old CA does not stay for the overlap).
func TestDeletingTheKeyAndTheConfigMapReplacesTheCAAtOnce(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	kube := fake.NewSimpleClientset()
	ctx := context.Background()
	const ns = "ambit-system"
	_ = EnsureCaptureTLS(ctx, kube, ns, now)
	first, server0, client0 := bundleOf(t, kube), secretCrt(t, kube, CaptureTLSSecret), secretCrt(t, kube, CaptureClientSecret)
	_ = kube.CoreV1().Secrets(ns).Delete(ctx, captureCAKeySecret, metav1.DeleteOptions{})
	_ = kube.CoreV1().ConfigMaps(ns).Delete(ctx, CaptureCAConfigMap, metav1.DeleteOptions{})
	at := now.Add(time.Hour)
	if err := EnsureCaptureTLS(ctx, kube, ns, at); err != nil {
		t.Fatal(err)
	}
	got := bundleOf(t, kube)
	if len(got) != 1 || got[0].Equal(first[0]) {
		t.Fatalf("%d CAs in the bundle, or the CA is the old one: want the new CA alone", len(got))
	}
	if secretCrt(t, kube, CaptureTLSSecret) == server0 || secretCrt(t, kube, CaptureClientSecret) == client0 {
		t.Fatal("a certificate was not made again in the same pass")
	}
	pool := x509.NewCertPool()
	pool.AddCert(got[0])
	for name, use := range map[string]x509.ExtKeyUsage{CaptureTLSSecret: x509.ExtKeyUsageServerAuth, CaptureClientSecret: x509.ExtKeyUsageClientAuth} {
		b, _ := pem.Decode([]byte(secretCrt(t, kube, name)))
		c, _ := x509.ParseCertificate(b.Bytes)
		if _, err := c.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: at.Add(time.Minute), KeyUsages: []x509.ExtKeyUsage{use}}); err != nil {
			t.Errorf("%s does not verify against the new CA: %v", name, err)
		}
	}
}
