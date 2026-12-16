package capture

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

func stateMap(t *testing.T, capturing ...string) *corev1.ConfigMap {
	t.Helper()
	text, err := State{Capturing: capturing, NotCapturing: map[string]string{"w-out": "The window is not in the gateway's filter: a reason"}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: StateConfigMap, Namespace: "ambit-system"}, Data: map[string]string{StateKey: text}}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// #928 (2): only a window that the controller lists as capturing takes calls. Nothing before the first read, nothing when the last read is old, and the
// state of the last read decides.
func TestConfigMapStateListsOnlyTheWindowsInTheFilter(t *testing.T) {
	cl := &clock{t: t0}
	cs := fake.NewSimpleClientset(stateMap(t, "w-in"))
	s := &ConfigMapState{Client: cs, Namespace: "ambit-system", Now: cl.now}
	w := func(name string) *v1.CaptureWindow {
		x := mwindow(name, v1.CaptureScope{People: []string{"user01@acme.com"}})
		return &x
	}
	if s.Captures(w("w-in")) {
		t.Fatal("a window captures before the first read")
	}
	s.Load(context.Background())
	if !s.Captures(w("w-in")) || s.Captures(w("w-out")) || s.Captures(w("w-none")) {
		t.Fatal("the state of the controller is not followed")
	}
	cl.t = t0.Add(KeysMaxAge + time.Second) // the receiver could not read for longer than the limit
	if s.Captures(w("w-in")) {
		t.Fatal("a window captures on an old state")
	}
	s.Load(context.Background())
	if !s.Captures(w("w-in")) {
		t.Fatal("a fresh read did not make it work again")
	}
}

// No ConfigMap (the controller published nothing yet) is a successful read of an empty list: no window captures.
func TestConfigMapStateWithoutAConfigMapCapturesNothing(t *testing.T) {
	s := &ConfigMapState{Client: fake.NewSimpleClientset(), Namespace: "ambit-system", Now: (&clock{t: t0}).now}
	s.Load(context.Background())
	w := mwindow("w-in", v1.CaptureScope{People: []string{"user01@acme.com"}})
	if s.Captures(&w) {
		t.Fatal("a window captures with no state")
	}
}

