package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
	"github.com/craftsman-apps/ambit/internal/pricing"
	"github.com/craftsman-apps/ambit/internal/routerconfig"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlcontroller "sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

var (
	AgentgatewayModelGVK   = schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: "AgentgatewayModel"}
	AgentgatewayBackendGVK = schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: "AgentgatewayBackend"}
	AgentgatewayPolicyGVK  = schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: "AgentgatewayPolicy"}
	MCPServerGVK           = schema.GroupVersionKind{Group: "toolhive.stacklok.dev", Version: "v1beta1", Kind: "MCPServer"}
	NetworkPolicyGVK       = schema.GroupVersionKind{Group: "networking.k8s.io", Version: "v1", Kind: "NetworkPolicy"}
)

// Every kind the controller generates; each is watched so manual edits are reverted.
var generatedGVKs = []schema.GroupVersionKind{AgentgatewayModelGVK, MCPServerGVK, AgentgatewayBackendGVK, AgentgatewayPolicyGVK, NetworkPolicyGVK}

const fieldOwner = client.FieldOwner("ambit-controller")

// Reconciler recomputes the whole namespace on every change. ponytail: fine for hundreds of
// models, servers and rules; switch to per-object keys if a namespace ever holds thousands.
type Reconciler struct {
	client.Client
	// OwnSecrets are the names that the install's values give to Ambit's own Secrets (AMBIT_OWN_SECRETS): a Server whose environment
	// takes a value from one of them, or from the Secrets of v1.OwnSecretRefused, is refused (RefuseOwnSecrets).
	OwnSecrets []string
	// Live reads Ambit objects from the API server, not the cache. Status writes are skipped when
	// nothing changed, and a stale cached status once made that skip keep a wrong Pending forever.
	Live      client.Reader
	Namespace string
	Route     RouteRef
	// ListTools reads a running server's tools into Server.status.tools; nil turns this off.
	ListTools ToolLister
	// Probe asks an image server that needs a person's token (connection) whether it answers, without
	// a token; nil: ProbeProxy. Its tools cannot be read at admission, so this stands in for ListTools.
	Probe func(context.Context, v1.Server) error
	// ToolsRefresh is how often tools are read again (0: 10 minutes).
	ToolsRefresh time.Duration
	// RateLimit is where Budgets are enforced; an empty Service turns budgets off.
	RateLimit RateLimit

	toolsRead   map[types.UID]time.Time // when the last successful read of each Server's tools began (single worker, no lock)
	toolsFailed map[types.UID]time.Time // when a Server's tools last failed to be read
	restarts    restartState            // servers that refuse ServerProtocolVersion and their one restart (restart.go)
	// Events records what the controller did to a server's proxy (proxyrepair.go); nil: no events.
	Events        record.EventRecorder
	mcpServers    map[types.UID]*unstructured.Unstructured // each Server's own MCPServer, as this pass read it
	repairWatches map[types.UID]repairWatch
	repairTurns   repairTurns
	admitAt       map[types.UID]time.Time // when to ask a server that has not answered its MCP introduction again
	admitWait     map[types.UID]time.Duration
	// ArgumentLimits is true when ambit-guard runs (protection on) and enforces argument limits.
	ArgumentLimits bool
	// Classifier is ambit-router, which labels prompts for routers of type LLM.
	Classifier Classifier
	// Now is the clock (nil: time.Now); tests move it.
	Now func() time.Time
	// AccessMode is "enforce" (or "") or "audit" (--access-mode).
	AccessMode string
	// Activation is the gate each step of a mode switch or rules change waits on; nil: no gate.
	Activation *Activation
	// PublicGateway is the name of the public Gateway (--public-gateway, frontDoor.enabled); empty: none. It gets its own
	// access-log policy, and offboarded people are refused on its route as on the others.
	PublicGateway string
	// Snapshots records the AccessRules in force in otel_logs for evidence exports; nil: off (no evidence store).
	Snapshots *Snapshots
	// AppRemovals records each deleted Server (MCP app removal) in otel_logs; nil: off (no evidence store).
	AppRemovals *AppRemovals
	// Capture is capture.* of the chart; the zero value turns it off.
	Capture CaptureConfig

	passRules        []v1.AccessRule             // the AccessRules this pass compiled (single worker, no lock)
	watchRevocations bool                        // this pass enforces: a removed or narrowed rule ends its waits (revocation.go)
	passAudit        bool                        // this pass relaxes for audit mode: any change of the rules ends its waits (#446)
	carried          map[string]bool             // "<kind>/<name>" of what an ended wait still waited for; the next pass waits for it too
	stalled          *stalledStep                // the step a change stopped at (single worker, no lock)
	gateRetry        time.Duration               // the last wait before trying a stopped change again
	refusal          *refusalStatic              // what the refusal fields are made of besides the lists (set by every pass)
	accessLog        *logState                   // the mode and rules version ambit-access-log was last written with
	captureNext      time.Time                   // the next start or end of a capture window, as this pass read them (single worker, no lock)
	captureAttach    captureAttachState          // how long agentgateway has had to attach the TLS policy of ambit-capture (single worker, no lock)
	captureReport    *capture.State              // which windows in force are in the filter, as the last captureBlockFor saw it; nil: not computed
	deletions        func(context.Context) error // this pass's deletions of objects no longer generated; urgent runs them
	applied          map[string]applied          // the last apply of each object, so that an unchanged one is not applied again (apply.go)

	// ReaderPoll is how often the console is asked whether a server that waits for a tool reader has one now (0: 30 s).
	ReaderPoll    time.Duration
	waitingMu     sync.Mutex
	waitingReader []v1.Server // the servers whose tools this pass found no reader for (readers.go)

	lastHeld              []string          // the last readable key held of ambit-offboarded (L-7: a broken list does not stop the reconcile)
	lastHeldKnown         bool              // a readable held list was seen (even an empty one)
	captureAttachRestored bool              // the check of the TLS policy was read back from ambit-capture-state (once per process)
	captureLogged         map[string]string // windows the log said are not in the gateway's filter, with the reason: said again only when it changes
	captureHeldLogged     string            // the reason the log gave for holding the block back because of the TLS policy: said again only when it changes

	baseDroppedLogged string // the keys of ambit-access-log-base the log said are not taken over: said again only when they change
	baseChangedLogged string // what the log said the controller replaced or refused in ambit-access-log-base: said again only when it changes
}

// How often the tools of a running server are read again by default: servers may add or change tools.
const toolsRefresh = 10 * time.Minute

// How long a server whose tools could not be read waits before it is asked again.
const toolsRetry = time.Minute

func (r *Reconciler) refresh() time.Duration {
	if r.ToolsRefresh > 0 {
		return r.ToolsRefresh
	}
	return toolsRefresh
}

