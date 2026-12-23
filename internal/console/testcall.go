package console

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/otlplog"
	"github.com/craftsman-apps/ambit/internal/refusal"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The test buttons of the server page (docs/maintainers/console-test-key.md). The console makes a test key (testkey.go),
// calls the gateway with it as any client would, shows the answer in plain words, and deletes the key.

const (
	testPressLimit  = 60 * time.Second
	testMCPTimeout  = 15 * time.Second
	testTextLimit   = 300
	testReplyLimit  = 200
	testMaxResponse = 1 << 20
)

// A new key may not be loaded by the gateway yet (tests shorten these).
var testWaitForKey, testWaitStep = 10 * time.Second, 500 * time.Millisecond

// TestResult is the answer to a press: plain words, never the key.
type TestResult struct {
	Kind    string `json:"kind"`    // "tools" or "call"
	Outcome string `json:"outcome"` // answered, refused, failed
	Text    string `json:"text"`
	MS      int64  `json:"ms"`
	KeyID   string `json:"keyId,omitempty"`
	// plain replaces Text for everyone but an admin, when Text holds what the server or the provider said about an error.
	plain string
}

// TestCalls is the part of the console that calls the gateway for a test; nil on the Catalog switches the buttons off.
type TestCalls struct {
	Gateway *GatewayClient
}

// GatewayClient calls the gateway's Service in this cluster. It is its own HTTP client: it uses no proxy (the key must never
// go through one) and follows no redirect (Go would copy the key's header to the target), and it verifies the certificate
// for the route's host name; there is no setting to skip that.
type GatewayClient struct {
	base    *url.URL
	host    string              // the MCP route's host name: the Host header and the TLS server name
	path    string              // the MCP path
	press   func() *http.Client // the client of one press: one connection (tests replace it)
	llmHost string              // the same for the LLM route (the model test button); "" when the install has no LLM URL
	llmHC   *http.Client
}

var clusterHost = regexp.MustCompile(`\.svc(\.cluster\.local)?$`)

// NewGatewayClient refuses an address that is not a Service of this cluster, so a wrong setting can never send a key
// outside it. rawURL is the Service address (the chart derives it; it is not an operator setting), mcpURL is the MCP URL
// the chart shows to people (only its host name and path are used).
func NewGatewayClient(rawURL, mcpURL, llmURL string) (*GatewayClient, error) {
	return newGatewayClient(rawURL, mcpURL, llmURL, false)
}

// newHTTPClient is an HTTP client for one route host: no proxy, no redirect, the certificate checked for that host name.
// With oneConn the client keeps its connection and uses no other: a press that sends several requests (the model test) must
// reach the same gateway pod with all of them, because only that pod is known to have loaded the key.
func newHTTPClient(serverName string, oneConn bool) *http.Client {
	tr := &http.Transport{
		Proxy:                 nil, // never a proxy, although HTTPS_PROXY may be set for the price list
		TLSClientConfig:       &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12},
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: testMCPTimeout,
		DisableKeepAlives:     !oneConn,
	}
	if oneConn {
		tr.MaxConnsPerHost, tr.MaxIdleConnsPerHost, tr.IdleConnTimeout = 1, 1, 30*time.Second
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func newGatewayClient(rawURL, mcpURL, llmURL string, anyHost bool) (*GatewayClient, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, fmt.Errorf("the gateway address %q is not a http or https URL", rawURL)
	}
	if !anyHost && !clusterHost.MatchString(u.Hostname()) {
		return nil, fmt.Errorf("the gateway address %q is not a Service of this cluster (*.svc or *.svc.cluster.local)", rawURL)
	}
	m, err := url.Parse(mcpURL)
	if err != nil || m.Hostname() == "" {
		return nil, fmt.Errorf("the MCP URL %q is not a URL", mcpURL)
	}
	g := &GatewayClient{base: &url.URL{Scheme: u.Scheme, Host: u.Host}, host: m.Hostname(), path: cmpPath(m.Path)}
	g.press = func() *http.Client { return newHTTPClient(g.host, true) }
	if llmURL != "" {
		l, err := url.Parse(llmURL)
		if err != nil {
			return nil, fmt.Errorf("the LLM URL %q is not a URL", llmURL)
		}
		if l.Hostname() != "" { // no host name (llm.host is empty): no model button; the console still starts
			g.llmHost, g.llmHC = l.Hostname(), newHTTPClient(l.Hostname(), false)
		}
	}
	return g, nil
}

