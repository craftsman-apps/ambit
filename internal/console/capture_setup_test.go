package console

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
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
