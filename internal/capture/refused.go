package capture

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"google.golang.org/grpc/credentials"
)

// Reasons of ambit_capture_connections_refused_total: a small fixed set, so that the label never holds text from the peer.
const (
	RefusedNoCertificate = "no certificate" // the client sent no certificate
	RefusedUnknownCA     = "unknown CA"     // the client certificate is not signed by a CA of the bundle
	RefusedExpired       = "expired"        // the client certificate is expired or not valid yet
	RefusedOther         = "other"          // any other failed handshake (another client check, a client that does not trust the receiver, a damaged CA file)
)

// refusalReason sorts the error of a failed server handshake into one of the reasons above.
func refusalReason(err error) string {
	var verify *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	switch {
	case errors.As(err, &verify) && errors.As(err, &unknown):
		return RefusedUnknownCA
	case errors.As(err, &verify) && errors.As(err, &invalid) && invalid.Reason == x509.Expired: // also "not valid yet"
		return RefusedExpired
	case err.Error() == "tls: client didn't provide a certificate": // crypto/tls has no error type for it; the whole text, so that a name in a certificate cannot match
		return RefusedNoCertificate
	}
	return RefusedOther
}

// refusals counts the connections that fail the TLS handshake and logs them, at most once for each reason in each Every (the other ones are
// counted and the next line says how many there were): a client that retries must not fill the log.
type refusals struct {
	metrics *Metrics
	log     *slog.Logger
	every   time.Duration
	now     func() time.Time

	mu         sync.Mutex
	last       map[string]time.Time
	suppressed map[string]int
}

func newRefusals(m *Metrics, log *slog.Logger, every time.Duration, now func() time.Time) *refusals {
	if log == nil {
		log = slog.Default()
	}
	return &refusals{metrics: m, log: log, every: every, now: now, last: map[string]time.Time{}, suppressed: map[string]int{}}
}

func (r *refusals) refused(peer net.Addr, err error) {
	reason := refusalReason(err)
	if r.metrics != nil && r.metrics.ConnectionsRefused != nil {
		r.metrics.ConnectionsRefused.WithLabelValues(reason).Inc()
	}
	r.mu.Lock()
	now := r.now()
	if last, ok := r.last[reason]; ok && now.Sub(last) < r.every {
		r.suppressed[reason]++
		r.mu.Unlock()
		return
	}
	r.last[reason] = now
	skipped := r.suppressed[reason]
	r.suppressed[reason] = 0
	r.mu.Unlock()
	msg := err.Error()
	if len(msg) > 200 { // the text may hold names from the certificate of the peer
		msg = msg[:200]
	}
	addr := "unknown"
	if peer != nil {
		addr = peer.String()
	}
	r.log.Warn("capture: a connection was refused at the TLS handshake", "peer", addr, "reason", reason, "err", msg, "alsoRefusedSinceTheLastLine", skipped)
}

// refusalCreds wraps the credentials of the server to see each failed handshake.
type refusalCreds struct {
	credentials.TransportCredentials
	r *refusals
}

// readCounter counts the bytes the peer sent, to tell a port check (nothing was sent) from a handshake that failed.
type readCounter struct {
	net.Conn
	n atomic.Int64
}

func (c *readCounter) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.n.Add(int64(n))
	return n, err
}

func (c refusalCreds) ServerHandshake(conn net.Conn) (net.Conn, credentials.AuthInfo, error) {
	rc := &readCounter{Conn: conn}
	out, info, err := c.TransportCredentials.ServerHandshake(rc)
	// A peer that closed or reset before it sent anything (a port check) was not refused.
	if err != nil && !(rc.n.Load() == 0 && (errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET))) {
		c.r.refused(conn.RemoteAddr(), err)
	}
	return out, info, err
}

func (c refusalCreds) Clone() credentials.TransportCredentials {
	return refusalCreds{c.TransportCredentials.Clone(), c.r}
}
