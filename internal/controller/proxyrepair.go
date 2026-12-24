package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

// ToolHive's proxy in front of a stdio server answers `initialize` from its own store. When the server's pod or
// container is replaced under it, the new process never gets one, and many servers then refuse every request until the
// proxy starts again (issue 1265). The controller notices it by comparing the two pods with the ones of the last good
// tool read: the server's is another one, the proxy's is the same, and the read fails twice. It then asks ToolHive's
// operator for a rolling restart of the proxy. The read is the proof, so a ToolHive that repairs itself is left alone.
// Remove this when the pinned ToolHive release clears its store after it attaches again.
const (
	// repairAnnotation on the generated MCPServer is what is known of the proxy, so it survives a restart of the controller.
	repairAnnotation = "ambitproject.dev/proxy-repair"
	// toolhiveRestartedAt asks ToolHive's operator for a rolling restart of the MCPServer's proxy.
	toolhiveRestartedAt = "mcpserver.toolhive.stacklok.dev/restarted-at"
	// toolhiveLastRestart is the last restart ToolHive's operator made; it ignores a time that is not after it.
	toolhiveLastRestart = "mcpserver.toolhive.stacklok.dev/last-processed-restart"

	repairRetry    = 10 * time.Second // between the two reads that must fail
	repairCooldown = 10 * time.Minute // between two restarts
	repairLimit    = 3                // restarts without a good read
	repairSettle   = 2 * time.Minute  // what the last restart gets before Ready says that Ambit stopped
	repairConfirm  = 30 * time.Second // how long after a server change a good read is taken as proof
)

// proxyRepair is the value of repairAnnotation. An identity is a pod's UID and container IDs.
type proxyRepair struct {
	Server string `json:"server,omitempty"` // the server pod at the last good read, or the one restarted for
	Proxy  string `json:"proxy,omitempty"`  // the proxy pod at that time
	// Awaiting: a restart was asked for, and the next other proxy pod takes the place of Proxy.
	Awaiting    bool   `json:"awaiting,omitempty"`
	RestartedAt string `json:"restartedAt,omitempty"`
	Restarts    int    `json:"restarts,omitempty"` // since the last good read
}

func readRepair(o *unstructured.Unstructured) proxyRepair {
	var p proxyRepair
	// Anyone with the right to write MCPServers can edit it: what is not one of Ambit's values is not used.
	if json.Unmarshal([]byte(o.GetAnnotations()[repairAnnotation]), &p) != nil || p.Restarts < 0 {
		return proxyRepair{}
	}
	at, err := time.Parse(time.RFC3339, p.RestartedAt)
	if p.RestartedAt = ""; err == nil {
		p.RestartedAt = at.UTC().Format(time.RFC3339)
	}
	return p
}

// restartTime is when the restart on record was asked for. Zero for none, and for a time after now (edited, or a clock
// that was set back): that is no wait.
func (p proxyRepair) restartTime(now time.Time) time.Time {
	if t, err := time.Parse(time.RFC3339, p.RestartedAt); err == nil && !t.After(now) {
		return t
	}
	return time.Time{}
}

// cooledAt is when the next restart may be made. The stored time has whole seconds: one is added for the fraction.
func (p proxyRepair) cooledAt(now time.Time) time.Time {
	return p.restartTime(now).Add(repairCooldown + time.Second)
}

// repairWatch is what has been seen of one pair of pods: since when, and the failed reads. In memory: after a restart
// of the controller the reads are made again.
type repairWatch struct {
	pods   string
	since  time.Time // when this pair was first seen
	looked bool      // its tools were read since
	n      int       // failed reads since the last good one
	at     time.Time // of the last failed read
}

// repairTurns gives the one forced read of a pass to the server that has waited longest for it: a read without an
// answer takes 15 s, access changes wait for the pass, and a node that goes away replaces many servers at once.
type repairTurns struct {
	next        types.UID               // the server that had waited longest at the end of the last pass
	taken       bool                    // in this pass
	last, waits map[types.UID]time.Time // since when each waits: as of the last pass, and of this one
}

