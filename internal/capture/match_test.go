package capture

import (
	"slices"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func mwindow(name string, scope v1.CaptureScope) v1.CaptureWindow {
	return v1.CaptureWindow{ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:   v1.CaptureWindowSpec{Scope: scope, Start: metav1.NewTime(t0), End: metav1.NewTime(t0.Add(20 * time.Second)), StartedBy: "admin@acme.com"},
		Status: v1.CaptureWindowStatus{State: v1.CaptureActive}}
}

type fakeWindows struct {
	ws   []v1.CaptureWindow
	wire map[string]string
}

func (f fakeWindows) Active() ([]v1.CaptureWindow, map[string]string) { return f.ws, f.wire }

func mcall(mod func(*Call)) Call {
	c := Call{SpanID: "00f067aa0ba902b7", Start: t0.Add(time.Second), Email: "user01@acme.com", Groups: []string{"eng"}, Agent: "coder", Window: "w1"}
	if mod != nil {
		mod(&c)
	}
	return c
}

func TestMatchesScopeKinds(t *testing.T) {
	wire := map[string]string{"gpt-main": "openai/gpt-5", "gpt-fallback": "openai/gpt-5-mini"}
	for name, c := range map[string]struct {
		scope v1.CaptureScope
		call  Call
		want  bool
	}{
		"person":                  {v1.CaptureScope{People: []string{"User01@Acme.com"}}, mcall(nil), true},
		"person, agent of person": {v1.CaptureScope{People: []string{"user01@acme.com"}}, mcall(func(c *Call) { c.Agent = "other-agent" }), true},
		"mixed-case address (the gateway tests the exact text)": {v1.CaptureScope{People: []string{"user01@acme.com"}}, mcall(func(c *Call) { c.Email = "User01@acme.com" }), false},
		"other person":         {v1.CaptureScope{People: []string{"user02@acme.com"}}, mcall(nil), false},
		"no email":             {v1.CaptureScope{People: []string{"user01@acme.com"}}, mcall(func(c *Call) { c.Email = "" }), false},
		"group":                {v1.CaptureScope{Groups: []string{"eng"}}, mcall(nil), true},
		"other group":          {v1.CaptureScope{Groups: []string{"ops"}}, mcall(nil), false},
		"agent":                {v1.CaptureScope{Agents: []string{"coder"}}, mcall(nil), true},
		"other agent":          {v1.CaptureScope{Agents: []string{"reviewer"}}, mcall(nil), false},
		"server":               {v1.CaptureScope{Servers: []string{"github"}}, mcall(func(c *Call) { c.Server = "github" }), true},
		"server, a model call": {v1.CaptureScope{Servers: []string{"github"}}, mcall(nil), false},
		"model, served":        {v1.CaptureScope{Models: []string{"gpt-fallback"}}, mcall(func(c *Call) { c.Model = "openai/gpt-5-mini" }), true},
		"model, client named":  {v1.CaptureScope{Models: []string{"gpt-main"}}, mcall(func(c *Call) { c.Model = "openai/gpt-5-mini" }), false},
	} {
		w := mwindow("w1", c.scope)
		if got := Matches(&w, c.call, wire); got != c.want {
			t.Errorf("%s: Matches = %v", name, got)
		}
	}
}

func TestMatchesIsHalfOpenOnTheCallStart(t *testing.T) {
	w := mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}})
	for name, c := range map[string]struct {
		start time.Time
		want  bool
	}{
		"one second before": {t0.Add(-time.Second), false}, "at start": {t0, true}, "inside": {t0.Add(5 * time.Second), true},
		"last nanosecond": {t0.Add(20*time.Second - 1), true}, "at end": {t0.Add(20 * time.Second), false}, "no start": {time.Time{}, false},
	} {
		if got := Matches(&w, mcall(func(x *Call) { x.Start = c.start }), nil); got != c.want {
			t.Errorf("%s: Matches = %v", name, got)
		}
	}
}

