package console

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	clienttesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const captureBaseSpec = `frontend:
  accessLog:
    attributes:
      add:
        - { name: jwt.email, expression: "has(jwt.email) ? jwt.email : ''" }
        - { name: jwt.groups, expression: "has(jwt.groups) ? jwt.groups : []" }
        - { name: ambit.agent, expression: "has(apiKey.agent) ? apiKey.agent : ''" }
`

var cwNow = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)

func captureFixture(t *testing.T, mutate func(*CaptureSettings), objs ...client.Object) (*CaptureWindows, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	base := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "ambit-access-log-base", Namespace: testNS}, Data: map[string]string{"spec.yaml": captureBaseSpec}}
	model := &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gpt-mini", Namespace: testNS}, Spec: v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1-mini"}}
	k := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&v1.CaptureWindow{}).WithObjects(append(objs, base, model)...).Build()
	now := cwNow
	c := &CaptureWindows{Client: k, Namespace: testNS, Now: func() time.Time { return now },
		Settings: CaptureSettings{Enabled: true, Retention: 168 * time.Hour, MaxRetention: 720 * time.Hour, MaxWindow: 168 * time.Hour, MaxActive: 10}}
	if mutate != nil {
		mutate(&c.Settings)
	}
	return c, k
}

func (c *CaptureWindows) at(t time.Time) { c.Now = func() time.Time { return t } }

func goodRequest() StartRequest {
	return StartRequest{Scope: v1.CaptureScope{People: []string{"dev.042@corp.example"}}, Start: cwNow, End: cwNow.Add(48 * time.Hour),
		Reason: "Case 4411", Admin: "Sec.Lead-1@corp.example"}
}

func stateOf(t *testing.T, k client.Client, name string) v1.CaptureWindowStatus {
	t.Helper()
	var w v1.CaptureWindow
	if err := k.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: name}, &w); err != nil {
		t.Fatal(err)
	}
	return w.Status
}

func TestStartMakesAnActiveWindow(t *testing.T) {
	c, k := captureFixture(t, nil)
	w, err := c.Start(t.Context(), goodRequest())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(w.Name, "cw-") || w.Spec.StartedBy != "sec.lead-1@corp.example" || w.Spec.Retention.Duration != 168*time.Hour {
		t.Fatalf("%+v", w.Spec)
	}
	if st := stateOf(t, k, w.Name); st.State != v1.CaptureActive {
		t.Fatalf("state %q", st.State)
	}
	// A start in the past is a start now.
	req := goodRequest()
	req.Start = cwNow.Add(-5 * time.Hour)
	if w2, err := c.Start(t.Context(), req); err != nil || !w2.Spec.Start.Time.Equal(cwNow) {
		t.Fatalf("%v %v", w2, err)
	}
}

// Every mistake comes back with a reason an admin can read.
func TestStartRefusals(t *testing.T) {
	long := func(r *StartRequest) { r.End = cwNow.Add(169 * time.Hour) }
	for name, tc := range map[string]struct {
		mutate func(*StartRequest)
		set    func(*CaptureSettings)
		want   string
	}{
		"capture off":        {nil, func(s *CaptureSettings) { s.Enabled = false }, "turned off"},
		"no reason":          {func(r *StartRequest) { r.Reason = "  " }, nil, "reason"},
		"long reason":        {func(r *StartRequest) { r.Reason = strings.Repeat("r", 201) }, nil, "200 characters"},
		"no admin":           {func(r *StartRequest) { r.Admin = "" }, nil, "admin"},
		"no scope":           {func(r *StartRequest) { r.Scope = v1.CaptureScope{} }, nil, "exactly one kind"},
		"two scopes":         {func(r *StartRequest) { r.Scope.Servers = []string{"github"} }, nil, "exactly one kind"},
		"21 values":          {func(r *StartRequest) { r.Scope = v1.CaptureScope{Groups: manyNames(21)} }, nil, "1 to 20"},
		"end before start":   {func(r *StartRequest) { r.End = r.Start.Add(-time.Hour) }, nil, "end must be after"},
		"too long a window":  {long, nil, "capture.maxWindow"},
		"too long retention": {func(r *StartRequest) { r.Retention = 721 * time.Hour }, nil, "capture.maxRetention"},
		"too short":          {func(r *StartRequest) { r.Retention = time.Minute }, nil, "1h"},
		"unknown model":      {func(r *StartRequest) { r.Scope = v1.CaptureScope{Models: []string{"nope"}} }, nil, "none of the models exists"},
	} {
		c, k := captureFixture(t, tc.set)
		req := goodRequest()
		if tc.mutate != nil {
			tc.mutate(&req)
		}
		_, err := c.Start(t.Context(), req)
		var in *CaptureInputError
		if !errors.As(err, &in) || !strings.Contains(in.Msg, tc.want) {
			t.Errorf("%s: %v, want a reason with %q", name, err, tc.want)
		}
		if ws, _ := c.Windows(t.Context()); len(ws) != 0 {
			t.Errorf("%s: a refused start stored a window", name)
		}
		_ = k
	}
}

