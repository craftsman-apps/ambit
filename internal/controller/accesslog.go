package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/yaml"
)

// The access log. agentgateway uses only the first access-log policy of a Gateway (store/binds.rs), so the
// controller writes the one policy, under the name the chart used before, from the chart's static part.
const (
	AccessLogBase   = "ambit-access-log-base" // chart: spec.yaml holds the policy's spec without the generated fields
	AccessLogPolicy = "ambit-access-log"
	// PublicAccessLogPolicy is the access-log policy of the public Gateway (frontDoor.enabled). agentgateway uses only the
	// first access-log policy of a Gateway, so each Gateway has exactly one; this one differs from the other only in its
	// target and in ambit.ingress.
	PublicAccessLogPolicy = "ambit-public-access-log"
	// PublicMCPRoute is the route of the public Gateway that offboarded people are refused on, like the private routes.
	PublicMCPRoute      = "ambit-mcp-public"
	AccessModeConfigMap = "ambit-access-mode" // the published mode and rules version, for the console and ambit check
	// AgentScopeKey is the data key of AccessModeConfigMap that says the MCP policy in force carries the agent-scope
	// clause (published with the rules version, after agentgateway applied the change): the console issues no agent
	// key before it (docs/agents.md). An older controller never writes it.
	AgentScopeKey    = "agentScope"
	accessLogManager = "ambit-controller" // app.kubernetes.io/managed-by of the policy: not Helm's any more
)

// baseOwned is the part of the base's spec.yaml that the policy takes over; nil means the whole subtree. Every other key of the base is
// dropped: the controller builds the rest itself (the tracing block of a capture window above all), so a block that someone put into the
// ConfigMap never reaches a Gateway.
var baseOwned = map[string]any{
	"targetRefs": nil,
	"frontend": map[string]any{
		"accessLog": map[string]any{
			"attributes": map[string]any{"add": nil, "remove": nil},
			"otlp":       map[string]any{"protocol": nil, "backendRef": nil}, // the keys the chart writes; not url, attributes or filter
		},
	},
}

// pruneBaseSpec keeps of spec only what allowed names and says which keys it dropped, as paths ("frontend.tracing"), in order.
func pruneBaseSpec(spec map[string]any, allowed map[string]any, prefix string) (map[string]any, []string) {
	out := map[string]any{}
	var dropped []string
	for _, k := range slices.Sorted(maps.Keys(spec)) {
		path := prefix + k
		sub, ok := allowed[k]
		switch child, isMap := spec[k].(map[string]any); {
		case !ok:
			dropped = append(dropped, path)
		case sub == nil || !isMap:
			if sub != nil { // the base has a value where a map of owned keys is expected: not taken over
				dropped = append(dropped, path)
				continue
			}
			out[k] = spec[k]
		default:
			kept, d := pruneBaseSpec(child, sub.(map[string]any), path+".")
			out[k] = kept
			dropped = append(dropped, d...)
		}
	}
	return out, dropped
}

// baseDropped lists the keys of the base's spec.yaml that the policy does not take over (nothing when it cannot be read).
func baseDropped(base *corev1.ConfigMap) []string {
	var spec map[string]any
	if yaml.Unmarshal([]byte(base.Data["spec.yaml"]), &spec) != nil {
		return nil
	}
	_, dropped := pruneBaseSpec(spec, baseOwned, "")
	return dropped
}

// baseSpec is the spec the policy takes from the base: only the keys the controller owns, the collector target written by the
// controller itself, and no attribute that reads the content of a call (#898). changes says what was not taken as it is.
func baseSpec(base *corev1.ConfigMap) (map[string]any, []baseChange, error) {
	var spec map[string]any
	if err := yaml.Unmarshal([]byte(base.Data["spec.yaml"]), &spec); err != nil {
		return nil, nil, fmt.Errorf("%s: spec.yaml: %w", AccessLogBase, err)
	}
	spec, dropped := pruneBaseSpec(spec, baseOwned, "")
	var changes []baseChange
	for _, k := range dropped {
		changes = append(changes, baseChange{Key: k, Action: "ignored"})
	}
	changes = append(changes, refuseContentAttributes(spec)...)
	changes = append(changes, setCollectorTarget(spec)...)
	changes = append(changes, setGatewayTarget(spec)...)
	return spec, changes, nil
}

