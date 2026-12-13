package controller

// The network policy of each image Server (ambit-mcp-server-<name>) in every mode and on every path (0.8.1: #832, #833, #834).

import (
	"context"
	"strings"
	"testing"
	"time"

	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

func imageServer(ns, name string) *v1.Server {
	return &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: v1.ServerSpec{Image: digestImage, Transport: "streamable-http", MCPPort: 9000}}
}

func netpolOf(ctx context.Context, ns, server string) error {
	return envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: NetworkPolicyPrefix + server}, &networkingv1.NetworkPolicy{})
}

func mcpServerOf(ctx context.Context, ns, name string) error {
	var u unstructured.Unstructured
	u.SetGroupVersionKind(MCPServerGVK)
	return envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &u)
}

// playUntilDone plays agentgateway for every Model and Policy that the pass writes, until the pass ends.
func playUntilDone(t *testing.T, ns string, done chan error) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
		}
		for _, kind := range []string{"AgentgatewayModel", "AgentgatewayPolicy"} {
			var l unstructured.UnstructuredList
			l.SetGroupVersionKind(schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: kind + "List"})
			if err := envClient.List(t.Context(), &l, client.InNamespace(ns)); err != nil {
				t.Fatal(err)
			}
			for _, o := range l.Items {
				playAgentgateway(t, ns, kind, o.GetName())
			}
		}
	}
	t.Fatal("the pass did not finish")
}

func readyOfServer(t *testing.T, ns, name string) metav1.Condition {
	t.Helper()
	var s v1.Server
	if err := envClient.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: name}, &s); err != nil {
		t.Fatal(err)
	}
	if c := meta.FindStatusCondition(s.Status.Conditions, "Ready"); c != nil {
		return *c
	}
	return metav1.Condition{}
}

// #832: audit-only mode does not relax the authorization before the access log is active, and a change that waits for the
// gateway holds back every generated object that grants access. The network policy of an existing image Server grants
// nothing: it is written at once, also while the change waits.
func TestServerNetworkPolicyIsWrittenWhileTheChangeWaits(t *testing.T) {
	needEnv(t)
	ns := "ambit-netpol-audit"
	gateFixture(t, ns)
	ctx := t.Context()
	if err := envClient.Create(ctx, imageServer(ns, "crm")); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: "audit",
		Activation: &Activation{Timeout: 300 * time.Millisecond, Poll: 50 * time.Millisecond}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if c := ruleReady(t, ns, "eng"); c.Reason != "RulesNotActive" {
		t.Fatalf("rule condition %+v, want the change waiting for the access log", c)
	}
	if _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); !apierrors.IsNotFound(err) {
		t.Fatalf("authorization written before the access log was active: %v", err)
	}
	if err := netpolOf(ctx, ns, "crm"); err != nil {
		t.Fatalf("the network policy of the Server waits for the access log: %v", err)
	}
	if err := mcpServerOf(ctx, ns, "crm"); err != nil {
		t.Fatalf("the MCPServer is not written (the policy comes first, the server after it): %v", err)
	}
}