func (t *repairTurns) begin() {
	t.last, t.waits, t.taken, t.next = t.waits, map[types.UID]time.Time{}, false, ""
	for uid, since := range t.last {
		if t.next == "" || since.Before(t.last[t.next]) {
			t.next = uid
		}
	}
}

func (t *repairTurns) take(uid types.UID, now time.Time) bool {
	if !t.taken && (t.next == "" || t.next == uid) {
		t.taken = true
		return true
	}
	since, ok := t.last[uid]
	if !ok {
		since = now
	}
	t.waits[uid] = since
	return false
}

// repairStep is what one pass knows about the proxy of one Server, from before its tools are read.
type repairStep struct {
	object        *unstructured.Unstructured // nil: not a server whose proxy Ambit repairs
	state         proxyRepair
	server, proxy string // "": not one Ready pod now
	read, failed  time.Time
	waits         bool // for its turn: the next pass is due at once
}

// fault: the server was replaced under the proxy that was there at the last good read.
func (st repairStep) fault() bool {
	return st.state.Server != "" && !st.state.Awaiting && st.server != st.state.Server && st.proxy == st.state.Proxy
}

// repairBefore looks at the pods of s, and drops what is known of the last read when the tools must be read now.
func (r *Reconciler) repairBefore(ctx context.Context, s v1.Server) repairStep {
	st := repairStep{}
	o := r.mcpServers[s.UID]
	if o == nil || !r.repairs(s, o) {
		return st
	}
	st.object, st.state = o, readRepair(o)
	st.server, st.proxy = r.serverPods(ctx, r.Client, s.Name)
	now := r.now()
	force := false
	f := r.repairWatches[s.UID]
	switch {
	case st.server == "" || st.proxy == "" || (st.server == st.state.Server && st.proxy == st.state.Proxy):
	case st.state.Awaiting && st.proxy == st.state.Proxy: // ToolHive has not replaced the proxy yet
	case f.pods != st.server+" "+st.proxy: // the first look at these two
		force, f = true, repairWatch{pods: st.server + " " + st.proxy, since: now}
		r.watch(s.UID, f)
	case !f.looked: // another server had the turn
		force = true
	case !st.fault():
	case f.n == 0: // a read worked too early to prove anything
		force = !now.Before(f.since.Add(repairConfirm))
	case f.n == 1:
		force = !now.Before(f.at.Add(repairRetry))
	default: // waiting out the time between two restarts
		force = st.state.Restarts < repairLimit && !now.Before(st.state.cooledAt(now))
	}
	if force && !r.repairTurns.take(s.UID, now) {
		st.waits = true
	} else if force {
		f.looked = true
		r.watch(s.UID, f)
		delete(r.toolsRead, s.UID)
		delete(r.toolsFailed, s.UID)
	}
	st.read, st.failed = r.toolsRead[s.UID], r.toolsFailed[s.UID]
	return st
}

func (r *Reconciler) watch(uid types.UID, f repairWatch) {
	if r.repairWatches == nil {
		r.repairWatches = map[types.UID]repairWatch{}
	}
	r.repairWatches[uid] = f
}

// repairs: s is an image server with ToolHive's stdio proxy, and neither it nor its MCPServer is being changed or deleted.
func (r *Reconciler) repairs(s v1.Server, o *unstructured.Unstructured) bool {
	if s.Spec.URL != "" || s.Spec.Connection != "" || (s.Spec.Transport != "" && s.Spec.Transport != "stdio") {
		return false
	}
	if s.DeletionTimestamp != nil || o.GetDeletionTimestamp() != nil {
		return false
	}
	if seen, ok, _ := unstructured.NestedInt64(o.Object, "status", "observedGeneration"); ok && seen != o.GetGeneration() {
		return false
	}
	if until, ok := r.restarts.until[s.UID]; ok && r.now().Before(until) { // restart.go is replacing the pod
		return false
	}
	return !r.restarts.refuses[s.UID] // a refused version is not this fault
}

