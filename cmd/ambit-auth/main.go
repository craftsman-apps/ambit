// ambit-auth is Ambit's OAuth sign-in component (experimental in 0.8.x, docs/oauth.md). It runs the sign-in host, and two commands
// that run beside Ory Hydra:
//
//	ambit-auth check-database   an init container of Hydra's pods: the DSN, the server and the role (exit 1: not usable)
//	ambit-auth serve            the sign-in host (docs/oauth.md)
//	ambit-auth hydra-keys       a container of Hydra's pods: keeps the signing key sets at one key, and is the pod's readiness
//	ambit-auth hydra-admin-proxy a container of Hydra's pods: the only way to Hydra's admin API from outside the pod (ambit-auth
//	                            and the console, with their service account tokens)
//	ambit-auth dex-api-proxy     a container of Dex's pod: the only way to Dex's gRPC API from outside the pod (the console, with its
//	                            service account token)
//	ambit-auth hydra-public-front a container of Hydra's pods: the only way to Hydra's public API from outside the pod; it refuses
//	                            the token and revoke requests that Hydra must not parse (docs/oauth.md)
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/craftsman-apps/ambit/internal/oauth"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	authnv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: ambit-auth serve | check-database | hydra-keys | hydra-admin-proxy | dex-api-proxy | hydra-public-front")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var err error
	switch os.Args[1] {
	case "check-database":
		err = checkDatabase(ctx, os.Args[2:])
	case "serve":
		err = serve(ctx)
	case "hydra-keys":
		err = hydraKeys(ctx, os.Args[2:])
	case "hydra-admin-proxy":
		err = hydraAdminProxy(ctx, os.Args[2:])
	case "dex-api-proxy":
		err = dexAPIProxy(ctx, os.Args[2:])
	case "hydra-public-front":
		err = hydraPublicFront(ctx, os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		slog.Error("ambit-auth", "command", os.Args[1], "err", err)
		os.Exit(1)
	}
}

func checkDatabase(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("check-database", flag.ExitOnError)
	replicas := fs.Int("replicas", 2, "Hydra pods (each may hold max_conns connections)")
	env := fs.String("dsn-env", "DSN", "environment variable with the DSN")
	_ = fs.Parse(args)
	problems, f, err := oauth.CheckDatabase(ctx, os.Getenv(*env), *replicas)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		for _, p := range problems {
			slog.Error("the database is not usable for Ambit's OAuth sign-in (docs/oauth.md, \"PostgreSQL\")", "problem", p)
		}
		return fmt.Errorf("%d problem(s) with the database", len(problems))
	}
	slog.Info("database ok", "postgresMajor", f.Major(), "tls", f.TLS)
	return nil
}