// A state that cannot be read keeps the last good one for 20 seconds only; a broken state is not "empty": it keeps the last good one too.
func TestConfigMapStateKeepsTheLastGoodStateBriefly(t *testing.T) {
	cl := &clock{t: t0}
	cm := stateMap(t, "w-in")
	cs := fake.NewSimpleClientset(cm)
	s := &ConfigMapState{Client: cs, Namespace: "ambit-system", Now: cl.now}
	s.Load(context.Background())
	cm.Data[StateKey] = "{not json"
	if _, err := cs.CoreV1().ConfigMaps("ambit-system").Update(context.Background(), cm, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	cl.t = t0.Add(5 * time.Second)
	s.Load(context.Background())
	w := mwindow("w-in", v1.CaptureScope{People: []string{"user01@acme.com"}})
	if !s.Captures(&w) {
		t.Fatal("a broken state emptied the list at once")
	}
	cl.t = t0.Add(KeysMaxAge + time.Second)
	s.Load(context.Background())
	if s.Captures(&w) {
		t.Fatal("a state that cannot be read for a long time still allows storing")
	}
}

// A call that started before the end of a window can end up to LateCalls later, when the controller has taken the window out of the filter: it is stored when
// the window was in the filter until its end, and not when the window had left the filter before.
func TestConfigMapStateTakesLateCallsOfAWindowThatCapturedUntilItsEnd(t *testing.T) {
	cl := &clock{t: t0}
	cs := fake.NewSimpleClientset(stateMap(t, "w-end", "w-early", "w-near"))
	s := &ConfigMapState{Client: cs, Namespace: "ambit-system", Now: cl.now}
	end := t0.Add(20 * time.Second)
	win := func(name string) *v1.CaptureWindow {
		x := mwindow(name, v1.CaptureScope{People: []string{"user01@acme.com"}})
		return &x
	}
	cl.t = t0
	s.Load(context.Background()) // both are in the filter
	cl.t = t0.Add(5 * time.Second)
	// w-early leaves the filter 15 seconds before the end (a Model with its wire name was added); w-end stays until the end.
	if _, err := cs.CoreV1().ConfigMaps("ambit-system").Update(context.Background(), stateMap(t, "w-end", "w-near"), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	s.Load(context.Background())
	for _, at := range []time.Duration{10 * time.Second, 16 * time.Second} {
		cl.t = t0.Add(at)
		s.Load(context.Background())
	}
	// w-near is stopped 3 seconds before the end: a call that starts after the stop must not be stored in it, even when the call ends after the end.
	cl.t = t0.Add(17 * time.Second)
	if _, err := cs.CoreV1().ConfigMaps("ambit-system").Update(context.Background(), stateMap(t, "w-end"), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	s.Load(context.Background())
	cl.t = t0.Add(18 * time.Second)
	s.Load(context.Background())
	// The end passes, and the controller takes both windows out of the state.
	cl.t = end.Add(time.Second)
	if _, err := cs.CoreV1().ConfigMaps("ambit-system").Update(context.Background(), stateMap(t), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	s.Load(context.Background())
	cl.t = end.Add(3 * time.Minute)
	s.Load(context.Background())
	if !s.Captures(win("w-end")) {
		t.Fatal("a late call of a window that captured until its end is not stored")
	}
	if s.Captures(win("w-early")) {
		t.Fatal("a window that left the filter early takes late calls")
	}
	if s.Captures(win("w-near")) {
		t.Fatal("a window that left the filter 3 seconds before its end takes late calls")
	}
	// Before its end, a window that is not listed does not capture.
	early := win("w-end")
	early.Spec.End = metav1.NewTime(cl.t.Add(time.Hour))
	if s.Captures(early) {
		t.Fatal("a window that is not listed captures before its end")
	}
}

// #928 (2), end to end through the receiver's own list: a call that fits a window that is not in the state is not stored in it, and the window that is
// in the filter still takes it.
func TestAWindowThatIsNotInTheFilterTakesNoCall(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	mk := func(name string, scope v1.CaptureScope) *v1.CaptureWindow {
		w := mwindow(name, scope)
		w.Namespace = "ambit-system"
		return &w
	}
	// w1 (a person) is in the filter; w2 (a group that the person is in) is Active but the controller left it out.
	c := ctrlfake.NewClientBuilder().WithScheme(scheme).WithObjects(mk("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}), mk("w2", v1.CaptureScope{Groups: []string{"eng"}})).Build()
	state := &ConfigMapState{Client: fake.NewSimpleClientset(stateMap(t, "w1")), Namespace: "ambit-system", Now: func() time.Time { return t0.Add(time.Second) }}
	state.Load(context.Background())
	k := KubeWindows{Client: client.Reader(c), Namespace: "ambit-system", Now: func() time.Time { return t0.Add(time.Second) }, State: state}
	got, reason := Matching(k, mcall(nil)) // the call is of user01, in group eng, and the span names w1
	if reason != "" || len(got) != 1 || got[0].Name != "w1" {
		t.Fatalf("%v %q", names(got), reason)
	}
	// Without the check the call would be stored in both windows (the behaviour before #928).
	k.State = nil
	if got, _ = Matching(k, mcall(nil)); len(got) != 2 {
		t.Fatalf("the test would prove nothing: %v", names(got))
	}
	// A call that names a window that is not in the filter is refused as an unknown window.
	k.State = state
	if got, reason = Matching(k, mcall(func(c *Call) { c.Window = "w2" })); len(got) != 0 || reason != UnknownWindow {
		t.Fatalf("%v %q", names(got), reason)
	}
}

func names(ws []*v1.CaptureWindow) []string {
	var out []string
	for _, w := range ws {
		out = append(out, w.Name)
	}
	return out
}

// Review: the receiver could not read the state for a while. A window that left the filter well before its end, and is first missing in a read after
// its end, did not capture until its end: it takes no late calls.
func TestConfigMapStateAfterAGapOfReadsTakesNoLateCallsOfAWindowThatLeftEarly(t *testing.T) {
	cl := &clock{t: t0}
	cs := fake.NewSimpleClientset(stateMap(t, "w-gap"))
	s := &ConfigMapState{Client: cs, Namespace: "ambit-system", Now: cl.now}
	s.Load(context.Background())
	cl.t = t0.Add(5 * time.Second)
	s.Load(context.Background()) // the last read that lists it
	if _, err := cs.CoreV1().ConfigMaps("ambit-system").Update(context.Background(), stateMap(t), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	cl.t = t0.Add(31 * time.Second) // no read in between
	s.Load(context.Background())
	w := mwindow("w-gap", v1.CaptureScope{People: []string{"user01@acme.com"}})
	w.Spec.End = metav1.NewTime(t0.Add(30 * time.Second))
	if s.Captures(&w) {
		t.Fatal("a window that left the filter 25 seconds before its end takes late calls")
	}
}
