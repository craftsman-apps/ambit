package capture

import (
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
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
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	switch {
	case strings.Contains(err.Error(), "client didn't provide a certificate"): // no error type for it in crypto/tls
		return RefusedNoCertificate
	case errors.As(err, &unknown):
		return RefusedUnknownCA
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired: // also "not valid yet"
		return RefusedExpired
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
	if errors.Is(err, io.EOF) { // the peer closed before it sent anything (a port check): nobody was refused
		return
	}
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

func (c refusalCreds) ServerHandshake(conn net.Conn) (net.Conn, credentials.AuthInfo, error) {
	out, info, err := c.TransportCredentials.ServerHandshake(conn)
	if err != nil {
		c.r.refused(conn.RemoteAddr(), err)
	}
	return out, info, err
}

func (c refusalCreds) Clone() credentials.TransportCredentials {
	return refusalCreds{c.TransportCredentials.Clone(), c.r}
}
