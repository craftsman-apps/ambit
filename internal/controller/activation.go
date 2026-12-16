package controller

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// A Kubernetes write is not gateway activation: agentgateway's controller must translate the object and push it to
// every proxy. Each step of a mode switch or rules change waits until agentgateway reports the written generation
// accepted (and attached, for a policy), with no proxy NACK since the write, then a settle time for the push:
// agentgateway v1.6.0 exposes no ACK a controller can read.

const (
	agentgatewayController = "agentgateway.dev/agentgateway"
	nackReason             = "AgentGatewayNackError"
	// A stalled change is tried again after gateRetryMin, doubling up to gateRetryMax.
	gateRetryMin = 10 * time.Second
	gateRetryMax = 5 * time.Minute
)

// Activation configures the gate (--activation-timeout, --activation-settle). A Reconciler without one has no gate
// (tests that do not play agentgateway); no flag turns it off.
type Activation struct {
	Timeout time.Duration
	Settle  time.Duration
	Gateway string        // the Gateway whose NACK Events count; "": ambit
	Poll    time.Duration // 0: 1 s
	// Sleep waits (nil: a timer); tests move a fake clock.
	Sleep func(context.Context, time.Duration) error
}

// Check refuses a timeout of 0 or less (many tools read 0 as "no limit"; here it would be no gate) and a negative
// settle time.
func (a *Activation) Check() error {
	if a.Timeout <= 0 {
		return fmt.Errorf("--activation-timeout must be more than 0 (got %s)", a.Timeout)
	}
	if a.Settle < 0 {
		return fmt.Errorf("--activation-settle must not be negative (got %s)", a.Settle)
	}
	return nil
}

// gated is one object a step wrote, at the generation the write returned.
type gated struct {
	kind, name string
	generation int64
	changed    bool // the write created it or changed its spec
	// acceptedOnly: the policy's target is not generated yet, so it cannot be attached; waiting for Attached would last
	// until the timeout (#431). Accepted (and so an Invalid verdict) still counts.
	acceptedOnly bool
	// attachWait: agentgateway has the policy as not attached while its backend is now generated (awaitsAttachment): the
	// step waits for it like for a written object, but it is not a fresh write (a retry still checks once).
	attachWait bool
}

// stalledError is a step that agentgateway did not apply: the change stops there. objects are the objects that
// agentgateway rejected (<Kind>/<name>, Ambit's kinds), when the NACK names any.
type stalledError struct {
	msg     string
	objects []string
}

func (e *stalledError) Error() string { return e.msg }

