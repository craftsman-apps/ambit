// ambit-console serves the Ambit admin console.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/console"
	"github.com/craftsman-apps/ambit/internal/console/notify"
	"github.com/craftsman-apps/ambit/internal/controller"
	"github.com/craftsman-apps/ambit/internal/oauth"
	"github.com/craftsman-apps/ambit/internal/presets"
	"github.com/craftsman-apps/ambit/internal/pricing"
	"github.com/craftsman-apps/ambit/web"
	"github.com/dexidp/dex/api/v2"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// envInt reads an integer setting; an unset or invalid value gives def.
func envInt(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return n
	}
	return def
}

// keySettingsFromEnv reads the key settings; values the service cannot work with stop the start.
func keySettingsFromEnv() (console.KeySettings, error) {
	k := console.KeySettings{Enabled: os.Getenv("AMBIT_KEYS_ENABLED") != "false", DeviceSignInOff: os.Getenv("AMBIT_KEYS_DEVICE_SIGNIN") == "false",
		InactivityDays: envInt("AMBIT_KEYS_INACTIVITY_DAYS", 30), MaxDays: envInt("AMBIT_KEYS_MAX_DAYS", 365)}
	if k.InactivityDays < 1 || k.InactivityDays > 365 {
		return k, fmt.Errorf("AMBIT_KEYS_INACTIVITY_DAYS is %d; it must be 1 to 365", k.InactivityDays)
	}
	if k.MaxDays != 30 && k.MaxDays != 90 && k.MaxDays != 365 {
		return k, fmt.Errorf("AMBIT_KEYS_MAX_DAYS is %d; it must be 30, 90 or 365", k.MaxDays)
	}
	return k, nil
}

// captureSettingsFromEnv reads the capture.* values; values the console cannot work with stop the start.
func captureSettingsFromEnv() (console.CaptureSettings, error) {
	c := console.CaptureSettings{Enabled: os.Getenv("AMBIT_CAPTURE_ENABLED") == "true", MaxActive: envInt("AMBIT_CAPTURE_MAX_ACTIVE", 10)}
	for _, d := range []struct {
		env string
		to  *time.Duration
	}{{"AMBIT_CAPTURE_RETENTION", &c.Retention}, {"AMBIT_CAPTURE_MAX_RETENTION", &c.MaxRetention}, {"AMBIT_CAPTURE_MAX_WINDOW", &c.MaxWindow}} {
		v, err := time.ParseDuration(env(d.env, map[string]string{"AMBIT_CAPTURE_RETENTION": "168h", "AMBIT_CAPTURE_MAX_RETENTION": "720h", "AMBIT_CAPTURE_MAX_WINDOW": "168h"}[d.env]))
		if err != nil || v < time.Hour {
			return c, fmt.Errorf("%s must be a duration of at least 1h", d.env)
		}
		*d.to = v
	}
	if c.Enabled && c.Retention > c.MaxRetention {
		return c, errors.New("capture.retention is longer than capture.maxRetention")
	}
	if c.MaxActive < 1 || c.MaxActive > 10 {
		return c, fmt.Errorf("AMBIT_CAPTURE_MAX_ACTIVE is %d; it must be 1 to 10", c.MaxActive)
	}
	c.MaxItemBytes = 256 << 10
	if v := os.Getenv("AMBIT_CAPTURE_MAX_ITEM_BYTES"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1<<10 || n > 8<<20 {
			return c, fmt.Errorf("AMBIT_CAPTURE_MAX_ITEM_BYTES is %q; it must be a number of bytes from 1 KiB to 8 MiB", v)
		}
		c.MaxItemBytes = n
	}
	c.MaxBytes = 2 << 30
	if v := os.Getenv("AMBIT_CAPTURE_MAX_BYTES_PER_WINDOW"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1<<20 {
			return c, fmt.Errorf("AMBIT_CAPTURE_MAX_BYTES_PER_WINDOW is %q; it must be a number of bytes, at least 1 MiB", v)
		}
		c.MaxBytes = n
	}
	return c, nil
}

// serviceSettingsFromEnv reads the serviceAccounts.* values; values the service cannot work with stop the start.
func serviceSettingsFromEnv() (console.ServiceSettings, error) {
	s := console.ServiceSettings{Enabled: os.Getenv("AMBIT_SA_ENABLED") != "false",
		MaxDays: envInt("AMBIT_SA_MAX_DAYS", 90), ExposureDays: envInt("AMBIT_SA_EXPOSURE_DAYS", 7)}
	if s.MaxDays != 30 && s.MaxDays != 90 && s.MaxDays != 365 {
		return s, fmt.Errorf("AMBIT_SA_MAX_DAYS is %d; it must be 30, 90 or 365", s.MaxDays)
	}
	if s.ExposureDays < 0 || s.ExposureDays > 30 {
		return s, fmt.Errorf("AMBIT_SA_EXPOSURE_DAYS is %d; it must be 0 to 30", s.ExposureDays)
	}
	return s, nil
}

