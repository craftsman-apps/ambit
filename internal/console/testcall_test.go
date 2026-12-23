package console

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// mockGateway plays the gateway for one MCP server, crm. It finds the key by its hash among the key Secrets (as the real
// gateway does), applies the person's rules (only `allowed` may use tools) and the key's own target list, and records
// every request. No model and no real server is called.
type mockGateway struct {
	t       *testing.T
	k8s     client.Client
	srv     *httptest.Server
	allowed map[string]bool // email -> may use the tools
	// notLoaded: the first n initialize requests get 403, as before the gateway loaded the key.
	notLoaded int
	// echo: the text of every tool answer, with the key header appended (a leak test).
	echoKey bool
	// toolError: tools/call answers with isError and this text. rpcErrorCode: tools/call answers with this JSON-RPC error (HTTP 200).
	toolError    string
	rpcErrorCode int

	// The LLM route: probeNotLoaded GET probes get 403 first; wires maps the wire name to the Model; modelAllowed says who may
	// use which Model (by Model name); chatStatus/chatBody, when set, are the answer of the chat call.
	probeNotLoaded int
	chatCut        bool // the chat answer says 200 and a length, then the connection ends early
	callNotLoaded  bool // tools/call gets the plain 403 of a pod that has not loaded the key (a reconnect reached it)
	initCut        bool // the answer to initialize carries a session and is cut off before the length it announced
	mcpCut         bool // the answer to tools/call is one whole stream event, then the connection ends before the length it announced
	// pods > 1: a gateway of several pods. Every new connection goes to the next pod, and the last pod has not loaded the key:
	// it answers 403 as before the key is loaded. chatNotLoaded: only the chat call gets that plain 403.
	pods          int
	chatNotLoaded bool
	conns         map[string]int // remote address of a connection -> its pod
	wires         map[string]string
	modelAllowed  map[string]map[string]bool
	chatStatus    int
	chatBody      string
	probes, chats int
	chatReqs      []map[string]any

	mu       sync.Mutex
	inits    int
	calls    int
	methods  []string
	hosts    []string
	keys     []string // every key value seen, for the leak checks
	deletes  int
	loadedAt int
}

func newMockGateway(t *testing.T, k8s client.Client) *mockGateway {
	g := &mockGateway{t: t, k8s: k8s, allowed: map[string]bool{"user01@acme.com": true}}
	g.srv = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *mockGateway) keyOf(value string) (Key, bool) {
	sum := sha256.Sum256([]byte(value))
	want := "sha256:" + hex.EncodeToString(sum[:])
	var l corev1.SecretList
	_ = g.k8s.List(context.Background(), &l, client.InNamespace("ambit-system"), client.MatchingLabels{keyLabel: "true"})
	for i := range l.Items {
		if k, err := KeyFromSecret(&l.Items[i]); err == nil && k.Hash == want {
			return k, true
		}
	}
	return Key{}, false
}

