// ambit-controller turns Ambit objects into agentgateway configuration.
package main

import (
	"errors"
	"flag"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/fields"
	"os"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/controller"
	"github.com/craftsman-apps/ambit/internal/exportca"
	"github.com/craftsman-apps/ambit/internal/otlplog"
	"github.com/craftsman-apps/ambit/internal/xdscert"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func main() {
	// An init container of ambit-otel-collector (the CA of the OTLP export, docs/audit.md), not the controller: it never starts it.
	if len(os.Args) > 1 && os.Args[1] == "export-ca" {
		os.Exit(exportca.Run(os.Args[2:], os.Stdout, os.Stderr))
	}
	ns := os.Getenv("AMBIT_NAMESPACE")
	requireEmail := flag.Bool("require-email", true, "gateway JWTs must carry a usable email (llm/mcp.jwt.requireEmail)")
	usersVerified := flag.Bool("users-require-verified-email", true, "an AccessRule's users match a JWT's email only with email_verified: true (accessRules.usersRequireVerifiedEmail)")
	agentIssuer := flag.String("agent-token-issuer", "", "the issuer whose tokens may carry agent claims (agents.tokenIssuer); empty: none")
	route := flag.String("llm-route", "ambit-llm", "HTTPRoute that every model attaches to")
	rlService := flag.String("ratelimit-service", "", "Service of envoy's ratelimit for Budgets; empty turns budgets off")
	rlPort := flag.Int64("ratelimit-port", 8081, "gRPC port of the ratelimit service")
	rlFailure := flag.String("ratelimit-failure-mode", "FailOpen", "FailOpen or FailClosed when the ratelimit service is down")
	argLimits := flag.Bool("argument-limits", false, "ambit-guard runs and enforces argument limits in access rules")
	toolsRefresh := flag.Duration("tools-refresh", 10*time.Minute, "how often each running server's tools are read again (changed tools are hidden until approved)")
	xdsAddr := flag.String("xds-addr", "", "agentgateway control plane (xDS) host:port; its certificate is nudged when not renewed. Empty turns this off")
	xdsSecret := flag.String("xds-secret", "kgateway-xds-cert", "agentgateway's Secret for the xDS certificate")
	consoleTools := flag.String("console-tools-url", "", "console tools listener (e.g. http://ambit-console.ambit-system.svc:8083); per-user servers' tools are read through it. Empty leaves them unlisted")
	routerDep := flag.String("router-deployment", "", "ambit-router's Deployment (routers of type LLM); empty: not installed")
	routerReplicas := flag.Int("router-replicas", 2, "ambit-router replicas while a router of type LLM exists")
	accessMode := flag.String("access-mode", "enforce", "enforce: AccessRules decide; audit: every signed-in request is allowed and its record says whether the rules would have refused it")
	activationTimeout := flag.Duration("activation-timeout", 2*time.Minute, "how long a mode switch or rules change waits for agentgateway to apply one step")
	activationSettle := flag.Duration("activation-settle", 3*time.Second, "wait after agentgateway accepted a step, for the change to reach every gateway pod")
	publicGateway := flag.String("public-gateway", "", "the public Gateway (frontDoor.enabled): it gets its own access-log policy, and offboarded people are refused on its route; empty: none")
	captureEnabled := flag.Bool("capture-enabled", false, "capture.enabled: while a capture window is in force, the access-log policies export its calls to ambit-capture")
	captureService := flag.String("capture-service", "ambit-capture", "the Service of ambit-capture (the tracing block's backendRef)")
	capturePort := flag.Int64("capture-port", 4317, "OTLP gRPC port of ambit-capture")
	captureMaxActive := flag.Int("capture-max-active-windows", 10, "capture.maxActiveWindows: the most windows in the gateway's filter")
	captureMaxItem := flag.String("capture-max-item-bytes", "256Ki", "capture.maxItemBytes (a Kubernetes quantity): each content field is cut here in the gateway")
	flag.Parse()
	controller.RequireEmail = *requireEmail
	controller.UsersRequireVerifiedEmail = *usersVerified
	controller.AgentTokenIssuer = *agentIssuer
	ctrl.SetLogger(zap.New())
	log := ctrl.Log.WithName("setup")
	if ns == "" {
		log.Info("AMBIT_NAMESPACE is required")
		os.Exit(1)
	}
	if *accessMode != "enforce" && *accessMode != "audit" {
		log.Error(errors.New("--access-mode must be enforce or audit"), "bad flag", "got", *accessMode)
		os.Exit(1)
	}
	activation := &controller.Activation{Timeout: *activationTimeout, Settle: *activationSettle}
	if err := activation.Check(); err != nil {
		log.Error(err, "bad flag")
		os.Exit(1)
	}
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		panic(err)
	}
	if err := v1.AddToScheme(scheme); err != nil {
		panic(err)
	}
	// Leader election: during a rolling update, or with two replicas, only one controller writes.
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme: scheme,
		Cache: cache.Options{DefaultNamespaces: map[string]cache.Config{ns: {}},
			// RBAC names ambit-router's Deployment only, so its list and watch must name it too.
			ByObject: map[client.Object]cache.ByObject{&appsv1.Deployment{}: {Field: fields.OneTermEqualSelector("metadata.name", deploymentOrNone(*routerDep))},
				// The pods of the MCP servers and their proxies, without their specs (proxyrepair.go).
				&corev1.Pod{}: controller.PodCache()}},
		Metrics:                 metricsserver.Options{BindAddress: ":8080"},
		HealthProbeBindAddress:  ":8081",
		LeaderElection:          true,
		LeaderElectionID:        "ambit-controller",
		LeaderElectionNamespace: ns,
	})
	if err != nil {
		log.Error(err, "create manager")
		os.Exit(1)
	}
	// Access snapshots (evidence exports) go to the collector, like the gateway's records; no endpoint: off.
	var snapshots *controller.Snapshots
	var appRemovals *controller.AppRemovals
	if ep := os.Getenv("AMBIT_OTLP_ENDPOINT"); ep != "" {
		exp, err := otlplog.New(ep, "ambit-controller", controller.RecordDropped)
		if err != nil {
			log.Error(err, "AMBIT_OTLP_ENDPOINT")
			os.Exit(1)
		}
		defer exp.Close()
		snapshots = &controller.Snapshots{Send: exp.Send}
		appRemovals = &controller.AppRemovals{Send: exp.Send}
		if err := mgr.Add(snapshots); err != nil { // the daily record, on the leader
			log.Error(err, "add access snapshots")
			os.Exit(1)
		}
	}
	itemBytes, err := resource.ParseQuantity(*captureMaxItem)
	if err != nil || itemBytes.Value() < 1024 || itemBytes.Value() > 8<<20 {
		log.Error(err, "--capture-max-item-bytes must be a quantity from 1Ki to 8Mi", "value", *captureMaxItem)
		os.Exit(1)
	}
	listTools := controller.ListTools
	if *consoleTools != "" {
		listTools = controller.WithConsoleTools(controller.ListTools, controller.ConsoleTools{URL: *consoleTools})
	}
	if err := (&controller.Reconciler{Client: mgr.GetClient(), Live: mgr.GetAPIReader(), OwnSecrets: v1.ParseOwnSecrets(os.Getenv("AMBIT_OWN_SECRETS")), ListTools: listTools, Namespace: ns, Route: controller.RouteRef{Name: *route},
		Events:    mgr.GetEventRecorderFor("ambit-controller"),
		RateLimit: controller.RateLimit{Service: *rlService, Port: *rlPort, FailureMode: *rlFailure}, ToolsRefresh: *toolsRefresh, ArgumentLimits: *argLimits,
		Classifier: controller.Classifier{Deployment: *routerDep, Replicas: int32(*routerReplicas)}, AccessMode: *accessMode,
		Activation: activation, Snapshots: snapshots, AppRemovals: appRemovals, PublicGateway: *publicGateway,
		Capture: controller.CaptureConfig{Enabled: *captureEnabled, Service: *captureService, Port: *capturePort, MaxActive: *captureMaxActive, MaxItemBytes: int(itemBytes.Value())}}).SetupWithManager(mgr); err != nil {
		log.Error(err, "set up controller")
		os.Exit(1)
	}
	// The stop list of agents: policies on every MCP and LLM route, and the acknowledgment per Gateway.
	if err := (&controller.StopReconciler{Client: mgr.GetClient(), Live: mgr.GetAPIReader(), Namespace: ns,
		Routes: []string{"ambit-mcp", *route, "ambit-llm-codex-models"}, Issuer: *agentIssuer, Settle: *activationSettle}).SetupWithManager(mgr); err != nil {
		log.Error(err, "set up the agent stop controller")
		os.Exit(1)
	}
	if *xdsAddr != "" {
		if err := mgr.Add(&xdscert.Nudger{Client: mgr.GetClient(), Namespace: ns, Secret: *xdsSecret, Addr: *xdsAddr}); err != nil {
			log.Error(err, "add xds certificate check")
			os.Exit(1)
		}
	}
	// Ready only once ambit-access-log exists: an upgrade from a chart that rendered it leaves no gap unnoticed.
	accessLog := &controller.AccessLogStartup{Client: mgr.GetClient(), Namespace: ns, PublicGateway: *publicGateway}
	if err := mgr.Add(accessLog); err != nil {
		log.Error(err, "add access-log start")
		os.Exit(1)
	}
	_ = mgr.AddHealthzCheck("healthz", healthz.Ping)
	_ = mgr.AddReadyzCheck("readyz", accessLog.Ready)
	log.Info("starting", "namespace", ns, "llmRoute", *route, "accessMode", *accessMode)
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		log.Error(err, "manager stopped")
		os.Exit(1)
	}
}

// deploymentOrNone: with no ambit-router, the Deployment cache names an object that cannot exist instead of
// listing every Deployment.
func deploymentOrNone(name string) string {
	if name == "" {
		return "-"
	}
	return name
}