func (r *Reconciler) sleep(ctx context.Context, d time.Duration) error {
	if r.Activation.Sleep != nil {
		return r.Activation.Sleep(ctx, d)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// nackSeen is the NACK Events on the Gateway before a write, by name, with their count.
type nackSeen map[string]int32

// nacksSeen lists the NACK Events on the Gateway now; a gate after the write fails on any other one, or on a higher
// count (the recorder folds a repeated NACK into the same Event). Clocks are not compared: the recorder stores whole
// seconds, and a NACK in the same second as the write would look older than it.
// Best effort: the recorder's spam filter (per object, 25 at once, then one per 5 minutes) can drop a NACK Event.
func (r *Reconciler) nacksSeen(ctx context.Context) (nackSeen, error) {
	nacks, err := r.nacks(ctx)
	if err != nil {
		return nil, err
	}
	seen := nackSeen{}
	for _, e := range nacks {
		seen[e.Name] = e.Count
	}
	return seen, nil
}

func (r *Reconciler) nacks(ctx context.Context) ([]corev1.Event, error) {
	var events corev1.EventList
	// The API server filters by reason (a field selector), so a namespace full of other Events is not read on
	// every poll. The kind and name are checked below.
	if err := r.Live.List(ctx, &events, client.InNamespace(r.Namespace), client.MatchingFields{"reason": nackReason}); err != nil {
		return nil, err
	}
	gw := r.Activation.Gateway
	if gw == "" {
		gw = "ambit"
	}
	var out []corev1.Event
	for _, e := range events.Items {
		// The public Gateway (frontDoor.enabled) has proxies of its own; one of them can reject what the other accepted.
		if e.Type == corev1.EventTypeWarning && e.Reason == nackReason && e.InvolvedObject.Kind == "Gateway" &&
			(e.InvolvedObject.Name == gw || (r.PublicGateway != "" && e.InvolvedObject.Name == r.PublicGateway)) {
			out = append(out, e)
		}
	}
	return out, nil
}

// gate waits until every object is active, polling, for up to Activation.Timeout; then the settle time. seen is
// the NACK Events before the write;
// timeout 0 checks once (the retry of a stopped step). Every poll first applies what must not wait (urgent).
func (r *Reconciler) gate(ctx context.Context, objs []gated, seen nackSeen, timeout time.Duration) error {
	if len(objs) == 0 {
		return nil
	}
	poll := r.Activation.Poll
	if poll <= 0 {
		poll = time.Second
	}
	deadline := r.now().Add(timeout)
	for {
		if err := r.urgent(ctx); err != nil {
			return err
		}
		waiting, err := r.activated(ctx, objs, seen)
		if err != nil {
			return err
		}
		if waiting == "" {
			log.FromContext(ctx).Info("agentgateway accepted the step; waiting the settle time", "settle", r.Activation.Settle.String())
			// Offboarding and deletions must not wait for the settle time: apply them on every poll.
			for end := r.now().Add(r.Activation.Settle); r.now().Before(end); {
				if err := r.sleepWatching(ctx, min(poll, end.Sub(r.now()))); err != nil {
					return r.lastLook(ctx, err, objs, seen)
				}
				if err := r.urgent(ctx); err != nil {
					return err
				}
			}
			return nil
		}
		if !r.now().Before(deadline) {
			return &stalledError{msg: waiting}
		}
		if err := r.sleepWatching(ctx, poll); err != nil {
			return r.lastLook(ctx, err, objs, seen)
		}
	}
}

// lastLook: a wait that ends because a rule was revoked looks once more for a NACK or an Invalid verdict on what it
// waited for. The next pass takes a new NACK baseline, so one that arrived since the last poll would be lost (#430).
func (r *Reconciler) lastLook(ctx context.Context, err error, objs []gated, seen nackSeen) error {
	if !errors.Is(err, errRulesRevoked) {
		return err
	}
	var st *stalledError
	if _, aerr := r.activated(ctx, objs, seen); errors.As(aerr, &st) {
		return aerr
	}
	return err // also when the look itself failed to read: the carried objects must still be saved
}

// activated returns "" when every object is active, or what it waits for. A NACK or an Invalid verdict on the
// written generation is a *stalledError at once.
func (r *Reconciler) activated(ctx context.Context, objs []gated, seen nackSeen) (string, error) {
	nacks, err := r.nacks(ctx)
	if err != nil {
		return "", err
	}
	var fresh []corev1.Event
	for _, e := range nacks {
		if n, ok := seen[e.Name]; !ok || e.Count > n {
			fresh = append(fresh, e)
		}
	}
	if len(fresh) > 0 {
		return "", r.nackStall(ctx, fresh)
	}
	first := ""
	for _, g := range objs {
		o := &unstructured.Unstructured{}
		o.SetGroupVersionKind(AgentgatewayPolicyGVK.GroupVersion().WithKind(g.kind))
		if err := r.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: g.name}, o); err != nil {
			if !apierrors.IsNotFound(err) {
				return "", err
			}
			// Not in the cache. Gone from the API server too: deleted after the write (deleting a Model removes its
			// AgentgatewayModel), so there is nothing left to apply. Otherwise the cache has not caught up yet.
			live := &unstructured.Unstructured{}
			live.SetGroupVersionKind(AgentgatewayPolicyGVK.GroupVersion().WithKind(g.kind))
			if err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: g.name}, live); apierrors.IsNotFound(err) {
				if g.kind == AgentgatewayPolicyGVK.Kind && g.name == AccessLogPolicy {
					// Deleted by someone: urgent writes it again on the next poll, and the step must not pass
					// until agentgateway has accepted that one. (A race: urgent can run just before the delete
					// reaches the cache, and this check just after.)
					if first == "" {
						first = fmt.Sprintf("waiting for agentgateway to apply %s/%s generation %d: the object is missing", g.kind, g.name, g.generation)
					}
				}
				continue
			} else if err != nil {
				return "", err
			}
			o = nil
		}
		waiting, invalid := activationOf(o, g)
		if invalid {
			return "", &stalledError{msg: waiting}
		}
		if first == "" {
			first = waiting
		}
	}
	return first, nil
}