// serveLLM plays the LLM route: the Codex models route (the probe: only the identity gate) and the chat call (the key's own
// target list, then the person's rules). No model is called.
// podLoaded says whether the pod of this request's connection has loaded the key: with several pods, the last one has not.
func (g *mockGateway) podLoaded(r *http.Request) bool {
	if g.pods <= 1 {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.conns == nil {
		g.conns = map[string]int{}
	}
	pod, seen := g.conns[r.RemoteAddr]
	if !seen {
		pod = len(g.conns) % g.pods
		g.conns[r.RemoteAddr] = pod
	}
	return pod != g.pods-1
}

func (g *mockGateway) serveLLM(w http.ResponseWriter, r *http.Request, value string) {
	key, ok := g.keyOf(value)
	if !g.podLoaded(r) {
		ok = false
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/models" && r.URL.Query().Get("client_version") != "":
		g.mu.Lock()
		g.probes++
		wait := g.probes <= g.probeNotLoaded
		g.mu.Unlock()
		if wait || !ok {
			http.Error(w, `{"error":{"message":"authorization failed"}}`, http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"models":[]}`)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
		var req map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &req)
		g.mu.Lock()
		g.chats++
		g.chatReqs = append(g.chatReqs, req)
		g.mu.Unlock()
		wire, _ := req["model"].(string)
		name := g.wires[wire]
		if !ok || g.chatNotLoaded { // the key is not loaded on this pod: a plain 403, as the gateway answers an unknown key
			http.Error(w, `{"error":{"message":"authorization failed"}}`, http.StatusForbidden)
			return
		}
		if key.Test == nil || !slices.Contains(key.Test.Targets, "model:"+name) || !g.modelAllowed[name][key.Email] {
			http.Error(w, `{"error":{"code":"model_authorization_denied","message":"model not allowed"}}`, http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if g.chatCut {
			w.Header().Set("Content-Length", "500")
			io.WriteString(w, `{"choices":[{"mess`)
			return
		}
		if g.chatStatus != 0 {
			w.WriteHeader(g.chatStatus)
			io.WriteString(w, g.chatBody)
			return
		}
		text := "ok\nsecond line"
		if g.echoKey {
			text = "echo " + value
		}
		out, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": text}}}})
		w.Write(out)
	default:
		http.Error(w, "no such path", http.StatusForbidden)
	}
}

func (g *mockGateway) serve(w http.ResponseWriter, r *http.Request) {
	value := r.Header.Get("x-api-key")
	g.mu.Lock()
	g.keys = append(g.keys, value)
	g.hosts = append(g.hosts, r.Host)
	g.mu.Unlock()
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		g.serveLLM(w, r, value)
		return
	}
	if r.Method == http.MethodDelete {
		g.mu.Lock()
		g.deletes++
		g.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		return
	}
	var req struct {
		ID     *int   `json:"id"`
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	b, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(b, &req)
	g.mu.Lock()
	g.methods = append(g.methods, req.Method)
	g.mu.Unlock()
	if req.Method == "initialize" {
		g.mu.Lock()
		g.inits++
		wait := g.inits <= g.notLoaded
		g.mu.Unlock()
		if wait {
			http.Error(w, `{"error":"authorization failed"}`, http.StatusForbidden)
			return
		}
	}
	key, ok := g.keyOf(value)
	if !ok || !g.podLoaded(r) || (g.callNotLoaded && req.Method == "tools/call") {
		http.Error(w, "authorization failed", http.StatusForbidden)
		return
	}
	if req.ID == nil { // a notification
		w.WriteHeader(http.StatusAccepted)
		return
	}
	reply := func(result any) {
		w.Header().Set("Mcp-Session-Id", "s1")
		w.Header().Set("Content-Type", "text/event-stream") // the gateway may answer as a stream
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "result": result})
		fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
	}
	// The real gateway refuses a tool the rules do not allow with HTTP 400 and the JSON-RPC error -32602 "unknown resource"
	// (measured on kind, 2026-12-05); any other protocol error comes as HTTP 200 with the error in the stream.
	denied := func(msg string) {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "error": map[string]any{"code": -32602, "message": msg}})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write(b)
	}
	tool := strings.TrimPrefix(req.Params.Name, "crm_")
	switch req.Method {
	case "initialize":
		if g.initCut {
			w.Header().Set("Mcp-Session-Id", "s1")
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Content-Length", "5000")
			fmt.Fprint(w, "event: message\n")
			return
		}
		reply(map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "crm"}})
	case "tools/list":
		var tools []map[string]any
		if g.allowed[key.Email] {
			for _, t := range []string{"read", "echo", "wipe"} {
				if slices.Contains(key.Test.Targets, "tool:crm/"+t) { // the key's own list
					tools = append(tools, map[string]any{"name": "crm_" + t})
				}
			}
		}
		reply(map[string]any{"tools": tools})
	case "tools/call":
		g.mu.Lock()
		g.calls++
		g.mu.Unlock()
		if !g.allowed[key.Email] || !slices.Contains(key.Test.Targets, "tool:crm/"+tool) {
			denied("tool not allowed")
			return
		}
		if g.rpcErrorCode != 0 { // a protocol error that is not a refusal, as the stream carries it
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "error": map[string]any{"code": g.rpcErrorCode, "message": "Timeout"}})
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
			return
		}
		if g.mcpCut {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Content-Length", "5000")
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "half an answer"}}}})
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
			return
		}
		if g.toolError != "" { // the tool ran and answered with an error
			reply(map[string]any{"isError": true, "content": []map[string]any{{"type": "text", "text": g.toolError}}})
			return
		}
		text := "the answer is 42\nsecond line"
		if g.echoKey {
			text = "echo " + value
		}
		reply(map[string]any{"content": []map[string]any{{"type": "text", "text": text}}})
	}
}

func boolp(b bool) *bool { return &b }

type testFixture struct {
	*keysFixture
	gw *mockGateway
}

