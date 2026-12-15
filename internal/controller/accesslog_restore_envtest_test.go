package controller

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// #887: after a restart that finds a rule change waiting at the gate (listsKnown false), a deleted access-log policy is written again at
// once (it is evidence), with the mode and the rules version in force, but without any field that is made from the rules of the
// change: the audit fields, the limit fields and the refusal reasons of this pass belong to rules that are not in force yet. The steps of
// the change write the rest.
func TestDeletedAccessLogIsWrittenAgainWithoutTheFieldsOfPendingRules(t *testing.T) {
	const pendingMark = "pending-rule-marker"
	for _, known := range []bool{false, true} {
		name := "rules waiting at the gate"
		if known {
			name = "same rules"
		}
		t.Run(name, func(t *testing.T) {
			g := newAttachRig(t, "ambit-restore-"+map[bool]string{false: "pending", true: "same"}[known])
			ctx := t.Context()
			// The policy in force before the restart: audit mode, the rules of before, a would-refuse field.
			inForce := []any{map[string]any{"name": "ambit.wouldRefuse", "expression": `"rule-before"`}}
			if _, err := g.r.writeAccessLog(ctx, "audit", "rules-before", inForce); err != nil {
				t.Fatal(err)
			}
			g.restart()
			g.r.Capture.Enabled = false
			// What the restarted pass holds: the state restored from the published values, and the refusal reasons and limit fields of the
			// rules of this pass. The fields of this pass are not kept in the restored state while other rules wait (reconciler.go).
			g.r.refusal = &refusalStatic{
				private: RefusalInput{Enforce: true, MCPExpr: pendingMark, MCPScope: "true"},
				public:  RefusalInput{Enforce: true, Public: true, MCPExpr: pendingMark, MCPScope: "true"},
				limits:  []any{map[string]any{"name": "ambit.limit", "expression": `"` + pendingMark + `"`}},
			}
			g.r.accessLog = &logState{mode: "audit", rulesVersion: "rules-before", listsKnown: known, listsUnread: known, captureFP: captureFPUnknown}
			if known {
				g.r.accessLog.fields = inForce
				g.r.accessLog.refusal = g.r.refusal // a restart with the same rules keeps the reasons of this pass (reconciler.go)
			}
			for _, pol := range []string{AccessLogPolicy, PublicAccessLogPolicy} {
				p := &unstructured.Unstructured{}
				p.SetGroupVersionKind(AgentgatewayPolicyGVK)
				p.SetNamespace(g.ns)
				p.SetName(pol)
				if err := envClient.Delete(ctx, p); err != nil {
					t.Fatal(err)
				}
			}
			if err := g.r.urgent(ctx); err != nil {
				t.Fatal(err)
			}
			for _, pol := range []string{AccessLogPolicy, PublicAccessLogPolicy} {
				p, err := genGet(ctx, g.ns, "AgentgatewayPolicy", pol)
				if err != nil {
					t.Fatalf("%s is not written again within one pass: %v", pol, err)
				}
				got := attributes(p)
				if pol == AccessLogPolicy && got["ambit.accessMode"] != `"audit"` || got["ambit.rulesVersion"] != `"rules-before"` {
					t.Errorf("%s: mode %s, rules version %s: want the ones in force", pol, got["ambit.accessMode"], got["ambit.rulesVersion"])
				}
				b, _ := json.Marshal(p.Object["spec"])
				_, wouldRefuse := got["ambit.wouldRefuse"]
				if known {
					if pol == AccessLogPolicy && !wouldRefuse {
						t.Errorf("%s: the fields of the rules in force are lost with the same rules", pol)
					}
					continue
				}
				if wouldRefuse || strings.Contains(string(b), pendingMark) || got[RefusalAttr] != "" || got["ambit.limit"] != "" {
					t.Errorf("%s carries a field of rules that are not in force yet: %v", pol, got)
				}
			}
			if g.r.accessLog.listsKnown != known {
				t.Errorf("the state says listsKnown=%v after the write, want %v: the steps of the waiting change write the rest", g.r.accessLog.listsKnown, known)
			}
			if g.r.refusal == nil || g.r.refusal.private.MCPExpr != pendingMark {
				t.Errorf("the refusal reasons of the pass were not given back: %+v", g.r.refusal)
			}
			// Nothing else writes the policy before the steps: another pass of the same state leaves it alone.
			before, _ := genGet(ctx, g.ns, "AgentgatewayPolicy", AccessLogPolicy)
			if err := g.r.urgent(ctx); err != nil {
				t.Fatal(err)
			}
			after, _ := genGet(ctx, g.ns, "AgentgatewayPolicy", AccessLogPolicy)
			if before.GetResourceVersion() != after.GetResourceVersion() {
				t.Errorf("the policy was written again while it existed")
			}
		})
	}
}