// pinTools pins a server's tools the first time they are read (trust on first use) and reports every
// tool whose definition no longer matches its pin, or that has none. ambit-guard hides and refuses those.
// It returns how many approvals made before 0.5.0 it moved to the new fingerprint (issue 299).
func pinTools(s *v1.Server) (repinned int) {
	var clashing []string
	s.Status.Tools, clashing = dropDuplicateTools(s.Status.Tools) // a name with two definitions is never pinned (#675)
	if len(clashing) > 0 {
		s.Status.ClashingTools = mergeClashing(s.Status.ClashingTools, clashing)
	}
	if len(s.Status.Tools) == 0 {
		if len(s.Status.ApprovedTools) > 0 {
			return 0 // the last read is empty; the approvals stay
		}
		// Nothing listed and nothing approved: a shared server's tools are refused until they are read. A per-person
		// server's tools are usable without pinning until a reader has read it once (issue 300, option C); after that
		// it is pinned like a shared one, so an empty or failed read hides its tools.
		c := metav1.Condition{Type: "ToolsPinned", Status: metav1.ConditionFalse, Reason: "NotRead", ObservedGeneration: s.Generation,
			Message: "no tools have been read from this server yet; ambit-guard keeps its tools hidden and refused until they are read"}
		if PerPersonUnpinned(*s) {
			c.Reason = "NotPinned"
			c.Message = "tool pinning is off: no admin's account has read this server's tools, so changed or new tools are not detected; choose a reader on the Servers page"
		} else if s.Spec.Connection != "" {
			c.Message = "the reader's account listed no tools; ambit-guard hides and refuses every tool until a read lists them; choose a reader whose account sees the tools"
			if tr := meta.FindStatusCondition(s.Status.Conditions, "ToolsRead"); tr != nil && (tr.Reason == "ReaderCannotRead" || tr.Reason == "ReadFailed") {
				c.Message = "the reader chosen for this server cannot read it (see ToolsRead); ambit-guard hides and refuses every tool until a read succeeds"
			}
		}
		meta.SetStatusCondition(&s.Status.Conditions, c)
		return 0
	}
	// Upgrade: an approval in the legacy form (before 0.5.0) covered the name, description and input schema only. It moves to the new
	// fingerprint only when the tool's legacy fingerprint still equals it AND the title, annotations and output schema that the tool has now
	// are the defaults, i.e. nothing that was never approved is taken over (#676). Otherwise the pin stays as it is, with the definition that
	// was approved (the current one with those three parts at their defaults): the tool shows as changed, with those fields marked, until
	// an admin approves it. A pin in the new form never equals a legacy fingerprint, so this is safe to repeat on a retry. It is decided
	// before the definitions are fitted into their budget, which would hide what a definition has.
	legacy := map[string]v1.Tool{}
	for _, t := range s.Status.Tools {
		if t.LegacyFingerprint != "" {
			legacy[t.LegacyFingerprint] = t
		}
	}
	type move struct {
		tool     v1.Tool
		covered  bool
		approved string
	}
	moves := map[int]move{}
	covers := map[string]bool{} // tools that the upgrade covers: they need no approval, so they do not compete for room as the ones that wait
	for i, p := range s.Status.ApprovedTools {
		if t, ok := legacy[p.Fingerprint]; ok && t.Name == p.Name && t.Fingerprint != p.Fingerprint {
			approved, covered := legacyApproved(t.Definition)
			moves[i] = move{t, covered, approved}
			if covered {
				covers[t.Name+"\x00"+t.Fingerprint] = true
			}
		}
	}
	fitDefinitions(s, covers)
	if len(s.Status.ApprovedTools) == 0 {
		for _, t := range s.Status.Tools {
			s.Status.ApprovedTools = append(s.Status.ApprovedTools, v1.ToolPin{Name: t.Name, Fingerprint: t.Fingerprint, Definition: t.Definition})
		}
	}
	// The definitions of the pins count against the same budget as those of the tools: otherwise a server that lists its tools in another order
	// on each read would fill one pin after the other until the object is too large to store.
	used := 0
	for _, p := range s.Status.ApprovedTools {
		used += storedSize(p.Definition)
	}
	setDefinition := func(i int, def string) {
		if used-storedSize(s.Status.ApprovedTools[i].Definition)+storedSize(def) > maxDefinitions {
			return // no room: the pin keeps what it has, and has no earlier definition to show if that is nothing
		}
		used += storedSize(def) - storedSize(s.Status.ApprovedTools[i].Definition)
		s.Status.ApprovedTools[i].Definition = def
	}
	order := slices.Sorted(maps.Keys(moves)) // in index order: with a short budget the same pins get a definition on every pass
	for _, i := range order {
		m := moves[i]
		p := s.Status.ApprovedTools[i]
		if m.covered {
			// the tool as it is now (after fitting; a definition that did not fit is the marker, which only says that it was too large)
			now := m.tool
			for _, t := range s.Status.Tools {
				if t.Name == m.tool.Name && t.Fingerprint == m.tool.Fingerprint {
					now = t
				}
			}
			s.Status.ApprovedTools[i].Fingerprint = now.Fingerprint
			setDefinition(i, now.Definition)
			repinned++
		} else if p.Definition == "" || DefinitionOmitted(p.Definition) {
			setDefinition(i, m.approved) // "" when the current definition is not known
		}
	}
	// An approval made before the definition was recorded (#668): a tool that still has the approved fingerprint has the approved
	// definition, so it is recorded now. A tool that changed before the upgrade has no earlier definition to show.
	current := map[string]v1.Tool{}
	for _, t := range s.Status.Tools {
		current[t.Name+"\x00"+t.Fingerprint] = t
	}
	for i, p := range s.Status.ApprovedTools {
		t, ok := current[p.Name+"\x00"+p.Fingerprint]
		if !ok || t.Definition == "" || !(p.Definition == "" || DefinitionOmitted(p.Definition) && !DefinitionOmitted(t.Definition)) {
			continue
		}
		setDefinition(i, t.Definition)
	}
	pinned := map[string]string{}
	for _, p := range s.Status.ApprovedTools {
		pinned[p.Name] = p.Fingerprint
	}
	var changed []string
	for _, t := range s.Status.Tools {
		if pinned[t.Name] != t.Fingerprint {
			changed = append(changed, t.Name)
		}
	}
	c := metav1.Condition{Type: "ToolsPinned", Status: metav1.ConditionTrue, Reason: "Pinned",
		Message: fmt.Sprintf("%d tools match their approved definitions", len(s.Status.Tools)), ObservedGeneration: s.Generation}
	if len(changed) > 0 {
		c.Status, c.Reason = metav1.ConditionFalse, "ToolsChanged"
		c.Message = "changed or new since approval, hidden until an admin approves: " + toolNamesMessage(changed)
	}
	meta.SetStatusCondition(&s.Status.Conditions, c)
	return repinned
}

// A condition message is limited to 32768 characters by the CRD, and the names come from the server: at most maxMessageNames of them, each
// cut to maxMessageName bytes at a character boundary, then how many more there are.
const (
	maxMessageNames = 50
	maxMessageName  = 100
)

func toolNamesMessage(names []string) string {
	var out []string
	for i, n := range names {
		if i == maxMessageNames {
			out = append(out, fmt.Sprintf("and %d more", len(names)-maxMessageNames))
			break
		}
		if len(n) > maxMessageName {
			cut := maxMessageName
			for cut > 0 && !utf8.RuneStart(n[cut]) {
				cut--
			}
			n = n[:cut] + "..."
		}
		out = append(out, n)
	}
	return strings.Join(out, ", ")
}

// approvalChanged passes an update that changes a Server's approved tools.
var approvalChanged = predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
	old, ok := e.ObjectOld.(*v1.Server)
	now, ok2 := e.ObjectNew.(*v1.Server)
	return ok && ok2 && !equality.Semantic.DeepEqual(old.Status.ApprovedTools, now.Status.ApprovedTools)
}}

// watchedConfigMaps passes the inputs, and the ConfigMaps the controller writes, so that a change or deletion by hand is
// put back. ambit-access-mode and ambit-capture-state pass only when deleted: a stalled change writes the first on every
// try, so its updates would start the next try at once, and admission policies refuse writes to both by anybody else.
func watchedConfigMaps() predicate.Funcs {
	changed := []string{OffboardedConfigMap, AccessLogBase, StopsConfigMap, RateLimitConfigMap, routerconfig.ConfigMapName}
	deleted := append(slices.Clone(changed), AccessModeConfigMap, capture.StateConfigMap)
	named := func(o client.Object) bool { return slices.Contains(changed, o.GetName()) }
	return predicate.Funcs{
		CreateFunc:  func(e event.CreateEvent) bool { return named(e.Object) },
		UpdateFunc:  func(e event.UpdateEvent) bool { return named(e.ObjectNew) },
		GenericFunc: func(e event.GenericEvent) bool { return named(e.Object) },
		DeleteFunc:  func(e event.DeleteEvent) bool { return slices.Contains(deleted, e.Object.GetName()) },
	}
}

// passRetry is the wait after a failed pass: 5 ms, doubled each time, at most 5 minutes. The limit must stay well below the
// 15 minutes of the alert AmbitControllerFailing: with a longer wait the alert sees no new error and resolves too early.
func passRetry() workqueue.TypedRateLimiter[reconcile.Request] {
	return workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](5*time.Millisecond, 5*time.Minute)
}

func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	all := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: r.Namespace, Name: "all"}}}
	})
	readers := make(chan event.GenericEvent, 1)
	if r.ListTools != nil {
		if err := mgr.Add(r.watchReaders(readers)); err != nil {
			return err
		}
	}
	b := ctrl.NewControllerManagedBy(mgr).Named("ambit").WithOptions(ctrlcontroller.Options{RateLimiter: passRetry()}).
		Watches(&corev1.ConfigMap{}, all, builder.WithPredicates(watchedConfigMaps())).
		// Only spec changes of Ambit objects: our own status writes must not trigger another pass.
		Watches(&v1.Model{}, all, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		// An approval of tools is a status write of the console; the ToolsPinned condition follows it.
		Watches(&v1.Server{}, r.recordServerRemoval(all), builder.WithPredicates(predicate.Or(predicate.TypedPredicate[client.Object](predicate.GenerationChangedPredicate{}), approvalChanged))).
		WatchesRawSource(source.Channel(readers, all)).
		Watches(&v1.AccessRule{}, all, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&v1.Budget{}, all, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&v1.ModelRouter{}, all, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&v1.Connection{}, all, builder.WithPredicates(predicate.GenerationChangedPredicate{}))
	if r.Capture.Enabled { // every change counts, status too: the console starts and stops a window by its status
		b = b.Watches(&v1.CaptureWindow{}, all)
	}
	if r.Classifier.Deployment != "" { // availability of ambit-router sets classifierState
		b = b.Watches(&appsv1.Deployment{}, all)
	}
	if r.ListTools != nil { // a replaced pod of a server or its proxy is read at once (proxyrepair.go)
		b = b.Watches(&corev1.Pod{}, all, builder.WithPredicates(podChanged))
	}
	// Generated objects: status changes (agentgateway or ToolHive accepting them) and manual edits both matter.
	for _, gvk := range generatedGVKs {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		b = b.Watches(u, all)
	}
	return b.Complete(r)
}

// recordServerRemoval is next with one more step: a deleted Server in our namespace is recorded (AppRemovals) first.
// The event holds the Server as the cache last saw it, with the annotations the console set before it deleted it.
func (r *Reconciler) recordServerRemoval(next handler.EventHandler) handler.EventHandler {
	return handler.Funcs{
		CreateFunc: next.Create, UpdateFunc: next.Update, GenericFunc: next.Generic,
		DeleteFunc: func(ctx context.Context, e event.DeleteEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			if srv, ok := e.Object.(*v1.Server); ok && srv.Namespace == r.Namespace {
				r.AppRemovals.Removed(srv)
			}
			next.Delete(ctx, e, q)
		},
	}
}

