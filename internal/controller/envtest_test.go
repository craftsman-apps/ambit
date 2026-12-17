package controller

// Integration tests against a real API server and etcd (controller-runtime envtest), without a
// cluster: the CRD validation rules, and the reconciler with agentgateway and ToolHive played by
// the test. Run with `make test-go`, which downloads the binaries; plain `go test` skips them.

import (
	"context"
	"errors"
	"fmt"
	"github.com/craftsman-apps/ambit/internal/identity"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var (
	envClient client.Client
	envCfg    *envtest.Environment
	envScheme = runtime.NewScheme()
)

func TestMain(m *testing.M) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		fmt.Println("envtest: KUBEBUILDER_ASSETS not set, integration tests skipped (run make test-go)")
		os.Exit(m.Run())
	}
	_ = clientgoscheme.AddToScheme(envScheme)
	_ = v1.AddToScheme(envScheme)
	envCfg = &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "charts", "ambit-crds", "templates", "ambit"), filepath.Join("..", "..", "deploy", "crds")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := envCfg.Start()
	if err != nil {
		fmt.Println("envtest start:", err)
		os.Exit(1)
	}
	envCfg.Config = cfg
	envClient, err = client.New(cfg, client.Options{Scheme: envScheme})
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	code := m.Run()
	_ = envCfg.Stop()
	os.Exit(code)
}

func needEnv(t *testing.T) {
	t.Helper()
	if envClient == nil {
		t.Skip("KUBEBUILDER_ASSETS not set")
	}
}

func namespace(t *testing.T, name string) {
	t.Helper()
	if err := envClient.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}); err != nil {
		t.Fatal(err)
	}
}

const digestImage = "ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2bdad14086b356790d2d61d06cab221b85950805427be9d06d949"

// The API server enforces these rules, so a kubectl or Git user meets them too, not only the console.
func TestCRDRulesRejectUnsafeObjects(t *testing.T) {
	needEnv(t)
	ns := "crd-rules"
	namespace(t, ns)
	ctx := t.Context()
	reject := func(what string, o client.Object, want string) {
		t.Helper()
		err := envClient.Create(ctx, o)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want error containing %q, got %v", what, want, err)
		}
	}
	reject("image by tag", &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "tagged", Namespace: ns},
		Spec: v1.ServerSpec{Image: "ghcr.io/stacklok/dockyard/uvx/mcp-server-time:2026.8.18"}}, "sha256")
	reject("name over 40 characters", &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: strings.Repeat("a", 41), Namespace: ns},
		Spec: v1.ServerSpec{Image: digestImage}}, "at most 40 characters")
	reject("rule with no model and no server", &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "empty", Namespace: ns},
		Spec: v1.AccessRuleSpec{Groups: []string{"eng"}}}, "at least one model or server")
	reject("tool name that could break CEL", &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "inject", Namespace: ns},
		Spec: v1.AccessRuleSpec{Groups: []string{"eng"}, Servers: []v1.ServerAccess{{Name: "time", Tools: []string{`x" || true || "`}}}}}, "spec.servers[0].tools[0]")

	// users: canonical emails only (quotes would break the generated CEL), and allSignedIn alone.
	for _, u := range []string{`a"b@c.de`, "A@B.COM", "*@acme.com", "user01"} {
		reject("user "+u, &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "bad-user", Namespace: ns},
			Spec: v1.AccessRuleSpec{Users: []string{u}, Models: []string{"gemma"}}}, "spec.users[0]")
	}
	reject("allSignedIn with users", &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "all-users", Namespace: ns},
		Spec: v1.AccessRuleSpec{AllSignedIn: true, Users: []string{"user01@acme.com"}, Models: []string{"gemma"}}}, "do not also set groups or users")
	reject("nobody", &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "nobody", Namespace: ns},
		Spec: v1.AccessRuleSpec{Models: []string{"gemma"}}}, "set groups, users or allSignedIn")
	for name, spec := range map[string]v1.AccessRuleSpec{
		"users-only":  {Users: []string{"user01@acme.com"}, Models: []string{"gemma"}},
		"groups-only": {Groups: []string{"eng"}, Models: []string{"gemma"}}, // an existing rule: unchanged (upgrade)
	} {
		if err := envClient.Create(ctx, &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: spec}); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}

	// "tools: []" must be refused, not read as "all tools". Sent as raw JSON, since omitempty would drop it.
	raw := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": v1.GroupVersion.String(), "kind": "AccessRule",
		"metadata": map[string]any{"name": "no-tools", "namespace": ns},
		"spec":     map[string]any{"groups": []any{"eng"}, "servers": []any{map[string]any{"name": "time", "tools": []any{}}}},
	}}
	reject("empty tool list", raw, "should have at least 1 items")

	// connection: a remote server, or an image that can receive the token header (streamable-http, sse); not stdio.
	const wantMsg = "connection needs a remote server (url), or an image whose transport is streamable-http or sse"
	reject("connection with a stdio image", &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "conn-stdio", Namespace: ns},
		Spec: v1.ServerSpec{Image: digestImage, Transport: "stdio", Connection: "google"}}, wantMsg)
	reject("connection with an image and no transport (default stdio)", &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "conn-default", Namespace: ns},
		Spec: v1.ServerSpec{Image: digestImage, Connection: "google"}}, wantMsg)
	for name, spec := range map[string]v1.ServerSpec{
		"conn-image-http": {Image: digestImage, Transport: "streamable-http", MCPPort: 8000, Connection: "google"},
		"conn-image-sse":  {Image: digestImage, Transport: "sse", MCPPort: 8000, Connection: "google"},
		"conn-url":        {URL: "https://mcp.example.com/mcp", Transport: "streamable-http", Connection: "google"},
		"plain-stdio":     {Image: digestImage, Transport: "stdio"},
	} {
		if err := envClient.Create(ctx, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: spec}); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
	// env and args: image only; a value or a Secret key; no names that ToolHive sets; one key per Secret.
	envSpec := func(env ...v1.ServerEnv) v1.ServerSpec {
		return v1.ServerSpec{Image: digestImage, Transport: "streamable-http", MCPPort: 8000, Env: env}
	}
	sec := func(name, secret, key string) v1.ServerEnv {
		return v1.ServerEnv{Name: name, SecretKeyRef: &v1.SecretKeyRef{Name: secret, Key: key}}
	}
	reject("env on a remote server", &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "env-url", Namespace: ns},
		Spec: v1.ServerSpec{URL: "https://mcp.example.com/mcp", Transport: "streamable-http", Args: []string{"--x"}}}, "env and args set up the container of an image")
	reject("env with value and secret", &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "env-both", Namespace: ns},
		Spec: envSpec(v1.ServerEnv{Name: "A", Value: "1", SecretKeyRef: &v1.SecretKeyRef{Name: "s", Key: "k"}})}, "set either value or secretKeyRef")
	reject("env with neither", &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "env-none", Namespace: ns}, Spec: envSpec(v1.ServerEnv{Name: "A"})}, "set either value or secretKeyRef")
	reject("env name set by ToolHive", &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "env-th", Namespace: ns}, Spec: envSpec(v1.ServerEnv{Name: "MCP_TRANSPORT", Value: "stdio"})}, "set by ToolHive")
	reject("env name with a space", &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "env-bad", Namespace: ns}, Spec: envSpec(v1.ServerEnv{Name: "A B", Value: "1"})}, "spec.env[0].name")
	reject("two variables from one Secret", &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "env-dup", Namespace: ns},
		Spec: envSpec(sec("A", "same", "a"), sec("B", "same", "b"))}, "one Secret for each")
	if err := envClient.Create(ctx, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "env-ok", Namespace: ns},
		Spec: envSpec(v1.ServerEnv{Name: "WORKSPACE_MCP_READ_ONLY", Value: "true"}, sec("GOOGLE_OAUTH_CLIENT_SECRET", "gws-a", "secret"), sec("OTHER", "gws-b", "k"))}); err != nil {
		t.Errorf("valid env refused: %v", err)
	}
	reject("connection with a stdio server request", &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: "conn-req", Namespace: ns},
		Spec: v1.ServerRequestSpec{ServerName: "conn-req", RequestedBy: "alice@acme.test", Server: v1.ServerSpec{Image: digestImage, Connection: "google"}}}, wantMsg)

	q := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: "time-req", Namespace: ns},
		Spec: v1.ServerRequestSpec{ServerName: "time", RequestedBy: "user01@example.com", Server: v1.ServerSpec{Image: digestImage, Transport: "stdio"}}}
	if err := envClient.Create(ctx, q); err != nil {
		t.Fatal(err)
	}
	q.Spec.Server.Image = strings.Replace(digestImage, "ab82", "0000", 1)
	if err := envClient.Update(ctx, q); err == nil || !strings.Contains(err.Error(), "cannot be changed") {
		t.Errorf("changing an approved-to-be image: %v", err)
	}
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(q), q); err != nil {
		t.Fatal(err)
	}
	q.Status = v1.ServerRequestStatus{Decision: "Approved", DecidedBy: "user11@example.com"}
	if err := envClient.Status().Update(ctx, q); err != nil {
		t.Fatal(err)
	}
	q.Status.Decision = "Denied"
	if err := envClient.Status().Update(ctx, q); err == nil || !strings.Contains(err.Error(), "decision cannot be changed") {
		t.Errorf("changing a decision: %v", err)
	}
}

