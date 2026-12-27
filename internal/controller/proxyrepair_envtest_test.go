package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// repairWorld is one stdio image Server "time" with its server pod (time-0) and its ToolHive proxy pod.
type repairWorld struct {
	t      *testing.T
	ns     string
	events *record.FakeRecorder
	mu     sync.Mutex
	now    time.Time
	fail   error
	reads  int
	pods   int    // makes pod and container names unique
	during func() // runs once inside the next tool read
}

func newRepairWorld(t *testing.T, spec v1.ServerSpec) *repairWorld {
	needEnv(t)
	w := &repairWorld{t: t, ns: fmt.Sprintf("ambit-repair-%d", time.Now().UnixNano()), now: time.Now().Truncate(time.Second),
		events: record.NewFakeRecorder(100)}
	namespace(t, w.ns)
	if err := envClient.Create(t.Context(), &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: w.ns}, Spec: spec}); err != nil {
		t.Fatal(err)
	}
	return w
}

func stdioSpec() v1.ServerSpec { return v1.ServerSpec{Image: digestImage, Transport: "stdio"} }

func (w *repairWorld) controller() *Reconciler {
	return &Reconciler{Client: envClient, Live: envClient, Namespace: w.ns, Route: RouteRef{Name: "ambit-llm"}, Events: w.events,
		Now: func() time.Time { w.mu.Lock(); defer w.mu.Unlock(); return w.now },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			w.mu.Lock()
			during := w.during
			w.during = nil
			w.mu.Unlock()
			if during != nil {
				during()
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			w.reads++
			if w.fail != nil {
				return nil, w.fail
			}
			return []v1.Tool{{Name: "now", Fingerprint: "f1"}}, nil
		}}
}

func (w *repairWorld) readCount() int { w.mu.Lock(); defer w.mu.Unlock(); return w.reads }

// stale is the fault: the proxy answers, and the new server process refuses every request. The text does not matter.
func (w *repairWorld) stale() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.fail = errors.New("tools/list: some text of some SDK")
}

func (w *repairWorld) healed() { w.mu.Lock(); defer w.mu.Unlock(); w.fail = nil }

func (w *repairWorld) pass(r *Reconciler) reconcile.Result {
	w.t.Helper()
	res, err := r.Reconcile(w.t.Context(), reconcile.Request{})
	if err != nil {
		w.t.Fatal(err)
	}
	return res
}

func (w *repairWorld) later(r *Reconciler, d time.Duration) reconcile.Result {
	w.t.Helper()
	w.mu.Lock()
	w.now = w.now.Add(d)
	w.mu.Unlock()
	return w.pass(r)
}

// pod creates a pod of the server ("time-0") or of its proxy, with one running container.
func (w *repairWorld) pod(name string, ready bool) {
	w.t.Helper()
	w.podOf("time", name, ready)
}

func (w *repairWorld) podOf(server, name string, ready bool) {
	w.t.Helper()
	w.pods++
	labels := map[string]string{"app": server, "toolhive": "true"}
	if name != server+"-0" {
		labels = map[string]string{"app": "mcpserver", "app.kubernetes.io/name": "mcpserver", "app.kubernetes.io/instance": server, "toolhive": "true", "toolhive-name": server}
	}
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: w.ns, Labels: labels},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "mcp", Image: "example.com/x", Env: []corev1.EnvVar{{Name: "TOKEN", Value: "secret-value"}}}}}}
	if err := envClient.Create(w.t.Context(), p); err != nil {
		w.t.Fatal(err)
	}
	w.status(name, ready, fmt.Sprintf("containerd://%d", w.pods))
}

func (w *repairWorld) status(name string, ready bool, containerID string) {
	w.t.Helper()
	var p corev1.Pod
	if err := envClient.Get(w.t.Context(), client.ObjectKey{Namespace: w.ns, Name: name}, &p); err != nil {
		w.t.Fatal(err)
	}
	c := corev1.ConditionFalse
	if ready {
		c = corev1.ConditionTrue
	}
	p.Status = corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: c}},
		ContainerStatuses: []corev1.ContainerStatus{{Name: "mcp", ContainerID: containerID, Ready: ready,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.Now()}}}}}
	if err := envClient.Status().Update(w.t.Context(), &p); err != nil {
		w.t.Fatal(err)
	}
}

// finish: the pod stays listed, evicted or ended for good.
func (w *repairWorld) finish(name string, phase corev1.PodPhase) {
	w.t.Helper()
	var p corev1.Pod
	if err := envClient.Get(w.t.Context(), client.ObjectKey{Namespace: w.ns, Name: name}, &p); err != nil {
		w.t.Fatal(err)
	}
	p.Status.Phase = phase
	if err := envClient.Status().Update(w.t.Context(), &p); err != nil {
		w.t.Fatal(err)
	}
}

func (w *repairWorld) delete(name string) {
	w.t.Helper()
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: w.ns}}
	if err := envClient.Delete(w.t.Context(), p, client.GracePeriodSeconds(0)); err != nil {
		w.t.Fatal(err)
	}
}

// replaceServer: the server pod is deleted and a new one with the same name starts (a new UID).
func (w *repairWorld) replaceServer() {
	w.t.Helper()
	w.delete("time-0")
	w.pod("time-0", true)
}

// endContainer: only the container ends and starts again in the same pod.
func (w *repairWorld) endContainer(pod string) {
	w.t.Helper()
	w.pods++
	w.status(pod, true, fmt.Sprintf("containerd://%d", w.pods))
}

func (w *repairWorld) proxyName() string {
	w.t.Helper()
	var l corev1.PodList
	if err := envClient.List(w.t.Context(), &l, client.InNamespace(w.ns), client.MatchingLabels{"app.kubernetes.io/instance": "time"}); err != nil {
		w.t.Fatal(err)
	}
	if len(l.Items) != 1 {
		w.t.Fatalf("%d proxy pods", len(l.Items))
	}
	return l.Items[0].Name
}