// pruneServers removes what a Server that is refused, or changed to a url, must not keep: the connection policy of a refused Server, and
// of an image Server that became a remote Server (url) or is refused, its MCPServer (and so its pods) and its network policy (#834). It reads
// only the Servers of this pass, not the access-log base: audit-only mode runs it before the reads that it needs, so that a failed read
// never holds the removal back (#917).
func (r *Reconciler) pruneServers(ctx context.Context, servers []v1.Server, refusedServers map[string]string, secretRefused, frontDoorRefused map[string]metav1.Condition) error {
	var errs []error // each deletion is tried: one that fails does not hold back the others
	// Objects of refused Servers: no general prune exists, and owner references only collect on Server deletion.
	for name := range refusedServers {
		if err := r.deleteGenerated(ctx, "AgentgatewayPolicy", "ambit-conn-"+name); err != nil {
			errs = append(errs, err)
		}
	}
	for name := range frontDoorRefused {
		if err := r.deleteGenerated(ctx, "AgentgatewayPolicy", "ambit-conn-"+name); err != nil {
			errs = append(errs, err)
		}
	}
	for name := range secretRefused {
		if err := r.deleteGenerated(ctx, "AgentgatewayPolicy", "ambit-conn-"+name); err != nil {
			errs = append(errs, err)
		}
	}
	// An image Server that became a remote Server (url), or is refused: its MCPServer (and so its pods) and its network
	// policy go (#834). The policy is the only way in to its pods, and the Server no longer runs from its image.
	// Most of these never had either object (a Server reached by url from the start): one list of each kind says which
	// exist, so that no pass asks for them one by one.
	var mcpExists, netpolExists func(string) bool
	for _, s := range servers {
		_, refused := refusedServers[s.Name]
		_, refusedSecret := secretRefused[s.Name]
		if !refused && !refusedSecret && s.Spec.URL == "" {
			continue
		}
		if mcpExists == nil {
			mcpExists, netpolExists = r.existing(ctx, MCPServerGVK), r.existing(ctx, NetworkPolicyGVK)
		}
		// An install without ToolHive has no MCPServer kind: then there is nothing to remove.
		if mcpExists(s.Name) {
			if err := r.deleteOwned(ctx, MCPServerGVK, s.Name); err != nil && !meta.IsNoMatchError(err) {
				errs = append(errs, err)
			}
		}
		if netpolExists(NetworkPolicyPrefix + s.Name) {
			if err := r.deleteOwned(ctx, NetworkPolicyGVK, NetworkPolicyPrefix+s.Name); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// existing says whether an object of gvk with a given name exists now. When the list fails, every name may: the caller
// then reads each one, so that a removal is never held back by the list.
func (r *Reconciler) existing(ctx context.Context, gvk schema.GroupVersionKind) func(string) bool {
	var l unstructured.UnstructuredList
	l.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	switch err := r.Live.List(ctx, &l, client.InNamespace(r.Namespace)); {
	case meta.IsNoMatchError(err):
		return func(string) bool { return false }
	case err != nil:
		return func(string) bool { return true }
	}
	names := map[string]bool{}
	for i := range l.Items {
		names[l.Items[i].GetName()] = true
	}
	return func(name string) bool { return names[name] }
}

func (r *Reconciler) reconcileAll(ctx context.Context, _ reconcile.Request) (reconcile.Result, error) {
	logger := log.FromContext(ctx)
	var models v1.ModelList
	var servers v1.ServerList
	var rules v1.AccessRuleList
	for _, l := range []client.ObjectList{&models, &servers, &rules} {
		if err := r.Live.List(ctx, l, client.InNamespace(r.Namespace)); err != nil {
			return reconcile.Result{}, err
		}
	}
	var conns v1.ConnectionList
	if err := r.Live.List(ctx, &conns, client.InNamespace(r.Namespace)); err != nil {
		return reconcile.Result{}, err
	}
	var statusErrs []error      // a status that cannot be saved is reported at the end, after the others were written
	saved := servers.DeepCopy() // the stored statuses: markRunning changes servers in memory before compiling
	admitRetry, err := r.markRunning(ctx, servers.Items)
	if err != nil {
		return reconcile.Result{}, err
	}
	// The next tool read, retry or introduction, as a time: the wait is calculated right before the return, so that a
	// slow pass does not push it back.
	var wake time.Time
	due := func(t time.Time) {
		if wake.IsZero() || t.Before(wake) {
			wake = t
		}
	}
	if admitRetry > 0 {
		due(r.now().Add(admitRetry))
	}
	boundServers, refusedServers := BindServers(servers.Items, conns.Items)
	// The Secrets that Models, their endpoints and Connections name are Ambit's own, whatever their names.
	boundServers, secretRefused := RefuseOwnSecrets(boundServers, append(slices.Clone(r.OwnSecrets), v1.ReferencedSecrets(models.Items, conns.Items)...))
	boundServers, frontDoorRefused := GateFrontDoor(boundServers)
	var routers v1.ModelRouterList
	if err := r.Live.List(ctx, &routers, client.InNamespace(r.Namespace)); err != nil {
		return reconcile.Result{}, err
	}
	var routerNames []string
	for _, mr := range routers.Items {
		routerNames = append(routerNames, mr.Name)
	}
	compiled := rules.Items
	var dropped map[string][]string
	if !r.ArgumentLimits {
		compiled, dropped = WithoutArgumentLimits(rules.Items)
	}
	res := Compile(models.Items, boundServers, compiled, r.Route, routerNames...)
	// A server marked for the front door without being ready is not served, and its proxy pod must not keep the label
	// that the public Gateway's network policy admits (it was labelled while it was acknowledged).
	for _, s := range servers.Items {
		if _, refused := frontDoorRefused[s.Name]; refused && s.Spec.URL == "" {
			unmarked := s.DeepCopy()
			unmarked.Spec.FrontDoor = nil
			// Its pods keep running, so the policy that admits its proxy pods stays too (the deletions below remove only the
			// policy of a Server that is no longer an image Server, or is refused).
			res.Objects = append(res.Objects, serverNetworkPolicy(*unmarked), mcpServer(*unmarked))
		}
	}
	if err := r.addRestartEnv(res.Objects, servers.Items); err != nil {
		return reconcile.Result{}, err
	}
	SetBrokerPaths(res.Objects, boundServers, conns.Items)
	ApplyDropped(&res, dropped)
	var budgets v1.BudgetList
	if err := r.Live.List(ctx, &budgets, client.InNamespace(r.Namespace)); err != nil {
		return reconcile.Result{}, err
	}
	prices := pricing.ByModel(models.Items)
	refused := refuseUnpricedIfEnforced(r.RateLimit, &res, models.Items, prices, budgets.Items)
	dep, err := r.routerDeployment(ctx)
	if err != nil {
		return reconcile.Result{}, err
	}
	keys, err := r.readKeys(ctx, routers.Items, models.Items)
	if err != nil {
		return reconcile.Result{}, err
	}
	// After RefuseUnpriced: each router line repeats its target's final access expression.
	ci := ClassifierInput{Installed: dep != nil, HasKey: hasKeys(keys)}
	routerConds, routerCfg := CompileRouters(routers.Items, models.Items, &res, r.Route, refused, ci)
	// The rules version comes from the enforce expressions: the same rules have the same version in both modes.
	mode, version := r.accessMode(), RulesVersion(res.Objects)
	var fields []any // audit mode: what each access-log record says the rules in force would have done
	var tooLarge *metav1.Condition
	enforced := res // the enforce compile, which audit-only mode replaces below: the refusal reasons read the rules from it
	// Audit mode: the inputs of the audit fields besides the AccessRules, as this pass read them.
	var inputs map[string]string
	if mode == "audit" {
		// Removals first: a Server that changed to a url or was refused loses its MCPServer and network policy whatever the reads below say.
		// A removal that fails does not stop the pass here (the removals of the gate run again and report it, as in the other modes).
		if err := r.pruneServers(ctx, servers.Items, refusedServers, secretRefused, frontDoorRefused); err != nil {
			logger.Error(err, "remove the objects of the Servers that are refused or run from a url; the removals of the pass try again")
		}
		room, base, err := r.auditRoom(ctx)
		if err != nil {
			// The base of the access log is unreadable: the pass stops, but offboarding does not wait for it.
			r.applyOffboarding(ctx)
			return reconcile.Result{}, err
		}
		var big *AuditTooLargeError
		switch fields, err = AuditFields(res, room); {
		case errors.As(err, &big): // the fields do not fit: keep enforcing, and say so on every AccessRule
			c := cond(metav1.ConditionFalse, "AuditTooLarge", big.Error())
			tooLarge, mode = &c, "enforce"
		case err != nil:
			return reconcile.Result{}, err
		default:
			res.Objects = RelaxForAudit(res, refused, func(a *Result) { CompileRouters(routers.Items, models.Items, a, r.Route, refused, ci) })
			inputs = auditInputs(models.Items, routers.Items, budgets.Items, base, ci)
		}
	}
	// The reasons of refusals (#564). A change of the offboarded or stopped lists is written first, with the rules still in
	// force, so that a refusal by the new policy is not recorded as one nobody explains; the rules of this pass go in the
	// step "access log", after the rules are written.
	r.syncRefusalListsOrLog(ctx)
	r.refusal = &refusalStatic{
		private: RefusalInputOf(enforced, refused, RefusalHosts{}, false, mode != "audit"),
		public:  RefusalInputOf(enforced, refused, RefusalHosts{}, true, true),
	}
	classify := dep != nil && len(routerCfg.Routers) > 0
	if dep != nil {
		res.Objects = append(res.Objects, configMapObject(r.Namespace, routerCfg))
	}
	if classify { // pods first, then the policy: a policy without ready pods fails open
		if err := r.scale(ctx, dep, r.Classifier.Replicas); err != nil {
			return reconcile.Result{}, err
		}
		res.Objects = append(res.Objects, classifyPolicy(r.Namespace, r.Route.Name, r.Classifier.Deployment, routerCfg))
	}
	budgetPolicy := false
	budgetsOver := map[string]bool{} // Budgets that do not fit in the gateway's policy
	if r.RateLimit.Service != "" {
		cfg, p, over := compileBudgets(budgets.Items, prices, r.Namespace, r.RateLimit, r.Route.Name)
		r.refusal.limits = LimitFields(budgets.Items) // the access log names the enforced limits only
		for _, n := range over {
			budgetsOver[n] = true
		}
		res.Objects = append(res.Objects, rateLimitConfigMap(r.Namespace, cfg))
		if p != nil {
			res.Objects = append(res.Objects, p)
			budgetPolicy = true
		}
	}
	retry := false
	if p := RetryPolicy(res.Objects, r.Namespace, r.Route.Name); p != nil {
		res.Objects = append(res.Objects, p)
		retry = true
	}
	switch p, err := r.offboarding(ctx); {
	case err != nil:
		return reconcile.Result{}, err
	case p != nil:
		res.Objects = append(res.Objects, p)
	}

	// Last: after audit-only mode and every other step, so that no mode and no later step removes the test-key
	// clauses. The unknown-tool and task-method clauses live in their own Require policy, which audit-only mode does
	// not relax.
	AddConsoleTestClause(res.Objects)
	AddConsoleTestLLMClause(res.Objects)

	// The network policies of image Servers are written before the gated steps, as the deletions are (#832): audit-only mode
	// and a change that waits for the gateway must not hold back what lets a server's own pods be reached. A refused write
	// marks only its Server (#833), so it never stops the activation of the rules.
	var netpols []*unstructured.Unstructured
	objects := make([]*unstructured.Unstructured, 0, len(res.Objects))
	for _, o := range res.Objects {
		if o.GetKind() == "NetworkPolicy" {
			netpols = append(netpols, o)
		} else {
			objects = append(objects, o)
		}
	}
	res.Objects = objects

	// Ready condition per Ambit object that controls a generated object, keyed "Kind/name".
	conds := map[string]metav1.Condition{}
	applyFailed := false
	var published corev1.ConfigMap // the mode and rules version in force; empty before the first change is active
	if err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: AccessModeConfigMap}, &published); client.IgnoreNotFound(err) != nil {
		return reconcile.Result{}, err
	}
	changing := r.Activation != nil && (published.Data["mode"] != mode || published.Data["rulesVersion"] != version || r.stalled != nil || len(r.carried) > 0 || r.attachPending(ctx, res.Objects))
	var logWritten []gated // what the step "access log" wrote
	notRelaxed := false    // audit mode: the authorization step stopped before it wrote anything (the access log is not active)
	steps := []step{
		{"authorization", func() (w []gated, err error) {
			// Audit mode writes this after the access log: a rule changed since the last look of that wait (or
			// with no settle time) may make the audit fields too large, so look once more before relaxing (#446).
			if mode == "audit" {
				switch changed, err := r.rulesRevoked(ctx); {
				case err != nil: // unread: do not relax (the next pass looks again)
					return nil, err
				case changed:
					return nil, errRulesRevoked
				}
			}
			if mode == "audit" && changing { // after the waits of the access log
				switch changed, err := r.auditInputsChanged(ctx, inputs); {
				case err != nil:
					return nil, err
				case changed:
					return nil, fmt.Errorf("%w: a Model, ModelRouter, Budget or classifier key, ambit-router, or the access-log base changed", errRulesRevoked)
				}
				switch waiting, err := r.accessLogActive(ctx, logWritten); {
				case err != nil:
					return nil, err
				case waiting != "":
					notRelaxed = true
					return nil, &stalledError{msg: "audit-only mode does not relax the authorization before the access log is active: " + waiting}
				}
			}
			applyFailed, w, err = r.applyAll(ctx, res.Objects, conds)
			if err == nil && applyFailed && changing { // the new rules are not all written: not active
				return w, &stalledError{msg: notApplied(conds)}
			}
			return w, err
		}},
		// After authorization: its rules version names the rules now written.
		{"access log", func() (w []gated, err error) {
			w, err = r.writeAccessLog(ctx, mode, version, fields)
			logWritten = w
			return w, err
		}},
	}
	if mode == "audit" { // the access log first: a request allowed in audit mode always finds its fields
		steps[0], steps[1] = steps[1], steps[0]
	}
	if r.accessLog == nil && published.Data["mode"] != "" { // after a restart: the values in force
		// The lists are written again at once only when the rules in force are these (else the steps of the change write the policy,
		// with the version of the new rules).
		same := published.Data["mode"] == mode && published.Data["rulesVersion"] == version
		r.accessLog = &logState{mode: published.Data["mode"], rulesVersion: published.Data["rulesVersion"], listsKnown: same, listsUnread: same, captureFP: captureFPUnknown}
		// The current rules' fields: the published ones are not kept. Only when these are the rules in force: while other rules wait at
		// the gate, the fields of this pass are those of rules that are not in force yet (#887).
		if same {
			r.accessLog.refusal = r.refusal // the reasons of these rules too
			if published.Data["mode"] == "audit" {
				r.accessLog.fields = fields
			}
		}
		// A restart while the lists changed: the access log in force has the lists of before, and the steps may not write it.
		r.syncRefusalListsOrLog(ctx)
	}
	// Deletions never wait for agentgateway: each one removes access or a restriction an admin already removed.
	// urgent runs them before the steps and on every poll of the gate; they run once more after the steps.
	r.deletions = func(ctx context.Context) error {
		if err := r.pruneServers(ctx, servers.Items, refusedServers, secretRefused, frontDoorRefused); err != nil {
			return err
		}
		if len(servers.Items) > 0 { // every Server refused, or none running: no shared backend (or policy) either
			for _, o := range [][2]string{{"AgentgatewayBackend", MCPBackendName}, {"AgentgatewayPolicy", MCPBackendName + "-access"}, {"AgentgatewayPolicy", refusePolicyName(MCPBackendName)}} {
				if generates(res.Objects, o[0], o[1]) {
					continue
				}
				if err := r.deleteGenerated(ctx, o[0], o[1]); err != nil {
					return err
				}
			}
		}
		// No server on the front door (or none acknowledged, or running): no public backend and no public policy. This
		// runs with no Server at all too: the last front-door server may just have been deleted.
		for _, o := range [][2]string{{"AgentgatewayBackend", PublicMCPBackendName}, {"AgentgatewayPolicy", PublicMCPBackendName + "-access"}, {"AgentgatewayPolicy", refusePolicyName(PublicMCPBackendName)}} {
			if generates(res.Objects, o[0], o[1]) {
				continue
			}
			if err := r.deleteGenerated(ctx, o[0], o[1]); err != nil {
				return err
			}
		}
		// No budgets (or budgets off): stop asking the ratelimit service on every request. No Model with failover: stop
		// retrying. The usage policy of 0.3.x is never wanted (issue #261).
		for name, wanted := range map[string]bool{BudgetPolicyName: budgetPolicy, UsagePolicyName: false, ClassifyPolicyName: classify, RetryPolicyName: retry} {
			if wanted {
				continue
			}
			stale := &unstructured.Unstructured{}
			stale.SetGroupVersionKind(AgentgatewayPolicyGVK)
			if err := r.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: name}, stale); err == nil && ownedByAmbit(stale) {
				if err := r.Delete(ctx, stale); err != nil && !apierrors.IsNotFound(err) {
					return err
				}
			}
		}
		if dep != nil && !classify { // the policy is gone (above), then the pods; they finish held requests on SIGTERM
			if err := r.scale(ctx, dep, 0); err != nil {
				return err
			}
		}
		// Virtual models of routers that are gone or now invalid. Read from the API server, not the cache: right after
		// the apply loop the cache can still show a router's label on an object that a Model has just taken over (a
		// Model named router-<name>).
		desiredRouters := map[string]bool{}
		for _, o := range res.Objects {
			if o.GetLabels()[RouterLabel] != "" {
				desiredRouters[o.GetName()] = true
			}
		}
		var vms unstructured.UnstructuredList
		vms.SetGroupVersionKind(AgentgatewayModelGVK)
		if err := r.Live.List(ctx, &vms, client.InNamespace(r.Namespace), client.HasLabels{RouterLabel}); err != nil {
			return err
		}
		for i := range vms.Items {
			vm := &vms.Items[i]
			if desiredRouters[vm.GetName()] || controllerOwnerKind(vm) != "ModelRouter" {
				continue
			}
			uid := vm.GetUID() // delete exactly this object, not one that replaced it meanwhile
			if err := r.Delete(ctx, vm, &client.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil &&
				!apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
				return err
			}
		}
		// Failover objects of Models that lost their additional endpoints or fallback list (the virtual model would
		// still answer for the wire name), the same way.
		desiredFailover := map[string]bool{}
		for _, o := range res.Objects {
			if o.GetLabels()[FallbackLabel] != "" {
				desiredFailover[o.GetName()] = true
			}
		}
		var fos unstructured.UnstructuredList
		fos.SetGroupVersionKind(AgentgatewayModelGVK)
		if err := r.Live.List(ctx, &fos, client.InNamespace(r.Namespace), client.HasLabels{FallbackLabel}); err != nil {
			return err
		}
		for i := range fos.Items {
			fo := &fos.Items[i]
			if desiredFailover[fo.GetName()] || controllerOwnerKind(fo) != "Model" {
				continue
			}
			uid := fo.GetUID()
			if err := r.Delete(ctx, fo, &client.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil &&
				!apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
				return err
			}
		}
		return nil
	}
	// Also in audit mode: the public MCP policy is not relaxed there (RelaxForAudit), so a removal for the front door
	// must not wait either. The restarted pass keeps the order of its mode, and waits for what was carried.
	// In audit mode any change of the rules ends the waits: it can make the audit fields too large (#446).
	r.passRules, r.watchRevocations, r.passAudit = rules.Items, r.Activation != nil, mode == "audit"
	defer func() { r.deletions, r.passRules, r.watchRevocations, r.passAudit = nil, nil, false, false }()
	netpolFailed, _, err := r.applyAll(ctx, netpols, conds)
	if err != nil {
		return reconcile.Result{}, err
	}
	stall, ran, err := r.runSteps(ctx, steps, changing, pending{Mode: mode, RulesVersion: version})
	if errors.Is(err, errRulesRevoked) {
		// #430: a removal must not wait for the change in progress (about 5 s with the default settle time, up to 2 x
		// activationTimeout when agentgateway stalls). The next pass compiles the rules as they are now and writes
		// the authorization first; a grant that is part of it waits as any change does.
		logger.Info("starting the change again", "reason", err.Error())
		return reconcile.Result{Requeue: true}, nil
	}
	if err != nil {
		return reconcile.Result{}, err
	}
	var stalled *metav1.Condition
	if stall == nil {
		r.gateRetry = 0
		if err := r.publishMode(ctx, mode, version,
			len(ConsoleTestMCPMissing(res.Objects)) == 0 && len(ConsoleTestLiveMissing(ctx, r.Live, r.Namespace, res.Objects)) == 0,
			len(ConsoleTestLLMMissing(res.Objects)) == 0 && len(ConsoleTestLLMLiveMissing(ctx, r.Live, r.Namespace, res.Objects)) == 0); err != nil {
			return reconcile.Result{}, err
		}
		r.Snapshots.Observe(ctx, mode, version, rules.Items) // the rules that now decide requests
	} else {
		reason := "RulesNotActive"
		if published.Data["mode"] != "" && published.Data["mode"] != mode {
			reason = "ModeSwitchStalled"
		}
		c := cond(metav1.ConditionFalse, reason, stall.msg)
		stalled = &c
		logger.Info("change not active in the gateway; stopped at this step", "step", r.stalled.step, "mode", mode, "rulesVersion", version, "error", stall.msg)
	}
	if stalled == nil {
		stalled = tooLarge // replaces every AccessRule's condition, like a stall
	}
	// Stopped before authorization (audit order), or stopped by it because the access log is not active: nothing that
	// grants access moves before the access log is active. Offboarding and the deletions were applied on every poll of the gate, and the deletions run once more.
	held := stall != nil && (!ran["authorization"] || notRelaxed)
	if err := r.deletions(ctx); err != nil {
		return reconcile.Result{}, err
	}
	if dep != nil {
		cred, err := credentialsObject(r.Namespace, routerCfg, keys)
		if err != nil {
			return reconcile.Result{}, err
		}
		if err := r.applyCredentials(ctx, cred); err != nil {
			return reconcile.Result{}, err
		}
	}
	if held {
		return reconcile.Result{RequeueAfter: r.retryStalled()}, r.writeRuleStatuses(ctx, rules.Items, res.RuleConditions, stalled)
	}
	// Look again while agentgateway or ToolHive has not decided yet: their status events can race
	// with our own apply (seen when the route's listener changed), and a missed one would leave
	// a Model or Server Pending for good.
	result := reconcile.Result{}
	for _, c := range conds {
		if c.Status == metav1.ConditionUnknown {
			result.RequeueAfter = 5 * time.Second
		}
	}
	// A failed apply is retried on its own; otherwise it waits for an unrelated change, and meanwhile the
	// gateway keeps the old object (e.g. without the refusal of an unpriced model to capped groups).
	if (applyFailed || netpolFailed) && result.RequeueAfter == 0 {
		result.RequeueAfter = 10 * time.Second
	}

	for i := range models.Items {
		m := &models.Items[i]
		a := res.Access[m.Name]
		next := m.DeepCopy()
		next.Status.AllowedGroups, next.Status.AllowedUsers, next.Status.AllowAllSignedIn = a.Groups, a.Users, a.AllSignedIn
		c := conds["Model/"+m.Name]
		if gs := refused[m.Name]; len(gs) > 0 && c.Status == metav1.ConditionTrue {
			c.Message = strings.TrimPrefix(c.Message+"; "+unpricedMessage(gs), "; ")
		}
		if c.Status == metav1.ConditionTrue { // fallback settings that are ignored or only partly work
			for _, n := range res.Notes[m.Name] {
				c.Message += "; " + n
			}
		}
		setReady(&next.Status.Conditions, c, m.Generation)
		if err := r.updateStatus(ctx, m.Status, next.Status, next); err != nil {
			statusErrs = append(statusErrs, err) // one object whose status cannot be saved must not stop the others
		}
	}
	seen := map[types.UID]bool{}
	var noReader []v1.Server
	r.repairTurns.begin()
	for i := range servers.Items {
		s := &servers.Items[i]
		seen[s.UID] = true
		next := s.DeepCopy()
		c, ok := conds["Server/"+s.Name]
		if !ok && s.Spec.URL != "" { // remote: no ToolHive object to report on
			c = cond(metav1.ConditionTrue, "Remote", "served from "+s.Spec.URL+" through the gateway")
		}
		if msg, ok := refusedServers[s.Name]; ok {
			c = cond(metav1.ConditionFalse, "ConnectionBound", msg)
		} else if sc, ok := secretRefused[s.Name]; ok {
			c = sc
		} else if fc, ok := frontDoorRefused[s.Name]; ok {
			c = fc
		}
		restartedAt := "" // when Ambit last restarted this server's proxy (proxyrepair.go)
		// Ready means its tools are available: an image server ToolHive runs is listed only once it has answered.
		if s.Spec.URL == "" && c.Status == metav1.ConditionTrue && !meta.IsStatusConditionTrue(s.Status.Conditions, "Serving") {
			c = cond(metav1.ConditionUnknown, "Starting", "running in ToolHive; its tools appear once its MCP server answers")
		}
		admitted := s.Spec.URL != "" || meta.IsStatusConditionTrue(s.Status.Conditions, "Serving")
		if c.Status == metav1.ConditionTrue && r.ListTools != nil && admitted { // admission reads the others' tools
			var tc *metav1.Condition
			var chosen bool
			asked := r.restarts.wanted[s.UID]
			step := r.repairBefore(ctx, *s)
			next.Status.Tools, next.Status.ClashingTools, tc, chosen = r.readTools(ctx, *s)
			if w := r.restarts.wanted[s.UID]; w != "" && w != asked {
				due(r.now()) // the objects of this pass are applied already
			}
			if tc != nil {
				if tc.Reason == "ReaderUnavailable" {
					noReader = append(noReader, *s.DeepCopy())
				}
				tc.ObservedGeneration = s.Generation
				meta.SetStatusCondition(&next.Status.Conditions, *tc)
			} else {
				meta.RemoveStatusCondition(&next.Status.Conditions, "ToolsRead")
			}
			// Planned from the last read, not from now: a pass for another reason must not move the next read. A failed
			// read is tried again after toolsRetry; a server with no reader is looked at again after the refresh time.
			if t, failed := r.toolsFailed[s.UID]; failed {
				due(t.Add(toolsRetry))
			} else if t, ok := r.toolsRead[s.UID]; ok {
				due(t.Add(r.refresh()))
				next.Status.ToolsReadAt = &metav1.MicroTime{Time: t}
			} else {
				due(r.now().Add(r.refresh()))
			}
			// An admin chose a reader for this per-person server, or a reader has read it (even an empty list): from now on it
			// is pinned. Approvals made before this field existed count the same.
			if s.Spec.Connection != "" && (chosen || len(next.Status.ApprovedTools) > 0 || (tc != nil && (tc.Reason == "Read" || tc.Reason == "DuplicateToolName"))) {
				next.Status.ToolPinningRequired = true
			}
			if n := pinTools(next); n > 0 {
				logger.Info("approvals made before 0.5.0 moved to the new tool fingerprint", "server", s.Name, "tools", n)
			}
			state, err := r.repairAfter(ctx, *s, step, due)
			if err != nil { // the next pass tries again; the status below is still written
				statusErrs = append(statusErrs, err)
			}
			c, restartedAt = r.repairCondition(*s, state, step.proxy, c, due), state.RestartedAt
		} else {
			meta.RemoveStatusCondition(&next.Status.Conditions, "ToolsRead")
		}
		if restartedAt == "" && r.mcpServers[s.UID] != nil {
			restartedAt = readRepair(r.mcpServers[s.UID]).RestartedAt
		}
		if restartedAt != "" {
			meta.SetStatusCondition(&next.Status.Conditions, metav1.Condition{Type: "ProxyRestarted", Status: metav1.ConditionTrue,
				Reason: "ServerReplaced", Message: proxyRestartedMessage(restartedAt), ObservedGeneration: s.Generation})
		}
		// A server that refuses the version Ambit asks in: the gateway cannot open a session with it, whatever ToolHive says.
		var until time.Time
		c, until = r.restartCondition(*s, r.Namespace, c)
		if !until.IsZero() {
			due(until)
		}
		// markRunning set ToolHive's verdict in memory: start from the stored condition, so that an unchanged one keeps its time.
		if old, now := meta.FindStatusCondition(saved.Items[i].Status.Conditions, "Ready"), meta.FindStatusCondition(next.Status.Conditions, "Ready"); old != nil && now != nil {
			*now = *old
		}
		setReady(&next.Status.Conditions, c, s.Generation)
		if err := r.updateStatus(ctx, saved.Items[i].Status, next.Status, next); err != nil {
			// The tools just read (and any approvals moved to the new fingerprint) were not saved: read them again
			// on the retry instead of reusing the stored list until the next refresh.
			delete(r.toolsRead, s.UID)
			statusErrs = append(statusErrs, err)
		} else if c.Reason == "ProxyRestartsStopped" || c.Reason == "ProxyNotRestarted" {
			if old := meta.FindStatusCondition(saved.Items[i].Status.Conditions, "Ready"); old == nil || old.Reason != c.Reason {
				r.event(s, corev1.EventTypeWarning, c.Reason, c.Message)
			}
		}
	}
	r.setWaitingReader(noReader)
	for _, m := range []map[types.UID]time.Time{r.toolsRead, r.toolsFailed, r.admitAt} {
		maps.DeleteFunc(m, func(uid types.UID, _ time.Time) bool { return !seen[uid] })
	}
	maps.DeleteFunc(r.admitWait, func(uid types.UID, _ time.Duration) bool { return !seen[uid] })
	r.restarts.forget(seen)
	maps.DeleteFunc(r.repairWatches, func(uid types.UID, _ repairWatch) bool { return !seen[uid] })
	first := map[string]string{} // group -> the Budget that governs it (first by name)
	sort.Slice(budgets.Items, func(i, j int) bool { return budgets.Items[i].Name < budgets.Items[j].Name })
	for i := range budgets.Items {
		b := &budgets.Items[i]
		next := b.DeepCopy()
		c := cond(metav1.ConditionTrue, "Enforced", "shared across every gateway replica")
		switch {
		case r.RateLimit.Service == "":
			c = cond(metav1.ConditionFalse, "LimitsOff", "budgets are off in this install (limits.enabled=false)")
		case first[b.Spec.Group] != "":
			c = cond(metav1.ConditionFalse, "DuplicateGroup", "Budget "+first[b.Spec.Group]+" already covers group "+b.Spec.Group+"; this one is ignored")
		default:
			first[b.Spec.Group] = b.Name
			if budgetsOver[b.Name] {
				c = cond(metav1.ConditionFalse, "TooManyLimits", fmt.Sprintf("not enforced: the gateway takes at most %d limits in all, and older Budgets use them; remove limits from other Budgets", maxGatewayDescriptors))
			}
		}
		setReady(&next.Status.Conditions, c, b.Generation)
		if err := r.updateStatus(ctx, b.Status, next.Status, next); err != nil {
			statusErrs = append(statusErrs, err)
		}
	}
	llmRouter := slices.ContainsFunc(routers.Items, func(mr v1.ModelRouter) bool { return mr.Spec.Classifier.Type == "LLM" })
	// Not classify: that is false exactly while the classifier's key is missing, and Secrets are not watched.
	if dep != nil && llmRouter && (result.RequeueAfter == 0 || result.RequeueAfter > time.Minute) {
		// ponytail: re-reads the classifier Models' Secrets every minute instead of watching all Secrets; also
		// notices a start that never finishes.
		result.RequeueAfter = time.Minute
	}
	classified := map[string]bool{}
	for _, rt := range routerCfg.Routers {
		classified[rt.Name] = true
	}
	for i := range routers.Items {
		mr := &routers.Items[i]
		next := mr.DeepCopy()
		c := routerConds[mr.Name]
		next.Status.ClassifierState = ""
		if classified[mr.Name] {
			var since time.Time
			if cr := meta.FindStatusCondition(mr.Status.Conditions, "ClassifierReady"); cr != nil && cr.Status == metav1.ConditionFalse && cr.Reason == "Starting" {
				since = cr.LastTransitionTime.Time
			}
			state, cc := classifierState(dep, true, since, r.now())
			next.Status.ClassifierState = state
			ready := metav1.Condition{Type: "ClassifierReady", Status: metav1.ConditionTrue, Reason: "Ready", Message: "ambit-router is available",
				ObservedGeneration: mr.Generation, LastTransitionTime: metav1.NewTime(r.now())}
			if state != "Ready" {
				ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, state, "ambit-router is "+strings.ToLower(state)
			}
			meta.SetStatusCondition(&next.Status.Conditions, ready) // keeps the time unless the status flips
			if cc.Reason != "" {
				if c.Status == metav1.ConditionTrue {
					c = cc
				} else {
					c.Message += "; " + cc.Message
				}
			}
		} else {
			meta.RemoveStatusCondition(&next.Status.Conditions, "ClassifierReady")
		}
		// The gateway's verdict replaces "Compiled"; a validation warning (UnknownModel, DefaultNotAllowed) stays
		// unless applying failed.
		if applied, ok := conds["ModelRouter/"+mr.Name]; ok &&
			(c.Status == metav1.ConditionTrue || applied.Reason == "NameConflict" || applied.Reason == "ApplyFailed") {
			c = applied
		}
		setReady(&next.Status.Conditions, c, mr.Generation)
		if err := r.updateStatus(ctx, mr.Status, next.Status, next); err != nil {
			statusErrs = append(statusErrs, err)
		}
	}
	if stall != nil {
		if retry := r.retryStalled(); result.RequeueAfter == 0 || result.RequeueAfter > retry {
			result.RequeueAfter = retry
		}
	}
	statusErrs = append(statusErrs, r.writeRuleStatuses(ctx, rules.Items, res.RuleConditions, stalled))
	if !wake.IsZero() {
		if w := max(wake.Sub(r.now()), time.Millisecond); result.RequeueAfter == 0 || result.RequeueAfter > w { // what is due runs at once
			result.RequeueAfter = w
		}
	}
	return result, errors.Join(statusErrs...)
}