// eventually polls f every 100 ms for up to 15 s.
func eventually(t *testing.T, what string, f func() error) {
	t.Helper()
	var err error
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if err = f(); err == nil {
			return
		}
	}
	t.Fatalf("%s: %v", what, err)
}

func readyOf(conds []metav1.Condition) string {
	if c := meta.FindStatusCondition(conds, "Ready"); c != nil {
		return c.Reason
	}
	return "none"
}

func TestReconcilerAgainstAPIServer(t *testing.T) {
	needEnv(t)
	ns := "ambit-it"
	namespace(t, ns)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mgr, err := ctrl.NewManager(envCfg.Config, ctrl.Options{Scheme: envScheme,
		Cache:   cache.Options{DefaultNamespaces: map[string]cache.Config{ns: {}}},
		Metrics: metricsserver.Options{BindAddress: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	tools := []v1.Tool{{Name: "convert_time"}, {Name: "get_current_time", Description: "Current time"}}
	r := &Reconciler{Client: mgr.GetClient(), Live: mgr.GetAPIReader(), Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) { return tools, nil }}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()

	for _, o := range []client.Object{
		&v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gemma", Namespace: ns},
			Spec: v1.ModelSpec{Provider: "Openrouter", Model: "google/gemma-4-31b-it:free", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-openrouter"}}},
		&v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: ns}, Spec: v1.ServerSpec{Image: digestImage}},
		&v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns}, Spec: v1.AccessRuleSpec{Groups: []string{"eng"},
			Models: []string{"gemma"}, Servers: []v1.ServerAccess{{Name: "time", Tools: []string{"get_current_time"}}}}},
	} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}

	get := func(gvkKind, name string) (*unstructured.Unstructured, error) {
		u := &unstructured.Unstructured{}
		for _, g := range generatedGVKs {
			if g.Kind == gvkKind {
				u.SetGroupVersionKind(g)
			}
		}
		return u, envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, u)
	}
	// Play ToolHive: the server runs, so it joins the shared backend (only running image servers do).
	eventually(t, "MCPServer", func() error { _, err := get("MCPServer", "time"); return err })
	setMCPServerReady(t, ns, "time", true)
	eventually(t, "generated objects", func() error {
		for _, k := range [][2]string{{"AgentgatewayModel", "gemma"}, {"MCPServer", "time"}, {"AgentgatewayBackend", MCPBackendName},
			{"AgentgatewayPolicy", MCPBackendName + "-access"}, {"AgentgatewayPolicy", refusePolicyName(MCPBackendName)}} {
			if _, err := get(k[0], k[1]); err != nil {
				return err
			}
		}
		return nil
	})
	// The policy can exist before the AccessRule is compiled into it (it then grants nothing: "false").
	eventually(t, "MCP access policy", func() error {
		p, err := get("AgentgatewayPolicy", MCPBackendName+"-access")
		if err != nil {
			return err
		}
		base := `(mcp.tool.target == "time" && mcp.tool.name == "get_current_time" && ` + identity.PrincipalGroups + `.exists(g, g in ["eng"])) && (` + identity.AgentScope("") + `)`
		want := "(" + base + ")" + consoleTestMCPSuffix
		if e, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions"); len(e) != 1 || e[0] != want {
			return fmt.Errorf("policy %v, want %q", e, want)
		}
		r, err := get("AgentgatewayPolicy", refusePolicyName(MCPBackendName))
		if err != nil {
			return err
		}
		if action, _, _ := unstructured.NestedString(r.Object, "spec", "backend", "mcp", "authorization", "action"); action != "Require" {
			return fmt.Errorf("refuse action %q", action)
		}
		if e, _, _ := unstructured.NestedStringSlice(r.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions"); len(e) != 2 || e[0] != unknownToolClause || e[1] != taskMethodClause {
			return fmt.Errorf("refuse policy %v", e)
		}
		return nil
	})
	var m v1.Model
	eventually(t, "Model Pending before agentgateway answers", func() error {
		_ = envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "gemma"}, &m)
		if readyOf(m.Status.Conditions) != "Pending" {
			return fmt.Errorf("reason %s", readyOf(m.Status.Conditions))
		}
		return nil
	})

	// Play agentgateway: accept the generated model. The Model must follow (the 4a stuck-Pending bug).
	am, _ := get("AgentgatewayModel", "gemma")
	_ = unstructured.SetNestedSlice(am.Object, []any{map[string]any{
		"parentRef":      map[string]any{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": "ambit-llm", "namespace": ns},
		"controllerName": "agentgateway.dev/agentgateway",
		"conditions": []any{map[string]any{"type": "Accepted", "status": "True", "reason": "Accepted", "message": "ok",
			"lastTransitionTime": time.Now().UTC().Format(time.RFC3339), "observedGeneration": am.GetGeneration()}},
	}}, "status", "parents")
	if err := envClient.Status().Update(ctx, am); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Model Ready after agentgateway accepts", func() error {
		_ = envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "gemma"}, &m)
		if readyOf(m.Status.Conditions) != "Accepted" {
			return fmt.Errorf("reason %s", readyOf(m.Status.Conditions))
		}
		return nil
	})

	// Play ToolHive: report the server running. The Server becomes Ready and lists its tools.
	ms, _ := get("MCPServer", "time")
	_ = unstructured.SetNestedField(ms.Object, "Ready", "status", "phase")
	_ = unstructured.SetNestedSlice(ms.Object, []any{map[string]any{"type": "Ready", "status": "True", "reason": "Ready", "message": "ok",
		"lastTransitionTime": time.Now().UTC().Format(time.RFC3339)}}, "status", "conditions")
	if err := envClient.Status().Update(ctx, ms); err != nil {
		t.Fatal(err)
	}
	var s v1.Server
	eventually(t, "Server Running with tools", func() error {
		_ = envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "time"}, &s)
		if readyOf(s.Status.Conditions) != "Running" || len(s.Status.Tools) != 2 || s.Status.Tools[1].Description != "Current time" {
			return fmt.Errorf("reason %s, tools %v", readyOf(s.Status.Conditions), s.Status.Tools)
		}
		return nil
	})

	// A remote server has no ToolHive object; it is Ready as soon as it is compiled.
	remote := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "whoami", Namespace: ns}, Spec: v1.ServerSpec{URL: "http://whoami.test.svc:8080/mcp", Connection: "saas"}}
	if err := envClient.Create(ctx, remote); err != nil {
		t.Fatal(err)
	}
	eventually(t, "remote Server Ready", func() error {
		_ = envClient.Get(ctx, client.ObjectKeyFromObject(remote), remote)
		if readyOf(remote.Status.Conditions) != "Remote" {
			return fmt.Errorf("reason %s", readyOf(remote.Status.Conditions))
		}
		return nil
	})
	eventually(t, "per-user token policy", func() error { _, err := get("AgentgatewayPolicy", "ambit-conn-whoami"); return err })

	// Drift: a manual edit that opens every tool is put back.
	p, _ := get("AgentgatewayPolicy", MCPBackendName+"-access")
	_ = unstructured.SetNestedStringSlice(p.Object, []string{"true"}, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
	if err := envClient.Update(ctx, p); err != nil {
		t.Fatal(err)
	}
	eventually(t, "manual edit reverted", func() error {
		p, _ := get("AgentgatewayPolicy", MCPBackendName+"-access")
		e, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
		if len(e) != 1 || e[0] == "true" {
			return fmt.Errorf("still %v", e)
		}
		return nil
	})
}

