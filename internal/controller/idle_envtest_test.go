package controller

// An install with nothing changing must be quiet (issue 1198), and still repair what somebody changes or deletes.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/event"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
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
		RateLimit:  RateLimit{Service: "ambit-ratelimit", Port: 8081, FailureMode: "FailOpen"},
		Activation: &Activation{Timeout: 10 * time.Second, Poll: 100 * time.Millisecond}, // as the shipped controller
		ListTools:  func(context.Context, v1.Server) ([]v1.Tool, error) { return []v1.Tool{{Name: "get_current_time"}}, nil }}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()
	go answerAsAgentgateway(ctx, ns)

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

// A change the gateway refuses is tried again at the planned time only: the controller's own writes of ambit-access-mode
// during a try must not start the next one.
func TestStalledChangeWaitsForItsRetryTime(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("ambit-idle-stalled-%d", time.Now().UnixNano())
	gateFixture(t, ns)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c, live := startCounted(ctx, t, ns, &Reconciler{Activation: &Activation{Timeout: 2 * time.Second, Poll: 100 * time.Millisecond}})
	eventually(t, "the model", func() error { _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); return err })
	m, err := genGet(ctx, ns, "AgentgatewayModel", "gemma")
	if err != nil {
		t.Fatal(err)
	}
	_ = unstructured.SetNestedSlice(m.Object, []any{map[string]any{"controllerName": agentgatewayController,
		"parentRef": map[string]any{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": "ambit-llm"},
		"conditions": []any{map[string]any{"type": "Accepted", "status": "False", "reason": "Invalid", "message": "no",
			"observedGeneration": m.GetGeneration(), "lastTransitionTime": time.Now().UTC().Format(time.RFC3339)}}}}, "status", "parents")
	if err := envClient.Status().Update(ctx, m); err != nil {
		t.Fatal(err)
	}
	eventually(t, "RulesNotActive", func() error {
		if c := ruleReady(t, ns, "eng"); c.Reason != "RulesNotActive" {
			return fmt.Errorf("condition %+v", c)
		}
		return nil
	})
	time.Sleep(3 * time.Second)
	passes, writes := live.passes.Load(), c.writes.Load()
	time.Sleep(3 * time.Second) // the retry time is 10 s at least
	if p, w := live.passes.Load()-passes, c.writes.Load()-writes; p != 0 || w != 0 {
		t.Fatalf("while the change waits for its retry: %d passes and %d writes in 3 s", p, w)
	}
}