// agentSettingsFromEnv reads the agents.* values; values the service cannot work with stop the start.
func agentSettingsFromEnv() (console.AgentSettings, error) {
	a := console.AgentSettings{Enabled: os.Getenv("AMBIT_AGENTS_ENABLED") != "false", MaxTotal: envInt("AMBIT_AGENTS_MAX_TOTAL", 2000),
		MaxPerPerson: envInt("AMBIT_AGENTS_MAX_PER_PERSON", 10), KeyMaxDays: envInt("AMBIT_AGENTS_KEY_MAX_DAYS", 90),
		OrphanDays: envInt("AMBIT_AGENTS_ORPHAN_DAYS", 7), StopRetention: time.Duration(envInt("AMBIT_AGENTS_STOP_RETENTION_MINUTES", 25)) * time.Minute}
	if a.MaxTotal < 1 || a.MaxTotal > 2000 {
		return a, fmt.Errorf("AMBIT_AGENTS_MAX_TOTAL is %d; it must be 1 to 2000", a.MaxTotal)
	}
	if a.MaxPerPerson < 1 || a.MaxPerPerson > 10 {
		return a, fmt.Errorf("AMBIT_AGENTS_MAX_PER_PERSON is %d; it must be 1 to 10", a.MaxPerPerson)
	}
	if a.KeyMaxDays != 30 && a.KeyMaxDays != 90 && a.KeyMaxDays != 365 {
		return a, fmt.Errorf("AMBIT_AGENTS_KEY_MAX_DAYS is %d; it must be 30, 90 or 365", a.KeyMaxDays)
	}
	if a.OrphanDays < 1 || a.OrphanDays > 90 {
		return a, fmt.Errorf("AMBIT_AGENTS_ORPHAN_DAYS is %d; it must be 1 to 90", a.OrphanDays)
	}
	if a.StopRetention < 10*time.Minute || a.StopRetention > 24*time.Hour {
		return a, fmt.Errorf("AMBIT_AGENTS_STOP_RETENTION_MINUTES is %d; it must be 10 to 1440", int(a.StopRetention.Minutes()))
	}
	return a, nil
}