func (w *repairWorld) replaceProxy() {
	w.t.Helper()
	w.delete(w.proxyName())
	w.pod(fmt.Sprintf("time-proxy-%d", w.pods+1), true)
}

// start is a server that runs and was read: the MCPServer exists, ToolHive says Ready, both pods run.
func (w *repairWorld) start(r *Reconciler) {
	w.t.Helper()
	w.pass(r)
	setMCPServerReady(w.t, w.ns, "time", true)
	w.pod("time-0", true)
	w.pod("time-proxy-1", true)
	w.pass(r)
}

// fault drives the fault to the restart of the proxy: two failed reads, some seconds apart.
func (w *repairWorld) fault(r *Reconciler) {
	w.t.Helper()
	w.replaceServer()
	w.stale()
	w.pass(r)
	w.later(r, repairRetry)
}

func (w *repairWorld) mcpServer() *unstructured.Unstructured {
	w.t.Helper()
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(MCPServerGVK)
	if err := envClient.Get(w.t.Context(), client.ObjectKey{Namespace: w.ns, Name: "time"}, u); err != nil {
		w.t.Fatal(err)
	}
	return u
}

// restartedAt is what Ambit asked ToolHive for.
func (w *repairWorld) restartedAt() string {
	w.t.Helper()
	return w.mcpServer().GetAnnotations()[toolhiveRestartedAt]
}

func (w *repairWorld) server() *v1.Server {
	w.t.Helper()
	var s v1.Server
	if err := envClient.Get(w.t.Context(), client.ObjectKey{Namespace: w.ns, Name: "time"}, &s); err != nil {
		w.t.Fatal(err)
	}
	return &s
}

func (w *repairWorld) ready(status metav1.ConditionStatus, reason string) *metav1.Condition {
	w.t.Helper()
	c := meta.FindStatusCondition(w.server().Status.Conditions, "Ready")
	if c == nil || c.Status != status || c.Reason != reason {
		w.t.Fatalf("Ready %+v, want %s %s", c, status, reason)
	}
	return c
}

func (w *repairWorld) took(eventReason string) bool {
	found := false
	for {
		select {
		case e := <-w.events.Events:
			found = found || strings.Contains(e, " "+eventReason+" ")
		default:
			return found
		}
	}
}

func TestProxyRepairAfterThePodOrTheContainerIsReplaced(t *testing.T) {
	for name, change := range map[string]func(*repairWorld){
		"pod":       func(w *repairWorld) { w.replaceServer() },
		"container": func(w *repairWorld) { w.endContainer("time-0") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newRepairWorld(t, stdioSpec())
			r := w.controller()
			w.start(r)
			w.ready(metav1.ConditionTrue, "Running")
			if v := w.restartedAt(); v != "" || meta.FindStatusCondition(w.server().Status.Conditions, "ProxyRestarted") != nil {
				t.Fatalf("a first start restarted the proxy: %q", v)
			}

			change(w)
			w.stale()
			before := w.readCount()
			res := w.pass(r) // at once, not after the 10 minutes of the refresh
			if w.readCount() != before+1 || w.restartedAt() != "" {
				t.Fatalf("after the change: %d reads, restarted %q", w.readCount()-before, w.restartedAt())
			}
			if res.RequeueAfter <= 0 || res.RequeueAfter > repairRetry {
				t.Fatalf("the second read is due in %v", res.RequeueAfter)
			}
			res = w.later(r, repairRetry/2)
			if w.readCount() != before+1 {
				t.Fatal("read again too early")
			}
			if res.RequeueAfter <= 0 || res.RequeueAfter > repairRetry/2 {
				t.Fatalf("after a pass in between, the next one is due in %v", res.RequeueAfter)
			}
			w.later(r, repairRetry/2)
			want := w.now.UTC().Format(time.RFC3339)
			if v := w.restartedAt(); v != want || w.readCount() != before+2 {
				t.Fatalf("after two failed reads: restarted %q, want %q, %d reads", v, want, w.readCount()-before)
			}
			c := meta.FindStatusCondition(w.server().Status.Conditions, "ProxyRestarted")
			if c == nil || c.Status != metav1.ConditionTrue || !strings.Contains(c.Message, want) {
				t.Fatalf("ProxyRestarted %+v", c)
			}
			if !w.took("ProxyRestarted") {
				t.Fatal("no event")
			}
			w.ready(metav1.ConditionTrue, "Running")

			// The same identity is restarted once only, however long it stays broken.
			for range 3 {
				w.later(r, time.Hour)
			}
			if v := w.restartedAt(); v != want {
				t.Fatalf("a second restart for one identity: %q", v)
			}

			// The new proxy pod is read at once, and a good read is the end.
			w.replaceProxy()
			w.healed()
			before = w.readCount()
			w.pass(r)
			if w.readCount() != before+1 {
				t.Fatal("the new proxy was not read at once")
			}
			if tr := meta.FindStatusCondition(w.server().Status.Conditions, "ToolsRead"); tr != nil {
				t.Fatalf("ToolsRead %+v", tr)
			}
			before = w.readCount()
			w.pass(r)
			if w.readCount() != before {
				t.Fatal("an idle pass read again")
			}
		})
	}
}

