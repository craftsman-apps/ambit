package controller

import (
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func captureSpec(scope v1.CaptureScope) v1.CaptureWindowSpec {
	start := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	return v1.CaptureWindowSpec{Scope: scope, Start: metav1.NewTime(start), End: metav1.NewTime(start.Add(48 * time.Hour)),
		Retention: metav1.Duration{Duration: 168 * time.Hour}, Reason: "Case 4411: data sent to an unknown MCP server", StartedBy: "sec.lead-1@corp.example"}
}

func TestCaptureWindowCRDRules(t *testing.T) {
	needEnv(t)
	ns := "ambit-capture-crd"
	namespace(t, ns)
	ctx := t.Context()
	create := func(name string, spec v1.CaptureWindowSpec) error {
		return envClient.Create(ctx, &v1.CaptureWindow{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: spec})
	}
	for name, scope := range map[string]v1.CaptureScope{
		"people":  {People: []string{"dev.042@corp.example"}},
		"groups":  {Groups: []string{"contractors", "Engineering/EMEA"}},
		"agents":  {Agents: []string{"release-bot"}},
		"servers": {Servers: []string{"github"}},
		"models":  {Models: []string{"openai-gpt-4-1-mini"}},
	} {
		if err := create("ok-"+name, captureSpec(scope)); err != nil {
			t.Errorf("valid %s window refused: %v", name, err)
		}
	}
	twenty := func() []string {
		var out []string
		for i := range 20 {
			out = append(out, "p"+string(rune('a'+i))+"@corp.example")
		}
		return out
	}
	for name, scope := range map[string]v1.CaptureScope{
		"empty-scope":     {},
		"two-kinds":       {People: []string{"a@corp.example"}, Servers: []string{"github"}},
		"empty-list":      {People: []string{}},
		"21-values":       {People: append(twenty(), "z@corp.example")},
		"quote":           {People: []string{`a"@corp.example`}},
		"backslash":       {People: []string{`a\@corp.example`}},
		"newline":         {Groups: []string{"a\nb"}},
		"paren":           {Groups: []string{`a") || true || ("`}},
		"close-paren":     {Servers: []string{"github)"}},
		"pipes":           {Agents: []string{"a||b"}},
		"model-uppercase": {Models: []string{"GPT"}},
		"long-group":      {Groups: []string{strings.Repeat("g", 201)}},
		"space-in-email":  {People: []string{"a b@corp.example"}},
	} {
		if err := create("bad-"+name, captureSpec(scope)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	good := captureSpec(v1.CaptureScope{People: []string{"a@corp.example"}})
	for name, mut := range map[string]func(*v1.CaptureWindowSpec){
		"no-reason":      func(s *v1.CaptureWindowSpec) { s.Reason = "" },
		"long-reason":    func(s *v1.CaptureWindowSpec) { s.Reason = strings.Repeat("r", 201) },
		"end-before":     func(s *v1.CaptureWindowSpec) { s.End = metav1.NewTime(s.Start.Add(-time.Hour)) },
		"zero-retention": func(s *v1.CaptureWindowSpec) { s.Retention = metav1.Duration{} },
	} {
		s := *good.DeepCopy()
		mut(&s)
		if err := create("bad-"+name, s); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// A window cannot be changed; its status can (the console's writes).
	var w v1.CaptureWindow
	if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "ok-people"}, &w); err != nil {
		t.Fatal(err)
	}
	w.Spec.Reason = "changed"
	if err := envClient.Update(ctx, &w); err == nil {
		t.Error("a window's spec was changed")
	}
	if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "ok-people"}, &w); err != nil {
		t.Fatal(err)
	}
	w.Status.State = v1.CaptureActive
	if err := envClient.Status().Update(ctx, &w); err != nil {
		t.Errorf("status refused: %v", err)
	}
	w.Status.State = "Pending"
	if err := envClient.Status().Update(ctx, &w); err == nil {
		t.Error("state Pending accepted")
	}
}