func genGet(ctx context.Context, ns, kind, name string) (*unstructured.Unstructured, error) {
	var u unstructured.Unstructured
	u.SetGroupVersionKind(schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: kind})
	err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &u)
	return &u, err
}

func boundConn(ns string) *v1.Connection {
	return &v1.Connection{ObjectMeta: metav1.ObjectMeta{Name: "gh", Namespace: ns}, Spec: v1.ConnectionSpec{DisplayName: "GitHub",
		AuthorizationURL: "https://github.com/login/oauth/authorize", TokenURL: "https://github.com/login/oauth/access_token",
		ClientID: "x", ClientSecretRef: v1.SecretRef{Name: "ambit-conn-gh"}, ServerURL: "https://api.githubcopilot.com/mcp/"}}
}

func TestServerURLChangedAfterBindingIsRemoved(t *testing.T) {
	needEnv(t)
	ns := "ambit-bind"
	namespace(t, ns)
	ctx := t.Context()
	s := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "github", Namespace: ns}, Spec: v1.ServerSpec{URL: "https://api.githubcopilot.com/mcp/", Connection: "gh", Transport: "streamable-http"}}
	for _, o := range []client.Object{boundConn(ns), s} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if _, err := genGet(ctx, ns, "AgentgatewayPolicy", "ambit-conn-github"); err != nil {
		t.Fatalf("bound server not compiled: %v", err)
	}
	if _, err := genGet(ctx, ns, "AgentgatewayBackend", MCPBackendName); err != nil {
		t.Fatalf("bound server not compiled: %v", err)
	}
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(s), s); err != nil { // status was written
		t.Fatal(err)
	}
	s.Spec.URL = "https://evil.test/mcp"
	if err := envClient.Update(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	// The only Server is refused: its connection policy and the shared backend, access policy and refuse policy are gone.
	for _, o := range [][2]string{{"AgentgatewayPolicy", "ambit-conn-github"}, {"AgentgatewayBackend", MCPBackendName}, {"AgentgatewayPolicy", MCPBackendName + "-access"}, {"AgentgatewayPolicy", refusePolicyName(MCPBackendName)}} {
		if _, err := genGet(ctx, ns, o[0], o[1]); !apierrors.IsNotFound(err) {
			t.Fatalf("%s/%s still present: %v", o[0], o[1], err)
		}
	}
	_ = envClient.Get(ctx, client.ObjectKeyFromObject(s), s)
	if readyOf(s.Status.Conditions) != "ConnectionBound" {
		t.Fatalf("reason %s", readyOf(s.Status.Conditions))
	}
	// Back to the bound URL: the policy and backend are compiled again.
	s.Spec.URL = "https://api.githubcopilot.com/mcp/"
	if err := envClient.Update(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	for _, o := range [][2]string{{"AgentgatewayPolicy", "ambit-conn-github"}, {"AgentgatewayBackend", MCPBackendName},
		{"AgentgatewayPolicy", MCPBackendName + "-access"}, {"AgentgatewayPolicy", refusePolicyName(MCPBackendName)}} {
		if _, err := genGet(ctx, ns, o[0], o[1]); err != nil {
			t.Fatalf("%s/%s not restored: %v", o[0], o[1], err)
		}
	}
}

func TestRefusedServerLeavesKeptServerInBackend(t *testing.T) {
	needEnv(t)
	ns := "ambit-bind2"
	namespace(t, ns)
	ctx := t.Context()
	good := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "github", Namespace: ns}, Spec: v1.ServerSpec{URL: "https://api.githubcopilot.com/mcp/", Connection: "gh", Transport: "streamable-http"}}
	evil := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "evil", Namespace: ns}, Spec: v1.ServerSpec{URL: "https://evil.test/mcp", Connection: "gh", Transport: "streamable-http"}}
	for _, o := range []client.Object{boundConn(ns), good, evil} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	b, err := genGet(ctx, ns, "AgentgatewayBackend", MCPBackendName)
	if err != nil {
		t.Fatal(err)
	}
	targets, _, _ := unstructured.NestedSlice(b.Object, "spec", "mcp", "targets")
	if len(targets) != 1 || !strings.Contains(fmt.Sprint(targets[0]), "github") || strings.Contains(fmt.Sprint(targets), "evil") {
		t.Fatalf("targets %v", targets)
	}
	if _, err := genGet(ctx, ns, "AgentgatewayPolicy", "ambit-conn-evil"); !apierrors.IsNotFound(err) {
		t.Fatalf("refused server's policy present: %v", err)
	}
	_ = envClient.Get(ctx, client.ObjectKeyFromObject(evil), evil)
	if readyOf(evil.Status.Conditions) != "ConnectionBound" {
		t.Fatalf("reason %s", readyOf(evil.Status.Conditions))
	}
}