// Seen on a cluster with a forced pod deletion: the new pod is Ready while the old process still answers through the
// proxy. A read that works so early says nothing about the new process, so the server is read once more.
func TestProxyRepairDoesNotTrustAnEarlyGoodRead(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	w.replaceServer()
	before := w.readCount()
	res := w.pass(r) // the old process answers
	if w.readCount() != before+1 || res.RequeueAfter <= 0 || res.RequeueAfter > repairConfirm {
		t.Fatalf("%d reads, next pass in %v", w.readCount()-before, res.RequeueAfter)
	}
	w.stale() // the proxy has attached to the new process now
	// A pass for another reason keeps the time of the next read: it replaces the wait of the pass before.
	res = w.later(r, repairConfirm/2)
	if w.readCount() != before+1 {
		t.Fatal("read again too early")
	}
	if res.RequeueAfter <= 0 || res.RequeueAfter > repairConfirm/2 {
		t.Fatalf("after a pass in between, the next one is due in %v", res.RequeueAfter)
	}
	w.later(r, repairConfirm/2)
	w.later(r, repairRetry)
	if w.restartedAt() == "" {
		t.Fatalf("not repaired after %d reads", w.readCount()-before)
	}
}

// A read that works after the change (a ToolHive that repairs itself, or a server that does not insist): nothing to do.
func TestProxyRepairNotNeededWhenTheReadWorks(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	before := w.readCount()
	w.replaceServer()
	w.pass(r)
	if w.readCount() != before+1 {
		t.Fatalf("%d reads", w.readCount()-before)
	}
	w.later(r, time.Hour)
	if v := w.restartedAt(); v != "" {
		t.Fatalf("restarted %q", v)
	}
	// The stored identity is now the new one: the next change is a fault of its own.
	w.fault(r)
	if w.restartedAt() == "" {
		t.Fatal("no restart for the next change")
	}
}

// One failed read followed by a good one (the proxy had not attached yet) restarts nothing.
func TestProxyRepairOneFailedReadIsNotEnough(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	w.replaceServer()
	w.stale()
	w.pass(r)
	w.healed()
	w.later(r, repairRetry)
	w.later(r, time.Hour)
	if v := w.restartedAt(); v != "" {
		t.Fatalf("restarted %q", v)
	}
}

func TestProxyRepairWaitsTenMinutesBetweenRestarts(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	w.fault(r)
	first := w.restartedAt()
	w.replaceProxy()
	w.healed()
	w.pass(r)

	w.later(r, time.Minute)
	w.fault(r)
	if v := w.restartedAt(); v != first {
		t.Fatalf("a second restart after one minute: %q", v)
	}
	w.later(r, repairCooldown-2*time.Minute)
	if v := w.restartedAt(); v != first {
		t.Fatalf("a second restart before ten minutes: %q", v)
	}
	w.later(r, 2*time.Minute+time.Second)
	if v := w.restartedAt(); v == first {
		t.Fatal("no restart after ten minutes")
	}
}

func TestProxyRepairStopsAfterThreeRestarts(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	seen := map[string]bool{}
	w.fault(r)
	seen[w.restartedAt()] = true
	for range 2 { // the server ends again and again
		w.replaceProxy()
		w.pass(r)
		w.later(r, repairCooldown+time.Second)
		w.fault(r)
		seen[w.restartedAt()] = true
	}
	if len(seen) != 3 {
		t.Fatalf("restarts %v", seen)
	}
	third := w.restartedAt()
	w.replaceProxy()
	w.pass(r)
	w.ready(metav1.ConditionTrue, "Running") // the third restart gets its time
	w.took("")
	w.later(r, repairSettle)
	c := w.ready(metav1.ConditionFalse, "ProxyRestartsStopped")
	command := "kubectl -n " + w.ns + " rollout restart deployment/time"
	if !strings.Contains(c.Message, command) {
		t.Fatal(c.Message)
	}
	if !w.took("ProxyRestartsStopped") {
		t.Fatal("no event at the limit")
	}
	w.later(r, repairCooldown+time.Second)
	w.fault(r)
	w.later(r, repairCooldown+time.Second)
	if v := w.restartedAt(); v != third {
		t.Fatalf("a fourth restart: %q", v)
	}
	w.ready(metav1.ConditionFalse, "ProxyRestartsStopped")
	if w.took("ProxyRestartsStopped") {
		t.Fatal("the event is repeated on every pass")
	}

	// A good read clears the count: Ready again, and the next fault is repaired.
	w.healed()
	w.later(r, toolsRetry)
	w.ready(metav1.ConditionTrue, "Running")
	w.later(r, repairCooldown+time.Second)
	w.fault(r)
	if v := w.restartedAt(); v == third {
		t.Fatal("no restart after a good read cleared the count")
	}
}

func TestProxyRepairSurvivesAControllerRestart(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	w.replaceServer() // the controller is down while the pod is replaced
	w.stale()
	r = w.controller()
	w.pass(r)
	w.later(r, repairRetry)
	first := w.restartedAt()
	if first == "" {
		t.Fatal("no restart after the controller started again")
	}
	r = w.controller() // between the restart and the new proxy pod
	w.later(r, time.Hour)
	w.later(r, repairRetry)
	if v := w.restartedAt(); v != first {
		t.Fatalf("a second restart after a controller restart: %q", v)
	}
	w.replaceProxy()
	r = w.controller()
	w.pass(r)
	w.later(r, repairCooldown+time.Second)
	w.fault(r)
	if v := w.restartedAt(); v == first {
		t.Fatal("the new proxy was not taken over after a controller restart")
	}
}

// Leader election lets one controller write; the write is also checked against the version that was read.
func TestProxyRepairWithTwoControllersRestartsOnce(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	a, b := w.controller(), w.controller()
	w.start(a)
	w.replaceServer()
	w.stale()
	w.pass(a)
	w.pass(b)
	w.mu.Lock()
	w.now = w.now.Add(repairRetry)
	w.mu.Unlock()
	var wg sync.WaitGroup
	for _, r := range []*Reconciler{a, b} {
		wg.Go(func() { _, _ = r.Reconcile(t.Context(), reconcile.Request{}) }) // one of them may lose a write
	}
	wg.Wait()
	w.pass(a)
	w.pass(b)
	if n := readRepair(w.mcpServer()).Restarts; n != 1 {
		t.Fatalf("%d restarts", n)
	}
}