const auditSuffix = "audit-only mode: recorded, not enforced"

// writeRuleStatuses sets each AccessRule's Ready condition; a change that is not active in the gateway replaces
// it on every rule.
func (r *Reconciler) writeRuleStatuses(ctx context.Context, rules []v1.AccessRule, compiled map[string]metav1.Condition, stalled *metav1.Condition) error {
	var errs []error
	for i := range rules {
		ar := &rules[i]
		next := ar.DeepCopy()
		c := compiled[ar.Name]
		if stalled != nil {
			c = *stalled
			c.ObservedGeneration = ar.Generation
		} else if r.accessMode() == "audit" { // the reason stays, so GitOps health checks stay green
			c.Message += "; " + auditSuffix
		}
		meta.SetStatusCondition(&next.Status.Conditions, c)
		if err := r.updateStatus(ctx, ar.Status, next.Status, next); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// notApplied names the first object (by owner) the API server refused in this pass.
func notApplied(conds map[string]metav1.Condition) string {
	for _, k := range slices.Sorted(maps.Keys(conds)) {
		if c := conds[k]; c.Reason == "ApplyFailed" {
			return k + " was not applied: " + c.Message
		}
	}
	return ""
}

// offboarding is the policy that refuses deactivated users, from ambit-offboarded as it is now; nil without it.
func (r *Reconciler) offboarding(ctx context.Context) (*unstructured.Unstructured, error) {
	var cm corev1.ConfigMap
	if err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: OffboardedConfigMap}, &cm); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	// A held list that cannot be read must not become a policy without its addresses. Keep the last good held list for this
	// object and go on with the others; without one, keep the policy in force (L-7: an edit by hand can break the list).
	emails, rejected := OffboardedEmails(&cm)
	held, rejectedHeld := HeldEmails(&cm)
	heldValid := true
	if raw := cm.Data["held"]; raw != "" {
		var l []string
		if err := json.Unmarshal([]byte(raw), &l); err != nil || l == nil { // "null" is no list either
			log.FromContext(ctx).Error(err, "ambit-offboarded: data.held is not a JSON list of email addresses; the last good held list stays in force", "key", "held")
			heldValid = false
			if !r.lastHeldKnown {
				return nil, nil // the policy in force stays as it is; the other objects are reconciled
			}
			held, rejectedHeld = r.lastHeld, nil
		}
	}
	if heldValid {
		r.lastHeld, r.lastHeldKnown = append([]string(nil), held...), true
	}
	if rejected = append(rejected, rejectedHeld...); len(rejected) > 0 {
		log.FromContext(ctx).Error(nil, "offboarded list has entries that are not plain emails; they are not blocked", "entries", rejected)
	}
	emails = UnionEmails(emails, held) // a held address is refused like an offboarded one; the reason differs (refusal.go)
	routes := []string{"ambit-mcp", r.Route.Name}
	if r.PublicGateway != "" {
		routes = append(routes, PublicMCPRoute)
	}
	return offboardedPolicy(&cm, emails, routes), nil
}