// reasonMax bounds the gateway's reason in the stop message: a proxy error can quote the bad input. The Event keeps
// the whole text.
const reasonMax = 300

// nackStall is the stop for new NACK Events. The Event text is the proxy's NACK: a JSON array with one entry per
// rejected resource (see rejectedOf), so the rejected objects are the Ambit-generated AgentgatewayModels named by an
// entry's key. agentgateway rejects the whole update, so the rejected object need not be one this change wrote.
func (r *Reconciler) nackStall(ctx context.Context, events []corev1.Event) *stalledError {
	var models unstructured.UnstructuredList
	models.SetGroupVersionKind(AgentgatewayModelGVK)
	listed := true
	if err := r.Live.List(ctx, &models, client.InNamespace(r.Namespace)); err != nil {
		log.FromContext(ctx).Error(err, "list the models to name the rejected object")
		listed = false
	}
	var objects, reasons []string
	for _, e := range events {
		names, reason := rejectedOf(e.Message, r.Namespace)
		if reason = boundedReason(reason); !slices.Contains(reasons, reason) {
			reasons = append(reasons, reason)
		}
		for _, m := range models.Items {
			owner := controllerOwner(&m)
			if owner == "" || !slices.Contains(names, m.GetName()) || slices.Contains(objects, owner) {
				continue
			}
			objects = append(objects, owner)
		}
	}
	slices.Sort(objects)
	reason := strings.Join(reasons, "; ")
	if len(objects) == 0 {
		why := "agentgateway does not say which object"
		if !listed {
			why = "the controller could not work out which object (listing the Models failed; see the controller log)"
		}
		return &stalledError{msg: fmt.Sprintf("a gateway pod rejected the update (%s): %s. %s; check the provider secret of each Model.", nackReason, reason, why)}
	}
	each, step := objects[0], "Check the provider secret of "+objects[0]+", or remove the Model."
	if len(objects) > 1 {
		each = strings.Join(objects[:len(objects)-1], ", ") + " and " + objects[len(objects)-1]
		step = "Check the provider secret of each rejected Model, or remove the Model."
	}
	if slices.ContainsFunc(objects, func(o string) bool { return strings.HasPrefix(o, "ModelRouter/") }) {
		step = "Check the lines of each rejected ModelRouter and the provider secret of each rejected Model, or remove the object."
	}
	return &stalledError{msg: fmt.Sprintf("agentgateway rejected %s: %s. %s", each, reason, step), objects: objects}
}

func boundedReason(s string) string {
	if r := []rune(s); len(r) > reasonMax {
		return string(r[:reasonMax]) + "…"
	}
	return s
}

// rejectedOf reads a NACK text. agentgateway sends a JSON array of {"key", "error" or "warn"}, one entry per
// resource with a problem, the key being "<kind>/<namespace>/<name>", for example "backend/default/bad-gcp" or
// "model/default/gpt-5-mini" (crates/xds/src/client.rs:76-82 and :715, crates/agentgateway/src/store/binds.rs:2603
// and :2973). names are the resource names in namespace; reason is "key: text" per entry. A text in another format
// names nothing and is the reason as it is: the caller then gives the generic message. Only "error" entries name a
// resource: since agentgateway v1.7.0 a NACK carries warnings only next to an error (upstream #3953), and a resource
// with a warning was applied.
func rejectedOf(text, namespace string) (names []string, reason string) {
	var entries []struct{ Key, Error, Warn string }
	if json.Unmarshal([]byte(text), &entries) != nil || len(entries) == 0 {
		return nil, text
	}
	var parts []string
	for _, e := range entries {
		parts = append(parts, e.Key+": "+cmp.Or(e.Error, e.Warn))
		if kind, rest, _ := strings.Cut(e.Key, "/"); e.Error != "" && (kind == "backend" || kind == "model") {
			if ns, name, ok := strings.Cut(rest, "/"); ok && ns == namespace && name != "" {
				names = append(names, name)
			}
		}
	}
	return names, strings.Join(parts, "; ")
}