func cmpPath(p string) string {
	if p == "" {
		return "/mcp"
	}
	return p
}

// secretShape is what a key looks like; it is cut out of every text that comes from outside.
var secretShape = regexp.MustCompile(`ambit_[0-9A-Za-z]{10,}`)

// clean makes text from outside safe to show: no key, one line, not too long, valid text.
func clean(s string, limit int) string {
	s = secretShape.ReplaceAllString(s, "[key]")
	s = strings.ToValidUTF8(s, "")
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > limit {
		s = string([]rune(s)[:limit]) + "..."
	}
	return s
}

// gwReply is one answer of the gateway to a JSON-RPC request.
type gwReply struct {
	status  int
	session string
	rpc     struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
}

// post sends one JSON-RPC request with the key. The body is built with json.Marshal. The key goes out in one header.
func (g *GatewayClient) post(ctx context.Context, hc *http.Client, key *TestKey, session string, id int, method string, params any) (gwReply, error) {
	body := map[string]any{"jsonrpc": "2.0", "method": method}
	if id != 0 {
		body["id"] = id
	}
	if params != nil {
		body["params"] = params
	}
	b, err := json.Marshal(body)
	if err != nil {
		return gwReply{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, testMCPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.base.String()+g.path, bytes.NewReader(b))
	if err != nil {
		return gwReply{}, errors.New("the request could not be made")
	}
	g.headers(req, key, session)
	req.Header.Set("Content-Type", "application/json")
	resp, err := send(hc, req)
	if err != nil {
		return gwReply{}, errUnreachable(err)
	}
	defer resp.Body.Close()
	out := gwReply{status: resp.StatusCode, session: resp.Header.Get("Mcp-Session-Id")}
	data, err := io.ReadAll(io.LimitReader(resp.Body, testMaxResponse))
	if err != nil { // the connection ended before the whole answer came: do not read half an answer as an answer
		return gwReply{session: out.session}, errors.New("the gateway cut off its reply") // the session is still closed by the caller
	}
	// The gateway refuses a tool the rules do not allow with HTTP 400 and a JSON-RPC error (-32602), so that body is read too.
	if (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusBadRequest) && id != 0 {
		_ = json.Unmarshal(jsonOf(resp.Header.Get("Content-Type"), data), &out.rpc)
	}
	return out, nil
}

func (g *GatewayClient) headers(req *http.Request, key *TestKey, session string) {
	req.Host = g.host
	req.Header.Set("x-api-key", key.reveal())
	req.Header.Set("Accept", "application/json, text/event-stream")
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
}

// send is hc.Do, with one more try when the connection could not be made (a lost SYN, a DNS answer that did not come: #849). Then
// nothing was sent, so sending again cannot make a second call. A failure after the connection was made is never repeated.
func send(hc *http.Client, req *http.Request) (*http.Response, error) {
	resp, err := hc.Do(req)
	var op *net.OpError
	if err == nil || !errors.As(err, &op) || op.Op != "dial" || req.Context().Err() != nil {
		return resp, err
	}
	if req.GetBody != nil {
		body, gerr := req.GetBody()
		if gerr != nil {
			return nil, err
		}
		req.Body = body
	}
	return hc.Do(req)
}

// errUnreachable never wraps the error of net/http: it can hold the URL, and the text must hold nothing else than a class.
func errUnreachable(err error) error {
	var tlsErr *tls.CertificateVerificationError
	if errors.As(err, &tlsErr) {
		return errors.New("the console cannot reach the gateway securely: its certificate cannot be verified")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("the gateway did not answer in time")
	}
	return errors.New("the gateway did not answer")
}

// jsonOf returns the JSON of an answer that is plain JSON or a server-sent event stream (the first data line).
func jsonOf(contentType string, data []byte) []byte {
	if !strings.HasPrefix(contentType, "text/event-stream") {
		return data
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), testMaxResponse)
	for sc.Scan() {
		if d, ok := strings.CutPrefix(sc.Text(), "data:"); ok && strings.TrimSpace(d) != "" {
			return []byte(strings.TrimSpace(d))
		}
	}
	return nil
}