func refusalWithLimit(mark string) *refusalStatic {
	return &refusalStatic{
		private: RefusalInput{Enforce: true, MCPExpr: mark, MCPScope: "true"},
		public:  RefusalInput{Enforce: true, Public: true, MCPExpr: mark, MCPScope: "true"},
		limits:  []any{map[string]any{"name": "ambit.limit", "expression": `"` + mark + `"`}},
	}
}

func deletePolicy(t *testing.T, ns, name string) {
	t.Helper()
	p := &unstructured.Unstructured{}
	p.SetGroupVersionKind(AgentgatewayPolicyGVK)
	p.SetNamespace(ns)
	p.SetName(name)
	if err := envClient.Delete(t.Context(), p); err != nil {
		t.Fatal(err)
	}
}

// Only the policy that is missing is written again: the other one keeps the fields it has (the front door's policy and the private one are
// separate Gateways, and one of them may still serve under the audit rules in force).
func TestRestoreWritesOnlyTheMissingPolicy(t *testing.T) {
	g := newAttachRig(t, "ambit-restore-one")
	ctx := t.Context()
	inForce := []any{map[string]any{"name": "ambit.wouldRefuse", "expression": `"rule-before"`}}
	g.r.refusal = refusalWithLimit("in-force-marker")
	if _, err := g.r.writeAccessLog(ctx, "audit", "rules-before", inForce); err != nil {
		t.Fatal(err)
	}
	g.restart()
	g.r.Capture.Enabled = false
	g.r.refusal = refusalWithLimit("pending-rule-marker")
	g.r.accessLog = &logState{mode: "audit", rulesVersion: "rules-before", listsKnown: false, captureFP: captureFPUnknown}
	before, _ := genGet(ctx, g.ns, "AgentgatewayPolicy", AccessLogPolicy)
	deletePolicy(t, g.ns, PublicAccessLogPolicy)
	if err := g.r.urgent(ctx); err != nil {
		t.Fatal(err)
	}
	after, _ := genGet(ctx, g.ns, "AgentgatewayPolicy", AccessLogPolicy)
	if before.GetResourceVersion() != after.GetResourceVersion() || attributes(after)["ambit.wouldRefuse"] == "" {
		t.Errorf("the private policy that was not missing was written again: %v", attributes(after))
	}
	pub, err := genGet(ctx, g.ns, "AgentgatewayPolicy", PublicAccessLogPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(pub.Object["spec"]); strings.Contains(string(b), "pending-rule-marker") || attributes(pub)["ambit.rulesVersion"] != `"rules-before"` {
		t.Errorf("the restored public policy: %v", attributes(pub))
	}
}

// With the same rules known, a change that waits at the gate has already replaced the pass's refusal reasons. The restored policy has the
// reasons it was written with, next to the rules version it was written with.
func TestRestoreKeepsTheReasonsOfTheRulesInForceWhileAChangeWaits(t *testing.T) {
	g := newAttachRig(t, "ambit-restore-reasons")
	g.r.Capture.Enabled = false
	ctx := t.Context()
	g.r.refusal = refusalWithLimit("in-force-marker")
	if _, err := g.r.writeAccessLog(ctx, "enforce", "rules-a", nil); err != nil {
		t.Fatal(err)
	}
	g.r.refusal = refusalWithLimit("pending-rule-marker") // the pass of rules B: the gate waits
	deletePolicy(t, g.ns, AccessLogPolicy)
	if err := g.r.urgent(ctx); err != nil {
		t.Fatal(err)
	}
	p, err := genGet(ctx, g.ns, "AgentgatewayPolicy", AccessLogPolicy)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(p.Object["spec"])
	if strings.Contains(string(b), "pending-rule-marker") || !strings.Contains(string(b), "in-force-marker") || attributes(p)["ambit.rulesVersion"] != `"rules-a"` {
		t.Errorf("the restored policy mixes the rules in force with the reasons of the change that waits: %v", attributes(p))
	}
	if g.r.refusal.limits[0].(map[string]any)["expression"] != `"pending-rule-marker"` {
		t.Errorf("the pass's refusal reasons were not given back")
	}
}

// The reads of the refusal lists do not hold back a restore that writes no reasons.
func TestRestoreDoesNotNeedTheRefusalLists(t *testing.T) {
	g := newAttachRig(t, "ambit-restore-lists")
	g.r.Capture.Enabled = false
	ctx := t.Context()
	if _, err := g.r.writeAccessLog(ctx, "enforce", "rules-a", nil); err != nil {
		t.Fatal(err)
	}
	g.restart()
	g.r.Capture.Enabled = false
	g.r.Live = failListsRead{envClient}
	g.r.refusal = refusalWithLimit("pending-rule-marker")
	g.r.accessLog = &logState{mode: "enforce", rulesVersion: "rules-a", listsKnown: false, captureFP: captureFPUnknown}
	deletePolicy(t, g.ns, AccessLogPolicy)
	if err := g.r.urgent(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := genGet(ctx, g.ns, "AgentgatewayPolicy", AccessLogPolicy); err != nil {
		t.Fatalf("the policy was not written again: %v", err)
	}
}

// failListsRead fails the reads of the offboarded and stopped lists.
type failListsRead struct{ client.Reader }

func (f failListsRead) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if key.Name == OffboardedConfigMap || key.Name == StopsConfigMap {
		return errors.New("forbidden")
	}
	return f.Reader.Get(ctx, key, obj, opts...)
}

// F6: a state that is known but keeps no refusal reasons is not paired with the reasons of the pass (they may be those of a change that
// waits): the missing policy is written without any field, like a state that is not known.
func TestRestoreWithNoKeptReasonsTakesNoReasonsFromThePass(t *testing.T) {
	g := newAttachRig(t, "ambit-restore-noreasons")
	ctx := t.Context()
	if _, err := g.r.writeAccessLog(ctx, "audit", "rules-before", nil); err != nil {
		t.Fatal(err)
	}
	g.restart()
	g.r.Capture.Enabled = false
	g.r.refusal = refusalWithLimit("pending-rule-marker")
	g.r.accessLog = &logState{mode: "audit", rulesVersion: "rules-before", listsKnown: true, captureFP: captureFPUnknown}
	deletePolicy(t, g.ns, AccessLogPolicy)
	if err := g.r.urgent(ctx); err != nil {
		t.Fatal(err)
	}
	p, err := genGet(ctx, g.ns, "AgentgatewayPolicy", AccessLogPolicy)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(p.Object["spec"])
	if got := attributes(p); strings.Contains(string(b), "pending-rule-marker") || got["ambit.limit"] != "" || got[RefusalAttr] != "" {
		t.Errorf("the restored policy carries the reasons of the pass: %v", got)
	}
	// A rewrite of a state with no reasons writes none either.
	g.r.accessLog = &logState{mode: "audit", rulesVersion: "rules-before", listsKnown: true, captureFP: captureFPUnknown}
	if err := g.r.rewriteAccessLog(ctx); err != nil {
		t.Fatal(err)
	}
	p, _ = genGet(ctx, g.ns, "AgentgatewayPolicy", AccessLogPolicy)
	if b, _ := json.Marshal(p.Object["spec"]); strings.Contains(string(b), "pending-rule-marker") {
		t.Errorf("the rewritten policy carries the reasons of the pass")
	}
}