// retry runs f until it succeeds or ctx ends. Dex may still be starting when the console starts.
func retry(ctx context.Context, what string, f func() error) error {
	for delay := time.Second; ; delay = min(delay*2, 15*time.Second) {
		err := f()
		if err == nil {
			return nil
		}
		slog.Warn("waiting", "for", what, "err", err, "retry_in", delay)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

// gitopsFromEnv reads GitOps mode settings rendered by the chart; nil means Direct mode.
func gitopsFromEnv() (*console.GitOps, error) {
	repo := os.Getenv("AMBIT_GITOPS_REPOSITORY")
	if repo == "" {
		return nil, nil
	}
	keyPEM, err := os.ReadFile(env("AMBIT_GITHUB_APP_KEY_FILE", "/etc/ambit/github/private-key.pem"))
	if err != nil {
		return nil, fmt.Errorf("GitOps mode needs the GitHub App private key: %w", err)
	}
	key, err := console.ParseAppKey(keyPEM)
	if err != nil {
		return nil, err
	}
	branch := env("AMBIT_GITOPS_BRANCH", "main")
	gh := &console.GitHub{API: env("AMBIT_GITHUB_API", "https://api.github.com"), Repository: repo, Branch: branch,
		AppID: os.Getenv("AMBIT_GITHUB_APP_ID"), Key: key}
	if gh.AppID == "" {
		return nil, errors.New("GitOps mode needs AMBIT_GITHUB_APP_ID")
	}
	return &console.GitOps{Repo: gh, Repository: repo, Branch: branch, Dir: env("AMBIT_GITOPS_PATH", "ambit")}, nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("console stopped", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	publicURL := env("AMBIT_PUBLIC_URL", "http://console.localtest.me:8080")
	ns := env("AMBIT_NAMESPACE", "ambit-system")
	hours, err := strconv.Atoi(env("AMBIT_SESSION_HOURS", "1"))
	if err != nil || hours < 1 {
		return errors.New("AMBIT_SESSION_HOURS must be a positive whole number")
	}

	bootstrapAdmin := env("AMBIT_BOOTSTRAP_ENABLED", "true") == "true"
	sso, err := console.ParseConnectors(os.Getenv("AMBIT_SSO_CONNECTORS"))
	if err != nil {
		return err
	}

	cfg, err := rest.InClusterConfig()
	if err != nil {
		return err
	}
	kube, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}
	// The chart's own Valkey gets its password from the Secret the console creates once (ambit-valkey); it is made
	// before the Dex bootstrap so the Valkey pod can start while the console waits for Dex.
	var valkeyPassword string
	if os.Getenv("AMBIT_VALKEY_ADDR") != "" && os.Getenv("AMBIT_VALKEY_BUNDLED") == "true" {
		if valkeyPassword, err = console.EnsureValkeyPassword(ctx, kube, ns); err != nil {
			return err
		}
	}
	scheme := runtime.NewScheme()
	// Core types for the Secrets the Connect SSO page creates; Ambit types for the catalog.
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}
	if err := v1.AddToScheme(scheme); err != nil {
		return err
	}
	// The token broker reads the owner record, held list, migration state and agent record on every request: the client's
	// default 5 requests a second would stall a per-user MCP session behind its own authorization checks.
	objCfg := rest.CopyConfig(cfg)
	objCfg.QPS, objCfg.Burst = 50, 100
	objects, err := client.New(objCfg, client.Options{Scheme: scheme})
	if err != nil {
		return err
	}
	// Plain gRPC inside the cluster. The proxy in Dex's pod passes a call only with this pod's service account token (audience
	// ambit-dex-api), which is read from its file at each call; NetworkPolicy is the second layer.
	dexOpts := []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}
	if f := os.Getenv("AMBIT_DEX_TOKEN_FILE"); f != "" {
		dexOpts = append(dexOpts, grpc.WithPerRPCCredentials(oauth.DexTokenFile(f)))
	}
	conn, err := grpc.NewClient(env("AMBIT_DEX_GRPC", "ambit-dex:5557"), dexOpts...)
	if err != nil {
		return err
	}
	defer conn.Close()

	var keys console.Keys
	if err := retry(ctx, "bootstrap", func() (e error) {
		keys, e = console.Bootstrap(ctx, kube, api.NewDexClient(conn), ns, publicURL, bootstrapAdmin)
		return e
	}); err != nil {
		return err
	}
	podName := os.Getenv("AMBIT_POD_NAME")
	if podName == "" {
		return errors.New("AMBIT_POD_NAME is required: it names this console in the key Lease")
	}
	keySettings, err := keySettingsFromEnv()
	if err != nil {
		return err
	}
	services, err := serviceSettingsFromEnv()
	if err != nil {
		return err
	}
	agents, err := agentSettingsFromEnv()
	if err != nil {
		return err
	}
	var hydra *oauth.HydraAdmin // set with OAuth sign-in
	keySvc := &console.KeyService{Client: objects, Namespace: ns, Now: time.Now, Settings: keySettings, Services: services, Agents: agents}
	keySvc.RecordKey = console.AgentRecordKey(keys.SessionKey)
	keySvc.PersonKey = console.PersonIdentityKey(keys.SessionKey)
	if addr := os.Getenv("AMBIT_OAUTH_ADDR"); addr != "" {
		// The internal API of OAuth sign-in (docs/oauth.md): only ambit-auth's own service account token is accepted.
		// TokenReviews of the guard have a client of their own: the shared one allows 5 a second, the guard's limit for one address.
		reviews, err := client.New(reviewConfig(cfg), client.Options{Scheme: scheme})
		if err != nil {
			return err
		}
		api := &console.OAuthAPI{Keys: keySvc, Client: objects, Review: reviews, Namespace: ns, Audience: "ambit-console", Subject: console.OAuthSubject(ns)}
		osrv := &http.Server{Addr: addr, Handler: api.Handler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			if err := osrv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				slog.Error("oauth internal API stopped", "err", err)
			}
		}()
		go func() { <-ctx.Done(); osrv.Close() }()
		slog.Info("OAuth internal API ready", "addr", addr)
		// Step S3 of a stop: the grants leave the agent's record (Hydra cannot revoke one grant). Setting it also tells the stop machine that
		// grants exist: it keeps the stop entry, and refuses to start the agent again, for the whole retention (25 minutes by default), longer
		// than a token lives (15 minutes).
		keySvc.RevokeGrants = keySvc.RevokeAgentGrants
		if h := os.Getenv("AMBIT_HYDRA_ADMIN"); h != "" {
			hydra = &oauth.HydraAdmin{Base: h, TokenFile: os.Getenv("AMBIT_HYDRA_ADMIN_TOKEN_FILE")}
		}
	}
	// The grant store is wired before the key Lease starts: the migration retirement (M4) must see grants on its first
	// repair and cannot race the assignment. With the app connections feature off (no AMBIT_GRANTS_NAMESPACE) M4 retires
	// keys and agents with grants=0 and writes retiredAt; a later start with the feature on revokes leftover legacy grants
	// in the hourly repair (legacy-window-ended).
	gns := os.Getenv("AMBIT_GRANTS_NAMESPACE")
	var conns *console.Connections
	if gns != "" {
		conns = &console.Connections{Client: objects, Namespace: ns, PublicURL: publicURL, Codec: console.Codec{Key: keys.SessionKey},
			Store: &console.GrantStore{Client: objects, Namespace: gns, Key: keys.GrantKey}, Keys: keySvc}
		keySvc.Conns, keySvc.Grants = conns, conns.Store
	}
	captureSettings, err := captureSettingsFromEnv()
	if err != nil {
		return err
	}
	// Capture windows: the console is their only writer. It ends them at their end time, stops them when capture is turned off or the
	// admin who started one is offboarded. (The screens and the start call are the next package.)
	captureWindows := &console.CaptureWindows{Client: objects, Namespace: ns, Settings: captureSettings}
	captureKeys := &console.CaptureKeys{Kube: kube, Namespace: ns}
	if captureSettings.Enabled {
		captureWindows.Keys = captureKeys // the key of a window is made before the window is Active
	}
	go captureWindows.Run(ctx)
	go func() { // stops: S2, S3 and the confirmation (S6) of every stopping agent, the orphan clock, pruning of stop entries
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		var n int
		more := true
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				// every 2 s while a stop is open or entries wait; otherwise once a minute (restart, orphans)
				if n++; keySvc.TakeStopWork() {
					more = true
				} else if !more && n%30 != 0 {
					continue
				}
				switch m, err := keySvc.AdvanceStops(ctx); {
				case errors.Is(err, console.ErrNotLeader):
					more = true
				case err != nil:
					slog.Error("agent stops", "err", err)
					more = true
				default:
					more = m
				}
			}
		}
	}()
	go func() { // the hourly full repair bounds any stale write or interrupted refresh to one hour
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				switch rep, err := keySvc.Repair(ctx); {
				case errors.Is(err, console.ErrNotLeader):
					slog.Debug("key repair skipped: not the key writer")
				case err != nil:
					slog.Error("key repair", "err", err)
				default:
					slog.Info("key repair", "deleted", rep.Deleted, "updated", rep.Updated)
				}
			}
		}
	}()
	groupStore := &console.GroupStore{Client: objects, Namespace: ns}
	approverStore := &console.ApproverStore{Client: objects, Namespace: ns}
	// The Dex connectors whose account IDs are the provider's own (the chart renders them from sso.connectors): their accounts have the
	// provider's issuer as their source, as the OAuth sign-in's do. A value that cannot be read stops the start: guessing would give two
	// sources to one account.
	var connectorIssuers map[string]string
	if raw := os.Getenv("AMBIT_DEX_CONNECTOR_ISSUERS"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &connectorIssuers); err != nil {
			return fmt.Errorf("AMBIT_DEX_CONNECTOR_ISSUERS: %w", err)
		}
	}
	// Open sessions check the offboarding list and the void marks from one cached snapshot (at most one ConfigMap GET per second).
	offboarding := console.NewOffboardingCache(objects, ns)
	var auth *console.Auth
	if err := retry(ctx, "dex discovery", func() (e error) {
		auth, e = console.NewAuth(ctx, console.AuthConfig{
			Issuer: publicURL + "/dex", InternalIssuer: os.Getenv("AMBIT_DEX_URL"), ClientID: console.ClientID, ClientSecret: keys.ClientSecret,
			PublicURL: publicURL, SessionKey: keys.SessionKey, SessionTTL: time.Duration(hours) * time.Hour, ConnectorIssuers: connectorIssuers,
			// The identity provider is this install's own Dex, which sends no auth_time (capture_stepup.go).
			TokenMayLackAuthTime: true, Offboarding: offboarding,
			OnSignIn: func(c context.Context, sess console.Session) {
				groupStore.RecordAsync(c, sess.Groups)
				approverStore.RecordAsync(c, sess)
				go func() { // never make sign-in wait for the key lock; Refresh keeps the newest sign-in, so order does not matter
					switch err := keySvc.RefreshAtSignIn(c, sess); {
					case errors.Is(err, console.ErrNotLeader):
						slog.Info("key refresh skipped: no key writer for 60 s; the next sign-in refreshes the keys", "email", sess.Email)
					case err != nil:
						slog.Error("key refresh at sign-in", "email", sess.Email, "err", err)
					}
				}()
			},
		})
		return e
	}); err != nil {
		return err
	}

	var reader *console.ToolReader
	if gns != "" {
		go conns.RunChecks(ctx)
		{
			broker := &console.Broker{Conns: conns, Agents: keySvc}
			bsrv := &http.Server{Addr: ":8082", Handler: broker.Handler(), ReadHeaderTimeout: 10 * time.Second}
			go func() {
				if err := bsrv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
					slog.Error("token broker stopped", "err", err)
				}
			}()
			go func() { <-ctx.Done(); bsrv.Close() }()
			slog.Info("token broker ready", "grants", gns)
			reader = &console.ToolReader{Conns: conns, Namespace: ns, Keys: keySvc, List: controller.ListToolsAt,
				// Less than the controller's refresh time, which counts from the start of a read: the next read must not get this answer again.
				TTL: 9 * time.Minute}
			tsrv := &http.Server{Addr: ":8083", Handler: reader.Handler(), ReadHeaderTimeout: 10 * time.Second}
			go func() {
				if err := tsrv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
					slog.Error("tools listener stopped", "err", err)
				}
			}()
			go func() { <-ctx.Done(); tsrv.Close() }()
		}
	}
	// Start the key Lease only after the grant store is wired: the first repair (M4) must see grants.
	go console.RunLeader(ctx, kube, ns, podName, keySvc.StartTerm, keySvc.EndTerm)
	gitops, err := gitopsFromEnv()
	if err != nil {
		return err
	}
	if gitops != nil {
		slog.Info("GitOps mode: changes become pull requests", "repository", gitops.Repository, "branch", gitops.Branch, "path", gitops.Dir)
	}
	var audit *console.Audit
	if addr := os.Getenv("AMBIT_CLICKHOUSE_ADDR"); addr != "" {
		// An external ClickHouse brings its own password (AMBIT_CLICKHOUSE_PASSWORD, from the customer's
		// Secret); the chart's own gets one the console creates once.
		pw, external := os.LookupEnv("AMBIT_CLICKHOUSE_PASSWORD") // set (even empty) only for an external one
		if !external {
			var err error
			if pw, err = console.EnsureClickHousePassword(ctx, kube, ns); err != nil {
				return err
			}
		}
		// The collector's bearer token (the gateways, the guard, the controller, the console and the sign-in service send it) and, with
		// the bundled ClickHouse, the password of the collector's own ClickHouse user. The collector starts once both exist.
		if err := console.EnsureCollectorToken(ctx, kube, ns); err != nil {
			return err
		}
		if !external {
			if _, err := console.EnsureCollectorClickHousePassword(ctx, kube, ns); err != nil {
				return err
			}
		}
		tlsc, err := console.TLSConfig(os.Getenv("AMBIT_CLICKHOUSE_TLS") == "true", os.Getenv("AMBIT_CLICKHOUSE_CA"))
		if err != nil {
			return fmt.Errorf("ClickHouse TLS: %w", err)
		}
		audit = console.OpenAudit(console.ClickHouse{Addr: addr, User: os.Getenv("AMBIT_CLICKHOUSE_USER"),
			Database: os.Getenv("AMBIT_CLICKHOUSE_DATABASE"), Password: pw, TLS: tlsc})
		audit.DedupAllowed = func(ctx context.Context) (bool, error) {
			return console.CollectorReadyForDedup(ctx, kube, ns)
		}
		audit.AgentOwners = keySvc.AgentOwners
		audit.KeyAgents = keySvc.AgentKeyPrefixes
		audit.CaptureKeys = captureKeys
		audit.People = keySvc.PeopleAt
		audit.Prices = func(ctx context.Context) map[string]v1.ModelPrice { // by the model name clients send
			var l v1.ModelList
			if objects.List(ctx, &l, client.InNamespace(ns)) != nil {
				return nil
			}
			return pricing.ByModel(l.Items)
		}
		audit.Routers = func(ctx context.Context) []console.RouterInfo { // as they are now, for the Savings baseline
			var rl v1.ModelRouterList
			var ml v1.ModelList
			if err := objects.List(ctx, &rl, client.InNamespace(ns)); err != nil {
				slog.Warn("savings: cannot list ModelRouters; routing is not priced", "err", err)
				return nil
			}
			if err := objects.List(ctx, &ml, client.InNamespace(ns)); err != nil {
				slog.Warn("savings: cannot list Models; routing is not priced", "err", err)
				return nil
			}
			return console.RouterInfos(rl.Items, ml.Items)
		}
		if v := os.Getenv("AMBIT_SAVINGS_REFERENCE_PRICE"); v != "" {
			p, err := strconv.ParseFloat(v, 64)
			if err != nil || p < 0 {
				return fmt.Errorf("AMBIT_SAVINGS_REFERENCE_PRICE %q is not a price in US dollars per million tokens", v)
			}
			audit.ReferenceInputPrice = &p
		}
		days, err := console.SummaryDays(cmp.Or(os.Getenv("AMBIT_SUMMARY_RETENTION"), "26280h"))
		if err != nil {
			return err
		}
		// The usage summary and the sessions table follow the raw records. A retention of zero or less keeps everything (as the
		// collector does for otel_logs); a retention over console.MaxRetentionDays is cut to it.
		callDays, keepAll, err := console.EvidenceRetention(cmp.Or(os.Getenv("AMBIT_EVIDENCE_RETENTION"), "8760h"))
		if err != nil {
			return err
		}
		audit.LogsRetentionOff = keepAll
		days = min(days, console.MaxRetentionDays)
		if external {
			go console.RunViewSecurity(ctx, audit.DB, os.Getenv("AMBIT_CLICKHOUSE_COLLECTOR_USER") != "", 15*time.Second)
		} else { // views first, then the collector's user, then the key "ready" that the collector waits for; it does not need otel_logs
			go console.RunCollectorAccess(ctx, kube, ns, audit.DB, cmp.Or(os.Getenv("AMBIT_CLICKHOUSE_DATABASE"), "otel"), 15*time.Second)
		}
		go audit.RunSummaries(ctx, days, callDays, 15*time.Second) // retries until the collector has created otel_logs
		keySvc.SetOnLeader(func(lead context.Context) {            // the steps copies/fills and only the leader runs them
			audit.RunStepsBackfill(lead, callDays, 15*time.Second)
		})
		if captureSettings.Enabled {
			if !external {
				if err := console.EnsureCaptureClickHousePassword(ctx, kube, ns); err != nil {
					return err
				}
			}
			go audit.RunCapture(ctx, captureWindows, captureKeys, captureSettings.MaxBytes, callDays, 15*time.Second)
		} else {
			go audit.RunAuditColumn(ctx, 15*time.Second) // an audit table of an older release still gets erase_id: expiry and erasure write proofs with capture off
		}
	}
	if captureSettings.Enabled { // the certificate of ambit-capture: made here, and made again 30 days before it ends
		go console.RunCaptureTLS(ctx, kube, ns, time.Now)
	}
	var appAudit *console.AppRecorder
	if ep := os.Getenv("AMBIT_OTLP_ENDPOINT"); ep != "" {
		if appAudit, err = console.NewAppRecorder(ep); err != nil {
			return fmt.Errorf("AMBIT_OTLP_ENDPOINT: %w", err)
		}
		defer appAudit.Close() // sends what is queued, within 5 seconds
		_, externalStore := os.LookupEnv("AMBIT_CLICKHOUSE_PASSWORD")
		// The times in which audit records can be missing.
		go (&console.AuditGaps{Kube: kube, Client: objects, Namespace: ns, BundledStore: !externalStore, Deliver: appAudit.Deliver}).Run(ctx)
	}
	// Expiry and erasure of capture: they need the capture tables, so they run with evidence. A proof record also goes to otel_logs.
	var captureErase *console.CaptureErase
	var captureStore console.ClickHouseCaptureStore
	var captureEmit func(*logspb.LogRecord)
	if audit != nil { // also with capture turned off: keys and rows of windows that exist must still expire
		store := console.ClickHouseCaptureStore{DB: audit.DB}
		captureStore = store
		var emit func(*logspb.LogRecord)
		if appAudit != nil {
			emit = appAudit.SendRecord
		}
		captureEmit = emit
		go (&console.CaptureExpiry{Windows: captureWindows, Keys: captureKeys, Store: store, Emit: emit, Margin: 10 * time.Minute}).Run(ctx)
		captureErase = &console.CaptureErase{Keys: captureKeys, Store: store, People: keySvc, Emit: emit, Settle: 45 * time.Second, Enabled: captureSettings.Enabled, Database: os.Getenv("AMBIT_CLICKHOUSE_DATABASE")}
		firstTry := make(chan struct{})
		go captureErase.RunResume(ctx, firstTry) // an erasure that the last run did not finish is finished by its hash
		// For as long as the console runs: rows of erased people that ClickHouse stored after the erasure (a write that the receiver gave up on).
		// It starts after the first attempt of the recovery (so that the recovery counts the rows of an erasure that it finishes, and the sweep does not
		// record them as late), and apart from it: a recovery that keeps failing must not stop the sweep of the other people.
		go func() {
			select {
			case <-firstTry:
				captureErase.RunSweep(ctx, 10*time.Minute)
			case <-ctx.Done():
			}
		}()
	}
	// Notifications (docs/notifications.md): off unless the chart sets notifications.enabled. The address comes from a Secret
	// file; no console screen sets it. Nothing starts when it is off.
	notifier, err := notify.FromEnv(os.Getenv, publicURL)
	if err != nil {
		return err
	}
	if notifier != nil {
		notifier.Start()
		defer func() { // after the server has stopped: one try for each message that is still queued, within 4 seconds
			shut, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			notifier.Close(shut)
		}()
		go (&console.NeedsYouWatcher{Client: objects, Namespace: ns, Notify: notifier}).Run(ctx, 30*time.Second)
		slog.Info("notifications on: a message goes to the channel set in notifications.webhook")
	}
	// The admin side of capture: windows, content and downloads. It needs the audit store (the records are written there first).
	var captureConsole *console.CaptureConsole
	if audit != nil {
		captureConsole = &console.CaptureConsole{Windows: captureWindows, Keys: captureKeys, Store: captureStore, Steps: console.AuditSteps{A: audit}, Emit: captureEmit,
			State: console.ReadCaptureState(objects, ns),
			Erased: func(ctx context.Context) ([]console.ErasedPerson, error) {
				return console.ErasedPeople(ctx, captureKeys, captureStore)
			}}
		if notifier != nil {
			captureConsole.Notify = notifier
		}
		captureWindows.Record = captureConsole.RecordStart // the start is on record before the window exists
	}
	var budgets *console.Budgets
	if addr := os.Getenv("AMBIT_VALKEY_ADDR"); addr != "" {
		tlsc, err := console.TLSConfig(os.Getenv("AMBIT_VALKEY_TLS") == "true", os.Getenv("AMBIT_VALKEY_CA"))
		if err != nil {
			return fmt.Errorf("Valkey TLS: %w", err)
		}
		// The chart's own Valkey uses the password made before the Dex bootstrap; an external Valkey keeps its own
		// password from AMBIT_VALKEY_PASSWORD, and the one-argument AUTH.
		vk := console.Valkey{Addr: addr, Password: os.Getenv("AMBIT_VALKEY_PASSWORD"), TLS: tlsc}
		if valkeyPassword != "" {
			vk.Username, vk.Password = "default", valkeyPassword
		}
		budgets = &console.Budgets{Client: objects, Namespace: ns, Valkey: vk, Bundled: valkeyPassword != ""}
		go budgets.Run(ctx)
	}
	if appAudit != nil || notifier != nil || captureSettings.Enabled || budgets != nil {
		// ambit_capture_window_fill_ratio and ambit_capture_lost_calls (AmbitCaptureWindowNearLimit, AmbitCaptureCallsLost),
		// ambit_console_audit_send_failures_total (AmbitConsoleAuditSendFailed), ambit_console_notify_total (AmbitConsoleNotifyFailing),
		// and the budget metrics ambit_budget_used_ratio and ambit_budget_store_write_ok (AmbitBudgetReached, AmbitBudgetStoreWriteFailing).
		msrv := &http.Server{Addr: ":8084", Handler: promhttp.Handler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			if err := msrv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				slog.Error("metrics listener stopped", "err", err)
			}
		}()
		go func() { <-ctx.Done(); msrv.Close() }()
	}
	if budgets != nil {
		go (&console.BudgetAlerts{Client: objects, Namespace: ns, Valkey: budgets.Valkey, Notify: notifier}).Run(ctx)
	}
	keySvc.Sessions = auth.Sessions // a hold ends the console sessions of the address
	if bootstrapAdmin {
		// A new password (ambit admin reset-password) reaches Dex within seconds, without a restart. A change after the
		// start ends the console sessions of the bootstrap admin and is recorded in the History of the keys.
		changed := func() {
			ended := auth.Sessions.RevokeUser(console.BootstrapEmail)
			slog.Info("bootstrap admin password changed", "sessions_ended", ended)
			if err := keySvc.RecordFor(context.WithoutCancel(ctx), "ambit-console", "admin-password-changed", console.BootstrapEmail, ""); err != nil {
				slog.Error("record the change of the bootstrap admin password", "err", err)
			}
		}
		if keys.Admin.Fresh { // set while the console was not running: no console has applied it before
			changed()
		}
		go console.WatchAdmin(ctx, kube, api.NewDexClient(conn), ns, keys.Admin, 10*time.Second,
			func(err error) { slog.Error("bootstrap admin password not applied", "err", err) }, changed)
	}
	// One password step for capture and for the people decisions (L-2): one failure counter per 5 minutes, not two.
	var passwordStep *console.PasswordStep
	if bootstrapAdmin {
		passwordStep = &console.PasswordStep{Check: console.BootstrapPasswordCheck(kube, ns)}
	}
	if captureConsole != nil && passwordStep != nil {
		captureConsole.Password = passwordStep
	}
	var scim *console.SCIM
	var people *console.People
	if conns != nil {
		scim = &console.SCIM{Client: objects, Namespace: ns, Token: keys.SCIMToken, Conns: conns, Sessions: auth.Sessions, Keys: keySvc, Windows: captureWindows}
	}
	if keySvc != nil {
		// The decision on a held address must work without the app connections feature too: its offboarding then has no grants to
		// revoke, and writes its record in the namespace of the console.
		offboarder := scim
		peopleConns := conns
		if offboarder == nil {
			peopleConns = &console.Connections{Client: objects, Namespace: ns, Store: &console.GrantStore{Client: objects, Namespace: ns, Key: keys.GrantKey}, Keys: keySvc}
			offboarder = &console.SCIM{Client: objects, Namespace: ns, Conns: peopleConns, Sessions: auth.Sessions, Keys: keySvc, Windows: captureWindows}
		}
		people = &console.People{Keys: keySvc, SCIM: offboarder, Windows: captureWindows, Conns: peopleConns, Client: objects, Namespace: ns}
		people.Password = passwordStep
		keySvc.SetAfterRepair(people.Resume)
	}
	catalogPresets, err := presets.All()
	if err != nil {
		return fmt.Errorf("app presets: %w", err)
	}
	if os.Getenv("AMBIT_TEST_PRESETS") == "1" {
		test, err := presets.LoadTesting()
		if err != nil {
			return fmt.Errorf("test presets: %w", err)
		}
		catalogPresets = append(catalogPresets, test...)
		slog.Warn("test presets enabled")
	}
	prices := &console.PriceSource{URL: os.Getenv("AMBIT_PRICES_URL")}
	go prices.Run(ctx)
	deps := &console.Dependencies{Client: objects, Namespace: ns, Audit: audit, Budgets: budgets,
		RatelimitMode: os.Getenv("AMBIT_RATELIMIT_FAILURE_MODE"), Protection: os.Getenv("AMBIT_PROTECTION") == "true", ModelRouting: os.Getenv("AMBIT_MODEL_ROUTING") == "true",
		XDSAddr: os.Getenv("AMBIT_XDS_ADDR"), Notify: notifier}
	loginOpts := console.LoginOptions{Bootstrap: bootstrapAdmin, SSO: sso}
	if bootstrapAdmin {
		loginOpts.Namespace = ns
	}
	var evidence *console.EvidenceExports
	if os.Getenv("AMBIT_EVIDENCE_EXPORTS") == "true" {
		maxRows, err := strconv.ParseInt(env("AMBIT_EVIDENCE_MAX_ROWS", "5000000"), 10, 64)
		if err != nil || maxRows < 1 {
			return fmt.Errorf("AMBIT_EVIDENCE_MAX_ROWS %q is not a positive number", os.Getenv("AMBIT_EVIDENCE_MAX_ROWS"))
		}
		maxDays, err := strconv.Atoi(env("AMBIT_EVIDENCE_MAX_DAYS", "366"))
		if err != nil || maxDays < 1 {
			return fmt.Errorf("AMBIT_EVIDENCE_MAX_DAYS %q is not a positive number", os.Getenv("AMBIT_EVIDENCE_MAX_DAYS"))
		}
		evidence = &console.EvidenceExports{MaxRows: maxRows, MaxDays: maxDays, Retention: env("AMBIT_EVIDENCE_RETENTION", "8760h"), Version: os.Getenv("AMBIT_VERSION")}
	}
	var testCalls *console.TestCalls
	if os.Getenv("AMBIT_TEST_CALLS") == "true" && keySvc != nil { // the test buttons of the server page (docs/maintainers/console-test-key.md)
		gw, err := console.NewGatewayClient(os.Getenv("AMBIT_GATEWAY_URL"), os.Getenv("AMBIT_MCP_URL"), os.Getenv("AMBIT_TEST_LLM_URL"))
		if err != nil {
			return fmt.Errorf("AMBIT_GATEWAY_URL: %w", err)
		}
		testCalls = &console.TestCalls{Gateway: gw}
	}
	srv := &http.Server{Addr: ":8080", Handler: console.NewServer(auth, web.FS(), loginOpts,
		&console.Catalog{Hydra: hydra, OAuthIssuer: os.Getenv("AMBIT_OAUTH_ISSUER"), OAuthResource: os.Getenv("AMBIT_OAUTH_RESOURCE"), OAuthGrantDays: envInt("AMBIT_OAUTH_MAX_GRANT_DAYS", 0), HydraPublic: os.Getenv("AMBIT_HYDRA_PUBLIC"), Client: objects, Namespace: ns, OwnSecrets: v1.ParseOwnSecrets(os.Getenv("AMBIT_OWN_SECRETS")), Erase: captureErase, Capture: captureConsole, Erased: captureKeys, Version: os.Getenv("AMBIT_VERSION"), GitOps: gitops, ArgoApplication: os.Getenv("AMBIT_ARGOCD_APPLICATION"), PublicURL: publicURL, Connectors: sso, Conns: conns, SCIM: scim, People: people, Audit: audit, AppAudit: appAudit, Evidence: evidence, Budgets: budgets, Dependencies: deps, AccessMode: os.Getenv("AMBIT_ACCESS_MODE"), Prices: prices, Tools: reader, Presets: catalogPresets,
			Groups: groupStore, Approvers: approverStore, Keys: keySvc, TestCalls: testCalls, LLMURL: os.Getenv("AMBIT_LLM_URL"), MCPURL: os.Getenv("AMBIT_MCP_URL")}), ReadHeaderTimeout: 10 * time.Second}
	shutDone := make(chan struct{})
	go func() {
		defer close(shutDone)
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shut)
	}()
	slog.Info("console ready", "url", publicURL)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-shutDone // ListenAndServe returns when Shutdown starts; wait for running requests, so their audit records are queued before the recorder closes
	return nil
}

// reviewConfig is the API client configuration for the TokenReviews of the OAuth internal API. client-go's default is 5 requests a
// second (burst 10), which equals the guard's limit for one source address (internal/oauth guardReviewRate): one address could use up
// all reviews, and ambit-auth's own review (needed every 30 seconds) would wait. 50 a second (burst 100) is what ambit-auth's proxies use.
func reviewConfig(cfg *rest.Config) *rest.Config {
	rc := rest.CopyConfig(cfg)
	rc.QPS, rc.Burst = 50, 100
	return rc
}