// open opens an MCP session. The gateway answers 403 for a key it has not loaded yet, and `initialize` has no check of the
// person's rules and counts against no budget, so it is repeated (and only it) until the key is 10 seconds old.
func (g *GatewayClient) open(ctx context.Context, hc *http.Client, key *TestKey) (string, gwReply, error) {
	start := time.Now()
	for {
		r, err := g.post(ctx, hc, key, "", 1, "initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "ambit-console", "version": "1"}})
		if err != nil || r.status != http.StatusForbidden || time.Since(start) > testWaitForKey {
			return r.session, r, err
		}
		select {
		case <-ctx.Done():
			return "", r, ctx.Err()
		case <-time.After(testWaitStep):
		}
	}
}

// closeSession ends the MCP session, so the gateway and the server behind it do not keep it open. A failure is not an error.
func (g *GatewayClient) closeSession(ctx context.Context, hc *http.Client, key *TestKey, session string) {
	if session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, g.base.String()+g.path, nil)
	if err != nil {
		return
	}
	g.headers(req, key, session)
	if resp, err := hc.Do(req); err == nil {
		resp.Body.Close()
	}
}

// readOnlyTools are the tools of a server that the console may test: the ones the server marks read-only, and not the
// ones that are new or changed (the gateway hides them until an admin approves them). A server's hint is its own claim;
// the guarantee is that a test key cannot call a tool the server does not mark read-only.
func readOnlyTools(s *v1.Server) []string {
	changed := changedTools(*s)
	var out []string
	for _, t := range s.Status.Tools {
		if t.ReadOnlyHint != nil && *t.ReadOnlyHint && !slices.Contains(changed, t.Name) {
			out = append(out, t.Name)
		}
	}
	return out
}

// waitingTools are the tools that changed or are new (the read-only ones only when readOnly): the gateway hides them, so a test cannot
// show them, and the answer must not leave them out (#668). The names are the server's words and are cleaned like the listed ones.
func waitingTools(s *v1.Server, readOnly bool) []string {
	changed := changedTools(*s)
	var out []string
	for _, t := range s.Status.Tools {
		if slices.Contains(changed, t.Name) && (!readOnly || t.ReadOnlyHint != nil && *t.ReadOnlyHint) {
			out = append(out, clean(t.Name, 120))
		}
	}
	return out
}

type testBody struct {
	Tool string `json:"tool"`
}

func decodeTestBody(w http.ResponseWriter, r *http.Request) (testBody, bool) {
	var in testBody
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, `send {} or {"tool": "<name>"}`)
		return in, false
	}
	return in, true
}

func (c *Catalog) registerTestCalls(mux *http.ServeMux, allow func(string, func(http.ResponseWriter, *http.Request, Session), ...string) http.HandlerFunc) {
	if c.TestCalls == nil || c.Keys == nil {
		return
	}
	mux.HandleFunc("POST /api/test/server/{name}/tools", allow("", func(w http.ResponseWriter, r *http.Request, s Session) { c.testServer(w, r, s, "tools") }))
	mux.HandleFunc("POST /api/test/server/{name}/call", allow("", func(w http.ResponseWriter, r *http.Request, s Session) { c.testServer(w, r, s, "call") }))
	c.registerTestModel(mux, allow)
}