func manyNames(n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf("group-%d", i))
	}
	return out
}

func TestMaxActiveWindows(t *testing.T) {
	c, _ := captureFixture(t, func(s *CaptureSettings) { s.MaxActive = 2 })
	for i := range 2 {
		req := goodRequest()
		req.Scope = v1.CaptureScope{People: []string{fmt.Sprintf("p%d@corp.example", i)}}
		if _, err := c.Start(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	}
	_, err := c.Start(t.Context(), goodRequest())
	var in *CaptureInputError
	if !errors.As(err, &in) || !strings.Contains(in.Msg, "capture.maxActiveWindows") {
		t.Fatalf("a third window: %v", err)
	}
	// One ends: there is room again.
	c.at(cwNow.Add(49 * time.Hour))
	if _, err := c.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	req := goodRequest()
	req.Start, req.End = c.now(), c.now().Add(time.Hour)
	if _, err := c.Start(t.Context(), req); err != nil {
		t.Fatalf("after the end: %v", err)
	}
}

// Starting a window that would push the gateway's filter past 16,384 characters is refused with a reason, even below maxActiveWindows.
func TestStartRefusedWhenTheFilterWouldBeTooLong(t *testing.T) {
	c, _ := captureFixture(t, nil)
	for i := range 10 {
		var p []string
		for j := range 20 {
			p = append(p, fmt.Sprintf("a.very.long.address.%02d.%02d@subsidiary.department.division.regional-office.corp.example", i, j))
		}
		req := goodRequest()
		req.Scope = v1.CaptureScope{People: p}
		if _, err := c.Start(t.Context(), req); err != nil {
			var in *CaptureInputError
			if !errors.As(err, &in) || !strings.Contains(in.Msg, "16384") {
				t.Fatalf("window %d: %v", i, err)
			}
			if ws, _ := c.Windows(t.Context()); len(ws) != i {
				t.Fatalf("%d windows stored after the refusal of window %d", len(ws), i)
			}
			return
		}
	}
	t.Fatal("ten windows of twenty long addresses were all taken")
}

func TestStopAndEnd(t *testing.T) {
	c, k := captureFixture(t, nil)
	w, _ := c.Start(t.Context(), goodRequest())
	if err := c.Stop(t.Context(), w.Name, "sec.lead-2@corp.example", "case closed"); err != nil {
		t.Fatal(err)
	}
	st := stateOf(t, k, w.Name)
	if st.State != v1.CaptureStopped || st.Stopped.By != "sec.lead-2@corp.example" || st.Stopped.Why != "case closed" || st.Stopped.At == nil {
		t.Fatalf("%+v", st)
	}
	if err := c.Stop(t.Context(), w.Name, "x", "again"); !errors.Is(err, ErrNotActive) {
		t.Fatalf("a second stop: %v", err)
	}
	if st := stateOf(t, k, w.Name); st.Stopped.By != "sec.lead-2@corp.example" {
		t.Fatalf("the second stop changed the record: %+v", st)
	}

	// A window ends at its end time, by the console's timer; before it, nothing happens.
	w2, _ := c.Start(t.Context(), goodRequest())
	next, err := c.Sweep(t.Context())
	if err != nil || !next.Equal(w2.Spec.End.Time) {
		t.Fatalf("next %v %v", next, err)
	}
	if st := stateOf(t, k, w2.Name); st.State != v1.CaptureActive {
		t.Fatalf("ended early: %+v", st)
	}
	c.at(w2.Spec.End.Time)
	if _, err := c.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st := stateOf(t, k, w2.Name); st.State != v1.CaptureEnded {
		t.Fatalf("not ended at its end: %+v", st)
	}
	if st := stateOf(t, k, w.Name); st.State != v1.CaptureStopped {
		t.Fatalf("a stopped window was touched: %+v", st)
	}
}

// The admin who started a window is offboarded: the window stops and the record says why.
func TestOffboardedAdminStopsTheWindow(t *testing.T) {
	c, k := captureFixture(t, nil)
	w, _ := c.Start(t.Context(), goodRequest())
	other := goodRequest()
	other.Admin = "sec.lead-2@corp.example"
	w2, _ := c.Start(t.Context(), other)
	off := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS}, Data: map[string]string{"emails": `["Sec.Lead-1@corp.example"]`}}
	if err := k.Create(t.Context(), off); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	st := stateOf(t, k, w.Name)
	if st.State != v1.CaptureStopped || !strings.Contains(st.Stopped.Why, "offboarded") || st.Stopped.By != "ambit-console" {
		t.Fatalf("%+v", st)
	}
	if st := stateOf(t, k, w2.Name); st.State != v1.CaptureActive {
		t.Fatalf("another admin's window: %+v", st)
	}
}