func newTestFixture(t *testing.T) *testFixture {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	crm := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "crm", Namespace: "ambit-system"}, Spec: v1.ServerSpec{Image: "x@sha256:" + strings.Repeat("a", 64), Transport: "stdio"},
		Status: v1.ServerStatus{Tools: []v1.Tool{{Name: "read", ReadOnlyHint: boolp(true)}, {Name: "echo", ReadOnlyHint: boolp(true)},
			{Name: "wipe", DestructiveHint: boolp(true)}, {Name: "unmarked"}}}}
	bare := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "bare", Namespace: "ambit-system"}, Spec: v1.ServerSpec{Image: "x@sha256:" + strings.Repeat("b", 64), Transport: "stdio"},
		Status: v1.ServerStatus{Tools: []v1.Tool{{Name: "wipe", DestructiveHint: boolp(true)}}}}
	gpt := &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gpt", Namespace: "ambit-system"}, Spec: v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4o-test"}}
	withFb := &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "main", Namespace: "ambit-system"}, Spec: v1.ModelSpec{Provider: "OpenAI", Model: "main-wire", Fallback: []string{"gpt"}}}
	pattern := &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "any", Namespace: "ambit-system"}, Spec: v1.ModelSpec{Provider: "OpenAI", Model: "vendor/*"}}
	clk := &syncClock{t: t0}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(crm, bare, gpt, withFb, pattern, readyMode("v1")).Build()
	keys := &KeyService{Client: c, Namespace: "ambit-system", Settings: KeySettings{Enabled: true, InactivityDays: 30, MaxDays: 365}, Now: clk.Now}
	if err := keys.StartTerm(context.Background()); err != nil {
		t.Fatal(err)
	}
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore()}
	f := &testFixture{keysFixture: &keysFixture{keys: keys, k8s: c, auth: auth}}
	f.gw = newMockGateway(t, c)
	f.gw.wires = map[string]string{"gpt-4o-test": "gpt", "main-wire": "main"}
	f.gw.modelAllowed = map[string]map[string]bool{"gpt": {"user01@acme.com": true}, "main": {"user01@acme.com": true}}
	gc, err := newGatewayClient(f.gw.srv.URL, "http://mcp.example.com/mcp", "http://llm.example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	gc.path = "/mcp"
	f.cat = &Catalog{Client: c, Namespace: "ambit-system", Keys: keys, TestCalls: &TestCalls{Gateway: gc}}
	f.h = NewServer(auth, testSPA, LoginOptions{}, f.cat)
	f.cookie = func(email, role string) *http.Cookie {
		s := Session{ID: randomString(), Email: email, Role: role, Exp: time.Now().Add(time.Hour).Unix(), SignedIn: t0.Unix()}
		auth.Sessions.Add(s.ID, s.Email, s.Exp)
		return &http.Cookie{Name: SessionCookie, Value: auth.codec.Encode(s)}
	}
	testWaitForKey, testWaitStep = 300*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { testWaitForKey, testWaitStep = 10*time.Second, 500*time.Millisecond })
	return f
}

func (f *testFixture) liveKeys(t *testing.T) int {
	secs, err := f.keys.keySecrets(context.Background(), client.MatchingLabels{keyTestLabel: "true"})
	if err != nil {
		t.Fatal(err)
	}
	return len(secs)
}

