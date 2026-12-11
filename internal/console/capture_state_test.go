package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/capture"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// An Active window that the gateway does not run says so, with the reason, on the window and in the list: an admin never reads "Active"
// while nothing is stored. Before the start, after the end and for a stopped window nothing is said.
func TestWindowSaysWhenItIsActiveButNotCapturing(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	ck, _ := f.admin()
	get := func() WindowView {
		t.Helper()
		r := f.req("GET", "/api/capture/windows/"+w, ck, nil)
		if r.Code != http.StatusOK {
			t.Fatalf("%d %s", r.Code, r.Body)
		}
		var v WindowView
		if err := json.Unmarshal(r.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	listed := func() WindowView {
		t.Helper()
		r := f.req("GET", "/api/capture/windows", ck, nil)
		var got struct{ Windows []WindowView }
		if err := json.Unmarshal(r.Body.Bytes(), &got); err != nil || len(got.Windows) != 1 {
			t.Fatalf("%v %s", err, r.Body)
		}
		return got.Windows[0]
	}
	if v := get(); v.Capturing != nil || v.NotCapturingWhy != "" || !strings.HasPrefix(v.StateWhy, "Capturing until") {
		t.Fatalf("a console with no state reader says something about capturing: %+v", v)
	}

	var st capture.State
	var readErr error
	f.cc.State = func(context.Context) (capture.State, error) { return st, readErr }

	// The controller has not published anything about this window yet.
	v := get()
	if v.Capturing == nil || *v.Capturing || !strings.Contains(v.NotCapturingWhy, "not confirmed") || !strings.HasPrefix(v.StateWhy, "Not capturing") {
		t.Fatalf("an unconfirmed window: %+v", v)
	}
	// The controller holds it back, and says why.
	why := "agentgateway did not attach the TLS policy of ambit-capture in time; the controller tries again at 2026-12-08T09:31:00Z."
	st = capture.State{NotCapturing: map[string]string{w: why}}
	for _, v := range []WindowView{get(), listed()} {
		if v.Capturing == nil || *v.Capturing || v.NotCapturingWhy != why || !strings.HasPrefix(v.StateWhy, "Not capturing: "+why) || v.State != "Active" {
			t.Fatalf("a window held back: %+v", v)
		}
	}
	// The state cannot be read: no claim that the window captures.
	readErr = errors.New("forbidden")
	if v := get(); v.Capturing == nil || *v.Capturing {
		t.Fatalf("a failed read of the state said the window captures: %+v", v)
	}
	readErr = nil
	// In the filter.
	st = capture.State{Capturing: []string{w}}
	if v := get(); v.Capturing == nil || !*v.Capturing || v.NotCapturingWhy != "" || !strings.HasPrefix(v.StateWhy, "Capturing until") {
		t.Fatalf("a window in the filter: %+v", v)
	}
	// After its end the window is not in force: the console ends it, and nothing is said about the filter.
	st = capture.State{}
	f.clock.add(49 * time.Hour)
	if v := get(); v.Capturing != nil {
		t.Fatalf("a window past its end: %+v", v)
	}
	// A stopped window says nothing either.
	f2 := newCapFix(t)
	w2 := f2.start()
	f2.cc.State = func(context.Context) (capture.State, error) { return capture.State{}, nil }
	ck2, _ := f2.admin()
	if r := f2.req("POST", "/api/capture/windows/"+w2+"/stop", ck2, map[string]string{}); r.Code != 200 {
		t.Fatalf("stop: %d %s", r.Code, r.Body)
	}
	r := f2.req("GET", "/api/capture/windows/"+w2, ck2, nil)
	var v2 WindowView
	_ = json.Unmarshal(r.Body.Bytes(), &v2)
	if v2.State != "Stopped" || v2.Capturing != nil || strings.Contains(v2.StateWhy, "Not capturing") {
		t.Fatalf("a stopped window: %+v", v2)
	}
}

// ReadCaptureState reads the ConfigMap of the controller; a missing one is an empty state, not an error.
func TestReadCaptureState(t *testing.T) {
	read := ReadCaptureState(fake.NewClientBuilder().Build(), "ambit-system")
	if st, err := read(t.Context()); err != nil || len(st.Capturing) != 0 || len(st.NotCapturing) != 0 {
		t.Fatalf("no ConfigMap: %+v %v", st, err)
	}
	text, _ := capture.State{At: time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC), Capturing: []string{"cw-b", "cw-a"}, NotCapturing: map[string]string{"cw-c": "why"}}.Encode()
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: capture.StateConfigMap, Namespace: "ambit-system"}, Data: map[string]string{capture.StateKey: text}}
	read = ReadCaptureState(fake.NewClientBuilder().WithObjects(cm).Build(), "ambit-system")
	st, err := read(t.Context())
	if err != nil || strings.Join(st.Capturing, ",") != "cw-a,cw-b" || st.NotCapturing["cw-c"] != "why" {
		t.Fatalf("%+v %v", st, err)
	}
	cm.Data[capture.StateKey] = "{not json"
	if _, err := ReadCaptureState(fake.NewClientBuilder().WithObjects(cm).Build(), "ambit-system")(t.Context()); err == nil {
		t.Fatal("a ConfigMap with text that is not JSON was accepted")
	}
}
