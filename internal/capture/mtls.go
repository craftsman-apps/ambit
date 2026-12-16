package capture

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"os"
	"sync"
	"time"
)

// ReloadingCA reads the CA that signs the certificate of the gateway from a file (the ConfigMap ambit-capture-ca, mounted), and reads it
// again when Every has passed (the kubelet updates a mounted ConfigMap), so that a new CA needs no restart. A read that fails keeps the pool
// that was read before; when there never was one, every handshake fails. The file may hold more than one certificate (the console keeps the old
// CA next to the new one while it replaces the CA, #906): a client certificate of any of them is good.
//
// A read that fails is logged once for each state of the file (the same failure is not logged again for each connection), and again when the
// file changes and still fails.
type ReloadingCA struct {
	File  string
	Every time.Duration // 0: 10 seconds
	Log   *slog.Logger  // nil: the default logger
	mu    sync.Mutex
	pool  *x509.CertPool
	read  time.Time
	fault string // the failure that was logged last (its text and the hash of the file); empty after a good read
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
			r.pool, r.read, r.fault = pool, time.Now(), ""
			return pool, nil
		}
		err = errors.New(r.File + " holds no certificate")
	}
	r.logFault(err, pem)
	if r.pool != nil {
		r.read = time.Now() // not a read of the file for each connection while it is damaged
		return r.pool, nil  // keep the pool that was read; the next try is after Every
	}
	return nil, err
}

// logFault logs a failed read once for each state of the file: the same error with the same content is not logged again.
func (r *ReloadingCA) logFault(err error, content []byte) {
	sum := sha256.Sum256(content)
	fault := err.Error() + " " + string(sum[:])
	if fault == r.fault {
		return
	}
	r.fault = fault
	log := r.Log
	if log == nil {
		log = slog.Default()
	}
	if r.pool != nil {
		log.Error("capture: the CA file for the client certificates could not be read; the receiver keeps the CA it read before", "file", r.File, "err", err)
	} else {
		log.Error("capture: the CA file for the client certificates could not be read, and there is none from before: every connection is refused", "file", r.File, "err", err)
	}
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