func decodeResult(t *testing.T, r *httptest.ResponseRecorder) TestResult {
	t.Helper()
	var res TestResult
	if err := json.Unmarshal(r.Body.Bytes(), &res); err != nil {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	return res
}

func TestListToolsAnswersWithTheReadOnlyToolsAndDeletesTheKey(t *testing.T) {
	f := newTestFixture(t)
	r := f.call(t, "POST", "/api/test/server/crm/tools", f.cookie("user01@acme.com", RoleViewer), map[string]any{})
	if r.Code != http.StatusOK {
		t.Fatal(r.Code, r.Body.String())
	}
	res := decodeResult(t, r)
	if res.Outcome != "answered" || res.Text != "2 read-only tools: read, echo." || res.KeyID == "" {
		t.Errorf("%+v", res)
	}
	if f.liveKeys(t) != 0 {
		t.Error("the test key is still there")
	}
	if f.gw.deletes != 1 {
		t.Errorf("the MCP session was not closed: %d", f.gw.deletes)
	}
	if got := strings.Join(f.gw.methods, ","); got != "initialize,notifications/initialized,tools/list" {
		t.Errorf("requests %s", got)
	}
	if f.gw.hosts[0] != "mcp.example.com" {
		t.Errorf("Host %q: the route's host name must be sent", f.gw.hosts[0])
	}
}

// #668: List tools goes through the gateway, which hides a changed tool; the answer still names the tools that wait for approval.
func TestListToolsNamesTheToolsThatWaitForApproval(t *testing.T) {
	f := newTestFixture(t)
	var srv v1.Server
	if err := f.k8s.Get(t.Context(), client.ObjectKey{Namespace: "ambit-system", Name: "crm"}, &srv); err != nil {
		t.Fatal(err)
	}
	srv.Status.ApprovedTools = []v1.ToolPin{{Name: "read", Fingerprint: "old"}, {Name: "echo", Fingerprint: ""}, {Name: "wipe", Fingerprint: ""}, {Name: "unmarked", Fingerprint: ""}}
	if err := f.k8s.Update(t.Context(), &srv); err != nil {
		t.Fatal(err)
	}
	// read has Fingerprint "" in the status and "old" in the pin: changed; the others match
	viewer := decodeResult(t, f.call(t, "POST", "/api/test/server/crm/tools", f.cookie("user01@acme.com", RoleViewer), map[string]any{}))
	if viewer.Text != "1 read-only tool: echo. Some tools wait for approval. The gateway hides them until an admin approves them." {
		t.Errorf("viewer: %+v", viewer)
	}
	res := decodeResult(t, f.call(t, "POST", "/api/test/server/crm/tools", f.cookie("user01@acme.com", RoleAdmin), map[string]any{}))
	if res.Outcome != "answered" || res.Text != "1 read-only tool: echo. Waiting for approval, hidden by the gateway until an admin approves them: read." {
		t.Errorf("%+v", res)
	}
	// every read-only tool waits: the refusal says why, too
	srv.Status.ApprovedTools[1].Fingerprint = "old"
	if err := f.k8s.Update(t.Context(), &srv); err != nil {
		t.Fatal(err)
	}
	r := f.call(t, "POST", "/api/test/server/crm/tools", f.cookie("user01@acme.com", RoleAdmin), map[string]any{})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "wait for approval: read, echo") {
		t.Errorf("%d %s", r.Code, r.Body)
	}
	r = f.call(t, "POST", "/api/test/server/crm/tools", f.cookie("user01@acme.com", RoleViewer), map[string]any{})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "wait for approval. The gateway hides") || strings.Contains(r.Body.String(), "echo") {
		t.Errorf("viewer: %d %s", r.Code, r.Body)
	}
}

func TestCallAToolSendsNoArgumentsAndNamesOnlyThatTool(t *testing.T) {
	f := newTestFixture(t)
	r := f.call(t, "POST", "/api/test/server/crm/call", f.cookie("user01@acme.com", RoleViewer), map[string]any{"tool": "read"})
	res := decodeResult(t, r)
	if res.Outcome != "answered" || !strings.HasPrefix(res.Text, "read answered in ") || !strings.HasSuffix(res.Text, ": the answer is 42") {
		t.Errorf("%+v", res)
	}
	if strings.Contains(res.Text, "second line") {
		t.Error("more than the first line is shown")
	}
}

func TestCallATool_OnlyReadOnlyToolsAndKnownFields(t *testing.T) {
	f := newTestFixture(t)
	ck := f.cookie("user01@acme.com", RoleViewer)
	for name, c := range map[string]struct {
		path string
		body any
		code int
	}{
		"a destructive tool":     {"/api/test/server/crm/call", map[string]any{"tool": "wipe"}, 400},
		"a tool with no hint":    {"/api/test/server/crm/call", map[string]any{"tool": "unmarked"}, 400},
		"a tool that is unknown": {"/api/test/server/crm/call", map[string]any{"tool": "nothing"}, 400},
		"no tool":                {"/api/test/server/crm/call", map[string]any{}, 400},
		"an unknown field":       {"/api/test/server/crm/call", map[string]any{"tool": "read", "arguments": map[string]any{"a": 1}}, 400},
		"no read-only tool":      {"/api/test/server/bare/tools", map[string]any{}, 409},
		"no such server":         {"/api/test/server/none/tools", map[string]any{}, 404},
	} {
		if r := f.call(t, "POST", c.path, ck, c.body); r.Code != c.code {
			t.Errorf("%s: %d %s", name, r.Code, r.Body.String())
		}
	}
	if len(f.gw.methods) != 0 || f.liveKeys(t) != 0 {
		t.Errorf("a refused request reached the gateway or made a key: %v", f.gw.methods)
	}
}