// activationOf checks agentgateway's verdict on one object: every entry of its controller in status.ancestors (a
// policy: Accepted and Attached) or status.parents (a model: Accepted) true at the written generation or later.
func activationOf(o *unstructured.Unstructured, g gated) (waiting string, invalid bool) {
	prefix := fmt.Sprintf("waiting for agentgateway to apply %s/%s generation %d: ", g.kind, g.name, g.generation)
	if o == nil {
		return prefix + "the object is missing", false
	}
	field, types := "ancestors", []string{"Accepted", "Attached"}
	if g.kind == "AgentgatewayModel" {
		field, types = "parents", []string{"Accepted"}
	}
	if g.acceptedOnly {
		types = []string{"Accepted"}
	}
	entries, _, _ := unstructured.NestedSlice(o.Object, "status", field)
	seen := false
	for _, e := range entries {
		em, _ := e.(map[string]any)
		if em["controllerName"] != agentgatewayController {
			continue
		}
		seen = true
		conds, _ := em["conditions"].([]any)
		for _, typ := range types {
			c := findCond(conds, typ)
			var detail string
			switch {
			case c == nil:
				detail = typ + " is missing"
			case observed(c) < g.generation:
				detail = fmt.Sprintf("%s is %v (%v: %v) for generation %d", typ, c["status"], c["reason"], c["message"], observed(c))
			case g.acceptedOnly && typ == "Accepted" && c["status"] == "True" && c["reason"] != "Valid":
				// PartiallyValid: agentgateway built the policy with translation errors and does not attach it
				detail = fmt.Sprintf("%s is %v (%v: %v)", typ, c["status"], c["reason"], c["message"])
			case c["status"] != "True":
				detail = fmt.Sprintf("%s is %v (%v: %v)", typ, c["status"], c["reason"], c["message"])
				if c["status"] == "False" && c["reason"] == "Invalid" {
					return prefix + detail, true
				}
			default:
				continue
			}
			if waiting == "" {
				waiting = prefix + detail
			}
		}
	}
	if !seen {
		return prefix + types[0] + " is missing", false
	}
	return waiting, false
}

// lagging: agentgateway reported this object, but for an older generation (not translated yet).
func lagging(o *unstructured.Unstructured) bool {
	for _, field := range []string{"ancestors", "parents"} {
		entries, _, _ := unstructured.NestedSlice(o.Object, "status", field)
		for _, e := range entries {
			em, _ := e.(map[string]any)
			conds, _ := em["conditions"].([]any)
			if em["controllerName"] != agentgatewayController {
				continue
			}
			for _, c := range conds {
				if cm, _ := c.(map[string]any); cm != nil && observed(cm) < o.GetGeneration() {
					return true
				}
			}
		}
	}
	return false
}

func findCond(conds []any, typ string) map[string]any {
	for _, c := range conds {
		if cm, _ := c.(map[string]any); cm != nil && cm["type"] == typ {
			return cm
		}
	}
	return nil
}

func observed(c map[string]any) int64 {
	switch v := c["observedGeneration"].(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	}
	return 0
}

// step is one write of a mode switch or rules change.
type step struct {
	name  string
	write func() ([]gated, error)
}

// stalledStep remembers what a stopped step wrote, so the retry waits for it although it writes nothing new.
type stalledStep struct {
	step string
	seen nackSeen
	objs []gated
}

// pending is what ambit-access-mode shows while a change is not active yet.
type pending struct {
	Mode         string `json:"mode"`
	RulesVersion string `json:"rulesVersion"`
	Step         string `json:"step"`
	Error        string `json:"error,omitempty"`
	// Objects are the objects agentgateway rejected (<Kind>/<name>), when Error is a rejection that names them.
	Objects []string `json:"objects,omitempty"`
}