// repairAfter records a good read, or counts a failed one and restarts the proxy when that is due. It returns what is
// stored now, and asks for the next pass through due.
func (r *Reconciler) repairAfter(ctx context.Context, s v1.Server, st repairStep, due func(time.Time)) (proxyRepair, error) {
	if st.object == nil || !r.repairs(s, st.object) {
		return proxyRepair{}, nil
	}
	if st.waits {
		due(r.now())
	}
	read, failed := r.toolsRead[s.UID], r.toolsFailed[s.UID]
	settled := st.server != "" && st.proxy != ""
	next := st.state
	pods := st.server + " " + st.proxy
	f := r.repairWatches[s.UID]
	// The next read that decides something is planned by every pass until it is made: a pass for another reason must not
	// lose it.
	if f.pods == pods && st.fault() {
		switch {
		case f.n == 0 && r.now().Before(f.since.Add(repairConfirm)):
			due(f.since.Add(repairConfirm))
		case f.n == 1 && r.now().Before(f.at.Add(repairRetry)):
			due(f.at.Add(repairRetry))
		}
	}
	switch {
	case !read.IsZero() && !read.Equal(st.read): // a good read
		// read is when the read began.
		if settled && st.fault() && f.pods == pods && read.Before(f.since.Add(repairConfirm)) {
			// The old process can still be the one that answered (a forced pod deletion): look again.
			log.FromContext(ctx).Info("the server answers right after it was replaced; its tools are read once more", "server", s.Name)
			f.n, f.looked = 0, true
			r.watch(s.UID, f)
			due(f.since.Add(repairConfirm))
			return next, nil
		}
		delete(r.repairWatches, s.UID)
		next.Restarts = 0
		if settled {
			next.Server, next.Proxy, next.Awaiting = st.server, st.proxy, false
		}
	case !failed.IsZero() && !failed.Equal(st.failed) && settled:
		if f.pods != pods {
			f = repairWatch{pods: pods, since: r.now()}
		}
		f.n, f.at, f.looked = f.n+1, r.now(), true
		r.watch(s.UID, f)
		switch {
		case st.state.Awaiting && st.proxy != st.state.Proxy:
			// The restarted proxy. The server stays the one restarted for: if it was replaced again meanwhile, the
			// new proxy can already hold the old process's answer, and that is the fault again.
			next.Proxy, next.Awaiting = st.proxy, false
			if st.server != next.Server {
				due(f.at.Add(repairRetry))
			}
		case st.state.Server != "" && st.proxy != st.state.Proxy:
			// The proxy was replaced too, so this is not the fault. These two are on record from now: when the server
			// ends again, it is.
			next.Server, next.Proxy = st.server, st.proxy
		case !st.fault() || next.Restarts >= repairLimit:
		case f.n == 1:
			due(f.at.Add(repairRetry))
		case r.now().Before(st.state.cooledAt(r.now())):
			due(st.state.cooledAt(r.now()))
		default:
			return r.restartProxy(ctx, s, st, due)
		}
	}
	if next == st.state {
		return next, nil
	}
	o, err := r.liveMCPServer(ctx, s.Name)
	if err == nil && readRepair(o) == st.state {
		err = r.patchRepair(ctx, o, next, "")
	}
	if err != nil {
		delete(r.toolsRead, s.UID) // what was read is not on record: read again, as after a status that was not saved
		return st.state, err
	}
	return next, nil
}

