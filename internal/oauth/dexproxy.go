package oauth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"google.golang.org/grpc/codes"
)

// DexAPIAudience is the audience of the projected service account token that the console sends to Dex's gRPC API (the proxy
// dex-api in Dex's pod checks it).
const DexAPIAudience = "ambit-dex-api"

// DexAPIRefused counts the calls that the Dex proxy refused, by reason: no_token, bad_token (the API server does not accept the
// token, or it was made for another audience), other_account, cannot_check (the API server could not be asked), busy (too many
// reviews of new tokens from one address).
var DexAPIRefused = promauto.NewCounterVec(prometheus.CounterOpts{Name: "ambit_dex_api_refused_total",
	Help: "Calls to Dex's gRPC API that the proxy refused, by reason."}, []string{"reason"})

// grpcRefuse answers a gRPC call without passing it on: a "trailers-only" response, which is how a gRPC server refuses a call
// (HTTP status 200, the gRPC status in the headers). A plain HTTP error would reach the caller as Unknown or Internal.
func grpcRefuse(w http.ResponseWriter, code codes.Code, msg string) {
	h := w.Header()
	h.Set("Content-Type", "application/grpc")
	h.Set("Grpc-Status", strconv.Itoa(int(code)))
	h.Set("Grpc-Message", msg)
	// End the caller's connection after this answer (HTTP/2: GOAWAY), so a caller with no valid token cannot keep one of the few
	// connection places by sending one refused call a minute.
	h.Set("Connection", "close")
	w.WriteHeader(http.StatusOK)
}

// DexAPIProxy is the only way into Dex's gRPC API from outside its pod (Dex listens on the pod's loopback address, upstream is
// host:port). A call passes only through the guard, which must have been made for DexAPIAudience; a refused call gets
// Unauthenticated (no token, or one that the API server does not accept), PermissionDenied (another service account) or
// Unavailable (the API server could not be asked), and is counted in DexAPIRefused. The token never reaches Dex.
func DexAPIProxy(upstream string, g ServiceAccountGuard) http.Handler {
	g.Refuse = func(w http.ResponseWriter, _ *http.Request, why Refusal) {
		reason, code, msg := "no_token", codes.Unauthenticated, "no token"
		switch why {
		case RefusedBadToken:
			reason, msg = "bad_token", "the token is not accepted"
		case RefusedOtherAccount:
			reason, code, msg = "other_account", codes.PermissionDenied, "not allowed"
		case RefusedCannotCheck:
			reason, code, msg = "cannot_check", codes.Unavailable, "cannot check the token"
		case RefusedBusy:
			reason, code, msg = "busy", codes.ResourceExhausted, "too many requests"
		}
		DexAPIRefused.WithLabelValues(reason).Inc()
		grpcRefuse(w, code, msg)
	}
	var p http.Protocols
	p.SetUnencryptedHTTP2(true) // gRPC needs HTTP/2; Dex's port is plain inside the pod
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(&url.URL{Scheme: "http", Host: upstream})
			pr.Out.Header.Del("Authorization")
		},
		// A Dex that stalls (its storage is the API server) ends a call after 30 seconds instead of holding it for ever.
		Transport: &http.Transport{Protocols: &p, IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: 30 * time.Second},
		// No FlushInterval: ReverseProxy flushes at once by itself when the answer has no length (a gRPC call with a message), and
		// not at all when the stream ends with the headers (an error status). A timer that flushes the headers of an answer with no
		// body would send them without the end of the stream, and gRPC clients reject that ("closed the stream without trailers").
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			var tooBig *http.MaxBytesError // the guard's limit on the request: not a Dex outage, and a retry cannot help
			if errors.As(err, &tooBig) {
				grpcRefuse(w, codes.ResourceExhausted, "the request is too large")
				return
			}
			slog.Error("dex api proxy", "path", r.URL.Path, "err", err)
			grpcRefuse(w, codes.Unavailable, "Dex did not answer")
		},
	}
	return g.Wrap(rp)
}

// DexAPIServer is the proxy's server: HTTP/2 without TLS only (gRPC), with limits for a container of 64Mi. The console makes one call
// at a time with a token of 1 to 2 KiB, so a connection may have 4 calls in flight, 8 KiB of headers per call and 10 seconds without
// a call. A call that waits for its token check holds at most 64 KiB of its body (the guard limits the body only after the check),
// and a connection at most 64 KiB. With DexAPIMaxConns connections the worst case is about 64 x (64 KiB of body + 4 x 8 KiB of
// headers + 5 goroutines of 8 KiB) = about 10 MiB, in a container with a limit of 64Mi.
func DexAPIServer(addr string, h http.Handler) *http.Server {
	var p http.Protocols
	p.SetUnencryptedHTTP2(true)
	return &http.Server{Addr: addr, Handler: h, Protocols: &p, ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8 << 10,
		HTTP2: &http.HTTP2Config{MaxConcurrentStreams: 4, MaxReadFrameSize: 16 << 10, MaxReceiveBufferPerConnection: 64 << 10, MaxReceiveBufferPerStream: 64 << 10}}
}

// DexAPIMaxConns is the most connections that the proxy holds at once (the console uses one).
const DexAPIMaxConns = 64

// LimitListen listens on addr for at most max connections at a time; a new one waits until another ends. The Dex API uses
// DexAPIMaxConns, its metrics server a few, the Hydra admin proxy AdminProxyMaxConns.
func LimitListen(addr string, max int) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return &limitListener{Listener: ln, sem: make(chan struct{}, max), done: make(chan struct{})}, nil
}

type limitListener struct {
	net.Listener
	sem  chan struct{}
	done chan struct{} // closed by Close: an Accept that waits for a place ends (http.Server.Close waits for its accept loop)
	once sync.Once
}

func (l *limitListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.Listener.Close()
}

func (l *limitListener) Accept() (net.Conn, error) {
	select {
	case l.sem <- struct{}{}:
	case <-l.done:
		return nil, net.ErrClosed
	}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.sem
		return nil, err
	}
	return &limitConn{Conn: c, release: sync.OnceFunc(func() { <-l.sem })}, nil
}

type limitConn struct {
	net.Conn
	release func()
}

func (c *limitConn) Close() error { defer c.release(); return c.Conn.Close() }

// DexTokenFile is the console's credential for every call to Dex's gRPC API: the service account token in a file, read at each
// call (the kubelet replaces the file before the token expires). The hop is plain HTTP/2 inside the cluster, so it does not
// require transport security.
type DexTokenFile string

func (f DexTokenFile) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	tok, err := os.ReadFile(string(f))
	if err != nil {
		return nil, fmt.Errorf("dex api: the service account token: %w", err)
	}
	return map[string]string{"authorization": "Bearer " + strings.TrimSpace(string(tok))}, nil
}

func (DexTokenFile) RequireTransportSecurity() bool { return false }