// applyAll applies every generated object. It returns the agentgateway Models and Policies it wrote, with the
// generation each write returned, for the activation gate.
func (r *Reconciler) applyAll(ctx context.Context, objs []*unstructured.Unstructured, conds map[string]metav1.Condition) (applyFailed bool, written []gated, err error) {
	for _, desired := range objs {
		name, kind := desired.GetName(), desired.GetKind()
		owner := controllerOwner(desired) // "" for the shared MCP backend and policy
		current := &unstructured.Unstructured{}
		current.SetGroupVersionKind(desired.GroupVersionKind())
		err := r.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: name}, current)
		switch {
		case err == nil && !ownedByAmbit(current):
			msg := fmt.Sprintf("a %s named %q already exists and was not created by Ambit", kind, name)
			if owner == "" {
				log.FromContext(ctx).Error(nil, msg+"; MCP traffic stays on the existing object until it is removed")
				continue
			}
			conds[owner] = cond(metav1.ConditionFalse, "NameConflict", msg+"; rename the "+strings.Split(owner, "/")[0])
			continue
		case err != nil && !apierrors.IsNotFound(err):
			return applyFailed, written, err
		}
		// Server-side apply keeps the generated object exactly as compiled; a manual edit is overwritten.
		if err := r.apply(ctx, current, desired); err != nil {
			log.FromContext(ctx).Error(err, "apply generated object", "kind", kind, "name", name)
			if owner == "" {
				return applyFailed, written, err
			}
			msg := err.Error()
			if kind == "NetworkPolicy" { // the Server and the rules go on; say what is wrong with this Server
				msg = fmt.Sprintf("the network policy %s was not written, so the gateway may not reach this server: %s", name, msg)
			}
			conds[owner] = cond(metav1.ConditionFalse, "ApplyFailed", msg)
			applyFailed = true
			continue
		}
		if kind == "AgentgatewayModel" || kind == "AgentgatewayPolicy" {
			written = append(written, gated{kind: kind, name: name, generation: desired.GetGeneration(),
				changed:      desired.GetGeneration() != current.GetGeneration(),
				attachWait:   awaitsAttachment(current, desired, objs),
				acceptedOnly: kind == "AgentgatewayPolicy" && attachesToAbsentTarget(desired, objs)})
		}
		switch kind {
		case "AgentgatewayModel":
			// A Model may own several objects (extra endpoints, a virtual model): the worst condition shows.
			if c := acceptedCondition(current); conds[owner].Status != metav1.ConditionFalse {
				conds[owner] = c
			}
		case "MCPServer":
			// A failure to write the Server's network policy (applied just before) stays: ToolHive's verdict must not hide it.
			if c := conds[owner]; c.Reason != "ApplyFailed" && c.Reason != "NameConflict" {
				conds[owner] = mcpServerCondition(current)
			}
		}
	}
	return applyFailed, written, nil
}

