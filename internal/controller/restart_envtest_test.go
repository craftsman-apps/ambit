package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var errVersion = fmt.Errorf("connect: %w", ErrVersionRefused)

// failingPatch fails the first write of the MCPServer that carries the restart value.
type failingPatch struct {
	client.Client
	failed atomic.Bool
}

func (f *failingPatch) Patch(ctx context.Context, o client.Object, p client.Patch, opts ...client.PatchOption) error {
	if u, ok := o.(*unstructured.Unstructured); ok && u.GetKind() == "MCPServer" && readRestartEnv(u) != "" && !f.failed.Swap(true) {
		return errors.New("the API server is busy")
	}
	return f.Client.Patch(ctx, o, p, opts...)
}

type restartWorld struct {
	t       *testing.T
	ns      string
	now     time.Time
	mu      sync.Mutex
	answers error
}

func newRestartWorld(t *testing.T, env ...v1.ServerEnv) *restartWorld {
	needEnv(t)
	w := &restartWorld{t: t, ns: fmt.Sprintf("ambit-restart-%d", time.Now().UnixNano()), now: time.Now(), answers: errVersion}
	namespace(t, w.ns)
	if err := envClient.Create(t.Context(), &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: w.ns}, Spec: v1.ServerSpec{Image: digestImage, Env: env}}); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *restartWorld) controller(c client.Client) *Reconciler {
	return &Reconciler{Client: c, Live: envClient, Namespace: w.ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return w.now },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.answers != nil {
				return nil, w.answers
			}
			return []v1.Tool{{Name: "now", Fingerprint: "f1"}}, nil
		}}
}

func (w *restartWorld) pass(r *Reconciler) {
	w.t.Helper()
	if _, err := r.Reconcile(w.t.Context(), reconcile.Request{}); err != nil {
		w.t.Log(err)
	}
}

// start runs the passes that create the MCPServer and, once it runs, ask the server.
func (w *restartWorld) start(r *Reconciler) {
	w.pass(r)
	setMCPServerReady(w.t, w.ns, "time", true)
	w.pass(r)
}

func (w *restartWorld) env() (string, int64) {
	w.t.Helper()
	var u unstructured.Unstructured
	u.SetGroupVersionKind(MCPServerGVK)
	if err := envClient.Get(w.t.Context(), client.ObjectKey{Namespace: w.ns, Name: "time"}, &u); err != nil {
		w.t.Fatal(err)
	}
	return readRestartEnv(&u), u.GetGeneration()
}

func (w *restartWorld) server() (*v1.Server, *metav1.Condition) {
	w.t.Helper()
	var s v1.Server
	if err := envClient.Get(w.t.Context(), client.ObjectKey{Namespace: w.ns, Name: "time"}, &s); err != nil {
		w.t.Fatal(err)
	}
	return &s, meta.FindStatusCondition(s.Status.Conditions, "Ready")
}

func (w *restartWorld) ready(status metav1.ConditionStatus, reason string) *metav1.Condition {
	w.t.Helper()
	_, c := w.server()
	if c == nil || c.Status != status || c.Reason != reason {
		w.t.Fatalf("Ready %+v, want %s %s", c, status, reason)
	}
	return c
}

func (w *restartWorld) later(r *Reconciler, d time.Duration) {
	w.now = w.now.Add(d)
	w.pass(r)
}

