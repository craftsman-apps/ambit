package capture

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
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

func TestConfigMapKeys(t *testing.T) {
	k, _ := ecdh.X25519().GenerateKey(rand.Reader)
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: PubKeysConfigMap, Namespace: "ambit-system"}, Data: map[string]string{
		"salt":              base64.StdEncoding.EncodeToString([]byte("salty")),
		"window.cw-1":       base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()),
		"window.cw-bad":     "not base64 !",
		"window.cw-short":   base64.StdEncoding.EncodeToString([]byte("short")),
		"erased.0102030405": "1",
	}}
	c := &ConfigMapKeys{Client: fake.NewSimpleClientset(cm), Namespace: "ambit-system"}
	if _, ok := c.PublicKey("cw-1", ""); ok || string(c.Salt()) != "" {
		t.Fatal("keys before the first read")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.Load(ctx) // synchronous: after it the receiver may take spans
	if string(c.Salt()) == "" {
		t.Fatal("no salt right after Load")
	}
	go c.Run(ctx, time.Hour)
	if got, ok := c.PublicKey("cw-1", "any"); !ok || string(got.Bytes()) != string(k.PublicKey().Bytes()) {
		t.Fatal("the window's key is not read")
	}
	for _, w := range []string{"cw-bad", "cw-short", "cw-none"} {
		if _, ok := c.PublicKey(w, ""); ok {
			t.Fatalf("%s: a bad or missing key was accepted", w)
		}
	}
	if string(c.Salt()) != "salty" || !c.Erased("0102030405") || c.Erased("ff") {
		t.Fatal("salt or erased")
	}
}

// A window that ended still takes the calls that started before its end and are still running, for a short time (the span arrives when the
// call ends). A window that was stopped, never started by an admin, or ended long ago takes nothing.
func TestKubeWindowsReturnsActiveAndJustEndedWindows(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	mk := func(name, state, by string) *v1.CaptureWindow {
		w := mwindow(name, v1.CaptureScope{People: []string{"a@b.co"}})
		w.Namespace, w.Status.State, w.Spec.StartedBy = "ambit-system", state, by
		return &w
	}
	other := mk("w-other-ns", v1.CaptureActive, "admin@acme.com")
	other.Namespace = "elsewhere"
	c := ctrlfake.NewClientBuilder().WithScheme(scheme).WithObjects(mk("w1", v1.CaptureActive, "admin@acme.com"), mk("w2", v1.CaptureStopped, "admin@acme.com"),
		mk("w3", v1.CaptureActive, ""), mk("w4", v1.CaptureEnded, "admin@acme.com"), other,
		&v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gpt-main", Namespace: "ambit-system"}, Spec: v1.ModelSpec{Model: "openai/gpt-5"}}).Build()
	// w4 ended 40 seconds before "now"; w5 ended 10 minutes before.
	w5 := mk("w5", v1.CaptureEnded, "admin@acme.com")
	w5.Spec.End = metav1.NewTime(t0.Add(-10 * time.Minute))
	if err := c.Create(context.Background(), w5); err != nil {
		t.Fatal(err)
	}
	w6 := mk("w6", v1.CaptureActive, "admin@acme.com") // Active, but its end passed 10 minutes ago (the console is down)
	w6.Spec.End = metav1.NewTime(t0.Add(-10 * time.Minute))
	if err := c.Create(context.Background(), w6); err != nil {
		t.Fatal(err)
	}
	k := KubeWindows{Client: client.Reader(c), Namespace: "ambit-system", Now: func() time.Time { return t0.Add(time.Minute) }}
	got, wire := k.Active()
	names := map[string]bool{}
	for _, w := range got {
		names[w.Name] = true
	}
	if len(got) != 2 || !names["w1"] || !names["w4"] || wire["gpt-main"] != "openai/gpt-5" {
		t.Fatalf("windows %v, wire %v", names, wire)
	}
}