// testServer is List tools (kind "tools") and Call a tool (kind "call").
func (c *Catalog) testServer(w http.ResponseWriter, r *http.Request, s Session, kind string) {
	w.Header().Set("Cache-Control", "no-store")
	in, ok := decodeTestBody(w, r)
	if !ok {
		return
	}
	var srv v1.Server
	if err := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: r.PathValue("name")}, &srv); err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, http.StatusNotFound, "no such server")
			return
		}
		serverErr(w, err)
		return
	}
	safe := readOnlyTools(&srv)
	if len(safe) == 0 {
		c.recordNotReadOnly(s, "server", srv.Name, kind, "no read-only tool")
		msg := "This server marks no tool as read-only, so the console does not test it. Use the test snippet."
		if w := waitingTools(&srv, true); len(w) > 0 {
			msg = "The read-only tools of this server wait for approval: " + strings.Join(w, ", ") + ". The gateway hides them until an admin approves them on the server page."
			if !seesAll(s) { // the names of tools that wait are not approved text
				msg = "The read-only tools of this server wait for approval. The gateway hides them until an admin approves them."
			}
		}
		writeErr(w, http.StatusConflict, msg)
		return
	}
	targets := safe
	if kind == "call" {
		// The browser's choice of a tool is never trusted: only a tool the server marks read-only, and the key names that one tool.
		if !slices.Contains(safe, in.Tool) {
			c.recordNotReadOnly(s, "server", srv.Name, kind, "tool not read-only") // the tool's name came from the browser: it is not recorded
			writeErr(w, http.StatusBadRequest, "This tool is not marked read-only by the server, so the console does not call it.")
			return
		}
		targets = []string{in.Tool}
	}
	entries := make([]string, len(targets))
	for i, t := range targets {
		entries[i] = "tool:" + srv.Name + "/" + t
	}
	ctx, cancel := context.WithTimeout(r.Context(), testPressLimit)
	defer cancel()
	key, err := c.Keys.CreateTest(ctx, s, TestKeySpec{Kind: "server", Object: srv.Name, Scope: ScopeMCP, Targets: entries})
	if err != nil {
		c.recordRefused(r.Context(), s, "server", srv.Name, kind, toolOf(kind, in.Tool), err)
		keyErr(w, err)
		return
	}
	// Close runs also when the call panics: the key and its slot must not outlive the press.
	closed := false
	defer func() {
		if !closed {
			_ = key.Close(r.Context())
		}
	}()
	start := time.Now()
	res := c.TestCalls.Gateway.runServerTest(ctx, key, srv.Name, kind, in.Tool)
	if w := waitingTools(&srv, false); kind == "tools" && (res.Outcome == "answered" || res.Outcome == "refused") && len(w) > 0 {
		if seesAll(s) {
			res.Text += " Waiting for approval, hidden by the gateway until an admin approves them: " + strings.Join(w, ", ") + "."
		} else {
			res.Text += " Some tools wait for approval. The gateway hides them until an admin approves them."
		}
	}
	res.forReader(s)
	res.MS, res.KeyID = time.Since(start).Milliseconds(), key.Key().ID
	closeErr := key.Close(r.Context())
	closed = true
	c.recordTest(r.Context(), s, "server", srv.Name, kind, toolOf(kind, in.Tool), key.Key(), res, closeErr)
	writeJSON(w, http.StatusOK, res)
}

// forReader takes out of the answer what only an admin may read.
func (res *TestResult) forReader(s Session) {
	if !seesAll(s) && res.plain != "" {
		res.Text = res.plain
	}
}

// runServerTest opens a session, lists the tools or calls one, and closes the session. Every text that comes from the gateway
// or the server is cleaned (no key, one line, cut).
func (g *GatewayClient) runServerTest(ctx context.Context, key *TestKey, server, kind, tool string) TestResult {
	res := TestResult{Kind: kind, Outcome: "failed"}
	// One connection for the whole press: the gateway has several pods, and only the pod that answered initialize is known to have
	// loaded the key. The connection is closed when the press ends.
	hc := g.press()
	defer hc.CloseIdleConnections()
	session, r, err := g.open(ctx, hc, key)
	defer g.closeSession(ctx, hc, key, session) // also after an initialize whose reply was cut off: it may have made a session
	if err != nil {
		res.Text = clean(err.Error(), testTextLimit)
		return res
	}
	switch {
	case r.status == http.StatusForbidden || r.status == http.StatusUnauthorized:
		res.Outcome, res.Text = "refused", "The gateway did not accept the test key. Wait a moment and try again. If it happens again, tell an administrator."
		return res
	case r.status != http.StatusOK || r.rpc.Error != nil:
		res.Text = "The gateway could not open a session with " + server + "."
		return res
	}
	if _, err := g.post(ctx, hc, key, session, 0, "notifications/initialized", nil); err != nil {
		res.Text = clean(err.Error(), testTextLimit)
		return res
	}
	if kind == "tools" {
		return g.listTools(ctx, hc, key, session, server, res)
	}
	return g.callTool(ctx, hc, key, session, server, tool, res)
}