// restartProxy asks ToolHive for a rolling restart of the proxy of s. A pass takes long (the apply, the tool reads), so
// the pods, the MCPServer and the Server are looked at again first, all from the API server and not the cache; and the
// write is refused when the MCPServer changed since that look, so a stale pass never restarts a second time.
func (r *Reconciler) restartProxy(ctx context.Context, s v1.Server, st repairStep, due func(time.Time)) (proxyRepair, error) {
	o, err := r.liveMCPServer(ctx, s.Name)
	if err != nil {
		return st.state, err
	}
	var now v1.Server
	if err := r.Live.Get(ctx, client.ObjectKeyFromObject(&s), &now); err != nil {
		return st.state, client.IgnoreNotFound(err)
	}
	server, proxy := r.serverPods(ctx, r.Live, s.Name)
	if server != st.server || proxy != st.proxy || readRepair(o) != st.state || !same(o, st.object) || !same(&now, &s) || !r.repairs(now, o) {
		due(r.now().Add(repairRetry))
		return st.state, nil
	}
	at := r.now().UTC()
	value := at
	for _, k := range []string{toolhiveRestartedAt, toolhiveLastRestart} {
		if t, err := time.Parse(time.RFC3339, o.GetAnnotations()[k]); err == nil && !value.Truncate(time.Second).After(t) {
			value = t.Add(time.Second)
		}
	}
	next := proxyRepair{Server: st.server, Proxy: st.proxy, Awaiting: true, RestartedAt: at.Format(time.RFC3339), Restarts: st.state.Restarts + 1}
	if err := r.patchRepair(ctx, o, next, value.Format(time.RFC3339)); err != nil {
		return st.state, err
	}
	log.FromContext(ctx).Info("restarting the server's proxy", "server", s.Name, "restarts", next.Restarts)
	r.event(&s, corev1.EventTypeNormal, "ProxyRestarted", proxyRestartedMessage(next.RestartedAt))
	return next, nil
}

// same: a is the object b was, with the same spec.
func same(a, b metav1.Object) bool {
	return a.GetUID() == b.GetUID() && a.GetGeneration() == b.GetGeneration()
}

func (r *Reconciler) liveMCPServer(ctx context.Context, name string) (*unstructured.Unstructured, error) {
	o := &unstructured.Unstructured{}
	o.SetGroupVersionKind(MCPServerGVK)
	return o, r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: name}, o)
}

// patchRepair stores next on o and, with a time, asks ToolHive to restart the proxy. The write is refused when the
// object changed since o was read.
func (r *Reconciler) patchRepair(ctx context.Context, o *unstructured.Unstructured, next proxyRepair, restartAt string) error {
	patch := client.MergeFromWithOptions(o.DeepCopy(), client.MergeFromWithOptimisticLock{})
	b, err := json.Marshal(next)
	if err != nil {
		return err
	}
	a := o.GetAnnotations()
	if a == nil {
		a = map[string]string{}
	}
	a[repairAnnotation] = string(b)
	if restartAt != "" {
		a[toolhiveRestartedAt] = restartAt
	}
	o.SetAnnotations(a)
	return r.Patch(ctx, o, patch, fieldOwner)
}

func (r *Reconciler) event(s *v1.Server, kind, reason, msg string) {
	if r.Events != nil {
		r.Events.Event(s, kind, reason, msg)
	}
}

func proxyRestartedMessage(at string) string {
	return "Ambit asked ToolHive to restart this server's proxy at " + at + ", because the server's process was replaced and did not answer through the old proxy"
}

// repairCondition is what Ready says instead of c about a server that Ambit cannot repair: it no longer restarts the
// proxy, or ToolHive did not make the restart it was asked for. proxy is the one that runs now, "" for none.
func (r *Reconciler) repairCondition(s v1.Server, p proxyRepair, proxy string, c metav1.Condition, due func(time.Time)) metav1.Condition {
	if c.Status != metav1.ConditionTrue || !p.Awaiting && p.Restarts < repairLimit {
		return c
	}
	if _, failed := r.toolsFailed[s.UID]; !failed {
		return c
	}
	if settled := p.restartTime(r.now()).Add(repairSettle); r.now().Before(settled) {
		due(settled)
		return c
	}
	command := fmt.Sprintf("kubectl -n %s rollout restart deployment/%s", r.Namespace, s.Name)
	// Another proxy runs: the restart was made, also when the server went down before its tools were read.
	if p.Awaiting && (proxy == "" || proxy == p.Proxy) {
		return cond(metav1.ConditionFalse, "ProxyNotRestarted", "Ambit asked ToolHive to restart this server's proxy, the restart has not happened, and the server's tools cannot be read. "+
			"Check that the ToolHive operator runs and that a new proxy pod can start, then restart the proxy: "+command)
	}
	if p.Restarts < repairLimit {
		return c
	}
	return cond(metav1.ConditionFalse, "ProxyRestartsStopped", fmt.Sprintf("Ambit asked ToolHive to restart this server's proxy %d times and could still not read its tools, so it stopped. "+
		"Check the server's pod, then restart the proxy: %s", p.Restarts, command))
}