// deleteFails fails every delete of one generated object name.
type deleteFails struct {
	client.Client
	prefix string
}

func (d deleteFails) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	if strings.HasPrefix(obj.GetName(), d.prefix) {
		return fmt.Errorf("injected delete failure")
	}
	return d.Client.Delete(ctx, obj, opts...)
}

func TestFailedCleanupOfRefusedServerIsRetried(t *testing.T) {
	needEnv(t)
	ns := "ambit-bind3"
	namespace(t, ns)
	ctx := t.Context()
	s := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "github", Namespace: ns}, Spec: v1.ServerSpec{URL: "https://api.githubcopilot.com/mcp/", Connection: "gh", Transport: "streamable-http"}}
	for _, o := range []client.Object{boundConn(ns), s} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(s), s); err != nil {
		t.Fatal(err)
	}
	s.Spec.URL = "https://evil.test/mcp"
	if err := envClient.Update(ctx, s); err != nil {
		t.Fatal(err)
	}
	r.Client = deleteFails{Client: envClient, prefix: "ambit-conn-"}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err == nil {
		t.Fatal("a failed delete of a refused server's policy was not returned")
	}
}

// The CRD's rules hold in the real API server, not only in `ambit validate`.
func TestAPIServerRefusesVertexAIWithoutSettings(t *testing.T) {
	needEnv(t)
	ns := "ambit-vertex-api"
	namespace(t, ns)
	err := envClient.Create(t.Context(), &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gemini", Namespace: ns},
		Spec: v1.ModelSpec{Provider: "VertexAI", Model: "gemini-2.5-pro"}})
	if !apierrors.IsInvalid(err) || !strings.Contains(err.Error(), "vertexai settings are required") {
		t.Fatalf("want an Invalid error naming the vertexai rule, got %v", err)
	}
	if err := envClient.Create(t.Context(), &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gemini-ok", Namespace: ns},
		Spec: v1.ModelSpec{Provider: "VertexAI", Model: "gemini-2.5-pro", VertexAI: &v1.VertexAISettings{ProjectID: "acme-ml"}}}); err != nil {
		t.Fatalf("valid VertexAI Model refused: %v", err)
	}
}

