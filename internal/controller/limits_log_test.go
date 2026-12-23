package controller

import (
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/ext"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func limitBudget(name, group string, spec func(*v1.BudgetSpec)) v1.Budget {
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1.BudgetSpec{Group: group}}
	spec(&b.Spec)
	return b
}

// #564 G9: the number the ratelimit service reports (x-ratelimit-limit, copied to metadata.ambitLimit by the chart) is mapped back
// to the Budget limit that has it, among the limits of the person's own groups.
func TestLimitFieldsNameTheLimitThatRefused(t *testing.T) {
	env, err := cel.NewEnv(ext.Strings(), cel.Variable("apiKey", cel.DynType), cel.Variable("jwt", cel.DynType), cel.Variable("metadata", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	fields := LimitFields([]v1.Budget{
		limitBudget("eng", "eng", func(s *v1.BudgetSpec) {
			s.GroupRequestsPerDay = ptr.To[int64](100)  // the service's number: 99
			s.UserRequestsPerMinute = ptr.To[int64](10) // 10
			s.GroupDollarsPerDay = "5"                  // 500000 units of $0.00001
		}),
		limitBudget("sales", "sales", func(s *v1.BudgetSpec) {
			s.UserRequestsPerDay = ptr.To[int64](11) // 10: the number of eng's per-minute limit
			s.UserDollarsPerDay = "0.5"
		}),
		limitBudget("ops", "ops", func(s *v1.BudgetSpec) { s.GroupRequestsPerDay = ptr.To[int64](100) }), // same number as eng's, another group
		// $5 a month is 50000 units of $0.0001, the number of sales' $0.50 a day: the month's number is 50001.
		limitBudget("qa", "qa", func(s *v1.BudgetSpec) {
			s.GroupDollarsPerMonth = "5"
			s.UserDollarsPerMonth = "40"
			s.GroupDollarsPerWeek = "3"
			s.UserDollarsPerWeek = "1"
		}),
	}, nil)
	if len(fields) != 2 {
		t.Fatalf("%d fields", len(fields))
	}
	eval := func(attr int, limit string, groups ...any) string {
		t.Helper()
		expr := fields[attr].(map[string]any)["expression"].(string)
		ast, iss := env.Compile(expr)
		if iss.Err() != nil {
			t.Fatalf("does not compile: %v\n%s", iss.Err(), expr)
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatal(err)
		}
		meta := map[string]any{}
		if limit != "" {
			meta["ambitLimit"] = limit
		}
		v, _, err := prg.Eval(map[string]any{"apiKey": map[string]any{"keyId": "k1", "groups": groups}, "jwt": map[string]any{}, "metadata": meta})
		if err != nil {
			t.Fatalf("limit %q: %v", limit, err)
		}
		return v.Value().(string)
	}
	for _, c := range []struct {
		name, limit string
		groups      []any
		kind, group string
	}{
		{"a group's daily request limit", "99", []any{"eng"}, "group:requests:day", "eng"},
		{"another group's limit with the same number is not the person's", "99", []any{"sales"}, "", ""},
		{"two groups with the same limit: both are told", "99", []any{"eng", "ops"}, "group:requests:day", "eng,ops"},
		{"a person's per-minute limit", "10", []any{"eng"}, "user:requests:minute", "eng"},
		{"the same number in two groups: only the person's own", "10", []any{"sales"}, "user:requests:day", "sales"},
		{"a person in both groups gets both limits", "10", []any{"eng", "sales"}, "user:requests:day,user:requests:minute", "eng,sales"},
		{"a group's dollar limit", "500000", []any{"eng"}, "group:dollars:day", "eng"},
		{"a month limit", "50001", []any{"qa", "sales"}, "group:dollars:month", "qa"},
		{"a person's month limit", "400000", []any{"qa"}, "user:dollars:month", "qa"},
		{"a week limit", "300000", []any{"qa"}, "group:dollars:week", "qa"},
		{"a person's week limit", "100000", []any{"qa"}, "user:dollars:week", "qa"},
		{"a person's dollar limit", "50000", []any{"sales"}, "user:dollars:day", "sales"},
		{"a number no Budget has", "7", []any{"eng"}, "", ""},
		{"not a Budget refusal", "", []any{"eng"}, "", ""},
	} {
		if got := eval(0, c.limit, c.groups...); got != c.kind {
			t.Errorf("%s: ambit.limit = %q, want %q", c.name, got, c.kind)
		}
		if got := eval(1, c.limit, c.groups...); got != c.group {
			t.Errorf("%s: ambit.limit_group = %q, want %q", c.name, got, c.group)
		}
	}
	if LimitFields(nil, nil) != nil {
		t.Error("no Budget: no fields")
	}
}

// After a restart that switches the mode, the access log in force is of the other mode and its fields are not known: a change
// of the lists must not write it again (it would drop the audit-mode fields until the steps of the change write the policy).
// A state restored from the same mode, or written by this process, is written again when the lists differ.
func TestSyncRefusalListsWritesOnlyFromAStateItKnows(t *testing.T) {
	ns := "ambit-system"
	base := baseConfigMap(testBase)
	base.Namespace, base.UID = ns, ""
	base.Data["llmHost"], base.Data["mcpHost"] = "llm.example.com", "mcp.example.com"
	off := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: ns}, Data: map[string]string{"emails": `["leaver@example.com"]`}}
	c := fake.NewClientBuilder().WithObjects(base, off).Build()
	in := refusalCatalog(t, true)
	r := &Reconciler{Client: c, Live: c, Namespace: ns, refusal: &refusalStatic{private: in, public: in}}
	policy := func() *unstructured.Unstructured {
		var u unstructured.Unstructured
		u.SetGroupVersionKind(schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: "AgentgatewayPolicy"})
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: AccessLogPolicy}, &u); err != nil {
			return nil
		}
		return &u
	}
	r.accessLog = &logState{mode: "audit", rulesVersion: "v1"} // restored from the other mode: listsKnown is false
	if err := r.syncRefusalLists(t.Context()); err != nil {
		t.Fatal(err)
	}
	if policy() != nil {
		t.Fatal("the access log was written from a state restored from another mode")
	}
	r.accessLog.listsKnown, r.accessLog.listsUnread = true, true // restored from the same mode and rules: written once, whatever the lists are
	r.accessLog.refusal = r.refusal                              // and with the reasons of these rules (reconciler.go keeps them)
	if err := r.syncRefusalLists(t.Context()); err != nil {
		t.Fatal(err)
	}
	p := policy()
	if p == nil || !strings.Contains(attributes(p)[RefusalAttr], "leaver@example.com") {
		t.Fatal("a known state is not written again with the list of the offboarded people")
	}
}

