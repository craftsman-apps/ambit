package controller

import (
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
