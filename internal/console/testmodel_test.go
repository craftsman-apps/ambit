package console

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/craftsman-apps/ambit/internal/controller"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The model test button (step 2). The gateway is a mock: no model and no provider is called.

func (f *testFixture) sendTest(t *testing.T, model, email string) TestResult {
	t.Helper()
	r := f.call(t, "POST", "/api/test/model/"+model+"/call", f.cookie(email, RoleViewer), map[string]any{})
	if r.Code != http.StatusOK {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	return decodeResult(t, r)
}

func TestSendTestCallProbesThenSendsOneSmallChatCallAndDeletesTheKey(t *testing.T) {
	f := newTestFixture(t)
	f.gw.probeNotLoaded = 3 // the gateway has not loaded the key for the first three probes
	res := f.sendTest(t, "gpt", "user01@acme.com")
	if res.Outcome != "answered" || !strings.HasPrefix(res.Text, "gpt answered in ") || !strings.Contains(res.Text, ": ok. A test call may cost a few tokens.") || strings.Contains(res.Text, "second line") {
		t.Errorf("%+v", res)
	}
	if f.gw.probes != 4 || f.gw.chats != 1 {
		t.Errorf("probes %d, chat calls %d: only the probe may be repeated, the chat call is sent once", f.gw.probes, f.gw.chats)
	}
	req := f.gw.chatReqs[0]
	if req["model"] != "gpt-4o-test" || req["max_tokens"] != float64(testMaxTokens) || req["stream"] != nil {
		t.Errorf("chat request %v", req)
	}
	for _, h := range f.gw.hosts {
		if h != "llm.example.com" {
			t.Errorf("Host %q: the LLM route's host name must be sent", h)
		}
	}
	if f.liveKeys(t) != 0 {
		t.Error("the test key is still there")
	}
}

// A reply that ends early (the connection is cut after the status) is a failure, not an answer.
func TestSendTestCallAReplyThatIsCutOffIsAFailure(t *testing.T) {
	f := newTestFixture(t)
	f.gw.chatCut = true
	res := f.sendTest(t, "gpt", "user01@acme.com")
	if res.Outcome != "failed" || !strings.Contains(res.Text, "cut off its reply") {
		t.Errorf("%+v", res)
	}
	if f.liveKeys(t) != 0 {
		t.Error("the test key is still there")
	}
}

func TestSendTestCallRefusalsAndFailuresAreSaidInWords(t *testing.T) {
	f := newTestFixture(t)
	res := f.sendTest(t, "gpt", "user02@acme.com") // may not use the model
	if res.Outcome != "refused" || !strings.HasPrefix(res.Text, "No access rule lets you use gpt.") || strings.Contains(res.Text, "fallback") {
		t.Errorf("%+v", res)
	}
	if f.gw.chats != 1 {
		t.Errorf("a refused chat call must not be repeated: %d", f.gw.chats)
	}
	f.gw.modelAllowed["main"] = map[string]bool{}
	if res := f.sendTest(t, "main", "user01@acme.com"); !strings.Contains(res.Text, "its fallback may have refused the test key") {
		t.Errorf("a Model with a fallback must say so: %+v", res)
	}
	f.gw.chatStatus, f.gw.chatBody = 429, `{"error":{"message":"rpm limit of group eng"}}`
	if res := f.sendTest(t, "gpt", "user01@acme.com"); res.Outcome != "refused" || res.Text != "Refused: a limit is reached: rpm limit of group eng." {
		t.Errorf("%+v", res)
	}
	f.gw.chatStatus, f.gw.chatBody = 502, `{"error":"provider said no\nsecond line"}`
	if res := f.sendTest(t, "gpt", "user01@acme.com"); res.Outcome != "failed" || res.Text != "The provider failed (502): provider said no." {
		t.Errorf("%+v", res)
	}
	if f.liveKeys(t) != 0 {
		t.Error("a test key is still there")
	}
}

func TestSendTestCallIsRefusedBeforeAnyKeyWhenItCannotBeSafe(t *testing.T) {
	f := newTestFixture(t)
	ck := f.cookie("user01@acme.com", RoleViewer)
	if r := f.call(t, "POST", "/api/test/model/any/call", ck, map[string]any{}); r.Code != http.StatusConflict {
		t.Errorf("a wildcard model: %d %s", r.Code, r.Body.String())
	}
	if r := f.call(t, "POST", "/api/test/model/nope/call", ck, map[string]any{}); r.Code != http.StatusNotFound {
		t.Errorf("an unknown model: %d", r.Code)
	}
	if r := f.call(t, "POST", "/api/test/model/gpt/call", ck, map[string]any{"model": "main"}); r.Code != http.StatusBadRequest {
		t.Errorf("the browser must choose nothing but the Model in the path: %d", r.Code)
	}
	if r := f.call(t, "POST", "/api/test/model/gpt/call", nil, map[string]any{}); r.Code != http.StatusUnauthorized {
		t.Errorf("without a session: %d", r.Code)
	}
	// An MCP-only mark is no proof for the model side: the server button still works, the model button is off.
	var cm corev1.ConfigMap
	if err := f.k8s.Get(context.Background(), client.ObjectKey{Namespace: "ambit-system", Name: controller.AccessModeConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	delete(cm.Data, controller.ConsoleTestLLMKey)
	if err := f.k8s.Update(context.Background(), &cm); err != nil {
		t.Fatal(err)
	}
	if r := f.call(t, "POST", "/api/test/model/gpt/call", ck, map[string]any{}); r.Code != http.StatusServiceUnavailable {
		t.Errorf("no model-side mark: %d %s", r.Code, r.Body.String())
	}
	if f.gw.chats != 0 || f.gw.probes != 0 || f.liveKeys(t) != 0 {
		t.Errorf("the gateway was called (%d probes, %d chats) or a key was made", f.gw.probes, f.gw.chats)
	}
	if r := f.call(t, "POST", "/api/test/server/crm/tools", ck, map[string]any{}); r.Code != http.StatusOK {
		t.Errorf("the server button must not need the model mark: %d", r.Code)
	}
}

// The key of a model test names one Model: the gateway refuses it for another Model, and the scope is LLM only.
func TestAModelTestKeyReachesOnlyItsModelAndTheLLMRoute(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()
	key, err := f.keys.CreateTest(ctx, user01(), TestKeySpec{Kind: "model", Object: "gpt", Scope: ScopeLLM, Targets: []string{"model:gpt"}})
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close(ctx)
	sec := secretOf(t, f.keys, key.Key().ID)
	if sec.Labels[keyLLMLabel] != "true" || sec.Labels[keyMCPLabel] != "" {
		t.Errorf("a model test key is for the LLM route only: %v", sec.Labels)
	}
	g := f.cat.TestCalls.Gateway
	for model, want := range map[string]int{"gpt-4o-test": http.StatusOK, "main-wire": http.StatusForbidden} {
		status, _, err := g.llmDo(ctx, key, http.MethodPost, testChatPath, map[string]any{"model": model, "messages": []any{}})
		if err != nil || status != want {
			t.Errorf("%s: %d %v, want %d", model, status, err, want)
		}
	}
	// A kind and a scope that do not belong together are never made.
	for _, spec := range []TestKeySpec{{Kind: "model", Object: "gpt", Scope: ScopeMCP, Targets: []string{"model:gpt"}}, {Kind: "server", Object: "crm", Scope: ScopeLLM, Targets: []string{"tool:crm/read"}}} {
		if _, err := f.keys.CreateTest(ctx, user01(), spec); !errors.Is(err, ErrBadInput) {
			t.Errorf("%+v: %v", spec, err)
		}
	}
}