// baseChanges is what the policy does not take from the base as it is (nothing when the base cannot be read).
func baseChanges(base *corev1.ConfigMap) []baseChange {
	_, changes, _ := baseSpec(base)
	return changes
}

// accessLogPolicy is the base spec with ambit.accessMode, ambit.rulesVersion and the audit fields (audit mode only)
// appended, owned by the base ConfigMap: evidence turned off removes the ConfigMap, and with it the policy.
func accessLogPolicy(base *corev1.ConfigMap, mode, rulesVersion string, fields []any) (*unstructured.Unstructured, error) {
	spec, changes, err := baseSpec(base)
	if err != nil {
		return nil, err
	}
	add, ok, _ := unstructured.NestedSlice(spec, "frontend", "accessLog", "attributes", "add")
	if !ok {
		return nil, fmt.Errorf("%s: spec.yaml has no frontend.accessLog.attributes.add", AccessLogBase)
	}
	add = append(add,
		map[string]any{"name": "ambit.accessMode", "expression": strconv.Quote(mode)},
		map[string]any{"name": "ambit.rulesVersion", "expression": strconv.Quote(rulesVersion)})
	add = append(add, fields...)
	if err := unstructured.SetNestedSlice(spec, add, "frontend", "accessLog", "attributes", "add"); err != nil {
		return nil, err
	}
	p := generated("agentgateway.dev/v1alpha1", "AgentgatewayPolicy", AccessLogPolicy, base.Namespace, spec)
	p.SetLabels(map[string]string{"app.kubernetes.io/managed-by": accessLogManager})
	if len(changes) > 0 { // the state of the policy says that the base was changed (#898)
		p.SetAnnotations(map[string]string{BaseChangesAnnotation: describeChanges(changes)})
	}
	p.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: base.Name, UID: base.UID}})
	return p, nil
}

// describeChanges is the text of the annotation and of the log line: one entry for each change, at most 1500 bytes long.
func describeChanges(changes []baseChange) string {
	parts := make([]string, len(changes))
	for i, c := range changes {
		parts[i] = c.String()
	}
	out := strings.Join(parts, "; ")
	if len(out) > 1500 {
		cut := 1500
		for cut > 0 && !utf8.RuneStart(out[cut]) { // not in the middle of a character
			cut--
		}
		out = out[:cut] + "; and more (see the log of the controller)"
	}
	return out
}

// publicAccessLogPolicy is the access-log policy of the public Gateway: the base's policy aimed at that Gateway, with
// ambit.ingress "public" (a constant of this Gateway's policy: no request header can set it). Audit-only mode relaxes
// the rules of the private Gateways only, never the public one: its records say "enforce" and carry no "would be
// refused" fields. Every other attribute is the private policy's, so a public request is recorded with the same identity
// and MCP fields as a private one.
func publicAccessLogPolicy(base *corev1.ConfigMap, rulesVersion, gateway string, fields []any) (*unstructured.Unstructured, error) {
	p, err := accessLogPolicy(base, "enforce", rulesVersion, fields)
	if err != nil {
		return nil, err
	}
	p.SetName(PublicAccessLogPolicy)
	if err := unstructured.SetNestedSlice(p.Object, []any{map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": gateway}}, "spec", "targetRefs"); err != nil {
		return nil, err
	}
	add, _, _ := unstructured.NestedSlice(p.Object, "spec", "frontend", "accessLog", "attributes", "add")
	add = slices.DeleteFunc(add, func(a any) bool { m, _ := a.(map[string]any); return m["name"] == "ambit.ingress" })
	add = append(add, map[string]any{"name": "ambit.ingress", "expression": strconv.Quote("public")})
	if err := unstructured.SetNestedSlice(p.Object, add, "spec", "frontend", "accessLog", "attributes", "add"); err != nil {
		return nil, err
	}
	return p, nil
}

// RulesVersion is the first 12 hex digits of a sha256 over every AccessRule decision the gateway makes: each
// AgentgatewayModel's authorization (router lines included) and the MCP access and mandatory Require policies. Order does not matter.
func RulesVersion(objs []*unstructured.Unstructured) string {
	auth := map[string]any{}
	for _, o := range objs {
		var path []string
		switch {
		case o.GetKind() == "AgentgatewayModel" && o.GetLabels()[RouterLabel] != "": // router access and lines
			path = []string{"spec", "virtualModel"}
		case o.GetKind() == "AgentgatewayModel":
			path = []string{"spec", "policies", "authorization"}
		case o.GetKind() == "AgentgatewayPolicy" && (o.GetName() == MCPBackendName+"-access" || o.GetName() == PublicMCPBackendName+"-access" ||
			o.GetName() == refusePolicyName(MCPBackendName) || o.GetName() == refusePolicyName(PublicMCPBackendName)):
			path = []string{"spec", "backend", "mcp", "authorization"}
		default:
			continue
		}
		a, _, _ := unstructured.NestedFieldNoCopy(o.Object, path...)
		if a == nil { // a virtual failover model: its targets carry the decisions
			continue
		}
		auth[o.GetKind()+"/"+o.GetName()] = a
	}
	auth["contract"] = ConsoleTestContract // the test-key clause is part of the rules in force
	b, _ := json.Marshal(auth)             // map keys are sorted
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:12]
}