func TestLockedServerIsRestartedOnce(t *testing.T) {
	w := newRestartWorld(t)
	r := w.controller(envClient)
	w.start(r)
	if c := w.ready(metav1.ConditionFalse, "Restarting"); c.Message != restartingMessage {
		t.Fatal(c.Message)
	}
	v, generation := w.env()
	if v != "1" {
		t.Fatalf("restart value %q", v)
	}
	same := func(what string) {
		t.Helper()
		if v2, g := w.env(); v2 != v || g != generation {
			t.Fatalf("%s: a second restart: value %q, generation %d", what, v2, g)
		}
	}
	w.later(r, time.Second)
	same("while the pod is replaced")
	w.later(r, restartGrace)
	if c := w.ready(metav1.ConditionFalse, "NewestVersionOnly"); c.Message != newestVersionOnlyMessage+" If the server does speak 2025-11-25, restart its pod: kubectl -n "+w.ns+" delete pod -l app=time,toolhive=true" {
		t.Fatal(c.Message)
	}
	same("still refused")
	restarted := w.controller(envClient) // the controller starts again
	w.pass(restarted)
	w.later(restarted, time.Minute)
	w.ready(metav1.ConditionFalse, "NewestVersionOnly")
	same("after a restart of the controller")

	w.answers = nil
	w.later(restarted, admissionRetryMax)
	w.pass(restarted)
	w.ready(metav1.ConditionTrue, "Running")
	same("answering")

	// Another change of the Server leaves the value: no restart for nothing.
	s, _ := w.server()
	s.Spec.DisplayName = "Time"
	if err := envClient.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	w.pass(restarted)
	same("a new display name")

	// A new lock in a later generation restarts once more, and the tools stay.
	w.answers = errVersion
	w.later(restarted, toolsRefresh)
	w.pass(restarted)
	if v2, _ := w.env(); v2 != "2" {
		t.Fatalf("value %q after a new lock", v2)
	}
	w.ready(metav1.ConditionFalse, "Restarting")
	if s, _ := w.server(); len(s.Status.Tools) != 1 || len(s.Status.ApprovedTools) != 1 {
		t.Fatalf("tools %v, approvals %v", s.Status.Tools, s.Status.ApprovedTools)
	}
}

func TestRestartOnceWithTwoControllersAndAFailedWrite(t *testing.T) {
	w := newRestartWorld(t)
	failing := &failingPatch{Client: envClient}
	a, b := w.controller(failing), w.controller(envClient)
	w.pass(a)
	setMCPServerReady(t, w.ns, "time", true)
	w.pass(a) // the write of the value fails
	if !failing.failed.Load() {
		t.Fatal("no write failed")
	}
	var wg sync.WaitGroup
	for _, r := range []*Reconciler{a, b} {
		wg.Go(func() { w.pass(r) })
	}
	wg.Wait()
	w.pass(a)
	v, generation := w.env()
	if v != "1" {
		t.Fatalf("restart value %q", v)
	}
	for range 3 {
		w.later(a, time.Minute)
		w.pass(b)
	}
	if v2, g := w.env(); v2 != v || g != generation {
		t.Fatalf("a second restart: value %q, generation %d", v2, g)
	}
}

func TestOwnersRestartEnvIsNotChanged(t *testing.T) {
	w := newRestartWorld(t, v1.ServerEnv{Name: restartEnv, Value: "mine"})
	r := w.controller(envClient)
	w.start(r)
	c := w.ready(metav1.ConditionFalse, "NewestVersionOnly")
	if want := "kubectl -n " + w.ns + " delete pod -l app=time,toolhive=true"; !strings.Contains(c.Message, want) {
		t.Fatal(c.Message)
	}
	if v, _ := w.env(); v != "mine" {
		t.Fatalf("value %q", v)
	}
}

// After the restart, no answer is not a refusal: only a refusal read after it says the server accepts nothing older.
func TestNoAnswerAfterTheRestartIsNotNewestOnly(t *testing.T) {
	w := newRestartWorld(t)
	r := w.controller(envClient)
	w.start(r)
	w.ready(metav1.ConditionFalse, "Restarting")
	w.answers = errors.New("context deadline exceeded")
	for range 3 {
		w.later(r, restartGrace)
		if _, c := w.server(); c.Reason == "NewestVersionOnly" || c.Reason == "Restarting" {
			t.Fatalf("Ready %+v", c)
		}
	}
}