// capture.enabled turned off: every Active window is stopped with the reason, and nothing new starts.
func TestCaptureDisabledStopsTheWindows(t *testing.T) {
	c, k := captureFixture(t, nil)
	w, _ := c.Start(t.Context(), goodRequest())
	c.Settings.Enabled = false
	if _, err := c.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := stateOf(t, k, w.Name)
	if st.State != v1.CaptureStopped || st.Stopped.Why != "capture disabled" {
		t.Fatalf("%+v", st)
	}
	if _, err := c.Start(t.Context(), goodRequest()); err == nil {
		t.Fatal("a window started with capture off")
	}
}

// A window created whose status never became Active (the console died between the two writes) is stopped a minute later.
func TestUnfinishedStartIsStopped(t *testing.T) {
	old := &v1.CaptureWindow{ObjectMeta: metav1.ObjectMeta{Name: "cw-unfinished", Namespace: testNS, CreationTimestamp: metav1.NewTime(cwNow.Add(-2 * time.Minute))},
		Spec: v1.CaptureWindowSpec{Scope: v1.CaptureScope{People: []string{"a@corp.example"}}, Start: metav1.NewTime(cwNow), End: metav1.NewTime(cwNow.Add(time.Hour)), StartedBy: "x@corp.example"}}
	c, k := captureFixture(t, nil, old)
	if _, err := c.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st := stateOf(t, k, "cw-unfinished"); st.State != v1.CaptureStopped || st.Stopped.Why != "the start did not finish" {
		t.Fatalf("%+v", st)
	}
}

// The key exists before the window is Active: nothing is ever captured without a key to seal to.
func TestStartMakesTheKeyBeforeTheWindowIsActive(t *testing.T) {
	c, k := captureFixture(t, nil)
	keys, kube := newKeys()
	c.Keys = keys
	w, err := c.Start(t.Context(), goodRequest())
	if err != nil {
		t.Fatal(err)
	}
	if pubKeysMap(t, kube)["window."+w.Name] == "" {
		t.Fatalf("no public key for %s", w.Name)
	}
	if _, err := keys.PrivateKey(t.Context(), w.Name); err != nil {
		t.Fatal(err)
	}
	if stateOf(t, k, w.Name).State != v1.CaptureActive {
		t.Fatal("not active")
	}
}