func (r *Reconciler) accessMode() string {
	if r.AccessMode == "" {
		return "enforce"
	}
	return r.AccessMode
}

// writeAccessLog writes ambit-access-log from the base ConfigMap, also over the chart's object of an older
// version (Helm deletes that one after an upgrade; the watch then writes it again), and with a public Gateway
// its own policy ambit-public-access-log. No base: no policy. No public Gateway: the public policy is removed.
func (r *Reconciler) writeAccessLog(ctx context.Context, mode, rulesVersion string, fields []any) ([]gated, error) {
	return r.writeAccessLogOnly(ctx, mode, rulesVersion, fields, nil)
}

// writeAccessLogOnly is writeAccessLog for the policies named in only (nil: every policy). The others are left as they are.
func (r *Reconciler) writeAccessLogOnly(ctx context.Context, mode, rulesVersion string, fields []any, only []string) ([]gated, error) {
	var base corev1.ConfigMap
	if err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: AccessLogBase}, &base); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	r.logBaseDropped(ctx, &base)
	// The reasons of refusals (ambit.refusal, ambit.limit): the lists of offboarded people and stopped agents are read now,
	// so that every write of the policy carries the lists as they are.
	var lists refusalLists
	var err error
	if r.refusal != nil { // no refusal reasons to write (a restore without them): the lists are not needed
		if lists, err = r.refusalLists(ctx); err != nil {
			return nil, err
		}
	}
	all, publicFields := r.refusalFields(&base, lists)
	policies, err := accessLogPolicies(&base, mode, rulesVersion, append(slices.Clone(fields), all...), publicFields, r.PublicGateway)
	if err != nil {
		return nil, err
	}
	// While a capture window is in force, every Gateway's policy also exports the window's calls to ambit-capture.
	// The access log is evidence: when the windows cannot be read, the policies are written without the block (nothing is captured) and
	// never held back; the next pass tries again.
	var cb *captureBlock
	readFailed := false
	if add, _, _ := unstructured.NestedSlice(policies[0].Object, "spec", "frontend", "accessLog", "attributes", "add"); r.Capture.Enabled {
		if cb, err = r.captureBlockFor(ctx, add, true); err != nil {
			captureErrors.Inc()
			log.FromContext(ctx).Error(err, "the capture windows could not be read: the access-log policy is written without the tracing block")
			cb, readFailed = nil, true
		}
	}
	var written []gated
	for _, p := range policies {
		if only != nil && !slices.Contains(only, p.GetName()) {
			continue
		}
		if err := applyCapture(p, cb); err != nil {
			return nil, err
		}
		current := &unstructured.Unstructured{}
		current.SetGroupVersionKind(AgentgatewayPolicyGVK)
		if err := r.Get(ctx, client.ObjectKeyFromObject(p), current); err != nil && !apierrors.IsNotFound(err) {
			return nil, err
		}
		if err := r.Patch(ctx, p, client.Apply, fieldOwner, client.ForceOwnership); err != nil {
			r.captureNotWritten(ctx, cb)
			return nil, err
		}
		written = append(written, gated{kind: p.GetKind(), name: p.GetName(), generation: p.GetGeneration(), changed: p.GetGeneration() != current.GetGeneration()})
	}
	if r.PublicGateway == "" { // front door turned off: its Gateway is gone, and so is the policy aimed at it
		if err := r.deleteAccessLog(ctx, PublicAccessLogPolicy); err != nil {
			return nil, err
		}
	}
	if readFailed { // the policies were written without the block: the state must not keep saying "capturing"
		r.publishBlockRemoved(ctx, captureUnreadable)
	}
	r.publishCaptureState(ctx) // after the write: the state says "capturing" only for a block that is in the gateway
	fp := cb.fingerprint()
	if only != nil { // the policies that were not written may hold another capture block: the next capture sync writes both again
		fp = captureFPUnknown
	}
	r.accessLog = &logState{mode: mode, rulesVersion: rulesVersion, fields: fields, refusal: r.refusal, lists: lists, listsKnown: true, captureFP: fp}
	return written, nil
}

