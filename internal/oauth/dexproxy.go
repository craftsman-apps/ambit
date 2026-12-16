package oauth

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"google.golang.org/grpc/codes"
)

// DexAPIAudience is the audience of the projected service account token that the console sends to Dex's gRPC API (the proxy
// dex-api in Dex's pod checks it).
const DexAPIAudience = "ambit-dex-api"

// DexAPIRefused counts the calls that the Dex proxy refused, by reason: no_token, bad_token (the API server does not accept the
// token, or it was made for another audience), other_account, cannot_check (the API server could not be asked).
var DexAPIRefused = promauto.NewCounterVec(prometheus.CounterOpts{Name: "ambit_dex_api_refused_total",
	Help: "Calls to Dex's gRPC API that the proxy refused, by reason."}, []string{"reason"})

// grpcRefuse answers a gRPC call without passing it on: a "trailers-only" response, which is how a gRPC server refuses a call
// (HTTP status 200, the gRPC status in the headers). A plain HTTP error would reach the caller as Unknown or Internal.
func grpcRefuse(w http.ResponseWriter, code codes.Code, msg string) {
	h := w.Header()
	h.Set("Content-Type", "application/grpc")
	h.Set("Grpc-Status", strconv.Itoa(int(code)))
	h.Set("Grpc-Message", msg)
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
		Transport:     &http.Transport{Protocols: &p, IdleConnTimeout: 90 * time.Second},
		FlushInterval: -1, // pass each message at once
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Error("dex api proxy", "path", r.URL.Path, "err", err)
			grpcRefuse(w, codes.Unavailable, "Dex did not answer")
		},
	}
	return g.Wrap(rp)
}

// DexAPIServer is the proxy's server: HTTP/2 without TLS only (gRPC), with the limits of adminProxyServer's kind.
func DexAPIServer(addr string, h http.Handler) *http.Server {
	var p http.Protocols
	p.SetUnencryptedHTTP2(true)
	return &http.Server{Addr: addr, Handler: h, Protocols: &p, ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
}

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