// attachesToAbsentTarget is true for a policy that targets an AgentgatewayBackend (or one of its targets, by
// sectionName) that this pass does not generate. agentgateway cannot attach such a policy ("Attached is False: the
// backend is not found"), so the step waits only until agentgateway has accepted it (an Invalid verdict or a NACK
// still stops the change), not for the attachment (#431). The shared MCP backend is left out while no image
// server answers (compileServers), and a server joins it only when the reconciler has set Serving, after the step: a
// wait here ran into activationTimeout on the first MCP Server of a new cluster. The policy is still written, so the
// backend never comes back before its authorization.
func attachesToAbsentTarget(p *unstructured.Unstructured, objs []*unstructured.Unstructured) bool {
	refs, _, _ := unstructured.NestedSlice(p.Object, "spec", "targetRefs")
	for _, r := range refs {
		ref, _ := r.(map[string]any)
		if ref["kind"] != "AgentgatewayBackend" {
			continue
		}
		var backend *unstructured.Unstructured
		for _, o := range objs {
			if o.GetKind() == "AgentgatewayBackend" && o.GetName() == ref["name"] {
				backend = o
			}
		}
		if backend == nil {
			return true
		}
		section, _ := ref["sectionName"].(string)
		if section == "" {
			continue
		}
		targets, _, _ := unstructured.NestedSlice(backend.Object, "spec", "mcp", "targets")
		found := false
		for _, t := range targets {
			if tm, _ := t.(map[string]any); tm["name"] == section {
				found = true
			}
		}
		if !found {
			return true
		}
	}
	return false
}