// logBaseDropped says once per change which keys of the base are not taken over into the policy, and which of its values the controller
// replaced or refused (#898).
func (r *Reconciler) logBaseDropped(ctx context.Context, base *corev1.ConfigMap) {
	changes := baseChanges(base)
	var ignored, changed []string
	for _, c := range changes {
		if c.Action == "ignored" {
			ignored = append(ignored, c.Key)
		} else {
			changed = append(changed, c.String())
		}
	}
	if dropped := strings.Join(ignored, ", "); dropped != r.baseDroppedLogged {
		r.baseDroppedLogged = dropped
		if dropped != "" {
			// logr has no warning level: this is an Error without an error value, so that it is seen (nothing is wrong with the policy; the base is not as the chart writes it).
			log.FromContext(ctx).Error(nil, "the access-log base has keys the controller does not write into the policy; they are ignored", "keys", dropped, "configMap", AccessLogBase)
		}
	}
	if text := strings.Join(changed, "; "); text != r.baseChangedLogged {
		r.baseChangedLogged = text
		if text != "" {
			log.FromContext(ctx).Error(nil, "the access-log base was changed by the controller before it was written into the policy: the collector target is the controller's own, and an attribute that reads the content of a call is left out; see the annotation "+BaseChangesAnnotation+" of the policy",
				"changes", text, "configMap", AccessLogBase)
		}
	}
}

// accessLogPolicies is the policy of every Gateway: ambit-access-log, and with a public Gateway ambit-public-access-log.
func accessLogPolicies(base *corev1.ConfigMap, mode, rulesVersion string, fields, publicFields []any, publicGateway string) ([]*unstructured.Unstructured, error) {
	p, err := accessLogPolicy(base, mode, rulesVersion, fields)
	if err != nil {
		return nil, err
	}
	out := []*unstructured.Unstructured{p}
	if publicGateway != "" {
		q, err := publicAccessLogPolicy(base, rulesVersion, publicGateway, publicFields)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, nil
}

// deleteAccessLog deletes an access-log policy the controller wrote; nothing else.
func (r *Reconciler) deleteAccessLog(ctx context.Context, name string) error {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(AgentgatewayPolicyGVK)
	if err := r.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: name}, u); err != nil {
		return client.IgnoreNotFound(err)
	}
	if u.GetLabels()["app.kubernetes.io/managed-by"] != accessLogManager {
		return nil
	}
	return client.IgnoreNotFound(r.Delete(ctx, u))
}

// auditRoom is how many attributes ambit.wouldRefuse may use beside the base's and the fixed ones; no base: 0. id is
// the base it read (baseID; no base: "").
func (r *Reconciler) auditRoom(ctx context.Context) (room int, id string, err error) {
	var base corev1.ConfigMap
	if err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: AccessLogBase}, &base); err != nil {
		return 0, "", client.IgnoreNotFound(err)
	}
	p, err := accessLogPolicy(&base, "", "", nil)
	if err != nil {
		return 0, "", err
	}
	add, _, _ := unstructured.NestedSlice(p.Object, "spec", "frontend", "accessLog", "attributes", "add")
	return maxLogFields - (len(add) - 2) - fixedLogFields, baseID(&base), nil
}

func baseID(b *corev1.ConfigMap) string { return string(b.UID) + "/" + b.ResourceVersion }