func hydraKeys(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("hydra-keys", flag.ExitOnError)
	admin := fs.String("admin", "http://127.0.0.1:4446", "Hydra's admin API in this pod (loopback only)")
	listen := fs.String("listen", ":8082", "address of the readiness endpoint /readyz")
	_ = fs.Parse(args)
	var ready atomic.Bool
	k := &oauth.KeyChecker{Admin: *admin, Client: &http.Client{Timeout: 10 * time.Second}, Sets: oauth.SigningSets, Jitter: 2 * time.Second}
	mux := http.NewServeMux()
	mux.Handle("GET /readyz", oauth.ReadyHandler(&ready))
	srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	go k.Watch(ctx, 5*time.Second, &ready, func(msg string, err error) {
		if err != nil {
			slog.Warn(msg, "ready", false, "err", err)
		} else {
			slog.Info(msg, "ready", true)
		}
	})
	if err := srv.ListenAndServe(); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

// adminProxyServer is the proxy's HTTP server: limits on the time to read a request, on idle connections and on the size of the
// headers (a token is at most 16 KiB), and on the time to send the answer, in a container with little memory. The number of
// connections is limited on the listener (adminProxyMaxConns).
func adminProxyServer(addr string, h http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
}

// adminProxyMaxConns is the most connections that the admin proxy holds at once: its callers are the pods of ambit-auth and the
// console, which keep a few each. At 32 KiB of headers a connection, 256 of them stay far below the container's 64 MiB.
const adminProxyMaxConns = 256

// hydraAdminProxy passes requests to Hydra's admin API, which listens on the pod's loopback address, only for ambit-auth and the
// console of this namespace: each request must carry a projected service account token of one of them with the audience
// ambit-hydra-admin, which the API server checks (TokenReview).
func hydraAdminProxy(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("hydra-admin-proxy", flag.ExitOnError)
	admin := fs.String("admin", "http://127.0.0.1:4446", "Hydra's admin API in this pod (loopback only)")
	listen := fs.String("listen", ":4445", "address of the proxy")
	_ = fs.Parse(args)
	ns := os.Getenv("AMBIT_NAMESPACE")
	if ns == "" {
		return errors.New("AMBIT_NAMESPACE is needed")
	}
	target, err := url.Parse(*admin)
	if err != nil || target.Host == "" {
		return fmt.Errorf("--admin %q is not an address", *admin)
	}
	review, err := tokenReviewer()
	if err != nil {
		return err
	}
	g := oauth.ServiceAccountGuard{Audience: oauth.AdminAudience, Review: review,
		Subjects: []string{"system:serviceaccount:" + ns + ":ambit-auth", "system:serviceaccount:" + ns + ":ambit-console"}}
	srv := adminProxyServer(*listen, oauth.AdminProxy(target, g))
	go func() { <-ctx.Done(); _ = srv.Close() }()
	ln, err := oauth.LimitListen(*listen, adminProxyMaxConns)
	if err != nil {
		return err
	}
	slog.Info("hydra admin proxy ready", "listen", *listen)
	if err := srv.Serve(ln); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

// tokenReviewer asks the API server (TokenReview) with the pod's own service account.
func tokenReviewer() (func(context.Context, *authnv1.TokenReview) error, error) {
	rc, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("no Kubernetes configuration: %w", err)
	}
	// client-go's default is 5 requests a second (burst 10); the guard keeps accepted reviews, so this is for new tokens and refusals
	rc.QPS, rc.Burst = 50, 100
	kc, err := kubernetes.NewForConfig(rc)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, tr *authnv1.TokenReview) error {
		out, err := kc.AuthenticationV1().TokenReviews().Create(ctx, tr, metav1.CreateOptions{})
		if err == nil {
			tr.Status = out.Status
		}
		return err
	}, nil
}

// dexAPIProxy passes the console's calls to Dex's gRPC API, which listens on the pod's loopback address, only with a projected
// service account token of the console of this namespace for the audience ambit-dex-api, which the API server checks
// (TokenReview). Refusals are counted (ambit_dex_api_refused_total on --metrics).
func dexAPIProxy(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("dex-api-proxy", flag.ExitOnError)
	upstream := fs.String("upstream", "127.0.0.1:5559", "Dex's gRPC API in this pod (loopback only)")
	listen := fs.String("listen", ":5557", "address of the proxy")
	metrics := fs.String("metrics", ":5560", "address of /metrics")
	_ = fs.Parse(args)
	ns := os.Getenv("AMBIT_NAMESPACE")
	if ns == "" {
		return errors.New("AMBIT_NAMESPACE is needed")
	}
	review, err := tokenReviewer()
	if err != nil {
		return err
	}
	g := oauth.ServiceAccountGuard{Audience: oauth.DexAPIAudience, Review: review,
		Subjects: []string{"system:serviceaccount:" + ns + ":ambit-console"}}
	srv := oauth.DexAPIServer(*listen, oauth.DexAPIProxy(*upstream, g))
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.Handler())
	// A few connections and short waits: a flood of idle connections on this port must not use up the container's memory.
	msrv := &http.Server{Addr: *metrics, Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close(); _ = msrv.Close() }()
	mln, err := oauth.LimitListen(*metrics, 4)
	if err != nil {
		return err
	}
	go func() {
		if err := msrv.Serve(mln); err != nil && ctx.Err() == nil {
			slog.Error("dex api proxy metrics", "err", err)
		}
	}()
	ln, err := oauth.LimitListen(*listen, oauth.DexAPIMaxConns)
	if err != nil {
		return err
	}
	slog.Info("dex api proxy ready", "listen", *listen, "upstream", *upstream)
	if err := srv.Serve(ln); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}