// attachPending: a policy of this pass waits for its attachment (see awaitsAttachment), so the change is gated.
func (r *Reconciler) attachPending(ctx context.Context, objs []*unstructured.Unstructured) bool {
	for _, o := range objs {
		if o.GetKind() != "AgentgatewayPolicy" {
			continue
		}
		current := &unstructured.Unstructured{}
		current.SetGroupVersionKind(o.GroupVersionKind())
		if err := r.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: o.GetName()}, current); err == nil && awaitsAttachment(current, o, objs) {
			return true
		}
	}
	return false
}

// awaitsAttachment is true for a policy of a backend (or target) that this pass generates, which agentgateway has
// reported as not attached: it was accepted while its backend was absent (attachesToAbsentTarget). The rules version
// does not change when the backend appears, so without this the first attachment would not be waited for (#431).
func awaitsAttachment(current, desired *unstructured.Unstructured, objs []*unstructured.Unstructured) bool {
	if desired.GetKind() != "AgentgatewayPolicy" || attachesToAbsentTarget(desired, objs) {
		return false
	}
	if refs, _, _ := unstructured.NestedSlice(desired.Object, "spec", "targetRefs"); len(refs) == 0 {
		return false
	} else if ref, _ := refs[0].(map[string]any); ref["kind"] != "AgentgatewayBackend" {
		return false
	}
	entries, _, _ := unstructured.NestedSlice(current.Object, "status", "ancestors")
	for _, e := range entries {
		em, _ := e.(map[string]any)
		if em["controllerName"] != agentgatewayController {
			continue
		}
		conds, _ := em["conditions"].([]any)
		if c := findCond(conds, "Attached"); c != nil && c["status"] == "False" {
			return true
		}
	}
	return false
}

// readTools returns the server's tools, reading them again when they are older than toolsRefresh.
// On failure it keeps the last known list: a slow server must not make its tools vanish from the console.
// It also returns the ToolsRead condition (per-user servers, a tool name listed twice, a failed read); nil means the
// condition does not apply.
// The third result is true when the console said that an admin chose a reader for the server: it is pinned from then on.
func (r *Reconciler) readTools(ctx context.Context, s v1.Server) ([]v1.Tool, []string, *metav1.Condition, bool) {
	if r.toolsRead == nil {
		r.toolsRead = map[types.UID]time.Time{}
	}
	last := func() *metav1.Condition {
		c := meta.FindStatusCondition(s.Status.Conditions, "ToolsRead")
		if s.Spec.Connection == "" && (c == nil || (c.Reason != "DuplicateToolName" && c.Reason != "ReadFailed") || c.ObservedGeneration != s.Generation) {
			return nil // for a shared server it says only that a tool name is listed twice, or that the last read failed
		}
		return c.DeepCopy()
	}
	if t, ok := r.toolsRead[s.UID]; ok && r.now().Sub(t) < r.refresh() {
		return s.Status.Tools, s.Status.ClashingTools, last(), false
	}
	// A server that could not be read is asked again only after toolsRetry: each try can wait up to the read
	// timeout (directly, or through the console, which asks the vendor), and a down vendor must not make every
	// pass, and every access change, slow.
	if t, ok := r.toolsFailed[s.UID]; ok && r.now().Before(t.Add(toolsRetry)) {
		return s.Status.Tools, s.Status.ClashingTools, last(), false
	}
	began := r.now().Truncate(time.Microsecond) // the precision of status.toolsReadAt
	tools, err := r.ListTools(ctx, s)
	r.noteVersion(s, err)
	if r.toolsFailed == nil {
		r.toolsFailed = map[types.UID]time.Time{}
	}
	delete(r.toolsFailed, s.UID)
	if errors.Is(err, ErrNoReader) || errors.Is(err, errToolsNotRead) {
		delete(r.toolsRead, s.UID) // no read is planned from an old one
	}
	if err != nil && !errors.Is(err, ErrNoReader) && !errors.Is(err, errToolsNotRead) { // those two are settings
		r.toolsFailed[s.UID] = r.now()
	}
	if errors.Is(err, errToolsNotRead) {
		return s.Status.Tools, s.Status.ClashingTools, nil, false
	}
	if errors.Is(err, ErrNoReader) {
		c := cond(metav1.ConditionFalse, "ReaderUnavailable", "no admin's account is set to read this server's tools; choose one on the Servers page")
		c.Type = "ToolsRead"
		return s.Status.Tools, s.Status.ClashingTools, &c, false
	}
	var chosen *ReaderChosenError
	if errors.As(err, &chosen) && s.Spec.Connection != "" {
		log.FromContext(ctx).Info("the chosen reader could not read the tools", "server", s.Name, "status", chosen.Status)
		if chosen.CannotUse() {
			c := cond(metav1.ConditionFalse, "ReaderCannotRead", cannotReadMessage(chosen.Reason))
			c.Type = "ToolsRead"
			return s.Status.Tools, s.Status.ClashingTools, &c, true
		}
		c := cond(metav1.ConditionFalse, "ReadFailed", "the last attempt to read this server's tools failed; the list shown is from an earlier read")
		c.Type = "ToolsRead"
		return s.Status.Tools, s.Status.ClashingTools, &c, true
	}
	if err != nil {
		log.FromContext(ctx).Error(err, "read tools", "server", s.Name)
		// The names that were listed twice stay said, with the failure, until a read lists each name once.
		if c := meta.FindStatusCondition(s.Status.Conditions, "ToolsRead"); c != nil && c.Reason == "DuplicateToolName" && c.ObservedGeneration == s.Generation {
			both := cond(metav1.ConditionFalse, "DuplicateToolName", duplicateToolsMessage(s.Status.ClashingTools)+"; "+readFailedMessage(s))
			both.Type = "ToolsRead"
			return s.Status.Tools, s.Status.ClashingTools, &both, false
		}
		c := cond(metav1.ConditionFalse, "ReadFailed", readFailedMessage(s))
		c.Type = "ToolsRead"
		return s.Status.Tools, s.Status.ClashingTools, &c, false
	}
	r.toolsRead[s.UID] = began
	tools, clashing := dropDuplicateTools(tools)
	if len(clashing) > 0 {
		log.FromContext(ctx).Info("tool names listed twice with different definitions are hidden", "server", s.Name, "tools", len(clashing))
		c := cond(metav1.ConditionFalse, "DuplicateToolName", duplicateToolsMessage(clashing))
		c.Type = "ToolsRead"
		return tools, clashing, &c, false
	}
	if s.Spec.Connection == "" {
		return tools, nil, nil, false
	}
	c := cond(metav1.ConditionTrue, "Read", fmt.Sprintf("%d tools", len(tools)))
	c.Type = "ToolsRead"
	return tools, nil, &c, false
}

func readFailedMessage(s v1.Server) string {
	if len(s.Status.Tools) > 0 {
		return "the server answered before and the last attempt to read its tools failed, so calls to its tools can fail until it answers; the list shown is from an earlier read"
	}
	return "the last attempt to read this server's tools failed"
}

// cannotReadMessage is the ToolsRead message when the chosen reader cannot be used: the console's reason (bounded: it crosses a service
// boundary) and what the guard does meanwhile.
func cannotReadMessage(reason string) string {
	if reason == "" || len(reason) > 400 || !utf8.ValidString(reason) {
		reason = "the account chosen to read this server's tools cannot be used"
	}
	return reason + ". Until a read succeeds, ambit-guard hides and refuses every tool of this server."
}

func setReady(conds *[]metav1.Condition, c metav1.Condition, generation int64) {
	c.ObservedGeneration = generation
	meta.SetStatusCondition(conds, c)
}

// updateStatus writes only when something changed, so a pass with no news writes nothing.
func (r *Reconciler) updateStatus(ctx context.Context, before, after any, obj client.Object) error {
	if equality.Semantic.DeepEqual(before, after) {
		return nil
	}
	if c := meta.FindStatusCondition(conditionsOf(obj), "Ready"); c != nil {
		log.FromContext(ctx).Info("status", "kind", fmt.Sprintf("%T", obj), "name", obj.GetName(), "ready", c.Status, "reason", c.Reason)
	}
	return r.Status().Update(ctx, obj)
}

