package console

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"log/slog"
	"math/big"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/craftsman-apps/ambit/internal/capture"
)

// What the console makes for ambit-capture when capture is on (the chart never renders a secret, GitOps rule 6):
//
//	Secret    ambit-capture-clickhouse   the password of the receiver's ClickHouse user (bundled ClickHouse only)
//	Secret    ambit-capture-ca-key       the private key of the CA (console only; ambit-capture never sees it)
//	Secret    ambit-capture-tls          the certificate and key of ambit-capture (tls.crt, tls.key)
//	Secret    ambit-capture-client       the certificate and key that the gateway presents to ambit-capture (tls.crt, tls.key); the TLS policy
//	                                     names it (mtlsCertificateRef), and ambit-capture takes a connection only with a certificate of the CA
//	ConfigMap ambit-capture-ca           the CA certificate (ca.crt), which the gateway checks the certificate against
//
// The admission policy ambit-capture-keys-writer lets only the console write them.
const (
	CaptureClickHouseSecret = "ambit-capture-clickhouse"
	captureCAKeySecret      = "ambit-capture-ca-key"
	CaptureTLSSecret        = "ambit-capture-tls"
	CaptureClientSecret     = "ambit-capture-client"
	CaptureCAConfigMap      = "ambit-capture-ca"
	captureRenewBefore      = 30 * 24 * time.Hour
)

// EnsureCaptureClickHousePassword creates the receiver's ClickHouse password once.
func EnsureCaptureClickHousePassword(ctx context.Context, kube kubernetes.Interface, ns string) error {
	secrets := kube.CoreV1().Secrets(ns)
	_, err := secrets.Get(ctx, CaptureClickHouseSecret, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = secrets.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: CaptureClickHouseSecret},
			Data: map[string][]byte{"password": []byte(randomPassword(40))}}, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			err = nil
		}
	}
	if err != nil {
		return fmt.Errorf("%s: %w", CaptureClickHouseSecret, err)
	}
	return nil
}

// CaptureHosts are the names the certificate of ambit-capture holds. The gateway checks the one in the sni of the TLS policy.
func CaptureHosts(ns string) []string {
	return []string{"ambit-capture", "ambit-capture." + ns, "ambit-capture." + ns + ".svc", "ambit-capture." + ns + ".svc.cluster.local"}
}

// EnsureCaptureTLS makes the CA and the certificate of ambit-capture when they are missing, and makes the certificate again when it has
// less than 30 days left or does not hold the right names. It is safe to call again and again.
func EnsureCaptureTLS(ctx context.Context, kube kubernetes.Interface, ns string, now time.Time) error {
	secrets := kube.CoreV1().Secrets(ns)
	caKeyPEM, caCertPEM, err := readCA(ctx, kube, ns)
	if err != nil {
		return err
	}
	var caKey *ecdsa.PrivateKey
	var caCert *x509.Certificate
	if caKeyPEM != nil && caCertPEM != nil {
		caKey, caCert = parseCA(caKeyPEM, caCertPEM, now)
	}
	if caKey == nil { // missing, damaged or about to expire: a new CA, and with it a new certificate
		if caKey, caCert, caCertPEM, caKeyPEM, err = newCA(now); err != nil {
			return err
		}
		if err := putSecret(ctx, secrets, captureCAKeySecret, map[string][]byte{"ca.key": caKeyPEM}); err != nil {
			return err
		}
		if err := putConfigMap(ctx, kube, ns, CaptureCAConfigMap, map[string]string{"ca.crt": string(caCertPEM)}); err != nil {
			return err
		}
	}
	if err := ensureLeaf(ctx, secrets, CaptureTLSSecret, func(crt []byte) bool { return leafOK(crt, caCert, ns, now) },
		func() ([]byte, []byte, error) { return newLeaf(caKey, caCert, ns, now) }); err != nil {
		return err
	}
	if err := ensureLeaf(ctx, secrets, CaptureClientSecret, func(crt []byte) bool { return clientLeafOK(crt, caCert, now) },
		func() ([]byte, []byte, error) { return newClientLeaf(caKey, caCert, now) }); err != nil {
		return err
	}
	return ensureCAConfigMap(ctx, kube, ns, caCertPEM)
}

