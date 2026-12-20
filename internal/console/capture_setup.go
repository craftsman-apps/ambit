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
	// A new CA is added to the bundle in the ConfigMap ambit-capture-ca next to the old one (#906). The certificates of the receiver and of the
	// gateway move to the new CA after captureBundleSettle (the kubelet has updated the mounted ConfigMap, the receiver has read it, and the
	// gateway has the bundle); the old CA leaves the bundle after captureCAOverlap, one renewal period (the check runs once a day).
	captureBundleSettle = 15 * time.Minute
	captureCAOverlap    = 24 * time.Hour
	// captureCABackdate is how far before its creation a new CA starts (clock differences); the creation time is NotBefore plus this.
	captureCABackdate = time.Hour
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
//
// A new CA does not replace the old one at once: the ConfigMap holds both (the new one first) for captureCAOverlap, and the two certificates
// (the receiver's and the gateway's) stay with the old CA for captureBundleSettle, so that the gateway and the receiver both have the
// bundle before a certificate of the new CA is used. The time of the change is in the bundle itself (NotBefore of the first CA), so a
// restart of the console loses nothing.
func EnsureCaptureTLS(ctx context.Context, kube kubernetes.Interface, ns string, now time.Time) error {
	_, err := ensureCaptureTLS(ctx, kube, ns, now)
	return err
}

// ensureCaptureTLS does the work of EnsureCaptureTLS; changing says that the bundle still holds an old CA (the caller looks again soon).
func ensureCaptureTLS(ctx context.Context, kube kubernetes.Interface, ns string, now time.Time) (changing bool, err error) {
	secrets := kube.CoreV1().Secrets(ns)
	caKeyPEM, bundlePEM, err := readCA(ctx, kube, ns)
	if err != nil {
		return false, err
	}
	certs := parseBundle(bundlePEM)
	var caKey *ecdsa.PrivateKey
	var caCert *x509.Certificate
	if caKeyPEM != nil && bundlePEM != nil {
		caKey, caCert = parseCA(caKeyPEM, bundlePEM, now)
	}
	if caKey == nil { // missing, damaged or about to expire: a new CA, and with it new certificates
		var keyPEM []byte
		if caKey, caCert, _, keyPEM, err = newCA(now); err != nil {
			return false, err
		}
		// The CAs that the certificates in use may still come from: the CA that signed until now, and an older one only while the CA that
		// replaced it is within its own renewal period (a repeated change must not keep an old CA for ever).
		// A CA that signed a certificate that is still in a Secret stays too (the console was away and the certificates did not move).
		var inUse []string
		for _, name := range []string{CaptureTLSSecret, CaptureClientSecret} {
			cur, gerr := secrets.Get(ctx, name, metav1.GetOptions{})
			if gerr != nil && !apierrors.IsNotFound(gerr) { // a failed read must not let a CA that signs a certificate in use leave the bundle; nothing is written yet
				return false, gerr
			}
			if gerr == nil {
				inUse = append(inUse, string(cur.Data["tls.crt"]))
			}
		}
		var old []*x509.Certificate
		for i, c := range certs {
			keep := i == 0 || now.Before(certs[i-1].NotBefore.Add(captureCABackdate+captureCAOverlap)) || slices.ContainsFunc(inUse, func(crt string) bool { return signedBy(crt, c) })
			if now.Before(c.NotAfter) && keep {
				old = append(old, c)
			}
		}
		certs = append([]*x509.Certificate{caCert}, old...)
		if err := putSecret(ctx, secrets, captureCAKeySecret, map[string][]byte{"ca.key": keyPEM}); err != nil {
			return false, err
		}
		if err := putConfigMap(ctx, kube, ns, CaptureCAConfigMap, map[string]string{"ca.crt": string(encodeBundle(certs))}); err != nil {
			return false, err
		}
	}
	// While both sides may not have the bundle yet, a certificate of any CA of the bundle is good and stays until it ends (a renewal 30 days
	// before the end would use the new CA at once); after that, only one of the new CA is good, and one with 30 days left is made again.
	trusted, margin := []*x509.Certificate{caCert}, captureRenewBefore
	if len(certs) > 1 && now.Before(caCert.NotBefore.Add(captureCABackdate+captureBundleSettle)) {
		trusted, margin = certs, 0
	}
	server, err := ensureLeaf(ctx, secrets, CaptureTLSSecret, func(crt []byte) bool { return leafOK(crt, trusted, ns, now, margin) },
		func() ([]byte, []byte, error) { return newLeaf(caKey, caCert, ns, now) })
	if err != nil {
		return false, err
	}
	client, err := ensureLeaf(ctx, secrets, CaptureClientSecret, func(crt []byte) bool { return clientLeafOK(crt, trusted, now, margin) },
		func() ([]byte, []byte, error) { return newClientLeaf(caKey, caCert, now) })
	if err != nil {
		return false, err
	}
	// The old CA leaves only when both certificates are of the new CA and have been in their Secrets for the settle time (a console that was
	// away past the renewal period must not make the certificates and remove the old CA in one pass).
	if len(certs) > 1 && !now.Before(caCert.NotBefore.Add(captureCABackdate+captureCAOverlap)) &&
		movedAndSettled(server, caCert, now) && movedAndSettled(client, caCert, now) {
		certs = certs[:1]
	}
	return len(certs) > 1, ensureCAConfigMap(ctx, kube, ns, encodeBundle(certs))
}

// parseBundle reads the CA certificates of a PEM bundle (the signing CA first); a block that is not a certificate is skipped.
func parseBundle(p []byte) (certs []*x509.Certificate) {
	for {
		var b *pem.Block
		if b, p = pem.Decode(p); b == nil {
			return certs
		}
		if c, err := x509.ParseCertificate(b.Bytes); err == nil && b.Type == "CERTIFICATE" {
			certs = append(certs, c)
		}
	}
}

