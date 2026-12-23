package controller

// An install with nothing changing must be quiet (issue 1198), and still repair what somebody changes or deletes.

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

// counting counts what the controller sends to the API server: its passes (each one lists the Models once) and its writes,
// and the gets of the objects named in watched.
type counting struct {
	client.Client
	passes, writes atomic.Int64
	mu             sync.Mutex
	written, got   []string
}

func (c *counting) wrote(o client.Object) {
	c.writes.Add(1)
	c.mu.Lock()
	c.written = append(c.written, fmt.Sprintf("%T %s %s", o, o.GetObjectKind().GroupVersionKind().Kind, o.GetName()))
	c.mu.Unlock()
}

func (c *counting) Patch(ctx context.Context, o client.Object, p client.Patch, opts ...client.PatchOption) error {
	c.wrote(o)
	return c.Client.Patch(ctx, o, p, opts...)
}

func (c *counting) Update(ctx context.Context, o client.Object, opts ...client.UpdateOption) error {
	c.wrote(o)
	return c.Client.Update(ctx, o, opts...)
}

func (c *counting) Create(ctx context.Context, o client.Object, opts ...client.CreateOption) error {
	c.wrote(o)
	return c.Client.Create(ctx, o, opts...)
}

func (c *counting) Delete(ctx context.Context, o client.Object, opts ...client.DeleteOption) error {
	c.wrote(o)
	return c.Client.Delete(ctx, o, opts...)
}

func (c *counting) Status() client.SubResourceWriter {
	return countingStatus{c.Client.Status(), c}
}

type countingStatus struct {
	client.SubResourceWriter
	c *counting
}

func (s countingStatus) Update(ctx context.Context, o client.Object, opts ...client.SubResourceUpdateOption) error {
	s.c.wrote(o)
	return s.SubResourceWriter.Update(ctx, o, opts...)
}

func (c *counting) Get(ctx context.Context, key client.ObjectKey, o client.Object, opts ...client.GetOption) error {
	if u, ok := o.(*unstructured.Unstructured); ok {
		c.mu.Lock()
		c.got = append(c.got, u.GetKind()+" "+key.Name)
		c.mu.Unlock()
	}
	return c.Client.Get(ctx, key, o, opts...)
}

func (c *counting) List(ctx context.Context, l client.ObjectList, opts ...client.ListOption) error {
	if _, ok := l.(*v1.ModelList); ok {
		c.passes.Add(1)
	}
	return c.Client.List(ctx, l, opts...)
}

// quiet waits until no write happened for two seconds, then reports the passes and writes of the next three seconds.
func (c *counting) quiet(t *testing.T, live *counting) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for last, since := c.writes.Load(), time.Now(); time.Since(since) < 2*time.Second; time.Sleep(100 * time.Millisecond) {
		if n := c.writes.Load(); n != last {
			last, since = n, time.Now()
		}
		if time.Now().After(deadline) {
			c.mu.Lock()
			defer c.mu.Unlock()
			t.Fatalf("the controller never stops writing: %d passes, %d writes, the last ones %v",
				live.passes.Load(), c.writes.Load(), c.written[max(0, len(c.written)-8):])
		}
	}
	passes, writes := live.passes.Load(), c.writes.Load()
	time.Sleep(3 * time.Second)
	if p, w := live.passes.Load()-passes, c.writes.Load()-writes; p != 0 || w != 0 {
		t.Fatalf("with nothing changing: %d passes and %d writes in 3 s", p, w)
	}
}