// A server with a connection is read through the console: the refusal arrives as its own answer.
func TestConsoleReaderReportsTheRefusedVersion(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("ambit-restart-conn-%d", time.Now().UnixNano())
	namespace(t, ns)
	console := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(VersionRefusedHeader, "true")
		if strings.HasSuffix(r.URL.Path, "/chosen") {
			w.Header().Set("X-Ambit-Reader-Chosen", "true")
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer console.Close()
	read := ConsoleTools{URL: console.URL}
	for _, name := range []string{"chosen", "plain"} {
		if _, err := read.List(t.Context(), v1.Server{ObjectMeta: metav1.ObjectMeta{Name: name}}); !errors.Is(err, ErrVersionRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	conn := boundConn(ns)
	s := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "chosen", Namespace: ns}, Spec: v1.ServerSpec{URL: conn.Spec.ServerURL, Transport: "streamable-http", Connection: conn.Name}}
	for _, o := range []client.Object{conn, s} {
		if err := envClient.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, ListTools: read.List}
	if _, err := r.Reconcile(t.Context(), reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if err := envClient.Get(t.Context(), client.ObjectKeyFromObject(s), s); err != nil {
		t.Fatal(err)
	}
	if c := meta.FindStatusCondition(s.Status.Conditions, "Ready"); c == nil || c.Reason != "NewestVersionOnly" || c.Message != newestVersionOnlyMessage {
		t.Fatalf("Ready %+v", c)
	}
}

// restartPolicy plays a policy of the cluster on the generated MCPServer: it refuses the restart variable, or drops it.
type restartPolicy struct {
	client.Client
	refuse bool
}

func (p restartPolicy) Patch(ctx context.Context, o client.Object, pa client.Patch, opts ...client.PatchOption) error {
	if u, ok := o.(*unstructured.Unstructured); ok && u.GetKind() == "MCPServer" && readRestartEnv(u) != "" {
		if p.refuse {
			return errors.New("denied by a policy")
		}
		unstructured.RemoveNestedField(u.Object, "spec", "env")
	}
	return p.Client.Patch(ctx, o, pa, opts...)
}

// refusesLater is a server that answered before and now refuses the version once it is read again.
func (w *restartWorld) refusesLater(r *Reconciler) {
	w.t.Helper()
	w.answers = nil
	w.start(r)
	w.ready(metav1.ConditionTrue, "Running")
	w.answers = errVersion
	w.later(r, toolsRefresh+time.Second)
}

// A policy that refuses the variable must not leave the Server (and every change of the rules) stopped for good.
func TestRestartThatAPolicyRefusesIsGivenUp(t *testing.T) {
	w := newRestartWorld(t)
	r := w.controller(restartPolicy{envClient, true})
	w.refusesLater(r)
	w.pass(r)
	w.ready(metav1.ConditionFalse, "ApplyFailed")
	w.later(r, restartGrace)
	w.ready(metav1.ConditionFalse, "NewestVersionOnly")
	w.answers = nil
	w.later(r, toolsRetry)
	w.ready(metav1.ConditionTrue, "Running")
}

func TestRestartVariableThatIsDroppedMakesNoFastLoop(t *testing.T) {
	w := newRestartWorld(t)
	r := w.controller(restartPolicy{envClient, false})
	w.refusesLater(r)
	w.pass(r)
	if res, err := r.Reconcile(t.Context(), reconcile.Request{}); err != nil || res.RequeueAfter < time.Second {
		t.Fatalf("the next pass is due in %v, err %v", res.RequeueAfter, err)
	}
}

// Restarting stands for a pod that is being replaced, not for a Server that Ambit refuses to run.
func TestRestartingDoesNotHideARefusedServer(t *testing.T) {
	w := newRestartWorld(t)
	r := w.controller(envClient)
	r.OwnSecrets = []string{"ambit-own"}
	w.refusesLater(r)
	w.ready(metav1.ConditionFalse, "Restarting")
	s, _ := w.server()
	s.Spec.Env = []v1.ServerEnv{{Name: "TOKEN", SecretKeyRef: &v1.SecretKeyRef{Name: "ambit-own", Key: "k"}}}
	if err := envClient.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	w.pass(r)
	w.ready(metav1.ConditionFalse, "SecretRefused")
}

func TestHTTPImageServerIsNotRestarted(t *testing.T) {
	w := newRestartWorld(t)
	s, _ := w.server()
	s.Spec.Transport = "streamable-http"
	if err := envClient.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	w.start(w.controller(envClient))
	w.ready(metav1.ConditionFalse, "NewestVersionOnly")
	if v, _ := w.env(); v != "" {
		t.Fatalf("restart value %q", v)
	}
}

// Audit-only mode still restarts a locked server: the variable is on the MCPServer object the pass writes.
func TestAuditOnlyModeGetsTheRestartVariable(t *testing.T) {
	w := newRestartWorld(t)
	r := w.controller(envClient)
	r.AccessMode = "audit"
	w.start(r)
	if v, _ := w.env(); v != "1" {
		t.Fatalf("restart value %q in audit-only mode", v)
	}
	w.ready(metav1.ConditionFalse, "Restarting")
}