func TestProxyRepairDoesNotRestart(t *testing.T) {
	ctx := context.Background()
	finalizer := func(t *testing.T, o client.Object) {
		t.Helper()
		o.SetFinalizers([]string{"example.com/hold"})
		if err := envClient.Update(ctx, o); err != nil {
			t.Fatal(err)
		}
		if err := envClient.Delete(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	for name, change := range map[string]func(*repairWorld, *Reconciler){
		"a proxy pod that was replaced too":    func(w *repairWorld, _ *Reconciler) { w.replaceServer(); w.replaceProxy() },
		"a proxy container that started again": func(w *repairWorld, _ *Reconciler) { w.replaceServer(); w.endContainer(w.proxyName()) },
		"a server scaled to 0":                 func(w *repairWorld, _ *Reconciler) { w.delete("time-0") },
		"a server pod that is not ready":       func(w *repairWorld, _ *Reconciler) { w.delete("time-0"); w.pod("time-0", false) },
		"a server pod that has failed":         func(w *repairWorld, _ *Reconciler) { w.replaceServer(); w.finish("time-0", corev1.PodFailed) },
		"a server pod that has succeeded":      func(w *repairWorld, _ *Reconciler) { w.replaceServer(); w.finish("time-0", corev1.PodSucceeded) },
		"a proxy that is not ready": func(w *repairWorld, _ *Reconciler) {
			w.replaceServer()
			w.status(w.proxyName(), false, "containerd://2")
		},
		"a proxy rollout with two pods":      func(w *repairWorld, _ *Reconciler) { w.replaceServer(); w.pod("time-proxy-9", true) },
		"a Server that is being deleted":     func(w *repairWorld, _ *Reconciler) { w.replaceServer(); finalizer(w.t, w.server()) },
		"an MCPServer that is being deleted": func(w *repairWorld, _ *Reconciler) { w.replaceServer(); finalizer(w.t, w.mcpServer()) },
		"a change that ToolHive has not yet seen": func(w *repairWorld, _ *Reconciler) {
			w.replaceServer()
			u := w.mcpServer()
			if err := unstructured.SetNestedField(u.Object, u.GetGeneration()+1, "status", "observedGeneration"); err != nil {
				w.t.Fatal(err)
			}
			if err := envClient.Status().Update(ctx, u); err != nil {
				w.t.Fatal(err)
			}
		},
		"a restart for the MCP version that runs": func(w *repairWorld, r *Reconciler) {
			w.replaceServer()
			r.restarts.until = map[types.UID]time.Time{w.server().UID: w.now.Add(24 * time.Hour)}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRepairWorld(t, stdioSpec())
			r := w.controller()
			w.start(r)
			change(w, r)
			w.stale()
			w.pass(r)
			w.later(r, repairRetry)
			w.later(r, time.Hour)
			w.later(r, repairRetry)
			u := &unstructured.Unstructured{}
			u.SetGroupVersionKind(MCPServerGVK)
			if err := envClient.Get(t.Context(), client.ObjectKey{Namespace: w.ns, Name: "time"}, u); client.IgnoreNotFound(err) != nil {
				t.Fatal(err)
			}
			if v := u.GetAnnotations()[toolhiveRestartedAt]; v != "" {
				t.Fatalf("restarted %q", v)
			}
		})
	}
}

// The pass reads the MCPServer before it applies it, and a tool read takes up to 15 s: what changed in between is
// looked at again before the restart.
func TestProxyRepairLooksAgainBeforeTheRestart(t *testing.T) {
	update := func(w *repairWorld, change func(*v1.Server)) {
		s := w.server()
		change(s)
		if err := envClient.Update(w.t.Context(), s); err != nil {
			w.t.Fatal(err)
		}
	}
	for name, change := range map[string]struct {
		before, during func(*repairWorld)
	}{
		"a Server change applied by this pass": {before: func(w *repairWorld) {
			update(w, func(s *v1.Server) { s.Spec.Env = []v1.ServerEnv{{Name: "MODE", Value: "x"}} })
		}},
		"a proxy replaced during the read":     {during: func(w *repairWorld) { w.replaceProxy() }},
		"a server scaled to 0 during the read": {during: func(w *repairWorld) { w.delete("time-0") }},
		"a Server made again under the same name during the read": {during: func(w *repairWorld) {
			if err := envClient.Delete(w.t.Context(), w.server()); err != nil {
				w.t.Fatal(err)
			}
			if err := envClient.Create(w.t.Context(), &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: w.ns}, Spec: stdioSpec()}); err != nil {
				w.t.Fatal(err)
			}
		}},
		"a Server deleted during the read": {during: func(w *repairWorld) {
			update(w, func(s *v1.Server) { s.Finalizers = []string{"example.com/hold"} })
			if err := envClient.Delete(w.t.Context(), w.server()); err != nil {
				w.t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRepairWorld(t, stdioSpec())
			r := w.controller()
			w.start(r)
			w.replaceServer()
			w.stale()
			w.pass(r)
			if change.before != nil {
				change.before(w)
			}
			if change.during != nil {
				w.during = func() { change.during(w) }
			}
			reads := w.readCount()
			w.now = w.now.Add(repairRetry)
			_, _ = r.Reconcile(t.Context(), reconcile.Request{}) // the status of a Server that changed under the pass is not saved
			if w.readCount() == reads {
				t.Fatal("no second read")
			}
			if v := w.restartedAt(); v != "" {
				t.Fatalf("restarted %q", v)
			}
		})
	}
}