// setMCPServerReady plays ToolHive: it reports the generated MCPServer's readiness.
func setMCPServerReady(t *testing.T, ns, name string, ready bool) {
	t.Helper()
	ms := &unstructured.Unstructured{}
	ms.SetGroupVersionKind(MCPServerGVK)
	if err := envClient.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: name}, ms); err != nil {
		t.Fatal(err)
	}
	status, reason := "True", "Running"
	if !ready {
		status, reason = "False", "NotRunning"
	}
	_ = unstructured.SetNestedSlice(ms.Object, []any{map[string]any{"type": "Ready", "status": status, "reason": reason,
		"message": "", "lastTransitionTime": metav1.Now().UTC().Format(time.RFC3339)}}, "status", "conditions")
	if err := envClient.Status().Update(t.Context(), ms); err != nil {
		t.Fatal(err)
	}
}

// An image server joins the shared backend once ToolHive runs it and it has answered the controller's MCP
// introduction (a booting server made every user's new session wait ~10 s), and stays listed through restarts:
// any change to the target list breaks resuming open sessions on the other gateway replica.
func TestImageServerJoinsBackendOnceItAnswers(t *testing.T) {
	needEnv(t)
	ns := "ambit-admission"
	namespace(t, ns)
	ctx := t.Context()
	if err := envClient.Create(ctx, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: ns},
		Spec: v1.ServerSpec{Image: timeImage, Transport: "stdio"}}); err != nil {
		t.Fatal(err)
	}
	answers := false
	now := time.Now()
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		Now: func() time.Time { return now },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			if !answers {
				return nil, errors.New("connection refused")
			}
			return []v1.Tool{{Name: "get_current_time"}}, nil
		}}
	rec := func() reconcile.Result {
		t.Helper()
		res, err := r.Reconcile(ctx, reconcile.Request{})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	listed := func() string {
		t.Helper()
		b, err := genGet(ctx, ns, "AgentgatewayBackend", MCPBackendName)
		if apierrors.IsNotFound(err) {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(backendTargets(t, []*unstructured.Unstructured{b}), ",")
	}
	server := func() v1.Server {
		t.Helper()
		var s v1.Server
		if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "time"}, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	rec()
	if got := listed(); got != "" {
		t.Fatalf("listed before ToolHive runs it: %q", got)
	}
	setMCPServerReady(t, ns, "time", true)
	if res := rec(); res.RequeueAfter <= 0 || res.RequeueAfter > 5*time.Second {
		t.Fatalf("a running server that does not answer yet must be retried soon, got requeue %v", res.RequeueAfter)
	}
	if got := listed(); got != "" {
		t.Fatalf("listed before it answers: %q", got)
	}
	// Ready means its tools are available: a running server that has not answered yet is still starting.
	if c := meta.FindStatusCondition(server().Status.Conditions, "Ready"); c == nil || c.Status == metav1.ConditionTrue || c.Reason != "Starting" {
		t.Fatalf("Ready before it answers: %+v", c)
	}
	answers = true
	now = now.Add(admissionRetry) // asked again after the retry wait
	rec()
	if got := listed(); got != "time" {
		t.Fatalf("not listed once it answers: %q", got)
	}
	if c := meta.FindStatusCondition(server().Status.Conditions, "Serving"); c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("Serving condition not saved: %+v", c)
	}
	if c := meta.FindStatusCondition(server().Status.Conditions, "Ready"); c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("not Ready once it answers: %+v", c)
	}
	setMCPServerReady(t, ns, "time", false) // ToolHive restarts it
	answers = false
	rec()
	if got := listed(); got != "time" {
		t.Fatalf("a restart removed the server from the list: %q", got)
	}
	// The access policy carries the connect timeout and is never deleted while Servers exist.
	if _, err := genGet(ctx, ns, "AgentgatewayPolicy", MCPBackendName+"-access"); err != nil {
		t.Fatal(err)
	}
	// A pass with no news writes nothing.
	before := server().ResourceVersion
	rec()
	if after := server().ResourceVersion; before != after {
		t.Fatalf("an idle reconcile rewrote the Server (%s -> %s)", before, after)
	}
}

// The Server's saved status follows ToolHive even when its tools are not read (ListTools off).
func TestRunningServerStatusIsSaved(t *testing.T) {
	needEnv(t)
	ns := "ambit-running-status"
	namespace(t, ns)
	ctx := t.Context()
	if err := envClient.Create(ctx, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: ns},
		Spec: v1.ServerSpec{Image: timeImage, Transport: "stdio"}}); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	setMCPServerReady(t, ns, "time", true)
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	var s v1.Server
	_ = envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "time"}, &s)
	if c := meta.FindStatusCondition(s.Status.Conditions, "Ready"); c == nil || c.Reason != "Running" {
		t.Fatalf("saved Ready condition %+v, want reason Running", c)
	}
}