// logState is what ambit-access-log was last written with.
type logState struct {
	mode, rulesVersion string
	fields             []any
	// refusal is what the refusal reasons and limit fields of the policy were made from: the rules it was written with, not the ones of a
	// change that waits at the gate (nil: restored after a restart, or none).
	refusal *refusalStatic
	lists   refusalLists // the offboarded people and stopped agents it carries
	// listsKnown: this process wrote the policy, or restored its state from the mode in force (same mode, so its fields are right).
	// A state restored from another mode (a restart that switches the mode) has no fields to write again: the steps of the
	// change write the policy.
	listsKnown bool
	// listsUnread: restored, so the lists the policy carries are not known: the first sync writes it whatever the lists are
	// (a person reinstated, or an agent started again, while the controller was down).
	listsUnread bool
	// captureFP is the fingerprint of the capture block it was written with ("": none; captureFPUnknown: restored after a restart).
	captureFP string
}

// urgent applies what a change waiting for agentgateway must never hold back: the offboarding policy, from
// ambit-offboarded as it is now, the pass's deletions, and ambit-access-log when it was deleted (with the values
// it was last written with). It runs before the steps of a change and on every poll of the gate.
func (r *Reconciler) urgent(ctx context.Context) error {
	r.applyOffboarding(ctx)
	if r.deletions != nil {
		if err := r.deletions(ctx); err != nil {
			return err
		}
	}
	// The reasons of the refusals the new offboarding policy makes (#564). After the policy and the deletions: the access log is
	// evidence, and a failed write of it never holds back a deny.
	r.syncRefusalListsOrLog(ctx)
	if r.accessLog == nil { // not written yet in this process: the pass (or the start) writes it
		return nil
	}
	r.captureSync(ctx)
	names := []string{AccessLogPolicy}
	if r.PublicGateway != "" {
		names = append(names, PublicAccessLogPolicy)
	}
	var missing []string
	for _, name := range names {
		current := &unstructured.Unstructured{}
		current.SetGroupVersionKind(AgentgatewayPolicyGVK)
		err := r.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: name}, current)
		if apierrors.IsNotFound(err) {
			missing = append(missing, name)
		} else if err != nil {
			return err
		}
	}
	if len(missing) > 0 {
		// The access log is evidence: a write that fails never holds back what comes after (the rules of the change). The
		// steps of the pass write it again.
		if err := r.restoreAccessLog(ctx, missing); err != nil {
			log.FromContext(ctx).Error(err, "the access log policy was deleted and could not be written again; the next pass tries again")
		}
	}
	return nil
}

// rewriteAccessLog writes the policies again with the values they were last written with, and with the refusal reasons of those rules, not
// the ones of a change that waits at the gate (r.refusal is the pass's: it is set before the steps run). A state that keeps no reasons
// writes none: the reasons of the pass are never taken for them.
func (r *Reconciler) rewriteAccessLog(ctx context.Context) error {
	pending := r.refusal
	r.refusal = r.accessLog.refusal
	defer func() { r.refusal = pending }()
	_, err := r.writeAccessLog(ctx, r.accessLog.mode, r.accessLog.rulesVersion, r.accessLog.fields)
	return err
}

// restoreAccessLog writes the access-log policies named in missing again after they were deleted, with the mode and rules version they were
// last written with. A missing policy is evidence that must exist at once. Fields of rules that are not in force yet never go with it: the
// refusal reasons and limit fields are those the policy was written with (not the ones of a change that waits at the gate), and after a
// restart that finds a change waiting (listsKnown false), or with a state that keeps no reasons, the fields of the rules in force are not
// known at all. The policy is then written without any (the base, the mode and the rules version in force), only the ones that are
// missing (the other policy keeps its fields), and the state stays "not known": the steps of that change write the rest, and nothing
// else writes it before (#887).
func (r *Reconciler) restoreAccessLog(ctx context.Context, missing []string) error {
	st := r.accessLog
	pending := r.refusal
	defer func() { r.refusal = pending }()
	if st.listsKnown && st.refusal != nil {
		r.refusal = st.refusal // the reasons of the rules the policy was written with, not those of the change that waits
		_, err := r.writeAccessLogOnly(ctx, st.mode, st.rulesVersion, st.fields, missing)
		return err
	}
	r.refusal = nil
	if _, err := r.writeAccessLogOnly(ctx, st.mode, st.rulesVersion, nil, missing); err != nil {
		return err
	}
	r.accessLog.listsKnown, r.accessLog.listsUnread = false, false // writeAccessLog says "known": this write is not the whole policy
	return nil
}