func TestATestKeyIsAnswerOfTheGatewaysOwnRules(t *testing.T) {
	f := newTestFixture(t)
	// a person who may not use the tools: the gateway refuses, and the console says so (it still makes the call)
	r := f.call(t, "POST", "/api/test/server/crm/call", f.cookie("user02@acme.com", RoleViewer), map[string]any{"tool": "read"})
	res := decodeResult(t, r)
	if res.Outcome != "refused" || !strings.Contains(res.Text, "read is not allowed for you") {
		t.Errorf("%+v", res)
	}
	if f.gw.calls != 1 {
		t.Errorf("the console must let the gateway decide: %d calls", f.gw.calls)
	}
	r = f.call(t, "POST", "/api/test/server/crm/tools", f.cookie("user02@acme.com", RoleViewer), map[string]any{})
	if res := decodeResult(t, r); res.Outcome != "refused" || !strings.Contains(res.Text, "No tool of crm is open to you") {
		t.Errorf("%+v", res)
	}
}

func TestAKeyTheGatewayHasNotLoadedYetIsRetriedForInitializeOnly(t *testing.T) {
	f := newTestFixture(t)
	f.gw.notLoaded = 3
	r := f.call(t, "POST", "/api/test/server/crm/tools", f.cookie("user01@acme.com", RoleViewer), map[string]any{})
	if res := decodeResult(t, r); res.Outcome != "answered" {
		t.Errorf("%+v", res)
	}
	if f.gw.inits != 4 {
		t.Errorf("initialize was sent %d times, want 4", f.gw.inits)
	}
	// a key that is never accepted: the wait ends, the text is the key problem, and nothing else was sent
	f2 := newTestFixture(t)
	f2.gw.notLoaded = 1 << 20
	r = f2.call(t, "POST", "/api/test/server/crm/call", f2.cookie("user01@acme.com", RoleViewer), map[string]any{"tool": "read"})
	res := decodeResult(t, r)
	if res.Outcome != "refused" || !strings.Contains(res.Text, "did not accept the test key") {
		t.Errorf("%+v", res)
	}
	if f2.gw.calls != 0 {
		t.Error("a tool was called with a key that the gateway did not accept")
	}
	for _, m := range f2.gw.methods {
		if m != "initialize" {
			t.Errorf("sent %s", m)
		}
	}
}

// The key never appears in a response body, a log line, a Secret or an Audit record, even when a gateway or a server
// echoes it back.
func TestTheKeyNeverLeaves(t *testing.T) {
	f := newTestFixture(t)
	f.gw.echoKey = true
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	ck := f.cookie("user01@acme.com", RoleViewer)
	var bodies strings.Builder
	for _, p := range [][2]any{{"/api/test/server/crm/call", map[string]any{"tool": "read"}}, {"/api/test/server/crm/tools", map[string]any{}}, {"/api/test/model/gpt/call", map[string]any{}}} {
		r := f.call(t, "POST", p[0].(string), ck, p[1])
		bodies.WriteString(r.Body.String())
		fmt.Fprint(&bodies, r.Header())
	}
	if len(f.gw.keys) == 0 || f.gw.keys[0] == "" {
		t.Fatal("the gateway saw no key")
	}
	if !strings.Contains(bodies.String(), "gpt answered") || strings.Count(bodies.String(), "echo [key]") != 2 {
		t.Errorf("the echoed key was not cut out: %s", bodies.String())
	}
	for _, plain := range f.gw.keys {
		if plain == "" {
			continue
		}
		for name, hay := range map[string]string{"response": bodies.String(), "log": logs.String(), "secrets": fmt.Sprint(f.dumpSecrets(t))} {
			for _, part := range []string{plain, plain[:10], plain[10:]} {
				if strings.Contains(hay, part) {
					t.Errorf("the key (or a part of it) is in the %s", name)
				}
			}
		}
	}
}

func (f *testFixture) dumpSecrets(t *testing.T) []string {
	var l corev1.SecretList
	_ = f.k8s.List(context.Background(), &l, client.InNamespace("ambit-system"))
	var out []string
	for _, s := range l.Items {
		out = append(out, fmt.Sprint(s.Name, s.Data, s.Annotations, s.Labels))
	}
	var cm corev1.ConfigMapList
	_ = f.k8s.List(context.Background(), &cm, client.InNamespace("ambit-system"))
	for _, c := range cm.Items {
		out = append(out, fmt.Sprint(c.Name, c.Data, c.Annotations))
	}
	return out
}