// stalePods is a cache that has not seen the latest pod events: it answers with the pods it was made with.
type stalePods struct {
	client.Client
	pods []corev1.Pod
}

func (c stalePods) Get(ctx context.Context, key client.ObjectKey, o client.Object, opts ...client.GetOption) error {
	p, ok := o.(*corev1.Pod)
	if !ok {
		return c.Client.Get(ctx, key, o, opts...)
	}
	for i := range c.pods {
		if c.pods[i].Name == key.Name {
			c.pods[i].DeepCopyInto(p)
			return nil
		}
	}
	return apierrors.NewNotFound(corev1.Resource("pods"), key.Name)
}

func (c stalePods) List(ctx context.Context, l client.ObjectList, opts ...client.ListOption) error {
	pods, ok := l.(*corev1.PodList)
	if !ok {
		return c.Client.List(ctx, l, opts...)
	}
	pods.Items = nil
	for i := range c.pods {
		if c.pods[i].Labels["app.kubernetes.io/instance"] != "" {
			pods.Items = append(pods.Items, *c.pods[i].DeepCopy())
		}
	}
	return nil
}

// The restart is decided on the pods as the API server has them, not on a cache that lags behind.
func TestProxyRepairDoesNotTrustALaggingCache(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	w.replaceServer()
	w.stale()
	w.pass(r)
	var seen corev1.PodList
	if err := envClient.List(t.Context(), &seen, client.InNamespace(w.ns)); err != nil {
		t.Fatal(err)
	}
	r.Client = stalePods{envClient, seen.Items}
	w.replaceProxy()
	w.later(r, repairRetry)
	if v := w.restartedAt(); v != "" {
		t.Fatalf("restarted %q", v)
	}
}

// failingRepairWrite fails the next write of what is known of a proxy.
type failingRepairWrite struct {
	client.Client
	fail *atomic.Bool
}

func (f failingRepairWrite) Patch(ctx context.Context, o client.Object, p client.Patch, opts ...client.PatchOption) error {
	if u, ok := o.(*unstructured.Unstructured); ok && u.GetKind() == "MCPServer" && p.Type() == types.MergePatchType && f.fail.Swap(false) {
		return errors.New("the API server is busy")
	}
	return f.Client.Patch(ctx, o, p, opts...)
}

// A good read whose record was not written is made again: the count must not stay.
func TestProxyRepairKeepsAGoodReadWhenTheWriteFails(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	fail := &atomic.Bool{}
	r.Client = failingRepairWrite{envClient, fail}
	w.start(r)
	w.fault(r)
	w.replaceProxy()
	w.pass(r) // the new proxy is on record; its read failed
	w.healed()
	w.now = w.now.Add(toolsRetry)
	fail.Store(true)
	if _, err := r.Reconcile(t.Context(), reconcile.Request{}); err == nil || fail.Load() {
		t.Fatalf("no write failed: %v", err)
	}
	w.pass(r)
	if p := readRepair(w.mcpServer()); p.Restarts != 0 || p.Awaiting {
		t.Fatalf("the good read is lost: %+v", p)
	}
}

// The new proxy can get its initialize from a client, and the server can be replaced again, before Ambit sees either.
func TestProxyRepairAfterASecondReplacementBeforeTheNewProxyWasRead(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	w.fault(r)
	first := w.restartedAt()
	w.replaceProxy()
	w.replaceServer()
	w.pass(r)
	w.later(r, repairRetry)
	w.later(r, repairCooldown+time.Second)
	w.later(r, repairRetry)
	if v := w.restartedAt(); v == first {
		t.Fatal("the second replacement was never repaired")
	}
}

// ToolHive ignores a restart time that is not after the last one it processed (another clock, a restart by hand).
func TestProxyRepairRestartTimeIsNewerThanTheLastProcessed(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	u := w.mcpServer()
	last := w.now.Add(time.Hour).UTC()
	a := u.GetAnnotations()
	if a == nil {
		a = map[string]string{}
	}
	a["mcpserver.toolhive.stacklok.dev/last-processed-restart"] = last.Format(time.RFC3339)
	u.SetAnnotations(a)
	if err := envClient.Update(t.Context(), u, client.FieldOwner("toolhive-operator")); err != nil {
		t.Fatal(err)
	}
	w.fault(r)
	got, err := time.Parse(time.RFC3339, w.restartedAt())
	if err != nil || !got.After(last) {
		t.Fatalf("restarted %q, last processed %s", w.restartedAt(), last.Format(time.RFC3339))
	}
	// The ten minutes count from the controller's clock, not from that value.
	first := w.restartedAt()
	w.replaceProxy()
	w.healed()
	w.pass(r)
	w.later(r, repairCooldown+time.Second)
	w.fault(r)
	if w.restartedAt() == first {
		t.Fatal("no restart after ten minutes")
	}
}

// The stored time has whole seconds: ten minutes are never cut short by the fraction.
func TestProxyRepairCooldownIsNotCutShort(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	w.now = w.now.Add(950 * time.Millisecond)
	w.fault(r)
	first, at := w.restartedAt(), w.now
	w.replaceProxy()
	w.healed()
	w.pass(r)
	w.replaceServer()
	w.stale()
	w.pass(r)
	w.later(r, at.Add(repairCooldown-500*time.Millisecond).Sub(w.now))
	if v := w.restartedAt(); v != first {
		t.Fatalf("a second restart after %v", w.now.Sub(at))
	}
}