func encodeBundle(certs []*x509.Certificate) []byte {
	var out []byte
	for _, c := range certs {
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})...)
	}
	return out
}

// ensureLeaf makes the certificate in Secret name when it is missing or ok says it is not good any more (the CA changed, it has less than
// 30 days left, or it is of an older version of Ambit).
func ensureLeaf(ctx context.Context, secrets interface {
	Get(context.Context, string, metav1.GetOptions) (*corev1.Secret, error)
	Create(context.Context, *corev1.Secret, metav1.CreateOptions) (*corev1.Secret, error)
	Update(context.Context, *corev1.Secret, metav1.UpdateOptions) (*corev1.Secret, error)
}, name string, ok func(crt []byte) bool, issue func() (crt, key []byte, err error)) (crt []byte, err error) {
	cur, err := secrets.Get(ctx, name, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}
	if err == nil && ok(cur.Data["tls.crt"]) {
		if _, kerr := tls.X509KeyPair(cur.Data["tls.crt"], cur.Data["tls.key"]); kerr == nil {
			return cur.Data["tls.crt"], nil
		}
	}
	crt, key, err := issue()
	if err != nil {
		return nil, err
	}
	return crt, putSecret(ctx, secrets, name, map[string][]byte{"tls.crt": crt, "tls.key": key})
}

// signedBy says that the certificate (PEM) is signed by the CA.
func signedBy(crt string, ca *x509.Certificate) bool {
	b, _ := pem.Decode([]byte(crt))
	if b == nil {
		return false
	}
	c, err := x509.ParseCertificate(b.Bytes)
	return err == nil && c.CheckSignatureFrom(ca) == nil
}

// movedAndSettled: the certificate is signed by this CA and was made at least captureBundleSettle ago (its NotBefore is captureCABackdate before that).
func movedAndSettled(crt []byte, ca *x509.Certificate, now time.Time) bool {
	b, _ := pem.Decode(crt)
	if b == nil {
		return false
	}
	c, err := x509.ParseCertificate(b.Bytes)
	return err == nil && c.CheckSignatureFrom(ca) == nil && !now.Before(c.NotBefore.Add(captureCABackdate+captureBundleSettle))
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
	tpl := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: "ambit-capture CA"}, NotBefore: now.Add(-captureCABackdate),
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

// clientLeafOK: the certificate is signed by one of these CAs, is good for a client, and has more than margin left.
func clientLeafOK(crt []byte, cas []*x509.Certificate, now time.Time, margin time.Duration) bool {
	b, _ := pem.Decode(crt)
	if b == nil {
		return false
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil || c.NotAfter.Sub(now) < margin || now.Before(c.NotBefore) {
		return false
	}
	pool := x509.NewCertPool()
	for _, ca := range cas {
		pool.AddCert(ca)
	}
	_, err = c.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	return err == nil
}

// leafOK: the certificate is signed by one of these CAs, holds the names, and has more than margin left.
func leafOK(crt []byte, cas []*x509.Certificate, ns string, now time.Time, margin time.Duration) bool {
	b, _ := pem.Decode(crt)
	if b == nil {
		return false
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil || c.NotAfter.Sub(now) < margin || now.Before(c.NotBefore) {
		return false
	}
	pool := x509.NewCertPool()
	for _, ca := range cas {
		pool.AddCert(ca)
	}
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
	// erase_id (the ID that ties an erased record to its erase-started record) came in 0.9.0: the ALTER adds it to the table of an older install.
	for _, ddl := range []string{capture.CaptureDDL(), capture.AuditDDL(auditDays), "ALTER TABLE " + capture.AuditTable + " ADD COLUMN IF NOT EXISTS detail String",
		"ALTER TABLE " + capture.AuditTable + " ADD COLUMN IF NOT EXISTS erase_id String"} {
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			return fmt.Errorf("create the capture tables: %w", err)
		}
	}
	return nil
}

// EnsureAuditColumn adds erase_id to the capture audit table of an install that has it (an older release made it without that column). With
// capture turned off the console still writes proofs (expiry, erasure), so it needs the column too. A missing table is not an error: capture
// was never turned on, and the table is made, with the column, when it is.
func EnsureAuditColumn(ctx context.Context, db execer) error {
	if _, err := db.ExecContext(ctx, "ALTER TABLE "+capture.AuditTable+" ADD COLUMN IF NOT EXISTS erase_id String"); err != nil && !unknownTable(err) {
		return fmt.Errorf("add erase_id to the capture audit table: %w", err)
	}
	return nil
}

// RunAuditColumn calls EnsureAuditColumn until it works once (ClickHouse may not answer at the start). It is for capture turned off.
func (a *Audit) RunAuditColumn(ctx context.Context, retry time.Duration) {
	for ctx.Err() == nil {
		err := EnsureAuditColumn(ctx, a.DB)
		if err == nil {
			return
		}
		slog.Warn("capture: the audit table could not be brought up to date", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}

// RunCaptureTLS makes the certificate of ambit-capture, retries every 15 seconds until it works, and checks it once a day (a certificate
// is made again 30 days before it ends). ambit-capture does not start until the Secret exists.
func RunCaptureTLS(ctx context.Context, kube kubernetes.Interface, ns string, now func() time.Time) {
	wait := 15 * time.Second
	for {
		if changing, err := ensureCaptureTLS(ctx, kube, ns, now()); err != nil {
			slog.Warn("capture: the certificate of ambit-capture is not ready", "err", err)
			wait = 15 * time.Second
		} else if changing { // a new CA: the certificates move after the settle time, and the old CA leaves after the overlap
			wait = captureBundleSettle / 3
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