// #833: a policy engine refuses the network policy of one Server. Only that Server reports it (ApplyFailed, with the reason);
// the change of the rules still becomes active, and the other Server is not affected.
func TestRefusedServerNetworkPolicyDoesNotStopTheRules(t *testing.T) {
	needEnv(t)
	ns := "ambit-netpol-refused"
	gateFixture(t, ns)
	ctx := t.Context()
	for _, name := range []string{"bad", "good"} {
		if err := envClient.Create(ctx, imageServer(ns, name)); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reconciler{Client: refuse{envClient, NetworkPolicyPrefix + "bad"}, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		Activation: &Activation{Timeout: 20 * time.Second, Poll: 50 * time.Millisecond}}
	done := reconcileAsync(r)
	playUntilDone(t, ns, done)

	if d, _ := accessMode(ctx, ns); d["mode"] != "enforce" || len(d["rulesVersion"]) != 12 || d["pending"] != "" {
		t.Fatalf("the rules did not become active: published %v", d)
	}
	if c := ruleReady(t, ns, "eng"); c.Status != metav1.ConditionTrue {
		t.Fatalf("rule condition %+v, want Ready", c)
	}
	c := readyOfServer(t, ns, "bad")
	if c.Status != metav1.ConditionFalse || c.Reason != "ApplyFailed" || !strings.Contains(c.Message, NetworkPolicyPrefix+"bad") || !strings.Contains(c.Message, "was not written") {
		t.Fatalf("condition of the Server with the refused policy: %+v", c)
	}
	if err := netpolOf(ctx, ns, "bad"); !apierrors.IsNotFound(err) {
		t.Fatalf("the refused policy exists: %v", err)
	}
	if c := readyOfServer(t, ns, "good"); c.Reason == "ApplyFailed" {
		t.Fatalf("the Server without the problem is marked: %+v", c)
	}
	if err := netpolOf(ctx, ns, "good"); err != nil {
		t.Fatalf("the policy of the other Server: %v", err)
	}
}

// #834: a Server that is no longer an image Server (it got a url), and one that is refused, lose their MCPServer and their
// network policy. A Server that stays an image Server keeps both, also one that is marked for the front door without the
// acknowledgement (its pods keep running).
func TestServerThatIsNoLongerAnImageServerLosesItsPolicyAndMCPServer(t *testing.T) {
	needEnv(t)
	ns := "ambit-netpol-prune"
	namespace(t, ns)
	ctx := t.Context()
	for _, name := range []string{"keep", "moved", "bound"} {
		if err := envClient.Create(ctx, imageServer(ns, name)); err != nil {
			t.Fatal(err)
		}
	}
	fd := imageServer(ns, "fd")
	fd.Spec.FrontDoor = &v1.ServerFrontDoor{Enabled: true} // not acknowledged: refused for the front door, still running
	for _, o := range []client.Object{fd, boundConn(ns)} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	reconcileOnce := func() {
		t.Helper()
		if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
	}
	reconcileOnce()
	for _, name := range []string{"keep", "moved", "bound", "fd"} {
		if err := netpolOf(ctx, ns, name); err != nil {
			t.Fatalf("the policy of %s before the change: %v", name, err)
		}
		if err := mcpServerOf(ctx, ns, name); err != nil {
			t.Fatalf("the MCPServer of %s before the change: %v", name, err)
		}
	}

	update := func(name string, f func(*v1.Server)) {
		t.Helper()
		var s v1.Server
		if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &s); err != nil {
			t.Fatal(err)
		}
		f(&s)
		if err := envClient.Update(ctx, &s); err != nil {
			t.Fatal(err)
		}
	}
	// "moved" becomes a remote Server; "bound" is bound to a Connection for another address, so it is refused.
	update("moved", func(s *v1.Server) {
		s.Spec.Image, s.Spec.Transport, s.Spec.MCPPort = "", "", 0
		s.Spec.URL = "https://crm.example.com/mcp"
	})
	update("bound", func(s *v1.Server) { s.Spec.Connection = "gh" })
	reconcileOnce()
	reconcileOnce() // a second pass changes nothing that stays

	for _, name := range []string{"moved", "bound"} {
		if err := netpolOf(ctx, ns, name); !apierrors.IsNotFound(err) {
			t.Errorf("the policy of %s is still there: %v", name, err)
		}
		if err := mcpServerOf(ctx, ns, name); !apierrors.IsNotFound(err) {
			t.Errorf("the MCPServer of %s is still there: %v", name, err)
		}
	}
	for _, name := range []string{"keep", "fd"} {
		if err := netpolOf(ctx, ns, name); err != nil {
			t.Errorf("the policy of %s was removed: %v", name, err)
		}
		if err := mcpServerOf(ctx, ns, name); err != nil {
			t.Errorf("the MCPServer of %s was removed: %v", name, err)
		}
	}

	// A policy of that name that Ambit did not make is never removed.
	foreign := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: NetworkPolicyPrefix + "remote", Namespace: ns},
		Spec: networkingv1.NetworkPolicySpec{PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"x": "y"}}}}
	if err := envClient.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	if err := envClient.Create(ctx, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "remote", Namespace: ns}, Spec: v1.ServerSpec{URL: "https://remote.example.com/mcp"}}); err != nil {
		t.Fatal(err)
	}
	reconcileOnce()
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(foreign), foreign); err != nil {
		t.Errorf("a policy that Ambit did not make was removed: %v", err)
	}
}