// The console may take longer than a server's MCP introduction to answer: the chosen reader is still seen.
func TestSlowConsoleStillShowsTheChosenReader(t *testing.T) {
	r := &Reconciler{ReaderPoll: 50 * time.Millisecond, ListTools: func(ctx context.Context, _ v1.Server) ([]v1.Tool, error) {
		select {
		case <-time.After(4 * time.Second):
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	r.setWaitingReader([]v1.Server{{ObjectMeta: metav1.ObjectMeta{Name: "crm"}}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out := make(chan event.GenericEvent, 1)
	go func() { _ = r.watchReaders(out)(ctx) }()
	select {
	case <-out:
	case <-time.After(10 * time.Second):
		t.Fatal("no pass asked for")
	}
}

// The classifier's key Secret is not watched: a router of type LLM without it is looked at again within a minute.
func TestMissingClassifierKeyIsReadAgain(t *testing.T) {
	ns := fmt.Sprintf("ambit-idle-classifier-%d", time.Now().UnixNano())
	classifierSetup(t, ns)
	setLLM(t, ns, "auto", "local", "coding")
	if err := envClient.Delete(t.Context(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ambit-llm-local", Namespace: ns}}); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Classifier: Classifier{Deployment: "ambit-router", Replicas: 2}}
	if _, err := r.Reconcile(t.Context(), reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	// agentgateway accepts every model, so that nothing else asks for another pass.
	var models unstructured.UnstructuredList
	models.SetGroupVersionKind(AgentgatewayModelGVK.GroupVersion().WithKind("AgentgatewayModelList"))
	if err := envClient.List(t.Context(), &models, client.InNamespace(ns)); err != nil {
		t.Fatal(err)
	}
	for _, m := range models.Items {
		playAgentgateway(t, ns, "AgentgatewayModel", m.GetName())
	}
	res, err := r.Reconcile(t.Context(), reconcile.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if res.RequeueAfter <= 0 || res.RequeueAfter > time.Minute {
		t.Fatalf("RequeueAfter %v, want at most 1 minute", res.RequeueAfter)
	}
}

// startCounted runs r in a manager over ns, with counted clients.
func startCounted(ctx context.Context, t *testing.T, ns string, r *Reconciler) (c, live *counting) {
	t.Helper()
	mgr, err := ctrl.NewManager(envCfg.Config, ctrl.Options{Scheme: envScheme,
		Cache: cache.Options{DefaultNamespaces: map[string]cache.Config{ns: {}}}, Metrics: metricsserver.Options{BindAddress: "0"},
		Controller: config.Controller{SkipNameValidation: ptr.To(true)}})
	if err != nil {
		t.Fatal(err)
	}
	c, live = &counting{Client: mgr.GetClient()}, &counting{Client: envClient}
	r.Client, r.Live, r.Namespace, r.Route = c, live, ns, RouteRef{Name: "ambit-llm"}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()
	return c, live
}

// answerAsAgentgateway accepts every Model and Policy of ns, once for each generation, until ctx ends.
func answerAsAgentgateway(ctx context.Context, ns string) {
	for ; ctx.Err() == nil; time.Sleep(50 * time.Millisecond) {
		for _, kind := range []string{"AgentgatewayModel", "AgentgatewayPolicy"} {
			var l unstructured.UnstructuredList
			l.SetGroupVersionKind(AgentgatewayModelGVK.GroupVersion().WithKind(kind + "List"))
			if err := envClient.List(ctx, &l, client.InNamespace(ns)); err != nil {
				continue
			}
			for _, o := range l.Items {
				field, ref := "ancestors", "ancestorRef"
				if kind == "AgentgatewayModel" {
					field, ref = "parents", "parentRef"
				}
				if seen, _, _ := unstructured.NestedInt64(o.Object, "status", "answered"); seen == o.GetGeneration() {
					continue
				}
				if entries, _, _ := unstructured.NestedSlice(o.Object, "status", field); len(entries) > 0 {
					conds, _ := entries[0].(map[string]any)["conditions"].([]any)
					if c := findCond(conds, "Accepted"); c != nil && observed(c) == o.GetGeneration() {
						continue
					}
				}
				var conds []any
				for _, typ := range []string{"Accepted", "Attached"} {
					reason := typ
					if typ == "Accepted" && kind == "AgentgatewayPolicy" {
						reason = "Valid"
					}
					conds = append(conds, map[string]any{"type": typ, "status": "True", "reason": reason, "message": "ok",
						"observedGeneration": o.GetGeneration(), "lastTransitionTime": time.Now().UTC().Format(time.RFC3339)})
				}
				_ = unstructured.SetNestedSlice(o.Object, []any{map[string]any{"controllerName": agentgatewayController,
					ref: map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": "ambit"}, "conditions": conds}}, "status", field)
				_ = envClient.Status().Update(ctx, &o) // a conflict is answered in the next round
			}
		}
	}
}

// An apply is left out only when it would send the same to the same object.
func TestApplyIsLeftOutOnlyWhenNothingWouldChange(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("ambit-idle-apply-%d", time.Now().UnixNano())
	namespace(t, ns)
	ctx := t.Context()
	c := &counting{Client: envClient}
	r := &Reconciler{Client: c, Namespace: ns}
	apply := func(spec string, want int64) { // -1: the patch is refused
		t.Helper()
		desired := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"match": map[string]any{"model": spec},
			"parentRefs": []any{map[string]any{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": "ambit-llm"}},
			"provider":   "Openrouter"}}}
		desired.SetGroupVersionKind(AgentgatewayModelGVK)
		desired.SetName("m")
		desired.SetNamespace(ns)
		current := &unstructured.Unstructured{}
		current.SetGroupVersionKind(AgentgatewayModelGVK)
		if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "m"}, current); client.IgnoreNotFound(err) != nil {
			t.Fatal(err)
		}
		before := c.writes.Load()
		if err := r.apply(ctx, current, desired); (err != nil) != (want < 0) {
			t.Fatalf("apply of %q: %v", spec, err)
		}
		if got := c.writes.Load() - before; got != max(want, 0) {
			t.Fatalf("apply of %q: %d writes, want %d", spec, got, max(want, 0))
		}
		if want >= 0 {
			if got, _, _ := unstructured.NestedString(desired.Object, "spec", "match", "model"); got != spec || desired.GetUID() == "" {
				t.Fatalf("desired after the apply of %q: %v", spec, desired.Object)
			}
		}
	}
	apply("a", 1)
	apply("a", 0)
	apply("b", 1)
	apply("a", 1) // back again: the object holds b
	apply("a", 0)
	// A refused patch (-1) is not remembered.
	r.Client = refuse{c, "m"}
	apply("b", -1)
	r.Client = c
	apply("b", 1)
	apply("b", 0)
	// Somebody else writes the status: another resourceVersion.
	playAgentgateway(t, ns, "AgentgatewayModel", "m")
	apply("b", 1)
	apply("b", 0)
	// Objects that are no longer applied are forgotten.
	r.forgetApplied()
	r.forgetApplied()
	if len(r.applied) != 0 {
		t.Fatalf("remembered %v", r.applied)
	}
}

// noList fails every list of unstructured objects.
type noList struct{ client.Client }

func (n noList) List(ctx context.Context, l client.ObjectList, opts ...client.ListOption) error {
	if _, ok := l.(*unstructured.UnstructuredList); ok {
		return errors.New("the list failed")
	}
	return n.Client.List(ctx, l, opts...)
}

// A removal is not held back by the list that only spares the reads.
func TestFailedListStillRemovesTheObjects(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("ambit-idle-list-%d", time.Now().UnixNano())
	namespace(t, ns)
	ctx := t.Context()
	s := imageServer(ns, "crm")
	if err := envClient.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if err := netpolOf(ctx, ns, "crm"); err != nil {
		t.Fatal(err)
	}
	moved := *s
	moved.Spec = v1.ServerSpec{URL: "https://crm.example.com/mcp"}
	r.Live = noList{envClient}
	if err := r.pruneServers(ctx, []v1.Server{moved}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := netpolOf(ctx, ns, "crm"); !apierrors.IsNotFound(err) {
		t.Fatalf("the network policy stays: %v", err)
	}
	if err := mcpServerOf(ctx, ns, "crm"); !apierrors.IsNotFound(err) {
		t.Fatalf("the MCPServer stays: %v", err)
	}
}

// An approval of tools is a status write: ToolsPinned follows it with no other event.
func TestApprovalOfToolsUpdatesToolsPinned(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("ambit-idle-approve-%d", time.Now().UnixNano())
	namespace(t, ns)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c, live := startCounted(ctx, t, ns, &Reconciler{ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
		return []v1.Tool{{Name: "search", Fingerprint: "one"}}, nil
	}})
	if err := envClient.Create(ctx, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "docs", Namespace: ns},
		Spec: v1.ServerSpec{URL: "https://mcp.example.com/mcp", Transport: "streamable-http"}}); err != nil {
		t.Fatal(err)
	}
	var server v1.Server
	pinned := func(want metav1.ConditionStatus) func() error {
		return func() error {
			if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "docs"}, &server); err != nil {
				return err
			}
			if cd := meta.FindStatusCondition(server.Status.Conditions, "ToolsPinned"); cd == nil || cd.Status != want {
				return fmt.Errorf("conditions %v", server.Status.Conditions)
			}
			return nil
		}
	}
	eventually(t, "pinned", pinned(metav1.ConditionTrue))
	c.quiet(t, live)
	for _, a := range []struct {
		fingerprint string
		want        metav1.ConditionStatus
	}{{"other", metav1.ConditionFalse}, {"one", metav1.ConditionTrue}} {
		eventually(t, "the approval", func() error {
			if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "docs"}, &server); err != nil {
				return err
			}
			server.Status.ApprovedTools = []v1.ToolPin{{Name: "search", Fingerprint: a.fingerprint}}
			return envClient.Status().Update(ctx, &server)
		})
		eventually(t, "ToolsPinned "+string(a.want), pinned(a.want))
		c.quiet(t, live)
	}
}

// What apply remembers: no Secret (the marshalled object is kept as it is), one entry for each object still wanted, and
// little memory for an install of the size of the trial cluster.
func TestAppliedKeepsNoSecretAndOnlyWantedObjects(t *testing.T) {
	ns := fmt.Sprintf("ambit-idle-memory-%d", time.Now().UnixNano())
	classifierSetup(t, ns) // 2 Models, a ModelRouter, its key Secret and ambit-router
	setLLM(t, ns, "auto", "local", "coding")
	ctx := t.Context()
	var objects []client.Object
	var names []string
	for i := range 4 {
		objects = append(objects, &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("m%d", i), Namespace: ns},
			Spec: v1.ModelSpec{Provider: "Openrouter", Model: fmt.Sprintf("vendor/model-%d", i), CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}})
	}
	for i := range 4 {
		names = append(names, fmt.Sprintf("image%d", i))
		objects = append(objects, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: names[i], Namespace: ns}, Spec: v1.ServerSpec{Image: digestImage}})
	}
	for i := range 5 {
		names = append(names, fmt.Sprintf("url%d", i))
		objects = append(objects, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: names[4+i], Namespace: ns},
			Spec: v1.ServerSpec{URL: fmt.Sprintf("https://url%d.example.com/mcp", i), Transport: "streamable-http"}})
	}
	for i := range 5 {
		access := []v1.ServerAccess{}
		for _, n := range names {
			access = append(access, v1.ServerAccess{Name: n})
		}
		objects = append(objects, &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("team%d", i), Namespace: ns},
			Spec: v1.AccessRuleSpec{Groups: []string{fmt.Sprintf("team%d", i)}, Models: []string{"gemma", "m0", "m1"}, Servers: access}})
	}
	for i := range 8 {
		objects = append(objects, &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("b%d", i), Namespace: ns},
			Spec: v1.BudgetSpec{Group: fmt.Sprintf("team%d", i), UserRequestsPerDay: ptr.To(int64(1000))}})
	}
	for _, o := range objects {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	createBase(t, ns)
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		RateLimit:  RateLimit{Service: "ambit-ratelimit", Port: 8081, FailureMode: "FailOpen"},
		Classifier: Classifier{Deployment: "ambit-router", Replicas: 2}}
	pass := func() (entries, bytes int) {
		t.Helper()
		if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
		for key, a := range r.applied {
			if strings.Contains(key, "/Secret/") {
				t.Fatalf("a Secret went through apply: %s", key)
			}
			bytes += len(key) + len(a.sent) + len(a.uid) + len(a.version)
		}
		return len(r.applied), bytes
	}
	entries, bytes := pass()
	if _, ok := secretData(t, ns)["local"]; !ok {
		t.Fatal("the credentials Secret was not written, so the test says nothing about it")
	}
	t.Logf("apply remembers %d entries, %d bytes", entries, bytes)
	if entries < 20 || bytes > 1<<20 {
		t.Fatalf("%d entries, %d bytes", entries, bytes)
	}
	// An object that is no longer wanted leaves no entry.
	const gone = "agentgateway.dev/v1alpha1/AgentgatewayModel/m3"
	if _, ok := r.applied[gone]; !ok {
		t.Fatalf("no entry for %s: %v", gone, slices.Collect(maps.Keys(r.applied)))
	}
	if err := envClient.Delete(ctx, &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "m3", Namespace: ns}}); err != nil {
		t.Fatal(err)
	}
	pass() // envtest collects no garbage, but the object is not generated any more
	if _, ok := r.applied[gone]; ok {
		t.Fatalf("the entry of a removed object stays: %s", gone)
	}
}
