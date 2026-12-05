package controller

import (
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/ext"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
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
	})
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
	if LimitFields(nil) != nil {
		t.Error("no Budget: no fields")
	}
}