// With no key the start fails and leaves no window and no key (a failed key or resource creation leaves nothing behind).
func TestStartWithoutAKeyLeavesNothing(t *testing.T) {
	c, k := captureFixture(t, nil)
	keys, kube := newKeys()
	kube.PrependReactor("create", "secrets", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("the API server is down")
	})
	c.Keys = keys
	if _, err := c.Start(t.Context(), goodRequest()); err == nil || !strings.Contains(err.Error(), "key") {
		t.Fatalf("%v", err)
	}
	if all, _ := c.Windows(t.Context()); len(all) != 0 {
		t.Fatalf("a window is left: %+v", all)
	}
	_, _ = k, kube
}

// Review F10: a sweep that keeps failing (the CaptureWindow CRD is missing) does not log every 5 seconds forever.
func TestCaptureSweepBacksOff(t *testing.T) {
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second, 160 * time.Second, 300 * time.Second, 300 * time.Second}
	for i, w := range want {
		if got := captureRetry(i); got != w {
			t.Errorf("after %d failures: %v, want %v", i, got, w)
		}
	}
	if got := captureRetry(1 << 30); got != 5*time.Minute {
		t.Errorf("many failures: %v", got)
	}
}

func modelObject(name, wire string) *v1.Model {
	return &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNS}, Spec: v1.ModelSpec{Provider: "OpenAI", Model: wire}}
}

func TestStartModelScope(t *testing.T) {
	for name, tc := range map[string]struct {
		models []string
		extra  []client.Object
		want   string // "" starts the window
	}{
		"unique model":                {[]string{"gpt-mini"}, nil, ""},
		"wildcard name":               {[]string{"all-gpt"}, []client.Object{modelObject("all-gpt", "gpt-*")}, "wildcard"},
		"name that another Model has": {[]string{"gpt-mini"}, []client.Object{modelObject("gpt-mini-eu", "gpt-4.1-mini")}, "gpt-mini-eu"},
		"both Models named":           {[]string{"gpt-mini", "gpt-mini-eu"}, []client.Object{modelObject("gpt-mini-eu", "gpt-4.1-mini")}, ""},
	} {
		c, _ := captureFixture(t, nil, tc.extra...)
		req := goodRequest()
		req.Scope = v1.CaptureScope{Models: tc.models}
		_, err := c.Start(t.Context(), req)
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		var in *CaptureInputError
		if !errors.As(err, &in) || !strings.Contains(in.Msg, tc.want) {
			t.Errorf("%s: %v, want a reason with %q", name, err, tc.want)
		}
		if ws, _ := c.Windows(t.Context()); len(ws) != 0 {
			t.Errorf("%s: a refused start stored a window", name)
		}
	}
}

func TestPersonScopeStartsWhenAWildcardModelExists(t *testing.T) {
	// The model check looks at a model scope only: a person scope starts although a Model has a wildcard name.
	c, _ := captureFixture(t, nil, modelObject("all-gpt", "gpt-*"))
	if _, err := c.Start(t.Context(), goodRequest()); err != nil {
		t.Fatal(err)
	}
}

func TestPersonPlusModelScopeIsStillRefused(t *testing.T) {
	c, _ := captureFixture(t, nil)
	req := goodRequest()
	req.Scope = v1.CaptureScope{People: []string{"dev.042@corp.example"}, Models: []string{"gpt-mini"}}
	_, err := c.Start(t.Context(), req)
	var in *CaptureInputError
	if !errors.As(err, &in) || !strings.Contains(in.Msg, "exactly one kind") {
		t.Fatalf("%v, want the one-kind reason", err)
	}
}