// PodCache is what the manager keeps of pods: only ToolHive's (servers and proxies), and of those only what serverPods
// reads. The spec is dropped before a pod is stored, so no environment value is held.
func PodCache() cache.ByObject {
	return cache.ByObject{
		Label: labels.SelectorFromSet(labels.Set{"toolhive": "true"}),
		Transform: func(i any) (any, error) {
			if p, ok := i.(*corev1.Pod); ok {
				return reducePod(p), nil
			}
			return i, nil
		},
	}
}

func reducePod(p *corev1.Pod) *corev1.Pod {
	out := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: p.Name, Namespace: p.Namespace, UID: p.UID, ResourceVersion: p.ResourceVersion,
		Labels: p.Labels, CreationTimestamp: p.CreationTimestamp, DeletionTimestamp: p.DeletionTimestamp}}
	out.Status.Phase = p.Status.Phase
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			out.Status.Conditions = []corev1.PodCondition{{Type: c.Type, Status: c.Status}}
		}
	}
	for _, c := range p.Status.ContainerStatuses {
		kept := corev1.ContainerStatus{Name: c.Name, ContainerID: c.ContainerID, Ready: c.Ready, RestartCount: c.RestartCount}
		if run := c.State.Running; run != nil {
			kept.State.Running = &corev1.ContainerStateRunning{StartedAt: run.StartedAt}
		}
		out.Status.ContainerStatuses = append(out.Status.ContainerStatuses, kept)
	}
	return out
}

// finished: p was evicted or ended for good. Kubernetes keeps it listed, with its labels, beside the pod that replaced it.
func finished(p *corev1.Pod) bool {
	return p.Status.Phase == corev1.PodFailed || p.Status.Phase == corev1.PodSucceeded
}

// podIdentity is p's UID and container IDs, or "" while p is being deleted, is finished or is not Ready.
func podIdentity(p *corev1.Pod) string {
	if p.DeletionTimestamp != nil || finished(p) {
		return ""
	}
	ready := false
	for _, c := range p.Status.Conditions {
		ready = ready || c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
	}
	var ids []string
	for _, c := range p.Status.ContainerStatuses {
		ids = append(ids, c.ContainerID)
	}
	if !ready || len(ids) == 0 {
		return ""
	}
	return string(p.UID) + "/" + strings.Join(ids, ",")
}

// serverPods are the identities of the server's pod and of its one proxy pod, as from has them; "" for one that is not
// there, not Ready, or (the proxy) not alone, as during a rollout.
func (r *Reconciler) serverPods(ctx context.Context, from client.Reader, name string) (server, proxy string) {
	var pod corev1.Pod
	switch err := from.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: name + "-0"}, &pod); {
	case client.IgnoreNotFound(err) != nil:
		log.FromContext(ctx).Error(err, "read the server's pod", "server", name)
	case err == nil && pod.Labels["app"] == name && pod.Labels["toolhive"] == "true":
		server = podIdentity(&pod)
	}
	var proxies corev1.PodList
	if err := from.List(ctx, &proxies, client.InNamespace(r.Namespace), client.MatchingLabels{
		"app.kubernetes.io/name": "mcpserver", "app.kubernetes.io/instance": name, "toolhive": "true"}); err != nil {
		log.FromContext(ctx).Error(err, "list the server's proxy pods", "server", name)
		return server, ""
	}
	var live []*corev1.Pod
	for i := range proxies.Items {
		if proxies.Items[i].DeletionTimestamp == nil && !finished(&proxies.Items[i]) {
			live = append(live, &proxies.Items[i])
		}
	}
	if len(live) == 1 {
		proxy = podIdentity(live[0])
	}
	return server, proxy
}

// podChanged passes the pod events that can change what serverPods says.
var podChanged = predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
	old, ok := e.ObjectOld.(*corev1.Pod)
	now, ok2 := e.ObjectNew.(*corev1.Pod)
	return ok && ok2 && (podIdentity(old) != podIdentity(now) || finished(old) != finished(now))
}}