func conditionsOf(obj client.Object) []metav1.Condition {
	switch o := obj.(type) {
	case *v1.Model:
		return o.Status.Conditions
	case *v1.Server:
		return o.Status.Conditions
	case *v1.AccessRule:
		return o.Status.Conditions
	case *v1.ModelRouter:
		return o.Status.Conditions
	}
	return nil
}

// controllerOwner returns "Kind/name" of the Ambit object that controls o, or "" if none does.
func controllerOwner(o *unstructured.Unstructured) string {
	for _, ref := range o.GetOwnerReferences() {
		if ref.Controller != nil && *ref.Controller {
			return ref.Kind + "/" + ref.Name
		}
	}
	return ""
}

func ownedByAmbit(o *unstructured.Unstructured) bool {
	if o.GetLabels()["app.kubernetes.io/managed-by"] == "ambit" {
		return true
	}
	return slices.ContainsFunc(o.GetOwnerReferences(), func(ref metav1.OwnerReference) bool {
		return ref.APIVersion == v1.GroupVersion.String()
	})
}

func cond(s metav1.ConditionStatus, reason, msg string) metav1.Condition {
	return metav1.Condition{Type: "Ready", Status: s, Reason: reason, Message: msg}
}

// A running server that does not answer its first MCP introduction is asked again after admissionRetry, doubling
// up to admissionRetryMax, so a broken server is neither asked every few seconds forever nor forgotten.
const (
	admissionRetry    = 3 * time.Second
	admissionRetryMax = time.Minute
	admissionTimeout  = 3 * time.Second
)

// markRunning sets each image Server's Ready condition, in memory, from ToolHive's live verdict on its MCPServer,
// before compiling. A running server that has not answered yet is asked once (its tools, through the same proxy
// Service the gateway uses); when it answers, Serving becomes true and stays true. Only Serving image servers join
// the shared backend (compileServers): agentgateway introduces every new session to every target, so a booting
// server would make every user wait, and any later change to the target list breaks resuming open sessions on the
// other gateway replica, so a restart does not remove it. Servers are asked in parallel, each for at most admissionTimeout, so a broken one cannot hold up the
// pass. It returns when to try the servers that have not answered yet (0: none).
func (r *Reconciler) markRunning(ctx context.Context, servers []v1.Server) (time.Duration, error) {
	var list unstructured.UnstructuredList
	list.SetGroupVersionKind(MCPServerGVK.GroupVersion().WithKind(MCPServerGVK.Kind + "List"))
	if err := r.Live.List(ctx, &list, client.InNamespace(r.Namespace)); err != nil && !meta.IsNoMatchError(err) {
		return 0, err
	}
	verdict := map[string]metav1.Condition{}
	owner := map[string]types.UID{}
	r.restarts.done = map[types.UID]string{}
	r.mcpServers = map[types.UID]*unstructured.Unstructured{}
	for i := range list.Items {
		o := &list.Items[i]
		if o.GetDeletionTimestamp() != nil { // a deleted Server's object, still being removed: its pod is not ours
			continue
		}
		verdict[o.GetName()] = mcpServerCondition(o)
		for _, ref := range o.GetOwnerReferences() {
			if ref.Kind == "Server" {
				owner[o.GetName()] = ref.UID
				r.restarts.done[ref.UID] = readRestartEnv(o)
				if o.GetName() == ref.Name { // another object with the same owner is not the Server's proxy
					r.mcpServers[ref.UID] = o
				}
			}
		}
	}
	now := r.now()
	var ask []int
	var retry time.Duration
	for i := range servers {
		s := &servers[i]
		if s.Spec.URL != "" {
			continue
		}
		c, ok := verdict[s.Name]
		if ok && owner[s.Name] != s.UID { // left by an earlier Server of the same name
			ok = false
		}
		if !ok {
			c = cond(metav1.ConditionUnknown, "Pending", "waiting for ToolHive to start the server")
		}
		c.ObservedGeneration = s.Generation // as setReady writes it: no status write on an idle pass
		meta.SetStatusCondition(&s.Status.Conditions, c)
		switch {
		case meta.IsStatusConditionTrue(s.Status.Conditions, "Serving"):
		case c.Status != metav1.ConditionTrue:
		case r.ListTools == nil:
			setServing(s, "Running", "running in ToolHive")
		case now.Before(r.admitAt[s.UID]):
			if w := r.admitAt[s.UID].Sub(now); retry == 0 || w < retry {
				retry = w
			}
		default:
			ask = append(ask, i)
		}
	}
	type answer struct {
		tools []v1.Tool
		err   error
	}
	answers := make([]answer, len(ask))
	began := r.now().Truncate(time.Microsecond)
	var wg sync.WaitGroup
	for k, i := range ask {
		wg.Add(1)
		go func(k int, s v1.Server) {
			defer wg.Done()
			actx, cancel := context.WithTimeout(ctx, admissionTimeout)
			defer cancel()
			if s.Spec.Connection != "" {
				probe := r.Probe
				if probe == nil {
					probe = ProbeProxy
				}
				answers[k].err = probe(actx, s)
				return
			}
			answers[k].tools, answers[k].err = r.ListTools(actx, s)
		}(k, servers[i])
	}
	wg.Wait()
	now = r.now() // waits count from the answer, not from before asking
	if r.admitAt == nil {
		r.admitAt, r.admitWait = map[types.UID]time.Time{}, map[types.UID]time.Duration{}
	}
	for k, i := range ask {
		s := &servers[i]
		if s.Spec.Connection == "" { // the others were only probed
			r.noteVersion(*s, answers[k].err)
		}
		if err := answers[k].err; err != nil {
			w := min(max(2*r.admitWait[s.UID], admissionRetry), admissionRetryMax)
			r.admitWait[s.UID], r.admitAt[s.UID] = w, now.Add(w)
			if retry == 0 || w < retry {
				retry = w
			}
			log.FromContext(ctx).Info("server does not answer its MCP introduction yet", "server", s.Name, "retryIn", w.String(), "err", err.Error())
			continue
		}
		delete(r.admitAt, s.UID)
		delete(r.admitWait, s.UID)
		if s.Spec.Connection == "" { // a per-person server was only probed: its tools are read next, through the console
			tools, clashing := dropDuplicateTools(answers[k].tools)
			s.Status.Tools, s.Status.ClashingTools = tools, clashing
			if len(clashing) == 0 { // otherwise the next pass reads again and says why a name is missing (DuplicateToolName)
				if r.toolsRead == nil {
					r.toolsRead = map[types.UID]time.Time{}
				}
				r.toolsRead[s.UID] = began
				delete(r.toolsFailed, s.UID) // an earlier failed read has no retry left to plan
			}
		}
		setServing(s, "Answered", "answered its first MCP introduction")
	}
	return retry, nil
}

func setServing(s *v1.Server, reason, msg string) {
	meta.SetStatusCondition(&s.Status.Conditions, metav1.Condition{Type: "Serving", Status: metav1.ConditionTrue,
		Reason: reason, Message: msg + "; listed for every session from now on", ObservedGeneration: s.Generation})
}

// mcpServerCondition mirrors ToolHive's verdict on the generated MCPServer into the Server.
func mcpServerCondition(o *unstructured.Unstructured) metav1.Condition {
	conds, _, _ := unstructured.NestedSlice(o.Object, "status", "conditions")
	for _, c := range conds {
		cm := c.(map[string]any)
		if cm["type"] != "Ready" {
			continue
		}
		if cm["status"] == "True" {
			return cond(metav1.ConditionTrue, "Running", "running in ToolHive and reachable through the gateway")
		}
		return cond(metav1.ConditionFalse, "NotRunning", fmt.Sprint(cm["message"]))
	}
	phase, _, _ := unstructured.NestedString(o.Object, "status", "phase")
	return cond(metav1.ConditionUnknown, "Pending", "waiting for ToolHive to start the server (phase "+phase+")")
}

// acceptedCondition mirrors agentgateway's verdict on the generated object into the Model.
func acceptedCondition(o *unstructured.Unstructured) metav1.Condition {
	parents, _, _ := unstructured.NestedSlice(o.Object, "status", "parents")
	for _, p := range parents {
		conds, _, _ := unstructured.NestedSlice(p.(map[string]any), "conditions")
		for _, c := range conds {
			cm := c.(map[string]any)
			if cm["type"] != "Accepted" {
				continue
			}
			if cm["status"] == "True" {
				return cond(metav1.ConditionTrue, "Accepted", "served by the gateway")
			}
			return cond(metav1.ConditionFalse, "NotAccepted", fmt.Sprint(cm["message"]))
		}
	}
	return cond(metav1.ConditionUnknown, "Pending",
		"waiting for agentgateway to accept the model; if this lasts, check that the agentgateway controller is running")
}

// controllerOwnerKind is the Kind of the Ambit object that controls o, or "".
func controllerOwnerKind(o *unstructured.Unstructured) string {
	return strings.Split(controllerOwner(o), "/")[0]
}

// deleteGenerated removes one object Ambit generated, if present and owned by Ambit.
func (r *Reconciler) deleteGenerated(ctx context.Context, kind, name string) error {
	return r.deleteOwned(ctx, schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: kind}, name)
}

// deleteOwned removes one object of any kind that Ambit made, if present.
func (r *Reconciler) deleteOwned(ctx context.Context, gvk schema.GroupVersionKind, name string) error {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	if err := r.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: name}, u); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !ownedByAmbit(u) {
		return nil
	}
	uid := u.GetUID() // delete exactly this object, not one that replaced it since the read
	err := r.Delete(ctx, u, &client.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}})
	if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
		return nil
	}
	return err
}

func generates(objs []*unstructured.Unstructured, kind, name string) bool {
	for _, o := range objs {
		if o.GetKind() == kind && o.GetName() == name {
			return true
		}
	}
	return false
}