// applyOffboarding writes the policy that refuses deactivated people, from ambit-offboarded as it is now. It needs nothing else:
// no access log, no audit-only room, no other object of the pass. An error is logged and does not stop the pass: the step
// "authorization" writes the policy again and reports the error, and the objects and deletions after it must still run.
func (r *Reconciler) applyOffboarding(ctx context.Context) {
	p, err := r.offboarding(ctx)
	if err == nil && p != nil {
		_, _, err = r.applyAll(ctx, []*unstructured.Unstructured{p}, map[string]metav1.Condition{})
	}
	if err != nil {
		log.FromContext(ctx).Error(err, "apply the offboarding policy")
	}
}

// accessLogSyncFailed counts the writes of the refusal lists into the access log that failed (the next pass tries again).
var accessLogSyncFailed = promauto.With(metrics.Registry).NewCounter(prometheus.CounterOpts{Name: "ambit_access_log_refusal_sync_failures_total",
	Help: "Writes of the offboarded people and stopped agents into the access log's refusal reason that failed. The offboarding policy and the rules are not held back by them."})

// syncRefusalListsOrLog is syncRefusalLists for callers that must go on when the access log cannot be written: offboarding, the
// deletions and the rules of a change come first, and the error is logged and counted, never returned.
func (r *Reconciler) syncRefusalListsOrLog(ctx context.Context) {
	if err := r.syncRefusalLists(ctx); err != nil {
		accessLogSyncFailed.Inc()
		log.FromContext(ctx).Error(err, "the refusal reasons of the access log were not updated with the offboarded people and stopped agents; the offboarding policy and the rules are not held back, the next pass tries again")
	}
}

// syncRefusalLists rewrites the access log when the offboarded people or the stopped agents are not the ones it was written
// with (#564): its refusal reason names them. Nothing is written before the access log was written by this process, or
// restored from the same mode: after a restart that switches the mode, the fields of the mode in force are not known.
func (r *Reconciler) syncRefusalLists(ctx context.Context) error {
	if r.accessLog == nil || !r.accessLog.listsKnown || r.refusal == nil {
		return nil
	}
	now, err := r.refusalLists(ctx)
	if err != nil || (now.equal(r.accessLog.lists) && !r.accessLog.listsUnread) {
		return err
	}
	return r.rewriteAccessLog(ctx)
}

// publishMode writes ambit-access-mode: the mode and the rules version in force, each with the time it last
// changed, once the change is active (no pending entry).
// consoleTestMCP and consoleTestLLM say that every MCP access policy, and every model object and router line, of this change
// carries the test-key clause: then the mark is the version just published; otherwise it is removed.
func (r *Reconciler) publishMode(ctx context.Context, mode, rulesVersion string, consoleTestMCP, consoleTestLLM bool) error {
	now := r.now().UTC().Format(time.RFC3339)
	return r.updateMode(ctx, func(d map[string]string) {
		if d["mode"] != mode {
			d["mode"], d["modeSince"] = mode, now
		}
		if d["rulesVersion"] != rulesVersion {
			d["rulesVersion"], d["rulesSince"] = rulesVersion, now
		}
		d[AgentScopeKey] = "1"
		for key, ok := range map[string]bool{ConsoleTestMCPKey: consoleTestMCP, ConsoleTestLLMKey: consoleTestLLM} {
			if ok {
				d[key] = rulesVersion
			} else {
				delete(d, key)
			}
		}
		delete(d, "pending")
	})
}

// updateMode changes ambit-access-mode's data, writing only when something changed.
func (r *Reconciler) updateMode(ctx context.Context, change func(map[string]string)) error {
	var cm corev1.ConfigMap
	err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: AccessModeConfigMap}, &cm)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	exists := err == nil
	next := maps.Clone(cm.Data)
	if next == nil {
		next = map[string]string{}
	}
	change(next)
	if exists && maps.Equal(cm.Data, next) {
		return nil
	}
	cm.Data = next
	if !exists {
		cm.Name, cm.Namespace = AccessModeConfigMap, r.Namespace
		cm.Labels = map[string]string{"app.kubernetes.io/managed-by": accessLogManager}
		return r.Create(ctx, &cm)
	}
	return r.Update(ctx, &cm)
}