// ensureLeaf makes the certificate in Secret name when it is missing or ok says it is not good any more (the CA changed, it has less than
// 30 days left, or it is of an older version of Ambit).
func ensureLeaf(ctx context.Context, secrets interface {
	Get(context.Context, string, metav1.GetOptions) (*corev1.Secret, error)
	Create(context.Context, *corev1.Secret, metav1.CreateOptions) (*corev1.Secret, error)
	Update(context.Context, *corev1.Secret, metav1.UpdateOptions) (*corev1.Secret, error)
}, name string, ok func(crt []byte) bool, issue func() (crt, key []byte, err error)) error {
	cur, err := secrets.Get(ctx, name, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if err == nil && ok(cur.Data["tls.crt"]) {
		if _, kerr := tls.X509KeyPair(cur.Data["tls.crt"], cur.Data["tls.key"]); kerr == nil {
			return nil
		}
	}
	crt, key, err := issue()
	if err != nil {
		return err
	}
	return putSecret(ctx, secrets, name, map[string][]byte{"tls.crt": crt, "tls.key": key})
}

func readCA(ctx context.Context, kube kubernetes.Interface, ns string) (keyPEM, certPEM []byte, err error) {
	sec, err := kube.CoreV1().Secrets(ns).Get(ctx, captureCAKeySecret, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, nil, err
	}
	if err == nil {
		keyPEM = sec.Data["ca.key"]
	}
	cm, err := kube.CoreV1().ConfigMaps(ns).Get(ctx, CaptureCAConfigMap, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, nil, err
	}
	if err == nil {
		certPEM = []byte(cm.Data["ca.crt"])
	}
	return keyPEM, certPEM, nil
}

func parseCA(keyPEM, certPEM []byte, now time.Time) (*ecdsa.PrivateKey, *x509.Certificate) {
	kb, _ := pem.Decode(keyPEM)
	cb, _ := pem.Decode(certPEM)
	if kb == nil || cb == nil {
		return nil, nil
	}
	key, err := x509.ParseECPrivateKey(kb.Bytes)
	if err != nil {
		return nil, nil
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil || cert.NotAfter.Sub(now) < 2*captureRenewBefore || now.Before(cert.NotBefore) {
		return nil, nil
	}
	if pub, ok := cert.PublicKey.(*ecdsa.PublicKey); !ok || !pub.Equal(&key.PublicKey) {
		return nil, nil
	}
	return key, cert
}

func newCA(now time.Time) (*ecdsa.PrivateKey, *x509.Certificate, []byte, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	tpl := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: "ambit-capture CA"}, NotBefore: now.Add(-time.Hour),
		NotAfter: now.AddDate(10, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	kd, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return key, cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}), nil
}

func newLeaf(caKey *ecdsa.PrivateKey, ca *x509.Certificate, ns string, now time.Time) (crt, key []byte, err error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	hosts := CaptureHosts(ns)
	tpl := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: hosts[len(hosts)-1]}, DNSNames: hosts,
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca, &k.PublicKey, caKey)
	if err != nil {
		return nil, nil, err
	}
	kd, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}), nil
}

// CaptureClientName is the name in the client certificate of the gateway. ambit-capture checks the CA and the use of the certificate, not the name.
const CaptureClientName = "ambit-capture-gateway"

// newClientLeaf makes the certificate that the gateway presents to ambit-capture: the same CA, and the use ClientAuth only.
func newClientLeaf(caKey *ecdsa.PrivateKey, ca *x509.Certificate, now time.Time) (crt, key []byte, err error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tpl := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: CaptureClientName},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca, &k.PublicKey, caKey)
	if err != nil {
		return nil, nil, err
	}
	kd, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}), nil
}