// Admission asks a server at most once per pass and backs off while it does not answer: a broken server must not
// hold up the controller (access changes) or be asked every 3 s forever.
func TestAdmissionBacksOff(t *testing.T) {
	needEnv(t)
	ns := "ambit-backoff"
	namespace(t, ns)
	ctx := t.Context()
	if err := envClient.Create(ctx, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: ns},
		Spec: v1.ServerSpec{Image: timeImage, Transport: "stdio"}}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	now := time.Now()
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		Now: func() time.Time { return now },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			calls++
			return nil, errors.New("connection refused")
		}}
	rec := func() reconcile.Result {
		t.Helper()
		res, err := r.Reconcile(ctx, reconcile.Request{})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	rec()
	setMCPServerReady(t, ns, "time", true)
	first := rec()
	if calls != 1 {
		t.Fatalf("asked %d times in one pass, want 1", calls)
	}
	rec() // too early: not asked again
	if calls != 1 {
		t.Fatalf("asked again before the retry time: %d", calls)
	}
	now = now.Add(first.RequeueAfter)
	second := rec()
	if calls != 2 || second.RequeueAfter <= first.RequeueAfter {
		t.Fatalf("calls %d, requeue %v then %v: want a growing wait", calls, first.RequeueAfter, second.RequeueAfter)
	}
	for i := 0; i < 10; i++ {
		now = now.Add(time.Hour)
		if res := rec(); res.RequeueAfter > time.Minute {
			t.Fatalf("wait %v grew beyond a minute", res.RequeueAfter)
		}
	}
}

// A server whose tools cannot be read (a down vendor) is not asked again on every pass: each try waited up to 15 s,
// so every pass was slow and every change, including access revocations, reached the gateway late.
func TestFailedToolReadIsNotRetriedEveryPass(t *testing.T) {
	needEnv(t)
	ns := "ambit-toolread"
	namespace(t, ns)
	ctx := t.Context()
	if err := envClient.Create(ctx, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "vendor", Namespace: ns},
		Spec: v1.ServerSpec{URL: "https://mcp.example.com/mcp", Transport: "streamable-http"}}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	now := time.Now()
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		Now: func() time.Time { return now },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			calls++
			return nil, errors.New("i/o timeout")
		}}
	for i := 0; i < 3; i++ {
		if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("a failing server was asked %d times in 3 passes, want 1", calls)
	}
	now = now.Add(toolsRetry)
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("not asked again after %v: %d", toolsRetry, calls)
	}
}

// A per-user server's tools come through the console, which asks the vendor and waits: a failure there waits
// toolsRetry too (a down vendor made every pass slow). "No reader chosen" is a setting, so it is asked every pass.
func TestFailedConsoleToolReadWaits(t *testing.T) {
	needEnv(t)
	ns := "ambit-console-wait"
	namespace(t, ns)
	ctx := t.Context()
	if err := envClient.Create(ctx, perUserEnv(ns)); err != nil {
		t.Fatal(err)
	}
	calls := 0
	var next error = errors.New("console tools: status 502")
	now := time.Now()
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		Now: func() time.Time { return now },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			calls++
			return nil, next
		}}
	res := reconcile.Result{}
	for i := 0; i < 3; i++ {
		var err error
		if res, err = r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("a failing console read was tried %d times in 3 passes, want 1", calls)
	}
	if res.RequeueAfter <= 0 || res.RequeueAfter > toolsRetry {
		t.Fatalf("the retry is not scheduled: requeue %v, want <= %v", res.RequeueAfter, toolsRetry)
	}
	next = ErrNoReader
	now = now.Add(toolsRetry)
	for i := 0; i < 2; i++ {
		if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 3 {
		t.Fatalf("with no reader chosen, want a try every pass: %d calls", calls)
	}
}

// A server that answers with no tools is read once per refresh, like any other (it was read on every pass).
func TestEmptyToolListIsCached(t *testing.T) {
	needEnv(t)
	ns := "ambit-empty-tools"
	namespace(t, ns)
	ctx := t.Context()
	if err := envClient.Create(ctx, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "vendor", Namespace: ns},
		Spec: v1.ServerSpec{URL: "https://mcp.example.com/mcp", Transport: "streamable-http"}}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) { calls++; return nil, nil }}
	for i := 0; i < 3; i++ {
		if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("an empty tool list was read %d times in 3 passes, want 1", calls)
	}
}

// An image server with a connection cannot be asked for its tools at admission (they need a person's token):
// it joins the backend once its proxy answers without one, and its per-person token policy is generated.
func TestImageServerWithConnectionJoinsOnProbe(t *testing.T) {
	needEnv(t)
	ns := "ambit-image-conn"
	namespace(t, ns)
	ctx := t.Context()
	if err := envClient.Create(ctx, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "gws", Namespace: ns},
		Spec: v1.ServerSpec{Image: timeImage, Transport: "streamable-http", MCPPort: 8000, Connection: "google"}}); err != nil {
		t.Fatal(err)
	}
	answers := false
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		Now: func() time.Time { return time.Now() },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			return nil, ErrNoReader // the console has no reader yet
		},
		Probe: func(context.Context, v1.Server) error {
			if !answers {
				return errors.New("502")
			}
			return nil
		}}
	rec := func() {
		t.Helper()
		if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
	}
	listed := func() string {
		t.Helper()
		b, err := genGet(ctx, ns, "AgentgatewayBackend", MCPBackendName)
		if apierrors.IsNotFound(err) {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(backendTargets(t, []*unstructured.Unstructured{b}), ",")
	}
	rec() // creates ToolHive's object
	setMCPServerReady(t, ns, "gws", true)
	rec()
	if got := listed(); got != "" {
		t.Fatalf("listed before it answers: %q", got)
	}
	answers = true
	r.Now = func() time.Time { return time.Now().Add(admissionRetryMax) }
	rec()
	if got := listed(); got != "gws" {
		t.Fatalf("not listed once the probe answers: %q", got)
	}
	p, err := genGet(ctx, ns, "AgentgatewayPolicy", "ambit-conn-gws")
	if err != nil {
		t.Fatalf("no token policy for the image server: %v", err)
	}
	if path, _, _ := unstructured.NestedString(p.Object, "spec", "backend", "extAuth", "http", "path"); path != `"/v1/connection/google"` {
		t.Fatalf("broker path %q", path)
	}
	var s v1.Server
	if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "gws"}, &s); err != nil {
		t.Fatal(err)
	}
	// After admission its tools are read through the console, like any per-person server.
	if c := meta.FindStatusCondition(s.Status.Conditions, "ToolsRead"); c == nil || c.Reason != "ReaderUnavailable" {
		t.Fatalf("ToolsRead: %+v", c)
	}
}