func TestIdleControllerIsQuietAndRepairs(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("ambit-idle-%d", time.Now().UnixNano())
	namespace(t, ns)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	createBase(t, ns)
	mgr, err := ctrl.NewManager(envCfg.Config, ctrl.Options{Scheme: envScheme,
		Cache: cache.Options{DefaultNamespaces: map[string]cache.Config{ns: {}}}, Metrics: metricsserver.Options{BindAddress: "0"},
		Controller: config.Controller{SkipNameValidation: ptr.To(true)}})
	if err != nil {
		t.Fatal(err)
	}
	// The manager's client, as in the install: unstructured objects are read from the API server.
	c := &counting{Client: mgr.GetClient()}
	live := &counting{Client: envClient}
	r := &Reconciler{Client: c, Live: live, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		RateLimit: RateLimit{Service: "ambit-ratelimit", Port: 8081, FailureMode: "FailOpen"},
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) { return []v1.Tool{{Name: "get_current_time"}}, nil }}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()

	for _, o := range []client.Object{
		&v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gemma", Namespace: ns},
			Spec: v1.ModelSpec{Provider: "Openrouter", Model: "google/gemma", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}},
		&v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: ns}, Spec: v1.ServerSpec{Image: digestImage}}, // stdio
		&v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "docs", Namespace: ns},
			Spec: v1.ServerSpec{URL: "https://mcp.example.com/mcp", Transport: "streamable-http"}},
		&v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns}, Spec: v1.AccessRuleSpec{Groups: []string{"eng"},
			Models: []string{"gemma"}, Servers: []v1.ServerAccess{{Name: "time"}, {Name: "docs"}}}},
		&v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns}, Spec: v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To(int64(1000))}},
	} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	generated := func(kind, name string) (*unstructured.Unstructured, error) { return genGet(ctx, ns, kind, name) }
	netpol := client.ObjectKey{Namespace: ns, Name: NetworkPolicyPrefix + "time"}
	eventually(t, "generated objects", func() error {
		if _, err := generated("AgentgatewayModel", "gemma"); err != nil {
			return err
		}
		return mcpServerOf(ctx, ns, "time")
	})
	setMCPServerReady(t, ns, "time", true)
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	eventually(t, "the MCP backend", func() error {
		_, err := generated("AgentgatewayBackend", MCPBackendName)
		return err
	})
	c.quiet(t, live)

	// A server reached by url has no MCPServer and no network policy: nothing asks for them one by one.
	c.mu.Lock()
	for _, name := range []string{"MCPServer docs", "NetworkPolicy " + NetworkPolicyPrefix + "docs"} {
		if slices.Contains(c.got, name) {
			t.Errorf("got %s, an object that a server reached by url does not have", name)
		}
	}
	c.mu.Unlock()

	// Changed by hand: put back.
	var np networkingv1.NetworkPolicy
	if err := envClient.Get(ctx, netpol, &np); err != nil {
		t.Fatal(err)
	}
	np.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{}} // opens the server to everyone
	if err := envClient.Update(ctx, &np); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the hand-added ingress rule is removed", func() error {
		var p networkingv1.NetworkPolicy
		if err := envClient.Get(ctx, netpol, &p); err != nil || len(p.Spec.Ingress) != 0 {
			return fmt.Errorf("ingress %v %v", p.Spec.Ingress, err)
		}
		return nil
	})
	m, err := generated("AgentgatewayModel", "gemma")
	if err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedField(m.Object, "other", "spec", "match", "model"); err != nil {
		t.Fatal(err)
	}
	if err := envClient.Update(ctx, m); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the hand-changed model is put back", func() error {
		m, err := generated("AgentgatewayModel", "gemma")
		if err != nil {
			return err
		}
		if got, _, _ := unstructured.NestedString(m.Object, "spec", "match", "model"); got == "other" {
			return fmt.Errorf("match %s", got)
		}
		return nil
	})
	var limits corev1.ConfigMap
	limitsKey := client.ObjectKey{Namespace: ns, Name: RateLimitConfigMap}
	if err := envClient.Get(ctx, limitsKey, &limits); err != nil {
		t.Fatal(err)
	}
	want := limits.Data["config.yaml"]
	limits.Data["config.yaml"] = "domain: nothing"
	if err := envClient.Update(ctx, &limits); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the hand-changed budget limits are put back", func() error {
		var l corev1.ConfigMap
		if err := envClient.Get(ctx, limitsKey, &l); err != nil || l.Data["config.yaml"] != want {
			return fmt.Errorf("config %q %v", l.Data["config.yaml"], err)
		}
		return nil
	})

	// Deleted by hand: written again.
	for _, o := range []client.Object{&np, m, &limits} {
		if err := envClient.Delete(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "the deleted objects are written again", func() error {
		if err := envClient.Get(ctx, netpol, &networkingv1.NetworkPolicy{}); err != nil {
			return err
		}
		if err := envClient.Get(ctx, limitsKey, &corev1.ConfigMap{}); err != nil {
			return err
		}
		_, err := generated("AgentgatewayModel", "gemma")
		return err
	})
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	c.quiet(t, live)
}

// Choosing a tool reader changes only a grant Secret of the console, which the controller does not watch.
func TestChosenToolReaderIsSeenWithoutAPass(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("ambit-idle-reader-%d", time.Now().UnixNano())
	namespace(t, ns)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mgr, err := ctrl.NewManager(envCfg.Config, ctrl.Options{Scheme: envScheme,
		Cache: cache.Options{DefaultNamespaces: map[string]cache.Config{ns: {}}}, Metrics: metricsserver.Options{BindAddress: "0"},
		Controller: config.Controller{SkipNameValidation: ptr.To(true)}})
	if err != nil {
		t.Fatal(err)
	}
	c, live := &counting{Client: mgr.GetClient()}, &counting{Client: envClient}
	var chosen atomic.Bool
	r := &Reconciler{Client: c, Live: live, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, ReaderPoll: 200 * time.Millisecond,
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			if !chosen.Load() {
				return nil, ErrNoReader
			}
			return []v1.Tool{{Name: "search"}}, nil
		}}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()
	for _, o := range []client.Object{boundConn(ns), &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "crm", Namespace: ns},
		Spec: v1.ServerSpec{URL: boundConn(ns).Spec.ServerURL, Transport: "streamable-http", Connection: boundConn(ns).Name}}} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	server := client.ObjectKey{Namespace: ns, Name: "crm"}
	eventually(t, "ReaderUnavailable", func() error {
		var s v1.Server
		if err := envClient.Get(ctx, server, &s); err != nil {
			return err
		}
		for _, cd := range s.Status.Conditions {
			if cd.Type == "ToolsRead" && cd.Reason == "ReaderUnavailable" {
				return nil
			}
		}
		return fmt.Errorf("conditions %v", s.Status.Conditions)
	})
	c.quiet(t, live)
	chosen.Store(true)
	eventually(t, "the tools are read", func() error {
		var s v1.Server
		if err := envClient.Get(ctx, server, &s); err != nil || len(s.Status.Tools) != 1 {
			return fmt.Errorf("tools %v %v", s.Status.Tools, err)
		}
		return nil
	})
	c.quiet(t, live)
}