// runSteps writes each step in order. When changing (the mode or the rules version differs from the published
// one), each step waits for the gate before the next one runs. It returns the stopped step's error, or nil when
// every step ran (the caller then publishes); ran tells which steps ran.
func (r *Reconciler) runSteps(ctx context.Context, steps []step, changing bool, target pending) (stall *stalledError, ran map[string]bool, err error) {
	ran = map[string]bool{}
	if changing {
		if err := r.urgent(ctx); err != nil {
			return nil, ran, err
		}
	} else {
		r.applyOffboarding(ctx) // audit-only mode writes the access log first: its failure must not hold this back
		// A pass that is not a change of the rules can still change which Models share a wire name (an edited spec.model): the narrower capture filter is
		// written before the step that writes the Models to the gateway, as urgent() does in a change (#928).
		r.captureSync(ctx)
	}
	for _, s := range steps {
		var seen nackSeen
		if changing {
			if seen, err = r.nacksSeen(ctx); err != nil {
				return nil, ran, err
			}
		}
		objs, err := s.write()
		var notWritten *stalledError
		if err != nil && !errors.As(err, &notWritten) {
			return nil, ran, err
		}
		ran[s.name] = true
		if !changing {
			continue
		}
		var wait []gated
		remembered := map[string]bool{}
		if r.stalled != nil && r.stalled.step == s.name {
			for _, g := range r.stalled.objs {
				remembered[g.kind+"/"+g.name] = true
			}
		}
		anyChanged := false
		for _, g := range objs {
			switch {
			case g.changed, r.carried[g.kind+"/"+g.name]:
				anyChanged = true
			case remembered[g.kind+"/"+g.name], g.attachWait:
			default:
				o := &unstructured.Unstructured{}
				o.SetGroupVersionKind(AgentgatewayPolicyGVK.GroupVersion().WithKind(g.kind))
				if err := r.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: g.name}, o); err != nil || !lagging(o) {
					continue
				}
			}
			wait = append(wait, g)
		}
		timeout := r.Activation.Timeout
		if !anyChanged && r.stalled != nil && r.stalled.step == s.name {
			seen = r.stalled.seen // a NACK seen for the stopped write still counts
			// A retry checks once: waiting the whole timeout again on every pass would hold up the rest of the pass.
			timeout = 0
		}
		target.Step, target.Error, target.Objects = s.name, "", nil
		if err := r.setPending(ctx, &target); err != nil {
			return nil, ran, err
		}
		log.FromContext(ctx).Info("change step written; waiting for agentgateway", "step", s.name, "mode", target.Mode, "rulesVersion", target.RulesVersion)
		if notWritten != nil { // a write the API server refused stops the change like a gate that does not pass
			err = notWritten
		} else {
			err = r.gate(ctx, wait, seen, timeout)
		}
		if errors.Is(err, errRulesRevoked) {
			// The next pass starts again: what this step still waited for (a grant that was written) is waited for
			// there too, with the whole timeout, also when its spec is unchanged and agentgateway has no status yet.
			if r.carried == nil {
				r.carried = map[string]bool{}
			}
			for _, g := range wait {
				r.carried[g.kind+"/"+g.name] = true
			}
		}
		if err != nil {
			var st *stalledError
			if !errors.As(err, &st) {
				return nil, ran, err
			}
			r.stalled, r.carried = &stalledStep{step: s.name, seen: seen, objs: wait}, nil
			target.Error, target.Objects = st.msg, st.objects
			if err := r.setPending(ctx, &target); err != nil {
				return nil, ran, err
			}
			return st, ran, nil
		}
		log.FromContext(ctx).Info("change step active in the gateway", "step", s.name, "mode", target.Mode, "rulesVersion", target.RulesVersion)
	}
	r.stalled, r.carried = nil, nil
	return nil, ran, nil
}

// retryStalled is how long until a stopped change is tried again (doubling, up to gateRetryMax).
func (r *Reconciler) retryStalled() time.Duration {
	r.gateRetry = min(max(2*r.gateRetry, gateRetryMin), gateRetryMax)
	return r.gateRetry
}

// setPending writes (nil: removes) the pending entry of ambit-access-mode.
func (r *Reconciler) setPending(ctx context.Context, p *pending) error {
	return r.updateMode(ctx, func(d map[string]string) {
		delete(d, "pending")
		if p != nil {
			b, _ := json.Marshal(p)
			d["pending"] = string(b)
		}
	})
}