// A state restored from the same mode and rules does not know the lists its policy carries: the first sync writes the policy
// even when the lists read now equal an empty list (the last offboarded person was reinstated while the controller was down).
func TestSyncRefusalListsWritesARestoredStateOnce(t *testing.T) {
	ns := "ambit-system"
	base := baseConfigMap(testBase)
	base.Namespace, base.UID = ns, ""
	base.Data["llmHost"], base.Data["mcpHost"] = "llm.example.com", "mcp.example.com"
	c := fake.NewClientBuilder().WithObjects(base).Build() // no list of offboarded people: the lists are empty
	in := refusalCatalog(t, true)
	in.Offboarded, in.Stopped = nil, Stopped{}
	r := &Reconciler{Client: c, Live: c, Namespace: ns, refusal: &refusalStatic{private: in, public: in}}
	r.accessLog = &logState{mode: "enforce", rulesVersion: "v1", listsKnown: true, listsUnread: true}
	if err := r.syncRefusalLists(t.Context()); err != nil {
		t.Fatal(err)
	}
	var u unstructured.Unstructured
	u.SetGroupVersionKind(schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: "AgentgatewayPolicy"})
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: AccessLogPolicy}, &u); err != nil {
		t.Fatalf("a restored state with the same lists was not written: %v", err)
	}
	if r.accessLog.listsUnread {
		t.Fatal("the lists are still unread after the write")
	}
}
