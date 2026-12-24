package console

import (
	"context"
	"errors"
	"io"
	"net"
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

// A gateway of several pods (the default is two): a new connection can reach a pod that has not loaded the key yet. The press
// uses one connection, so the probe and the chat call reach the same pod and the first press is answered.
func TestSendTestCallUsesOneConnectionSoTheProbeAndTheCallReachTheSamePod(t *testing.T) {
	f := newTestFixture(t)
	f.gw.pods = 2
	res := f.sendTest(t, "gpt", "user01@acme.com")
	if res.Outcome != "answered" || f.gw.chats != 1 {
		t.Errorf("%+v (chat calls %d)", res, f.gw.chats)
	}
}

// If the chat call still gets a plain 403 (the key is not loaded on the pod it reached), that is not "no access rule": the
// answer says the gateway did not accept the key yet, and the call is not repeated.
func TestSendTestCallAPlain403IsNotSaidToBeMissingAccess(t *testing.T) {
	f := newTestFixture(t)
	f.gw.chatNotLoaded = true
	res := f.sendTest(t, "gpt", "user01@acme.com")
	if res.Outcome != "refused" || strings.Contains(res.Text, "No access rule") || !strings.Contains(res.Text, "did not accept the test key") {
		t.Errorf("%+v", res)
	}
	if f.gw.chats != 1 {
		t.Errorf("the chat call must not be repeated: %d", f.gw.chats)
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
	if res := f.sendTest(t, "gpt", "user01@acme.com"); res.Outcome != "refused" || res.Text != "Refused: a limit is reached. Try again later, or ask an admin." {
		t.Errorf("%+v", res)
	}
	admin := func() TestResult {
		return decodeResult(t, f.call(t, "POST", "/api/test/model/gpt/call", f.cookie("user01@acme.com", RoleAdmin), map[string]any{}))
	}
	if res := admin(); res.Text != "Refused: a limit is reached: rpm limit of group eng." {
		t.Errorf("admin: %+v", res)
	}
	f.gw.chatStatus, f.gw.chatBody = 502, `{"error":"provider said no\nsecond line"}`
	if res := f.sendTest(t, "gpt", "user01@acme.com"); res.Outcome != "failed" || res.Text != "The provider failed (502). Try again later, or ask an admin." {
		t.Errorf("%+v", res)
	}
	if res := admin(); res.Text != "The provider failed (502): provider said no." {
		t.Errorf("admin: %+v", res)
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
		status, _, err := g.llmDo(ctx, newHTTPClient(g.llmHost, true), key, http.MethodPost, testChatPath, map[string]any{"model": model, "messages": []any{}})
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

// #849: one stalled connection (a lost SYN, a DNS answer that did not come) must not fail the press. Nothing was sent then, so the
// request is sent again, once.
type scriptedTransport struct {
	errs   []error // the error of each call, in order; nil means an answer
	bodies []string
}

func (s *scriptedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	b := ""
	if r.Body != nil {
		d, _ := io.ReadAll(r.Body)
		b = string(d)
	}
	s.bodies = append(s.bodies, b)
	if i := len(s.bodies) - 1; i < len(s.errs) && s.errs[i] != nil {
		return nil, s.errs[i]
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}, Request: r}, nil
}

func TestSendRepeatsARequestWhoseConnectionWasNotMade(t *testing.T) {
	dialErr := &net.OpError{Op: "dial", Net: "tcp", Err: context.DeadlineExceeded}
	readErr := &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
	cases := []struct {
		name  string
		errs  []error
		calls int
		fails bool
	}{
		{"one stalled dial", []error{dialErr}, 2, false},
		{"two stalled dials", []error{dialErr, dialErr}, 2, true},
		{"a failure after the connection was made is not repeated", []error{readErr}, 1, true},
		{"no failure", nil, 1, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := &scriptedTransport{errs: c.errs}
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://gw.example.com/v1/chat/completions", strings.NewReader(`{"a":1}`))
			resp, err := send(&http.Client{Transport: tr}, req)
			if (err != nil) != c.fails {
				t.Fatalf("err %v, want failure %v", err, c.fails)
			}
			if err == nil {
				resp.Body.Close()
			}
			if len(tr.bodies) != c.calls {
				t.Fatalf("%d calls, want %d", len(tr.bodies), c.calls)
			}
			for i, b := range tr.bodies {
				if b != `{"a":1}` {
					t.Errorf("call %d sent the body %q: a repeated request must carry the whole body", i, b)
				}
			}
		})
	}
}

func TestSendDoesNotRepeatWhenThePressIsOver(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tr := &scriptedTransport{errs: []error{&net.OpError{Op: "dial", Err: context.Canceled}}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://gw.example.com/", nil)
	if _, err := send(&http.Client{Transport: tr}, req); err == nil || len(tr.bodies) != 1 {
		t.Fatalf("err %v, %d calls: a finished press must not dial again", err, len(tr.bodies))
	}
}