func (g *GatewayClient) listTools(ctx context.Context, hc *http.Client, key *TestKey, session, server string, res TestResult) TestResult {
	r, err := g.post(ctx, hc, key, session, 2, "tools/list", nil)
	if err != nil {
		res.Text = clean(err.Error(), testTextLimit)
		return res
	}
	var l struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if r.status != http.StatusOK || r.rpc.Error != nil || json.Unmarshal(r.rpc.Result, &l) != nil {
		res.Text = "The gateway could not list the tools of " + server + "."
		return res
	}
	res.Outcome = "answered"
	if len(l.Tools) == 0 {
		res.Outcome = "refused"
		res.Text = "No tool of " + server + " is open to you: no access rule names a read-only tool of this server for you."
		return res
	}
	names := make([]string, len(l.Tools))
	for i, t := range l.Tools {
		names[i] = listedName(server, t.Name)
	}
	res.Text = fmt.Sprintf("%d read-only tool%s: %s.", len(names), map[bool]string{true: "", false: "s"}[len(names) == 1], strings.Join(names, ", "))
	return res
}

// listedName is a tool's name as the page shows it: redacted first (the server prefix may be part of an echoed key),
// then without the server prefix.
func listedName(server, wire string) string {
	return strings.TrimPrefix(clean(wire, 120), server+"_")
}

// rpcInvalidParams is the JSON-RPC code the gateway answers for a tool that is unknown to the person (the rules hide it).
const rpcInvalidParams = -32602

// missingArguments recognizes a tool error that says a required argument is missing, in the words of the common MCP SDKs. A
// heuristic: a tool that words it differently is shown as the tool's own error, which is still true.
var missingArguments = regexp.MustCompile(`(?i)input validation|required property|missing required|required argument|required parameter|field required|invalid arguments`)

func (g *GatewayClient) callTool(ctx context.Context, hc *http.Client, key *TestKey, session, server, tool string, res TestResult) TestResult {
	t0 := time.Now()
	r, err := g.post(ctx, hc, key, session, 3, "tools/call", map[string]any{"name": server + "_" + tool, "arguments": map[string]any{}})
	if err != nil {
		res.Text = clean(err.Error(), testTextLimit)
		return res
	}
	took := fmt.Sprintf("%.1f s", time.Since(t0).Seconds())
	// A plain 403 is the gateway's answer to a key that the pod has not loaded (a new connection can reach such a pod): it says
	// nothing about the rules. The denial of a tool is the JSON-RPC error -32602 (HTTP 400). Another protocol error (a timeout of
	// the server, for example) is a failure.
	if r.status == http.StatusForbidden || r.status == http.StatusUnauthorized {
		res.Outcome, res.Text = "refused", "The gateway did not accept the test key. Wait a moment and try again. If it happens again, tell an administrator."
		return res
	}
	if r.rpc.Error != nil && r.rpc.Error.Code == rpcInvalidParams {
		res.Outcome, res.Text = "refused", tool+" is not allowed for you: no access rule lets you use this tool, or the tool needs a sign-in of yours at the server (My connections)."
		return res
	}
	var c struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if r.status != http.StatusOK || json.Unmarshal(r.rpc.Result, &c) != nil {
		res.Text = "The gateway could not call " + tool + "."
		return res
	}
	first := ""
	for _, p := range c.Content {
		if p.Text != "" {
			first = clean(p.Text, testReplyLimit)
			break
		}
	}
	if c.IsError && missingArguments.MatchString(first) {
		// The call reached the server and the rules allowed it; the test sends no arguments, so the tool says what it lacks.
		res.Outcome, res.Text = "reached", "Reached "+tool+". It needs arguments that the test does not send."
		return res
	}
	if c.IsError {
		res.Text = tool + " returned an error: " + first + " (The test sends no arguments.)"
		res.plain = tool + " returned an error. (The test sends no arguments.) An admin can see the error text."
		return res
	}
	res.Outcome = "answered"
	res.Text = tool + " answered in " + took
	if first != "" {
		res.Text += ": " + first
	}
	return res
}