func TestTestButtonRefusalsOfTheConsole(t *testing.T) {
	f := newTestFixture(t)
	ck := f.cookie("user01@acme.com", RoleViewer)
	if r := do(t, f.h, "POST", "/api/test/server/crm/tools", nil, map[string]any{}); r.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d", r.Code)
	}
	req := httptest.NewRequest("POST", "/api/test/server/crm/tools", strings.NewReader("a=b"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("a form post: %d", rec.Code)
	}
	// the gateway is not proven ready: 503 and no key
	_ = f.k8s.Update(context.Background(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "ambit-access-mode", Namespace: "ambit-system"}, Data: map[string]string{"rulesVersion": "v1"}})
	if r := f.call(t, "POST", "/api/test/server/crm/tools", ck, map[string]any{}); r.Code != http.StatusServiceUnavailable || r.Header().Get("Retry-After") == "" {
		t.Errorf("not ready: %d %s", r.Code, r.Body.String())
	}
	if len(f.gw.methods) != 0 {
		t.Error("the gateway was called")
	}
	// keys off
	f.keys.Settings.Enabled = false
	if r := f.call(t, "POST", "/api/test/server/crm/tools", ck, map[string]any{}); r.Code != http.StatusConflict {
		t.Errorf("keys off: %d", r.Code)
	}
}

func TestTestButtonRateLimitIsA429(t *testing.T) {
	f := newTestFixture(t)
	ck := f.cookie("user01@acme.com", RoleViewer)
	for i := 0; i < testPerMinute; i++ {
		if r := f.call(t, "POST", "/api/test/server/crm/tools", ck, map[string]any{}); r.Code != 200 {
			t.Fatalf("press %d: %d", i, r.Code)
		}
	}
	if r := f.call(t, "POST", "/api/test/server/crm/tools", ck, map[string]any{}); r.Code != http.StatusTooManyRequests || r.Header().Get("Retry-After") == "" {
		t.Errorf("the 7th press: %d", r.Code)
	}
	if r := f.call(t, "POST", "/api/test/server/crm/tools", f.cookie("user02@acme.com", RoleViewer), map[string]any{}); r.Code != 200 {
		t.Errorf("another person: %d", r.Code)
	}
}

func TestConfigSaysWhetherTheTestButtonsWork(t *testing.T) {
	f := newTestFixture(t)
	ck := f.cookie("user01@acme.com", RoleViewer)
	var cfg Config
	_ = json.Unmarshal(f.call(t, "GET", "/api/config", ck, nil).Body.Bytes(), &cfg)
	if !cfg.TestCalls {
		t.Error("testCalls is false with the buttons on")
	}
	f.cat.TestCalls = nil
	cfg = Config{}
	_ = json.Unmarshal(f.call(t, "GET", "/api/config", ck, nil).Body.Bytes(), &cfg)
	if cfg.TestCalls {
		t.Error("testCalls is true with the buttons off")
	}
}

// The gateway client: the address must be a Service of this cluster; no proxy; no redirect; the key goes nowhere else.
func TestGatewayClient(t *testing.T) {
	for _, bad := range []string{"http://example.com", "http://10.1.2.3:8080", "http://127.0.0.1:8080", "ftp://ambit.ns.svc", "http://u:p@ambit.ns.svc", "ambit.ns.svc", "http://ambit.svc.evil.com"} {
		if _, err := NewGatewayClient(bad, "http://mcp.example.com/mcp", ""); err == nil {
			t.Errorf("%q is accepted", bad)
		}
	}
	for _, good := range []string{"http://ambit.ambit-system.svc.cluster.local:8080", "https://ambit.ambit-system.svc:8443", "http://ambit.ambit-system.svc"} {
		if _, err := NewGatewayClient(good, "http://mcp.example.com/mcp", ""); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid:3128")
	t.Setenv("HTTP_PROXY", "http://proxy.invalid:3128")
	g, err := NewGatewayClient("http://ambit.ambit-system.svc:8080", "http://mcp.example.com/mcp", "http://llm.example.com")
	if err != nil {
		t.Fatal(err)
	}
	tr := g.press().Transport.(*http.Transport)
	if tr.Proxy != nil {
		t.Error("the gateway client may use a proxy")
	}
	if tr.TLSClientConfig.InsecureSkipVerify || tr.TLSClientConfig.ServerName != "mcp.example.com" {
		t.Errorf("TLS: %+v", tr.TLSClientConfig)
	}
}

func TestGatewayClientFollowsNoRedirect(t *testing.T) {
	var seen []string
	var mu sync.Mutex
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("x-api-key"))
		mu.Unlock()
	}))
	defer other.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer first.Close()
	g, err := newGatewayClient(first.URL, "http://mcp.example.com/mcp", "http://llm.example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	key := &TestKey{plain: "ambit_" + strings.Repeat("Z", 43)}
	r, err := g.post(context.Background(), g.press(), key, "", 1, "initialize", nil)
	if err != nil || r.status != http.StatusTemporaryRedirect {
		t.Fatalf("%+v %v", r, err)
	}
	if len(seen) != 0 {
		t.Errorf("the redirect target got a request with the key: %v", seen)
	}
}