// clientLeafOK: the certificate is signed by this CA, is good for a client, and has more than 30 days left.
func clientLeafOK(crt []byte, ca *x509.Certificate, now time.Time) bool {
	b, _ := pem.Decode(crt)
	if b == nil {
		return false
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil || c.NotAfter.Sub(now) < captureRenewBefore || now.Before(c.NotBefore) {
		return false
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	_, err = c.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	return err == nil
}

// leafOK: the certificate is signed by this CA, holds the names, and has more than 30 days left.
func leafOK(crt []byte, ca *x509.Certificate, ns string, now time.Time) bool {
	b, _ := pem.Decode(crt)
	if b == nil {
		return false
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil || c.NotAfter.Sub(now) < captureRenewBefore || now.Before(c.NotBefore) {
		return false
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	if _, err := c.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: now, DNSName: CaptureHosts(ns)[3]}); err != nil {
		return false
	}
	have := slices.Clone(c.DNSNames)
	want := CaptureHosts(ns)
	slices.Sort(have)
	slices.Sort(want)
	return slices.Equal(have, want)
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	return n
}

func putSecret(ctx context.Context, secrets interface {
	Get(context.Context, string, metav1.GetOptions) (*corev1.Secret, error)
	Create(context.Context, *corev1.Secret, metav1.CreateOptions) (*corev1.Secret, error)
	Update(context.Context, *corev1.Secret, metav1.UpdateOptions) (*corev1.Secret, error)
}, name string, data map[string][]byte) error {
	cur, err := secrets.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = secrets.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name}, Type: corev1.SecretTypeOpaque, Data: data}, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	cur.Data = data
	_, err = secrets.Update(ctx, cur, metav1.UpdateOptions{})
	return err
}

func putConfigMap(ctx context.Context, kube kubernetes.Interface, ns, name string, data map[string]string) error {
	cms := kube.CoreV1().ConfigMaps(ns)
	cur, err := cms.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = cms.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name}, Data: data}, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	cur.Data = data
	_, err = cms.Update(ctx, cur, metav1.UpdateOptions{})
	return err
}

func ensureCAConfigMap(ctx context.Context, kube kubernetes.Interface, ns string, caCertPEM []byte) error {
	cm, err := kube.CoreV1().ConfigMaps(ns).Get(ctx, CaptureCAConfigMap, metav1.GetOptions{})
	if err == nil && cm.Data["ca.crt"] == string(caCertPEM) {
		return nil
	}
	return putConfigMap(ctx, kube, ns, CaptureCAConfigMap, map[string]string{"ca.crt": string(caCertPEM)})
}

// EnsureCaptureTables creates the two capture tables (the console has CREATE TABLE; the receiver's user can only insert into the first).
// auditDays is evidence.retention in days.
func EnsureCaptureTables(ctx context.Context, db execer, auditDays int) error {
	// detail (JSON: the scope, times and retention of a start; the file of a download) came with the console screens: the ALTER adds it to a table of 5c.
	for _, ddl := range []string{capture.CaptureDDL(), capture.AuditDDL(auditDays), "ALTER TABLE " + capture.AuditTable + " ADD COLUMN IF NOT EXISTS detail String"} {
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			return fmt.Errorf("create the capture tables: %w", err)
		}
	}
	return nil
}

// RunCaptureTLS makes the certificate of ambit-capture, retries every 15 seconds until it works, and checks it once a day (a certificate
// is made again 30 days before it ends). ambit-capture does not start until the Secret exists.
func RunCaptureTLS(ctx context.Context, kube kubernetes.Interface, ns string, now func() time.Time) {
	wait := 15 * time.Second
	for {
		if err := EnsureCaptureTLS(ctx, kube, ns, now()); err != nil {
			slog.Warn("capture: the certificate of ambit-capture is not ready", "err", err)
			wait = 15 * time.Second
		} else {
			wait = 24 * time.Hour
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// RunCapture creates the capture tables (retrying until ClickHouse answers) and then counts what the windows hold until ctx ends.
func (a *Audit) RunCapture(ctx context.Context, windows *CaptureWindows, keys *CaptureKeys, maxBytes int64, auditDays int, retry time.Duration) {
	for ctx.Err() == nil {
		err := EnsureCaptureTables(ctx, a.DB, auditDays)
		if err == nil {
			break
		}
		slog.Warn("capture: the tables are not created yet", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
	slog.Info("capture tables ready")
	(&CaptureCounters{DB: a.DB, Windows: windows, Keys: keys, MaxBytes: maxBytes, Grace: 2 * time.Minute}).Run(ctx)
}