// HTTP and SSE servers have ToolHive's transparent proxy, which stores no initialize; a remote server has no proxy.
func TestProxyRepairOnlyForStdioImageServers(t *testing.T) {
	for name, spec := range map[string]v1.ServerSpec{
		"streamable-http": {Image: digestImage, Transport: "streamable-http"},
		"sse":             {Image: digestImage, Transport: "sse"},
		"remote":          {URL: "https://mcp.example.com/mcp", Transport: "streamable-http"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRepairWorld(t, spec)
			r := w.controller()
			w.pass(r)
			if spec.URL == "" {
				setMCPServerReady(t, w.ns, "time", true)
			}
			w.pod("time-0", true)
			w.pod("time-proxy-1", true)
			w.pass(r)
			before := w.readCount()
			w.replaceServer()
			w.stale()
			w.pass(r)
			if w.readCount() != before {
				t.Fatal("read at once")
			}
			w.later(r, time.Hour)
			w.later(r, repairRetry)
			if spec.URL == "" {
				if a := w.mcpServer().GetAnnotations(); a[toolhiveRestartedAt] != "" || a[repairAnnotation] != "" {
					t.Fatalf("annotations %v", a)
				}
			}
		})
	}
}

// Without a good read on record (a first start, or a server that was already broken before an upgrade) there is
// nothing to compare with.
func TestProxyRepairNeedsAGoodReadFirst(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.stale()
	w.start(r)
	w.later(r, time.Hour)
	w.replaceServer()
	w.later(r, repairRetry)
	w.later(r, time.Hour)
	if v := w.restartedAt(); v != "" {
		t.Fatalf("restarted %q", v)
	}
}

// ToolHive's operator writes annotations on the MCPServer; the controller's own apply must not remove them.
func TestProxyRepairAnnotationsSurviveTheApply(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	w.fault(r)
	restarted := w.restartedAt()
	u := w.mcpServer()
	a := u.GetAnnotations()
	a["mcpserver.toolhive.stacklok.dev/last-processed-restart"] = restarted
	u.SetAnnotations(a)
	if err := envClient.Update(t.Context(), u, client.FieldOwner("toolhive-operator")); err != nil {
		t.Fatal(err)
	}
	s := w.server()
	s.Spec.Env = []v1.ServerEnv{{Name: "MODE", Value: "x"}}
	if err := envClient.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	w.pass(r)
	got := w.mcpServer()
	if env, _, _ := unstructured.NestedSlice(got.Object, "spec", "env"); len(env) != 1 {
		t.Fatalf("the change was not applied: %v", env)
	}
	for _, k := range []string{"mcpserver.toolhive.stacklok.dev/last-processed-restart", toolhiveRestartedAt, repairAnnotation} {
		if got.GetAnnotations()[k] == "" {
			t.Errorf("the apply removed %s: %v", k, got.GetAnnotations())
		}
	}
}

// The cache keeps no pod spec and no annotations, so no environment value is held in memory.
func TestPodCacheDropsTheSpec(t *testing.T) {
	cached := PodCache()
	if !cached.Label.Matches(labels.Set{"toolhive": "true"}) || cached.Label.Matches(labels.Set{"app": "x"}) {
		t.Fatalf("selector %v", cached.Label)
	}
	out, err := cached.Transform(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "time-0", Namespace: "n", UID: "u", ResourceVersion: "7", Labels: map[string]string{"app": "time"},
			Annotations:   map[string]string{"kubectl.kubernetes.io/last-applied-configuration": "secret-value"},
			ManagedFields: []metav1.ManagedFieldsEntry{{Manager: "x"}}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Env: []corev1.EnvVar{{Name: "TOKEN", Value: "secret-value"}}}}},
		Status: corev1.PodStatus{Phase: corev1.PodFailed, Message: "secret-value", Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue, Message: "secret-value"}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "mcp", ContainerID: "containerd://1", Ready: true, Image: "secret-value",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Message: "secret-value"}}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := out.(*corev1.Pod)
	if text := fmt.Sprintf("%+v", p); strings.Contains(text, "secret-value") {
		t.Fatalf("kept: %s", text)
	}
	if p.Name != "time-0" || p.UID != "u" || p.ResourceVersion != "7" || p.Labels["app"] != "time" || p.Status.Phase != corev1.PodFailed {
		t.Fatalf("dropped too much: %+v", p)
	}
	if id := podIdentity(p); id != "" {
		t.Fatalf("a failed pod has the identity %q", id)
	}
	p.Status.Phase = corev1.PodRunning
	if id := podIdentity(p); id != "u/containerd://1" {
		t.Fatalf("identity %q", id)
	}
}

// With a manager: a changed pod starts a pass by itself, and the reduced pods of the cache are enough.
func TestProxyRepairReactsToPodChanges(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mgr, err := ctrl.NewManager(envCfg.Config, ctrl.Options{Scheme: envScheme,
		Cache:      cache.Options{DefaultNamespaces: map[string]cache.Config{w.ns: {}}, ByObject: map[client.Object]cache.ByObject{&corev1.Pod{}: PodCache()}},
		Metrics:    metricsserver.Options{BindAddress: "0"},
		Controller: config.Controller{SkipNameValidation: ptr.To(true)}})
	if err != nil {
		t.Fatal(err)
	}
	r := w.controller()
	r.Client, r.Live = mgr.GetClient(), mgr.GetAPIReader()
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()
	eventually(t, "the MCPServer", func() error {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(MCPServerGVK)
		return envClient.Get(ctx, client.ObjectKey{Namespace: w.ns, Name: "time"}, u)
	})
	w.pod("time-0", true)
	w.pod("time-proxy-1", true)
	setMCPServerReady(t, w.ns, "time", true)
	stored := func() string { return readRepair(w.mcpServer()).Server }
	eventually(t, "the first identity", func() error {
		if stored() == "" {
			return errors.New("none")
		}
		return nil
	})
	before := w.readCount()
	w.endContainer("time-0")
	eventually(t, "a read after the container ended", func() error {
		if n := w.readCount(); n == before {
			return errors.New("none")
		}
		return nil
	})
}