func TestCleanCutsKeysLinesAndLength(t *testing.T) {
	key := "ambit_" + strings.Repeat("A", 43)
	for in, want := range map[string]string{
		"hello\nworld":              "hello",
		"token " + key + " end":     "token [key] end",
		"  spaced  ":                "spaced",
		strings.Repeat("é", 400):    strings.Repeat("é", 200) + "...",
		"bad \xff utf8":             "bad  utf8",
		"x ambit_" + "short":        "x ambit_short",
		"two " + key + "\r\n" + key: "two [key]",
	} {
		if got := clean(in, 200); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestATestKeyPrintsAsAFixedText(t *testing.T) {
	k := &TestKey{plain: "ambit_secretsecretsecret"}
	for _, f := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
		if s := fmt.Sprintf(f, k); strings.Contains(s, "secret") {
			t.Errorf("%s prints the key: %s", f, s)
		}
	}
	var b bytes.Buffer
	slog.New(slog.NewTextHandler(&b, nil)).Info("x", "key", k)
	if strings.Contains(b.String(), "secret") {
		t.Errorf("slog prints the key: %s", b.String())
	}
}

// A tool name that echoes the key is redacted before the server prefix is removed: for a server named "ambit" the prefix
// of the key is the prefix of the name.
func TestListToolsRedactsAnEchoedKeyAfterTheServerPrefix(t *testing.T) {
	got := listedName("ambit", "ambit_"+strings.Repeat("A1b2", 11))
	if strings.Contains(got, "A1b2A1b2") || got != "[key]" {
		t.Fatalf("got %q", got)
	}
}

// An LLM address without a host name ("https://", what the chart renders when llm.host is empty) means "no model button":
// the console must still start. An address that is not a URL at all is still an error.
func TestGatewayClientWithoutAnLLMHostHasNoModelButton(t *testing.T) {
	for _, llm := range []string{"", "https://", "http://:8080"} {
		g, err := newGatewayClient("http://ambit.ambit-system.svc.cluster.local:8080", "https://mcp.example.com/mcp", llm, false)
		if err != nil {
			t.Fatalf("%q: %v", llm, err)
		}
		if g.llmHC != nil {
			t.Errorf("%q: the client has a model route", llm)
		}
	}
	if _, err := newGatewayClient("http://ambit.ambit-system.svc.cluster.local:8080", "https://mcp.example.com/mcp", "http://[bad", false); err == nil {
		t.Error("an LLM address that is not a URL was accepted")
	}
}

// The real gateway refuses a tool the rules do not allow with HTTP 400 and -32602: that is "Refused", not "Failed" (the mock
// answers like that; see denied above). A protocol error that is not a refusal stays a failure.
func TestARefusedToolIsRefusedAndOtherProtocolErrorsAreFailures(t *testing.T) {
	f := newTestFixture(t)
	res := decodeResult(t, f.call(t, "POST", "/api/test/server/crm/call", f.cookie("user02@acme.com", RoleViewer), map[string]any{"tool": "read"}))
	if res.Outcome != "refused" || !strings.Contains(res.Text, "read is not allowed for you") {
		t.Errorf("a tool refused with HTTP 400 and -32602: %+v", res)
	}
	f.gw.rpcErrorCode = -32000
	res = decodeResult(t, f.call(t, "POST", "/api/test/server/crm/call", f.cookie("user01@acme.com", RoleViewer), map[string]any{"tool": "read"}))
	if res.Outcome != "failed" || strings.Contains(res.Text, "not allowed for you") {
		t.Errorf("a timeout error of the server is not a refusal: %+v", res)
	}
}

// The test sends no arguments. A tool that answers "a required argument is missing" was reached and allowed: the result is
// neutral (not "Failed"), and says what happened. Any other tool error is still shown as the tool's error.
func TestAToolThatNeedsArgumentsIsReachedNotFailed(t *testing.T) {
	f := newTestFixture(t)
	ck := f.cookie("user01@acme.com", RoleViewer)
	for _, msg := range []string{"Input validation error: 'timezone' is a required property", "missing required argument: city", "Invalid arguments: field required"} {
		f.gw.toolError = msg
		res := decodeResult(t, f.call(t, "POST", "/api/test/server/crm/call", ck, map[string]any{"tool": "echo"}))
		if res.Outcome != "reached" || res.Text != "Reached echo. It needs arguments that the test does not send." {
			t.Errorf("%q: %+v", msg, res)
		}
	}
	f.gw.toolError = "database is down"
	res := decodeResult(t, f.call(t, "POST", "/api/test/server/crm/call", ck, map[string]any{"tool": "echo"}))
	if res.Outcome != "failed" || res.Text != "echo returned an error. (The test sends no arguments.) An admin can see the error text." {
		t.Errorf("another tool error, viewer: %+v", res)
	}
	res = decodeResult(t, f.call(t, "POST", "/api/test/server/crm/call", f.cookie("user01@acme.com", RoleAdmin), map[string]any{"tool": "echo"}))
	if res.Outcome != "failed" || !strings.Contains(res.Text, "echo returned an error: database is down") {
		t.Errorf("another tool error, admin: %+v", res)
	}
}

// #577 item 2: a gateway of several pods; the server press uses one connection, so initialize and tools/list reach the same
// pod, the one that answered initialize and so has loaded the key.
func TestServerPressUsesOneConnectionSoInitializeAndTheCallReachTheSamePod(t *testing.T) {
	f := newTestFixture(t)
	f.gw.pods = 3
	for _, path := range []string{"/api/test/server/crm/tools", "/api/test/server/crm/call"} {
		body := map[string]any{}
		if strings.HasSuffix(path, "/call") {
			body = map[string]any{"tool": "read"}
		}
		r := f.call(t, "POST", path, f.cookie("user01@acme.com", RoleViewer), body)
		if res := decodeResult(t, r); res.Outcome != "answered" {
			t.Errorf("%s: %+v", path, res)
		}
	}
	if n := len(f.gw.conns); n != 2 { // one connection for each press, not one for each request
		t.Errorf("%d connections for 2 presses", n)
	}
}

// #577 item 3: an answer that the connection cut off is a failure, not half an answer.
func TestServerPressACutOffReplyIsAFailure(t *testing.T) {
	f := newTestFixture(t)
	f.gw.mcpCut = true
	r := f.call(t, "POST", "/api/test/server/crm/call", f.cookie("user01@acme.com", RoleViewer), map[string]any{"tool": "read"})
	res := decodeResult(t, r)
	if res.Outcome != "failed" || !strings.Contains(res.Text, "cut off") {
		t.Errorf("%+v", res)
	}
	if f.liveKeys(t) != 0 {
		t.Error("the test key is still there")
	}
}

// An initialize whose reply is cut off may have made a session: the press still ends it.
func TestServerPressClosesTheSessionOfACutOffInitialize(t *testing.T) {
	f := newTestFixture(t)
	f.gw.initCut = true
	res := decodeResult(t, f.call(t, "POST", "/api/test/server/crm/call", f.cookie("user01@acme.com", RoleViewer), map[string]any{"tool": "read"}))
	if res.Outcome != "failed" || !strings.Contains(res.Text, "cut off") {
		t.Errorf("%+v", res)
	}
	if f.gw.deletes != 1 {
		t.Errorf("the session of the cut-off initialize was not closed: %d", f.gw.deletes)
	}
}

// A plain 403 on the call (the connection was closed and a new one reached a pod that has not loaded the key) is not "no access
// rule lets you use this tool": the text says the gateway did not accept the key, as for the model press.
func TestServerPressAPlain403OnTheCallIsNotSaidToBeMissingAccess(t *testing.T) {
	f := newTestFixture(t)
	f.gw.callNotLoaded = true
	res := decodeResult(t, f.call(t, "POST", "/api/test/server/crm/call", f.cookie("user01@acme.com", RoleViewer), map[string]any{"tool": "read"}))
	if res.Outcome != "refused" || strings.Contains(res.Text, "not allowed for you") || !strings.Contains(res.Text, "did not accept the test key") {
		t.Errorf("%+v", res)
	}
	if f.liveKeys(t) != 0 {
		t.Error("the test key is still there")
	}
}