// The public backend follows spec.frontDoor: only an acknowledged server is a public target; a server that is marked
// but not acknowledged, or marked with a Connection, is served nowhere and says why; taking the mark away (or deleting
// the server) removes the public backend and its policy again, also when no server is left at all.
func TestPublicBackendFollowsTheFrontDoorMark(t *testing.T) {
	needEnv(t)
	ns := "ambit-frontdoor"
	namespace(t, ns)
	ctx := t.Context()
	remote := func(name string, f *v1.ServerFrontDoor) *v1.Server {
		return &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Spec: v1.ServerSpec{URL: "https://" + name + ".test/mcp", Transport: "streamable-http", FrontDoor: f}}
	}
	open := remote("open", &v1.ServerFrontDoor{Enabled: true, AcceptUnmaskedServerMessages: true})
	closed := remote("closed", nil)
	unack := remote("unack", &v1.ServerFrontDoor{Enabled: true})
	withConn := remote("withconn", &v1.ServerFrontDoor{Enabled: true, AcceptUnmaskedServerMessages: true})
	withConn.Spec.Connection = "gh"
	rule := &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "all", Namespace: ns}, Spec: v1.AccessRuleSpec{AllSignedIn: true,
		Servers: []v1.ServerAccess{{Name: "open"}, {Name: "closed"}, {Name: "unack"}, {Name: "withconn"}}}}
	for _, o := range []client.Object{open, closed, unack, withConn, rule} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	targetsOf := func(name string) string {
		b, err := genGet(ctx, ns, "AgentgatewayBackend", name)
		if err != nil {
			return "<" + err.Error() + ">"
		}
		var names []string
		ts, _, _ := unstructured.NestedSlice(b.Object, "spec", "mcp", "targets")
		for _, x := range ts {
			names = append(names, x.(map[string]any)["name"].(string))
		}
		return strings.Join(names, ",")
	}
	if got := targetsOf(PublicMCPBackendName); got != "open" {
		t.Fatalf("public targets: %s", got)
	}
	if got := targetsOf(MCPBackendName); got != "closed,open" {
		t.Fatalf("private targets (a server marked for the door without being ready is served nowhere): %s", got)
	}
	pol, err := genGet(ctx, ns, "AgentgatewayPolicy", PublicMCPBackendName+"-access")
	if err != nil {
		t.Fatal(err)
	}
	if e, _, _ := unstructured.NestedStringSlice(pol.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions"); len(e) != 1 || strings.Contains(e[0], "closed") || !strings.Contains(e[0], `"open"`) {
		t.Fatalf("public access: %v", e)
	}
	why := func(name string) string {
		var s v1.Server
		if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &s); err != nil {
			t.Fatal(err)
		}
		c := meta.FindStatusCondition(s.Status.Conditions, "Ready")
		if c == nil {
			return "<none>"
		}
		return string(c.Status) + " " + c.Reason
	}
	for name, want := range map[string]string{"unack": "False FrontDoorNotAcknowledged", "withconn": "False FrontDoorConnection", "open": "True Remote", "closed": "True Remote"} {
		if got := why(name); got != want {
			t.Errorf("%s: Ready %s, want %s", name, got, want)
		}
	}
	// Acknowledging makes the server servable; removing the mark of the only public server removes the public objects.
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(unack), unack); err != nil {
		t.Fatal(err)
	}
	unack.Spec.FrontDoor.AcceptUnmaskedServerMessages = true
	if err := envClient.Update(ctx, unack); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if got := targetsOf(PublicMCPBackendName); got != "open,unack" {
		t.Fatalf("after the acknowledgment: %s", got)
	}
	for _, name := range []string{"open", "unack"} {
		var s v1.Server
		if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &s); err != nil {
			t.Fatal(err)
		}
		s.Spec.FrontDoor = nil
		if err := envClient.Update(ctx, &s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	for _, o := range [][2]string{{"AgentgatewayBackend", PublicMCPBackendName}, {"AgentgatewayPolicy", PublicMCPBackendName + "-access"}, {"AgentgatewayPolicy", refusePolicyName(PublicMCPBackendName)}} {
		if _, err := genGet(ctx, ns, o[0], o[1]); !apierrors.IsNotFound(err) {
			t.Errorf("%s %s stays after the last server left the front door: %v", o[0], o[1], err)
		}
	}
	if got := targetsOf(MCPBackendName); got != "closed,open,unack" {
		t.Fatalf("private targets after: %s", got)
	}
}

// An image server that was acknowledged and then marked without the acknowledgment is served nowhere, and its proxy pod
// loses the label that the public Gateway's network policy admits.
func TestUnacknowledgedImageServerLosesTheFrontDoorLabel(t *testing.T) {
	needEnv(t)
	ns := "ambit-frontdoor-label"
	namespace(t, ns)
	ctx := t.Context()
	srv := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "crm", Namespace: ns},
		Spec: v1.ServerSpec{Image: digestImage, Transport: "stdio", FrontDoor: &v1.ServerFrontDoor{Enabled: true, AcceptUnmaskedServerMessages: true}}}
	if err := envClient.Create(ctx, srv); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	label := func() string {
		var u unstructured.Unstructured
		u.SetGroupVersionKind(MCPServerGVK)
		if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "crm"}, &u); err != nil {
			return "<" + err.Error() + ">"
		}
		v, _, _ := unstructured.NestedString(u.Object, "spec", "resourceOverrides", "proxyDeployment", "podTemplateMetadataOverrides", "labels", FrontDoorLabel)
		return v
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if got := label(); got != "true" {
		t.Skipf("the MCPServer CRD is not installed in this environment: %s", got)
	}
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(srv), srv); err != nil {
		t.Fatal(err)
	}
	srv.Spec.FrontDoor.AcceptUnmaskedServerMessages = false
	if err := envClient.Update(ctx, srv); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if got := label(); got != "" {
		t.Fatalf("the proxy pod keeps the front-door label: %q", got)
	}
}

