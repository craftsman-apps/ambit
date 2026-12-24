package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/craftsman-apps/ambit/internal/oauth"
	"github.com/craftsman-apps/ambit/internal/otlplog"
	"github.com/craftsman-apps/ambit/internal/refusal"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// frontAuditDropped counts refusal records that the front could not deliver to the collector, by reason (queue_full, send_failed, closed).
var frontAuditDropped = promauto.NewCounterVec(prometheus.CounterOpts{Name: "ambit_hydra_public_audit_send_failures_total",
	Help: "Refusal records the Hydra public front could not deliver to the collector, by reason."}, []string{"reason"})

// publicFrontMaxHeaderBytes limits the request line and the headers (more get 431). The largest real request is ambit-auth's authorize
// request: a query of about 1 KiB and a few small headers.
const publicFrontMaxHeaderBytes = 16 << 10

// publicFrontServer is the front's HTTP server: limits on the time to read a request, on idle connections and on the size of the headers.
// The number of requests in progress is limited in the handler (oauth.PublicFront).
func publicFrontServer(addr string, h http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second,
		IdleTimeout: 120 * time.Second, MaxHeaderBytes: publicFrontMaxHeaderBytes}
}

// hydraPublicFront listens on Hydra's public port; Hydra itself listens on the pod's loopback address. It refuses the token and revoke
// requests that Hydra must not parse, checks /oauth2/auth like ambit-auth and passes on everything else (oauth.PublicFront). Its refusals go to the collector (when
// AMBIT_OTLP_ENDPOINT is set) and to this container's log, like ambit-auth's.
func hydraPublicFront(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("hydra-public-front", flag.ExitOnError)
	public := fs.String("public", "http://127.0.0.1:4443", "Hydra's public API in this pod (loopback only)")
	listen := fs.String("listen", ":4444", "address of the front")
	_ = fs.Parse(args)
	target, err := url.Parse(*public)
	if err != nil || target.Host == "" {
		return fmt.Errorf("--public %q is not an address", *public)
	}
	resource := env("AMBIT_AUTH_RESOURCE") // the same value as ambit-auth's: the front checks /oauth2/auth like ambit-auth does
	if resource == "" {
		return errors.New("AMBIT_AUTH_RESOURCE is needed")
	}
	f := &oauth.PublicFront{Hydra: target, Resource: resource, Refusals: &refusal.Recorder{Log: slog.Default()}}
	if ep := env("AMBIT_OTLP_ENDPOINT"); ep != "" {
		exp, err := otlplog.New(ep, otlplog.HydraPublicService, frontAuditDropped)
		if err != nil {
			return fmt.Errorf("AMBIT_OTLP_ENDPOINT: %w", err)
		}
		defer exp.Close() // sends what is queued, within 5 seconds
		f.Refusals.Send = exp.Send
	}
	srv := publicFrontServer(*listen, f.Handler())
	// ListenAndServe returns as soon as Shutdown closes the listener: wait for Shutdown, which waits for the requests in progress (a token
	// exchange that Hydra has done must reach the client), or the pod's termination (30 s, of which the preStop sleep is 5 s) cuts it.
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		sc, c := context.WithTimeout(context.Background(), 15*time.Second)
		defer c()
		_ = srv.Shutdown(sc)
	}()
	slog.Info("hydra public front ready", "listen", *listen)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	<-done
	return nil
}