func TestMatchingReasons(t *testing.T) {
	person := mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}})
	stopped := mwindow("w2", v1.CaptureScope{People: []string{"user01@acme.com"}})
	stopped.Status.State = v1.CaptureStopped
	unstarted := mwindow("w3", v1.CaptureScope{People: []string{"user01@acme.com"}})
	unstarted.Spec.StartedBy = ""
	group := mwindow("w4", v1.CaptureScope{Groups: []string{"eng"}})
	ended := mwindow("w5", v1.CaptureScope{People: []string{"user03@acme.com"}}) // another person, so that it does not overlap w1
	ended.Status.State = v1.CaptureEnded
	ws := fakeWindows{ws: []v1.CaptureWindow{person, stopped, unstarted, group, ended}}
	for name, c := range map[string]struct {
		call   Call
		want   int
		reason string
	}{
		"in scope":             {mcall(func(c *Call) { c.Groups = nil }), 1, ""},
		"overlap: two windows": {mcall(nil), 2, ""},
		"no span ID":           {mcall(func(c *Call) { c.SpanID = "" }), 0, NoSpanID},
		"all-zero span ID":     {mcall(func(c *Call) { c.SpanID = "0000000000000000" }), 0, NoSpanID},
		"unknown window":       {mcall(func(c *Call) { c.Window = "w9" }), 0, UnknownWindow},
		"window is stopped":    {mcall(func(c *Call) { c.Window = "w2" }), 0, UnknownWindow},
		// The span of a call that started inside the window arrives after the end, when the call ends: the window is Ended by then.
		"window just ended: the call started inside": {mcall(func(c *Call) { c.Window = "w5"; c.Email = "user03@acme.com"; c.Groups = nil }), 1, ""},
		"window just ended: the call started after": {mcall(func(c *Call) {
			c.Window = "w5"
			c.Email = "user03@acme.com"
			c.Groups = nil
			c.Start = t0.Add(time.Minute)
		}), 0, OutsideWindow},
		"window never started": {mcall(func(c *Call) { c.Window = "w3" }), 0, UnknownWindow},
		"other person":         {mcall(func(c *Call) { c.Email = "user02@acme.com"; c.Groups = nil }), 0, OutsideWindow},
		"outside the time":     {mcall(func(c *Call) { c.Start = t0.Add(time.Minute) }), 0, OutsideWindow},
	} {
		got, reason := Matching(ws, c.call)
		if len(got) != c.want || reason != c.reason {
			t.Errorf("%s: Matching = %d windows, %q", name, len(got), reason)
		}
	}
}

// Review M2: a call that starts inside the window and ends after it is stored (the window is Ended when its span arrives); a call that
// starts after the end is not; a window that was stopped or deleted stores nothing. The 5 minutes after the end are KubeWindows' (kube_test).
func TestACallThatEndsAfterTheWindowIsStored(t *testing.T) {
	end := t0.Add(20 * time.Second)
	for name, c := range map[string]struct {
		state string
		start time.Time
		want  int
	}{
		"ended: started 2 s before the end": {v1.CaptureEnded, end.Add(-2 * time.Second), 1},
		"ended: started 1 s after the end":  {v1.CaptureEnded, end.Add(time.Second), 0},
		"ended: started at the end":         {v1.CaptureEnded, end, 0},
		"stopped":                           {v1.CaptureStopped, end.Add(-2 * time.Second), 0},
		"deleted":                           {v1.CaptureDeleted, end.Add(-2 * time.Second), 0},
		"active, call ends later":           {v1.CaptureActive, end.Add(-2 * time.Second), 1},
	} {
		w := mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}})
		w.Status.State = c.state
		got, _ := Matching(fakeWindows{ws: []v1.CaptureWindow{w}}, mcall(func(x *Call) { x.Start = c.start }))
		if len(got) != c.want {
			t.Errorf("%s: %d windows, want %d", name, len(got), c.want)
		}
	}
}

// A model window that the controller leaves out (another Model sends the same name, or the name has a wildcard) stores nothing: a call that
// another window exports is not also stored in it.
func TestAModelWindowThatIsNotSafeStoresNothingFromAnotherWindowsExport(t *testing.T) {
	person := mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}})
	model := mwindow("w2", v1.CaptureScope{Models: []string{"gpt-mini"}})
	call := mcall(func(c *Call) { c.Model = "gpt-4.1-mini" })
	for name, tc := range map[string]struct {
		wire map[string]string
		want []string
	}{
		"unique name: both windows store the call": {map[string]string{"gpt-mini": "gpt-4.1-mini"}, []string{"w1", "w2"}},
		"another Model has the same name":          {map[string]string{"gpt-mini": "gpt-4.1-mini", "gpt-copy": "gpt-4.1-mini"}, []string{"w1"}},
		"the Model has a wildcard name":            {map[string]string{"gpt-mini": "gpt-*"}, []string{"w1"}},
	} {
		got, _ := Matching(fakeWindows{ws: []v1.CaptureWindow{person, model}, wire: tc.wire}, call)
		var names []string
		for _, w := range got {
			names = append(names, w.Name)
		}
		if !slices.Equal(names, tc.want) {
			t.Errorf("%s: %v, want %v", name, names, tc.want)
		}
	}
}