// recordTest writes the Audit record of one press: who, which server and tool, the key ID, the outcome, and whether the key was
// deleted. It never holds the key or its hash. Without an Audit store the console logs one line. A failure never changes the answer.
func (c *Catalog) recordTest(ctx context.Context, s Session, objKind, object, kind, tool string, k Key, res TestResult, closeErr error) {
	deleted := closeErr == nil
	slog.Info("console test", "person", s.Email, "object", objKind+"/"+object, "action", kind, "tool", tool, "key", k.ID, "outcome", res.Outcome, "ms", res.MS, "keyDeleted", deleted)
	c.sendTestRecord(s, objKind, object, kind, tool, otlplog.Str("ambit.test.key_id", k.ID), otlplog.Str("ambit.test.created", k.Created.Format(time.RFC3339)),
		otlplog.Str("ambit.test.outcome", res.Outcome), otlplog.Str("ambit.test.key_deleted", fmt.Sprint(deleted)))
}

// recordRefused writes the Audit record of a press the console itself refused before it made a key (a limit, the gateway not
// proven ready, keys off, not the writer): there is no key ID, and the reason is a fixed word.
func (c *Catalog) recordRefused(ctx context.Context, s Session, objKind, object, kind, tool string, err error) {
	reason := "error"
	switch {
	case errors.Is(err, ErrGatewayNotReady):
		reason = "gateway not ready"
	case errors.Is(err, ErrTestTooFast), errors.Is(err, ErrTestBusy), errors.Is(err, ErrTestInstallationBusy):
		reason = "limit"
	case errors.Is(err, ErrKeysOff):
		reason = "keys off"
	case errors.Is(err, ErrNotLeader):
		reason = "not the key writer"
	case errors.Is(err, ErrOffboarded):
		reason = "offboarded"
	case errors.Is(err, ErrSignInAgain):
		reason = "sign in again"
	}
	noteRecorded(ctx) // the answer (a 403 for a person who is offboarded) has this record
	slog.Info("console test refused", "person", s.Email, "object", objKind+"/"+object, "action", kind, "reason", reason)
	c.sendTestRecord(s, objKind, object, kind, tool, otlplog.Str("ambit.test.outcome", "console-refused"), otlplog.Str("ambit.test.reason", reason))
}

// recordNotReadOnly writes the console-test record of a press that asks for a tool the console does not test (it is not
// marked read-only), or for an object that has no such tool: refused before any key exists.
func (c *Catalog) recordNotReadOnly(s Session, objKind, object, kind, reason string) {
	// Like every refusal that needs no key, it is limited per person, so a loop of presses cannot fill the queue of the other records.
	ev, ok := c.recorder().Admit(refusal.Event{Area: "console-test", Reason: reason, Actor: s.Email, Route: objKind + "/" + object + "/" + kind})
	if !ok {
		return
	}
	slog.Info("console test refused", "person", s.Email, "object", objKind+"/"+object, "action", kind, "reason", reason)
	more := []*commonpb.KeyValue{otlplog.Str("ambit.test.outcome", "console-refused"), otlplog.Str("ambit.test.reason", reason)}
	if ev.Suppressed > 0 {
		more = append(more, otlplog.Str("ambit.refusal.suppressed", strconv.Itoa(ev.Suppressed)))
	}
	c.sendTestRecord(s, objKind, object, kind, "", more...)
}

func (c *Catalog) sendTestRecord(s Session, objKind, object, kind, tool string, more ...*commonpb.KeyValue) {
	if c.AppAudit == nil {
		return
	}
	attrs := append([]*commonpb.KeyValue{otlplog.Str("ambit.kind", "console-test"), otlplog.Str("ambit.actor", s.Email), otlplog.Str("ambit.actor.role", s.Role),
		otlplog.Str("mcp.target", map[bool]string{true: object, false: ""}[objKind == "server"]), otlplog.Str("ambit.test.object", objKind+"/"+object), otlplog.Str("ambit.test.action", kind), otlplog.Str("ambit.test.tool", tool)}, more...)
	c.AppAudit.exp.Send(otlplog.Record(time.Now().UTC(), "console-test", attrs...))
}

// toolOf is the tool a press names: only Call a tool has one. The body of List tools is not trusted, so it is never recorded.
func toolOf(kind, tool string) string {
	if kind == "call" {
		return tool
	}
	return ""
}