// A proxy pod that was evicted, or ended for good, stays listed beside the one that serves.
func TestProxyRepairIgnoresAFinishedProxyPod(t *testing.T) {
	for _, phase := range []corev1.PodPhase{corev1.PodFailed, corev1.PodSucceeded} {
		t.Run(string(phase), func(t *testing.T) {
			w := newRepairWorld(t, stdioSpec())
			r := w.controller()
			w.start(r)
			w.pod("time-proxy-old", false)
			w.finish("time-proxy-old", phase)
			w.fault(r)
			if w.restartedAt() == "" {
				t.Fatal("no restart")
			}
		})
	}
}

// edit writes the state annotation as somebody with the right to write MCPServers can.
func (w *repairWorld) edit(value string) {
	w.t.Helper()
	o := w.mcpServer()
	patch := client.MergeFrom(o.DeepCopy())
	a := o.GetAnnotations()
	a[repairAnnotation] = value
	o.SetAnnotations(a)
	if err := envClient.Patch(w.t.Context(), o, patch); err != nil {
		w.t.Fatal(err)
	}
}

func (w *repairWorld) stored() (p proxyRepair) {
	w.t.Helper()
	if err := json.Unmarshal([]byte(w.mcpServer().GetAnnotations()[repairAnnotation]), &p); err != nil {
		w.t.Fatal(err)
	}
	return p
}

// with is the state on record with one change.
func (w *repairWorld) with(change func(*proxyRepair)) string {
	w.t.Helper()
	p := w.stored()
	change(&p)
	b, err := json.Marshal(p)
	if err != nil {
		w.t.Fatal(err)
	}
	return string(b)
}

func TestReadRepairChecksWhatItReads(t *testing.T) {
	long := "2026-01-01T00:00:00." + strings.Repeat("0", 40000) + "Z"
	for value, want := range map[string]proxyRepair{
		`{"server":"a","proxy":"b","restartedAt":"2026-01-02T03:04:05Z","restarts":2}`: {Server: "a", Proxy: "b", RestartedAt: "2026-01-02T03:04:05Z", Restarts: 2},
		`{"server":"a","restartedAt":"` + strings.Repeat("x", 40000) + `"}`:            {Server: "a"},
		`{"server":"a","restartedAt":"ask your admin"}`:                                {Server: "a"},
		`{"server":"a","restartedAt":"` + long + `"}`:                                  {Server: "a", RestartedAt: "2026-01-01T00:00:00Z"},
		`{"server":"a","proxy":"b","restarts":-1000}`:                                  {},
		`{"server":"a","proxy":"b","restarts":"many"}`:                                 {},
		`{"server":"a"`: {},
		`[1]`:           {},
		``:              {},
	} {
		o := &unstructured.Unstructured{Object: map[string]any{}}
		o.SetAnnotations(map[string]string{repairAnnotation: value})
		if got := readRepair(o); got != want {
			t.Errorf("%.80q: %+v, want %+v", value, got, want)
		}
	}
}

func TestProxyRepairWithAStateSomebodyEdited(t *testing.T) {
	t.Run("a restart time that is very long", func(t *testing.T) {
		w := newRepairWorld(t, stdioSpec())
		r := w.controller()
		w.start(r)
		w.edit(w.with(func(p *proxyRepair) { p.RestartedAt = strings.Repeat("x", 40000) }))
		w.later(r, time.Hour) // every pass saves the status
		if c := meta.FindStatusCondition(w.server().Status.Conditions, "ProxyRestarted"); c != nil {
			t.Fatalf("ProxyRestarted %.200s", c.Message)
		}
		w.fault(r)
		if w.restartedAt() == "" {
			t.Fatal("no restart")
		}
	})
	t.Run("a restart time in the future is no wait", func(t *testing.T) {
		w := newRepairWorld(t, stdioSpec())
		r := w.controller()
		w.start(r)
		w.edit(w.with(func(p *proxyRepair) { p.RestartedAt = w.now.Add(24 * time.Hour).UTC().Format(time.RFC3339) }))
		w.fault(r)
		if w.restartedAt() == "" {
			t.Fatal("no restart")
		}
	})
	t.Run("a restart time in the future does not hide the limit", func(t *testing.T) {
		w := newRepairWorld(t, stdioSpec())
		r := w.controller()
		w.start(r)
		w.edit(w.with(func(p *proxyRepair) {
			p.RestartedAt, p.Restarts = w.now.Add(24*time.Hour).UTC().Format(time.RFC3339), repairLimit
		}))
		w.fault(r)
		w.ready(metav1.ConditionFalse, "ProxyRestartsStopped")
	})
	t.Run("a count below zero", func(t *testing.T) {
		w := newRepairWorld(t, stdioSpec())
		r := w.controller()
		w.start(r)
		w.edit(w.with(func(p *proxyRepair) { p.Restarts = -1000 }))
		w.fault(r) // nothing is known, so there is nothing to compare with
		if v := w.restartedAt(); v != "" {
			t.Fatalf("restarted %q", v)
		}
		w.healed()
		w.later(r, toolsRetry) // the next good read records the pods anew
		if n := w.stored().Restarts; n != 0 {
			t.Fatalf("%d restarts on record", n)
		}
		w.fault(r)
		if n := w.stored().Restarts; n != 1 {
			t.Fatalf("%d restarts on record", n)
		}
	})
}

// A read says nothing about the new process when it began within 30 s of the change, however late it ended.
func TestProxyRepairCountsFromWhenTheReadBegan(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	w.replaceServer()
	w.during = func() { w.mu.Lock(); w.now = w.now.Add(repairConfirm + 2*time.Second); w.mu.Unlock() }
	w.pass(r) // the old process answers, late
	w.stale()
	w.pass(r)
	w.later(r, repairRetry)
	if w.restartedAt() == "" {
		t.Fatal("the late answer was taken as proof")
	}
}

