package capture

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
	"sync"
	"time"
)

// ReloadingCA reads the CA that signs the certificate of the gateway from a file (the ConfigMap ambit-capture-ca, mounted), and reads it
// again when Every has passed (the kubelet updates a mounted ConfigMap), so that a new CA needs no restart. A read that fails keeps the pool
// that was read before; when there never was one, every handshake fails.
type ReloadingCA struct {
	File  string
	Every time.Duration // 0: 10 seconds
	mu    sync.Mutex
	pool  *x509.CertPool
	read  time.Time
}

// Pool returns the CA pool.
func (r *ReloadingCA) Pool() (*x509.CertPool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	every := r.Every
	if every == 0 {
		every = 10 * time.Second
	}
	if r.pool != nil && time.Since(r.read) < every {
		return r.pool, nil
	}
	pem, err := os.ReadFile(r.File)
	if err == nil {
		pool := x509.NewCertPool()
		if pool.AppendCertsFromPEM(pem) {
			r.pool, r.read = pool, time.Now()
			return pool, nil
		}
		err = errors.New(r.File + " holds no certificate")
	}
	if r.pool != nil {
		return r.pool, nil // keep the pool that was read; the next call tries again
	}
	return nil, err
}

// ServerTLSConfig is the TLS of the receiver: its own certificate, and a client certificate that is required and checked against the CA
// (for the use of a client: ExtKeyUsage ClientAuth). The gateway presents it (the Secret ambit-capture-client, named in the TLS policy), so a
// pod that is not the gateway cannot send content even when a NetworkPolicy allows it to connect.
func ServerTLSConfig(cert *ReloadingCert, ca *ReloadingCA) *tls.Config {
	base := &tls.Config{GetCertificate: cert.GetCertificate, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2"}}
	// The CA is chosen for each connection, so that a new CA is used without a restart.
	base.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		pool, err := ca.Pool()
		if err != nil {
			return nil, err // fail closed: no CA, no connection
		}
		c := base.Clone()
		c.GetConfigForClient = nil
		c.ClientAuth, c.ClientCAs = tls.RequireAndVerifyClientCert, pool
		return c, nil
	}
	return base
}