// AccessLogStartup writes ambit-access-log once at start, before the controller reports ready, on every replica
// (not only the leader: a new pod must be ready before the old leader stops). It writes only a missing policy or
// the chart's (an upgrade from a version whose chart rendered it), with ambit.accessMode "enforce": only the
// leader relaxes authorization, after its own access-log write. A policy the controller already wrote belongs to
// the leader, which may be in the other mode during a rolling update, so it is left alone.
type AccessLogStartup struct {
	Client    client.Client
	Namespace string
	// PublicGateway is the public Gateway (frontDoor.enabled); its policy is written like the other.
	PublicGateway string
	done          atomic.Bool
}

// Ready is the readiness check.
func (s *AccessLogStartup) Ready(*http.Request) error {
	if !s.done.Load() {
		return errors.New("access-log policy not written yet")
	}
	return nil
}

// NeedLeaderElection: every replica runs it.
func (s *AccessLogStartup) NeedLeaderElection() bool { return false }

// Start tries until it succeeds or ctx ends.
func (s *AccessLogStartup) Start(ctx context.Context) error {
	for wait := time.Second; ; wait = min(2*wait, 30*time.Second) {
		err := s.ensure(ctx)
		if err == nil {
			s.done.Store(true)
			return nil
		}
		log.FromContext(ctx).Error(err, "write the access-log policy at start", "retryIn", wait.String())
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

func (s *AccessLogStartup) ensure(ctx context.Context) error {
	var base corev1.ConfigMap
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: AccessLogBase}, &base); err != nil {
		return client.IgnoreNotFound(err)
	}
	names := []string{AccessLogPolicy}
	if s.PublicGateway != "" {
		names = append(names, PublicAccessLogPolicy)
	}
	var missing []string // not written by the controller yet
	for _, name := range names {
		current := &unstructured.Unstructured{}
		current.SetGroupVersionKind(AgentgatewayPolicyGVK)
		switch err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: name}, current); {
		case err == nil && current.GetLabels()["app.kubernetes.io/managed-by"] == accessLogManager:
			continue
		case err != nil && !apierrors.IsNotFound(err):
			return err
		}
		missing = append(missing, name)
	}
	if len(missing) == 0 {
		return nil
	}
	// The mode and rules version in force are the published ones (as the restore of a deleted policy takes them). Only an install that has
	// published nothing yet takes the generated objects as they are now: nothing is relaxed before the first write of the controller.
	mode, version := "enforce", ""
	var published corev1.ConfigMap
	switch err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: AccessModeConfigMap}, &published); {
	case err == nil && published.Data["mode"] != "" && published.Data["rulesVersion"] != "":
		mode, version = published.Data["mode"], published.Data["rulesVersion"]
	case err != nil && !apierrors.IsNotFound(err):
		return err
	default:
		// The rules in force: the generated objects as they are now.
		var models unstructured.UnstructuredList
		models.SetGroupVersionKind(AgentgatewayModelGVK)
		if err := s.Client.List(ctx, &models, client.InNamespace(s.Namespace)); err != nil {
			return err
		}
		var live []*unstructured.Unstructured
		for i := range models.Items {
			if ownedByAmbit(&models.Items[i]) {
				live = append(live, &models.Items[i])
			}
		}
		for _, name := range []string{MCPBackendName + "-access", PublicMCPBackendName + "-access",
			refusePolicyName(MCPBackendName), refusePolicyName(PublicMCPBackendName)} {
			mcp := &unstructured.Unstructured{}
			mcp.SetGroupVersionKind(AgentgatewayPolicyGVK)
			switch err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: name}, mcp); {
			case err == nil && ownedByAmbit(mcp):
				live = append(live, mcp)
			case err != nil && !apierrors.IsNotFound(err):
				return err
			}
		}
		version = RulesVersion(live)
	}
	policies, err := accessLogPolicies(&base, mode, version, nil, nil, s.PublicGateway)
	if err != nil {
		return err
	}
	for _, p := range policies {
		if !slices.Contains(missing, p.GetName()) {
			continue
		}
		if err := s.Client.Patch(ctx, p, client.Apply, fieldOwner, client.ForceOwnership); err != nil {
			return err
		}
	}
	return nil
}