// A node is drained: many servers are replaced at once and none answers. A read without an answer takes 15 s, and
// access changes wait for the pass, so a pass makes one forced read, and every server gets its turn.
func TestProxyRepairMakesOneForcedReadInAPass(t *testing.T) {
	const n = 12
	w := newRepairWorld(t, stdioSpec())
	names := []string{"time"}
	for i := 1; i < n; i++ {
		name := fmt.Sprintf("time%02d", i)
		names = append(names, name)
		if err := envClient.Create(t.Context(), &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: w.ns}, Spec: stdioSpec()}); err != nil {
			t.Fatal(err)
		}
	}
	r := w.controller()
	var asked []string
	list := r.ListTools
	r.ListTools = func(ctx context.Context, s v1.Server) ([]v1.Tool, error) {
		w.mu.Lock()
		asked = append(asked, s.Name)
		w.mu.Unlock()
		return list(ctx, s)
	}
	w.pass(r)
	for _, name := range names {
		setMCPServerReady(t, w.ns, name, true)
		w.podOf(name, name+"-0", true)
		w.podOf(name, name+"-proxy", true)
	}
	for range 3 {
		w.pass(r)
	}
	for _, name := range names {
		w.delete(name + "-0")
		w.podOf(name, name+"-0", true)
	}
	w.stale()
	asked = nil
	seen := map[string]bool{}
	for i := range n {
		res := w.later(r, 15*time.Second) // as long as a read without an answer
		if i == 0 && (len(asked) != 1 || res.RequeueAfter <= 0 || res.RequeueAfter > time.Second) {
			t.Fatalf("first pass: %d reads %v, the next pass in %v", len(asked), asked, res.RequeueAfter)
		}
		for _, name := range asked {
			seen[name] = true
		}
	}
	if len(seen) != n {
		t.Fatalf("%d passes read %d of %d servers: %v", n, len(seen), n, asked)
	}
}

// The node with both pods goes away, the server ends once more as it starts, and the new proxy holds what it got
// from the process before.
func TestProxyRepairAfterBothPodsAndThenTheServerAgain(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	w.replaceServer()
	w.replaceProxy()
	w.stale()
	w.pass(r)
	w.later(r, repairRetry)
	w.later(r, time.Hour)
	if v := w.restartedAt(); v != "" {
		t.Fatalf("restarted for a proxy that was replaced: %q", v)
	}
	w.endContainer("time-0")
	w.pass(r)
	w.later(r, repairRetry)
	if w.restartedAt() == "" {
		t.Fatal("no restart")
	}
}

// ToolHive does not make the restart: the operator does not run, or the new proxy pod finds no room.
func TestProxyRepairSaysWhenARestartIsNotMade(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	w.fault(r)
	w.took("")
	w.later(r, repairSettle-2*time.Second) // a slow restart is no news
	w.ready(metav1.ConditionTrue, "Running")
	w.later(r, 3*time.Second)
	c := w.ready(metav1.ConditionFalse, "ProxyNotRestarted")
	if command := "kubectl -n " + w.ns + " rollout restart deployment/time"; !strings.Contains(c.Message, command) {
		t.Fatal(c.Message)
	}
	if !w.took("ProxyNotRestarted") {
		t.Fatal("no event")
	}
	w.later(r, time.Hour)
	if w.took("ProxyNotRestarted") {
		t.Fatal("the event is repeated on every pass")
	}
	w.healed()
	w.later(r, toolsRetry)
	w.ready(metav1.ConditionTrue, "Running")
}

// The map of MCPServers is by the owning Server: another object with the same owner is not the Server's.
func TestProxyRepairReadsTheServersOwnMCPServer(t *testing.T) {
	w := newRepairWorld(t, stdioSpec())
	r := w.controller()
	w.start(r)
	o := w.mcpServer().DeepCopy()
	o.SetName("zz-time")
	o.SetResourceVersion("")
	o.SetUID("")
	o.SetLabels(nil)
	o.SetAnnotations(nil)
	o.SetManagedFields(nil)
	unstructured.RemoveNestedField(o.Object, "status")
	if err := envClient.Create(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	w.fault(r)
	if w.restartedAt() == "" {
		t.Fatal("no restart")
	}
}

// ToolHive made the restart and then the server went down: "the restart has not happened" would be false. With the old
// proxy still there, the restart is missing whatever the server does.
func TestProxyRepairSaysARestartIsMissingOnlyWithTheOldProxy(t *testing.T) {
	for name, down := range map[string]func(*repairWorld){
		"the server crashed":     func(w *repairWorld) { w.status("time-0", false, "containerd://9") },
		"the server scaled to 0": func(w *repairWorld) { w.delete("time-0") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newRepairWorld(t, stdioSpec())
			r := w.controller()
			w.start(r)
			w.fault(r)
			w.replaceProxy()
			down(w) // before Ambit looked
			w.later(r, repairSettle+time.Second)
			w.ready(metav1.ConditionTrue, "Running")
			if c := meta.FindStatusCondition(w.server().Status.Conditions, "ToolsRead"); c == nil || c.Status != metav1.ConditionFalse {
				t.Fatalf("ToolsRead %+v", c)
			}
		})
		t.Run(name+", the old proxy", func(t *testing.T) {
			w := newRepairWorld(t, stdioSpec())
			r := w.controller()
			w.start(r)
			w.fault(r)
			down(w)
			w.later(r, repairSettle+time.Second)
			w.ready(metav1.ConditionFalse, "ProxyNotRestarted")
		})
	}
}
