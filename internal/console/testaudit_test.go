package console

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/craftsman-apps/ambit/internal/controller"
	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/grpc"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// withAuditSink gives the console an Audit store: a collector that keeps the records it receives.
func (f *testFixture) withAuditSink(t *testing.T) *otlpSink {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sink := &otlpSink{}
	gs := grpc.NewServer()
	collogs.RegisterLogsServiceServer(gs, sink)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	rec, err := NewAppRecorder(lis.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	sink.rec = rec
	f.cat.AppAudit = rec
	return sink
}

// One Audit record per press: who, the server, the action, the key ID, the outcome, whether the key was deleted. Never the key,
// its hash, or text the browser sent for List tools.
func TestThePressRecordIsWrittenAndHoldsNoSecret(t *testing.T) {
	f := newTestFixture(t)
	sink := f.withAuditSink(t)
	ck := f.cookie("user01@acme.com", RoleViewer)
	if r := f.call(t, "POST", "/api/test/server/crm/tools", ck, map[string]any{"tool": "wipe_everything"}); r.Code != http.StatusOK {
		t.Fatal(r.Code, r.Body.String())
	}
	rec := sink.last()
	for k, want := range map[string]string{"ambit.kind": "console-test", "ambit.actor": "user01@acme.com", "mcp.target": "crm", "ambit.test.action": "tools",
		"ambit.test.tool": "", "ambit.test.outcome": "answered", "ambit.test.key_deleted": "true"} {
		if rec[k] != want {
			t.Errorf("%s = %q, want %q (the body of List tools is not recorded)", k, rec[k], want)
		}
	}
	if rec["ambit.test.key_id"] == "" || rec["ambit.test.created"] == "" {
		t.Errorf("no key ID or time: %v", rec)
	}
	for _, plain := range f.gw.keys {
		for k, v := range rec {
			if plain != "" && (strings.Contains(v, plain) || strings.Contains(v, plain[10:])) {
				t.Errorf("the key is in the record attribute %s", k)
			}
			if strings.Contains(v, "sha256:") {
				t.Errorf("a hash is in the record attribute %s", k)
			}
		}
	}
	// Call a tool names its tool; a delete that fails is recorded as not deleted.
	f.keys.Client = noDelete{f.keys.Client}
	if r := f.call(t, "POST", "/api/test/server/crm/call", ck, map[string]any{"tool": "read"}); r.Code != http.StatusOK {
		t.Fatal(r.Code, r.Body.String())
	}
	rec = sink.last()
	if rec["ambit.test.tool"] != "read" || rec["ambit.test.key_deleted"] != "false" {
		t.Errorf("%v", rec)
	}
}

// A press the console refuses before it makes a key is recorded too, with a fixed reason and no key ID.
func TestRefusedPressesAreRecorded(t *testing.T) {
	f := newTestFixture(t)
	sink := f.withAuditSink(t)
	ck := f.cookie("user01@acme.com", RoleViewer)
	var cm corev1.ConfigMap
	if err := f.k8s.Get(context.Background(), client.ObjectKey{Namespace: "ambit-system", Name: controller.AccessModeConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	delete(cm.Data, controller.ConsoleTestMCPKey)
	if err := f.k8s.Update(context.Background(), &cm); err != nil {
		t.Fatal(err)
	}
	if r := f.call(t, "POST", "/api/test/server/crm/tools", ck, map[string]any{}); r.Code != http.StatusServiceUnavailable {
		t.Fatal(r.Code)
	}
	rec := sink.last()
	if rec["ambit.test.outcome"] != "console-refused" || rec["ambit.test.reason"] != "gateway not ready" || rec["ambit.test.key_id"] != "" || rec["ambit.actor"] != "user01@acme.com" {
		t.Errorf("%v", rec)
	}
	cm.Data[controller.ConsoleTestMCPKey] = cm.Data["rulesVersion"]
	if err := f.k8s.Update(context.Background(), &cm); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < testPerMinute; i++ {
		f.call(t, "POST", "/api/test/server/crm/tools", ck, map[string]any{})
	}
	if r := f.call(t, "POST", "/api/test/server/crm/tools", ck, map[string]any{}); r.Code != http.StatusTooManyRequests {
		t.Fatalf("limit: %d", r.Code)
	}
	if rec := sink.last(); rec["ambit.test.reason"] != "limit" {
		t.Errorf("%v", rec)
	}
}

type panicTransport struct{}

func (panicTransport) RoundTrip(*http.Request) (*http.Response, error) {
	panic("the gateway client broke")
}

// If the call panics, the key is still deleted and its slot is given back (otherwise two panics would end the person's presses).
func TestAPanicDuringThePressStillDeletesTheKey(t *testing.T) {
	f := newTestFixture(t)
	f.cat.TestCalls.Gateway.press = func() *http.Client { return &http.Client{Transport: panicTransport{}} }
	ck := f.cookie("user01@acme.com", RoleViewer)
	for i := 0; i < testConcurrent+1; i++ {
		func() {
			defer func() { _ = recover() }()
			f.call(t, "POST", "/api/test/server/crm/tools", ck, map[string]any{})
		}()
		if n := f.liveKeys(t); n != 0 {
			t.Fatalf("press %d: %d test keys are still live after a panic", i+1, n)
		}
	}
	if _, err := f.keys.CreateTest(context.Background(), user01(), oneTool); err != nil {
		t.Errorf("the slots were not given back: %v", err)
	}
}

// A model press is recorded like a server press (with the object "model/<name>" and no MCP target), and a refused one too.
func TestModelPressesAreRecordedAndRefusedOnesToo(t *testing.T) {
	f := newTestFixture(t)
	sink := f.withAuditSink(t)
	ck := f.cookie("user01@acme.com", RoleViewer)
	if r := f.call(t, "POST", "/api/test/model/gpt/call", ck, map[string]any{}); r.Code != http.StatusOK {
		t.Fatal(r.Code, r.Body.String())
	}
	rec := sink.last()
	for k, want := range map[string]string{"ambit.kind": "console-test", "ambit.actor": "user01@acme.com", "mcp.target": "", "ambit.test.object": "model/gpt",
		"ambit.test.action": "call", "ambit.test.outcome": "answered", "ambit.test.key_deleted": "true"} {
		if rec[k] != want {
			t.Errorf("%s = %q, want %q", k, rec[k], want)
		}
	}
	var cm corev1.ConfigMap
	if err := f.k8s.Get(context.Background(), client.ObjectKey{Namespace: "ambit-system", Name: controller.AccessModeConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	delete(cm.Data, controller.ConsoleTestLLMKey)
	if err := f.k8s.Update(context.Background(), &cm); err != nil {
		t.Fatal(err)
	}
	if r := f.call(t, "POST", "/api/test/model/gpt/call", ck, map[string]any{}); r.Code != http.StatusServiceUnavailable {
		t.Fatal(r.Code)
	}
	rec = sink.last()
	if rec["ambit.test.outcome"] != "console-refused" || rec["ambit.test.reason"] != "gateway not ready" || rec["ambit.test.object"] != "model/gpt" || rec["ambit.test.key_id"] != "" {
		t.Errorf("%v", rec)
	}
}
