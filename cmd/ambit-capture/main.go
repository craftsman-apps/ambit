// ambit-capture receives the content of captured calls from the gateway (OTLP traces over TLS), checks each span against the Active
// capture windows, masks it, keeps only new messages, cuts it, compresses it, seals it to the public key of its window, and writes it to
// ClickHouse. It holds public keys only and its ClickHouse user can only insert: it can never read back what it stored.
// Unmasked text lives in memory only. See docs/concepts.md, "Sessions and Capture".
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
	"github.com/craftsman-apps/ambit/internal/guard"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"google.golang.org/grpc/credentials"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func main() {
	if err := run(); err != nil {
		slog.Error("ambit-capture", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ns := os.Getenv("AMBIT_NAMESPACE")
	if ns == "" {
		return fmt.Errorf("AMBIT_NAMESPACE is not set")
	}
	maxItem, err := maxItemBytes(envOr("AMBIT_CAPTURE_MAX_ITEM_BYTES", "256Ki"))
	if err != nil {
		return err
	}
	maxWindow, err := bytesEnv("AMBIT_CAPTURE_MAX_BYTES_PER_WINDOW", 2<<30)
	if err != nil {
		return err
	}
	memoryMiB, err := strconv.Atoi(envOr("AMBIT_CAPTURE_MEMORY_LIMIT_MIB", strconv.Itoa(capture.DefaultMemoryLimitMiB)))
	if err != nil || memoryMiB < 1 {
		return fmt.Errorf("AMBIT_CAPTURE_MEMORY_LIMIT_MIB must be a number of MiB")
	}
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	cfg := ctrl.GetConfigOrDie()
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme, Cache: cache.Options{DefaultNamespaces: map[string]cache.Config{ns: {}}},
		Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0"})
	if err != nil {
		return err
	}
	kube, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}
	keys := &capture.ConfigMapKeys{Client: kube, Namespace: ns}
	state := &capture.ConfigMapState{Client: kube, Namespace: ns}
	windows := capture.KubeWindows{Client: mgr.GetClient(), Namespace: ns, State: state}

	var masker guard.Masker = guard.Builtin{}
	if a := os.Getenv("AMBIT_PRESIDIO_ANALYZER_URL"); a != "" {
		timeout, err := time.ParseDuration(os.Getenv("AMBIT_PRESIDIO_TIMEOUT")) // empty: the default
		if err != nil && os.Getenv("AMBIT_PRESIDIO_TIMEOUT") != "" {
			return fmt.Errorf("AMBIT_PRESIDIO_TIMEOUT: %w", err)
		}
		masker = guard.BuiltinThenPresidio{Presidio: &guard.Presidio{AnalyzerURL: a, AnonymizerURL: os.Getenv("AMBIT_PRESIDIO_ANONYMIZER_URL"),
			Language: os.Getenv("AMBIT_PRESIDIO_LANGUAGE"), Timeout: timeout}}
		slog.Info("masking with Presidio", "analyzer", a)
	}

	sink, err := clickhouse()
	if err != nil {
		return err
	}
	reg := prometheus.NewRegistry()
	reg.MustRegister(prometheus.NewGoCollector(), prometheus.NewProcessCollector(prometheus.ProcessCollectorOpts{}))
	srv := &capture.Server{
		Windows:           windows,
		Processor:         &capture.Processor{Masker: capture.Both{Personal: masker}, Keys: keys, MaxItem: maxItem},
		Sink:              sink,
		MaxBytesPerWindow: maxWindow,
		Limits:            capture.LimitsFor(memoryMiB),
		Metrics:           capture.NewMetrics(reg),
		Stored: func(window string) int64 {
			active, _ := windows.Active()
			for _, w := range active {
				if w.Name == window {
					return w.Status.Captured.Bytes
				}
			}
			return 0
		},
	}

	creds, err := serverTLS()
	if err != nil {
		return err
	}
	lis, err := net.Listen("tcp", envOr("AMBIT_CAPTURE_LISTEN", ":4317"))
	if err != nil {
		return err
	}
	go func() { _ = mgr.Start(ctx) }()
	if !mgr.GetCache().WaitForCacheSync(ctx) {
		return fmt.Errorf("the cache did not sync")
	}
	keys.Load(ctx) // before the first span and before the readiness probe answers
	go keys.Run(ctx, 5*time.Second)
	state.Load(ctx)
	go state.Run(ctx, capture.StateEvery)
	srv.Start(ctx)
	g := srv.GRPC(creds)
	go func() { <-ctx.Done(); g.GracefulStop() }()
	go func() {
		mux := http.NewServeMux()
		mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		_ = http.ListenAndServe(envOr("AMBIT_CAPTURE_METRICS", ":8081"), mux)
	}()
	slog.Info("ambit-capture ready", "namespace", ns, "listen", lis.Addr().String())
	err = g.Serve(lis)
	srv.Close()
	return err
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// bytesEnv reads a quantity such as 256Ki or 2Gi, or a number of bytes.
func bytesEnv(k string, d int64) (int64, error) {
	v := os.Getenv(k)
	if v == "" {
		return d, nil
	}
	return parseBytes(k, v)
}

func parseBytes(k, v string) (int64, error) {
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		return n, nil
	}
	q, err := resource.ParseQuantity(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", k, err)
	}
	return q.Value(), nil
}

// maxItemBytes reads AMBIT_CAPTURE_MAX_ITEM_BYTES: 1Ki to 8Mi, the range that the chart (capture.maxItemBytes) and the
// console check too.
func maxItemBytes(v string) (int, error) {
	const k = "AMBIT_CAPTURE_MAX_ITEM_BYTES"
	n, err := parseBytes(k, v)
	if err != nil {
		return 0, err
	}
	if n < 1<<10 || n > 8<<20 {
		return 0, fmt.Errorf("%s must be from 1Ki to 8Mi, not %q", k, v)
	}
	return int(n), nil
}

func serverTLS() (credentials.TransportCredentials, error) {
	crt, key := os.Getenv("AMBIT_CAPTURE_TLS_CERT"), os.Getenv("AMBIT_CAPTURE_TLS_KEY")
	if crt == "" || key == "" {
		return nil, fmt.Errorf("AMBIT_CAPTURE_TLS_CERT and AMBIT_CAPTURE_TLS_KEY are required: the gateway sends content over TLS only")
	}
	rc := &capture.ReloadingCert{CertFile: crt, KeyFile: key}
	if _, err := rc.GetCertificate(nil); err != nil {
		return nil, fmt.Errorf("TLS certificate: %w", err)
	}
	// The gateway must present a certificate from the CA of the console (#787): the CA is the ConfigMap ambit-capture-ca, mounted.
	caFile := os.Getenv("AMBIT_CAPTURE_CLIENT_CA")
	if caFile == "" {
		return nil, fmt.Errorf("AMBIT_CAPTURE_CLIENT_CA is required: the receiver takes content from a client with a certificate only")
	}
	ca := &capture.ReloadingCA{File: caFile}
	if _, err := ca.Pool(); err != nil {
		return nil, fmt.Errorf("client CA: %w", err)
	}
	return credentials.NewTLS(capture.ServerTLSConfig(rc, ca)), nil
}

func clickhouse() (*capture.ClickHouse, error) {
	addr := os.Getenv("AMBIT_CLICKHOUSE_ADDR")
	if addr == "" {
		return nil, fmt.Errorf("AMBIT_CLICKHOUSE_ADDR is not set: capture needs the audit store")
	}
	ch := &capture.ClickHouse{Addr: addr, User: envOr("AMBIT_CLICKHOUSE_USER", capture.ReceiverUser), Password: os.Getenv("AMBIT_CLICKHOUSE_PASSWORD"),
		Database: envOr("AMBIT_CLICKHOUSE_DATABASE", "otel")}
	if os.Getenv("AMBIT_CLICKHOUSE_TLS") == "true" {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if ca := os.Getenv("AMBIT_CLICKHOUSE_CA"); ca != "" {
			pem, err := os.ReadFile(ca)
			if err != nil {
				return nil, err
			}
			cfg.RootCAs = x509.NewCertPool()
			if !cfg.RootCAs.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("AMBIT_CLICKHOUSE_CA holds no certificate")
			}
		}
		ch.TLS = cfg
	}
	return ch, nil
}