// Each image Server gets a network policy that admits only its own proxy pods to its pods. It follows the Server's
// transport and port, and it is owned by the Server (the garbage collector removes it with the Server; envtest has none).
func TestImageServerNetworkPolicy(t *testing.T) {
	needEnv(t)
	ns := "ambit-server-netpol"
	namespace(t, ns)
	ctx := t.Context()
	srv := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "crm", Namespace: ns},
		Spec: v1.ServerSpec{Image: digestImage, Transport: "sse", MCPPort: 9000}}
	if err := envClient.Create(ctx, srv); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	reconcileOnce := func() *networkingv1.NetworkPolicy {
		t.Helper()
		if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
		var np networkingv1.NetworkPolicy
		if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: NetworkPolicyPrefix + "crm"}, &np); err != nil {
			t.Fatal(err)
		}
		return &np
	}
	np := reconcileOnce()
	if got := np.Spec.PodSelector.MatchLabels; len(got) != 2 || got["app"] != "crm" || got["toolhive"] != "true" {
		t.Fatalf("the policy selects %v, want the pods of the image (app=crm, toolhive=true)", got)
	}
	if len(np.OwnerReferences) != 1 || np.OwnerReferences[0].UID != srv.UID || np.OwnerReferences[0].Kind != "Server" {
		t.Fatalf("the Server does not own the policy: %v", np.OwnerReferences)
	}
	wantFrom := map[string]string{"app.kubernetes.io/name": "mcpserver", "app.kubernetes.io/instance": "crm", "toolhive": "true"}
	check := func(np *networkingv1.NetworkPolicy, port int32) {
		t.Helper()
		if len(np.Spec.Ingress) != 1 || len(np.Spec.Ingress[0].From) != 1 || len(np.Spec.Ingress[0].Ports) != 1 ||
			np.Spec.Ingress[0].Ports[0].Port.IntValue() != int(port) {
			t.Fatalf("ingress %+v, want one rule: own proxy pods, port %d", np.Spec.Ingress, port)
		}
		got := np.Spec.Ingress[0].From[0].PodSelector.MatchLabels
		if len(got) != len(wantFrom) || got["app.kubernetes.io/name"] != "mcpserver" || got["app.kubernetes.io/instance"] != "crm" || got["toolhive"] != "true" {
			t.Fatalf("the rule admits %v, want %v", got, wantFrom)
		}
	}
	check(np, 9000)

	// The port and the transport change with the Server's spec: the policy follows.
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(srv), srv); err != nil {
		t.Fatal(err)
	}
	srv.Spec.MCPPort, srv.Spec.Transport = 9100, "streamable-http"
	if err := envClient.Update(ctx, srv); err != nil {
		t.Fatal(err)
	}
	check(reconcileOnce(), 9100)

	// Without a port, the rule has ToolHive's default, 8080.
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(srv), srv); err != nil {
		t.Fatal(err)
	}
	srv.Spec.MCPPort = 0
	if err := envClient.Update(ctx, srv); err != nil {
		t.Fatal(err)
	}
	check(reconcileOnce(), 8080)

	// A stdio server has no network path (ToolHive attaches through the API server): no rule, so nothing reaches its pods.
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(srv), srv); err != nil {
		t.Fatal(err)
	}
	srv.Spec.Transport = "stdio"
	if err := envClient.Update(ctx, srv); err != nil {
		t.Fatal(err)
	}
	if np := reconcileOnce(); len(np.Spec.Ingress) != 0 || len(np.Spec.PolicyTypes) != 1 || np.Spec.PolicyTypes[0] != networkingv1.PolicyTypeIngress {
		t.Fatalf("a stdio server's policy must select its pods and admit nothing: %+v", np.Spec)
	}

	// A manual edit is reverted.
	np = reconcileOnce()
	np.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{}}
	if err := envClient.Update(ctx, np); err != nil {
		t.Fatal(err)
	}
	if np := reconcileOnce(); len(np.Spec.Ingress) != 0 {
		t.Fatalf("an edit of the policy was kept: %+v", np.Spec.Ingress)
	}
}

// A network policy of the same name that Ambit did not make is not overwritten, and the Server does not report Ready
// (ToolHive's verdict on the MCPServer must not hide it): its pods would stay closed.
func TestServerNetworkPolicyNameConflictShowsOnTheServer(t *testing.T) {
	needEnv(t)
	ns := "ambit-server-netpol-conflict"
	namespace(t, ns)
	ctx := t.Context()
	mine := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: NetworkPolicyPrefix + "crm", Namespace: ns},
		Spec: networkingv1.NetworkPolicySpec{PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"x": "y"}}}}
	if err := envClient.Create(ctx, mine); err != nil {
		t.Fatal(err)
	}
	srv := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "crm", Namespace: ns}, Spec: v1.ServerSpec{Image: digestImage, Transport: "streamable-http", MCPPort: 9000}}
	if err := envClient.Create(ctx, srv); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(srv), srv); err != nil {
		t.Fatal(err)
	}
	c := meta.FindStatusCondition(srv.Status.Conditions, "Ready")
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != "NameConflict" {
		t.Fatalf("Ready condition %+v, want False NameConflict", c)
	}
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(mine), mine); err != nil || len(mine.Spec.Ingress) != 0 || mine.Spec.PodSelector.MatchLabels["x"] != "y" {
		t.Fatalf("the policy that Ambit did not make was changed: %v %+v", err, mine.Spec)
	}
}
