package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/big"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ToolLister reads the tools a running Server offers.
type ToolLister func(ctx context.Context, s v1.Server) ([]v1.Tool, error)

// ListTools asks the Server's ToolHive proxy for its tools. The NetworkPolicy lets only the gateway
// and this controller reach the proxy.
func ListTools(ctx context.Context, s v1.Server) ([]v1.Tool, error) {
	endpoint := Endpoint(s)
	if s.Spec.Connection != "" {
		// Per-user servers need a user's token; without --console-tools-url their tools stay unlisted
		// and rules grant "all tools". With it, WithConsoleTools sends them to the console instead.
		return nil, errToolsNotRead
	}
	return listToolsHTTP(ctx, endpoint, s.Spec.Transport, noRedirects)
}

// ProbeProxy asks the proxy of an image server that needs a person's token (connection) whether the server
// answers. It sends no token, so the server may refuse (401): any HTTP answer below 500 counts. ToolHive's
// proxy answers 502 while the container does not listen yet.
func ProbeProxy(ctx context.Context, s v1.Server) error {
	return probeAt(ctx, Endpoint(s))
}

func probeAt(ctx context.Context, endpoint string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := noRedirects.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 500 {
		return fmt.Errorf("probe %s: status %d", endpoint, resp.StatusCode)
	}
	return nil
}

// noRedirects keeps tool discovery at the approved URL: a redirect could otherwise send the
// controller to an address nobody approved, such as a cloud metadata service.
var noRedirects = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
	return errors.New("redirects are not followed: approve the final URL instead")
}}

type bearerTransport struct {
	token, scheme, host string
	next                http.RoundTripper
}

// RoundTrip adds the token only for the server's own scheme and host.
func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme == b.scheme && r.URL.Host == b.host {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return b.next.RoundTrip(r)
}

// BearerClient sends token to endpoint's host only and follows no redirects.
func BearerClient(base *http.Client, endpoint, token string) *http.Client {
	next := http.DefaultTransport
	if base != nil && base.Transport != nil {
		next = base.Transport
	}
	u, _ := url.Parse(endpoint)
	if u == nil {
		u = &url.URL{} // unparsable endpoint matches no request, so no token is sent
	}
	hc := &http.Client{Transport: bearerTransport{token: token, scheme: u.Scheme, host: u.Host, next: next},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if base != nil {
		hc.Timeout, hc.Jar = base.Timeout, base.Jar
	}
	return hc
}

// ListToolsAt lists the tools of an MCP server at a URL with one user's token (per-user servers). It
// follows no redirects, like ListTools.
func ListToolsAt(ctx context.Context, base *http.Client, endpoint, transport, bearer string) ([]v1.Tool, error) {
	return listToolsHTTP(ctx, endpoint, transport, BearerClient(base, endpoint, bearer))
}

// Fingerprint identifies a tool definition as clients see it (issue 299): the name, description, title, input schema,
// output schema and the standard annotations (title, readOnlyHint, destructiveHint, idempotentHint, openWorldHint,
// with the MCP defaults for missing hints). def is the tool's JSON object as the server sends it; name is passed apart
// because the gateway's tools/list prefixes it. Values are compared decoded, so key order, spacing and a default
// written out do not change it. _meta, icons and unknown annotations are not pinned. The annotations are read by their
// exact keys, like a client reads them (a key in another case is an unknown annotation). An integer of 64 bits that float64
// cannot hold keeps all its digits (#669, see normNumber); every other number counts as the float64 it names (1.0, 1e3 and 0.50
// too), so the fingerprint of a schema without such an integer is the one that was made before. A field of the wrong type makes a
// fingerprint that no read by the controller produces, so the tool stays hidden. ambit-guard computes the same value
// from the gateway's tools/list response; the controller reads the same answer as raw JSON (listToolsHTTP).
func Fingerprint(name string, def map[string]json.RawMessage) string {
	bad := map[string]bool{} // fields that could not be decoded
	var description, title string
	for field, v := range map[string]any{"description": &description, "title": &title} {
		if raw := def[field]; len(raw) > 0 && json.Unmarshal(raw, v) != nil {
			bad[field] = true
		}
	}
	var ann map[string]json.RawMessage // exact keys: encoding/json would match a struct's fields without case
	if raw := def["annotations"]; len(raw) > 0 && json.Unmarshal(raw, &ann) != nil {
		bad["annotations"] = true
	}
	var annTitle string
	var readOnly, destructive, idempotent, openWorld *bool
	for key, v := range map[string]any{"title": &annTitle, "readOnlyHint": &readOnly, "destructiveHint": &destructive, "idempotentHint": &idempotent, "openWorldHint": &openWorld} {
		if raw := ann[key]; len(raw) > 0 && json.Unmarshal(raw, v) != nil {
			bad["annotations"] = true
		}
	}
	hint := func(b *bool, dflt bool) bool {
		if b == nil {
			return dflt
		}
		return *b
	}
	canonical := func(field string) any {
		raw := def[field]
		if len(raw) == 0 {
			return nil
		}
		v, ok := decodeExact(raw)
		if !ok {
			bad[field], v = true, nil
		}
		return v // decoded: json.Marshal sorts map keys
	}
	in, out := canonical("inputSchema"), canonical("outputSchema")
	var fields []string // nil, not empty, when all decoded: the fingerprint of a tool that decodes was made with null here
	for f := range bad {
		fields = append(fields, f)
	}
	sort.Strings(fields)
	b, _ := json.Marshal([]any{"ambit-tool-v2", name, description, title, in, out,
		[]any{annTitle, hint(readOnly, false), hint(destructive, true), hint(idempotent, false), hint(openWorld, true)}, fields})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// decodeExact decodes JSON with the numbers read as normNumber says. It reports false when raw is not one JSON value or a number is out of
// float64's range (as json.Unmarshal into an interface did before).
func decodeExact(raw []byte) (any, bool) {
	if !json.Valid(raw) {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return nil, false
	}
	return normNumbers(v)
}

func normNumbers(v any) (any, bool) {
	switch x := v.(type) {
	case json.Number:
		return normNumber(x)
	case map[string]any:
		for k, e := range x {
			n, ok := normNumbers(e)
			if !ok {
				return nil, false
			}
			x[k] = n
		}
	case []any:
		for i, e := range x {
			n, ok := normNumbers(e)
			if !ok {
				return nil, false
			}
			x[i] = n
		}
	}
	return v, true
}

// normNumber reads a number as the gateway passes it on. The gateway parses a tool's schema and writes it again before ambit-guard sees it, and
// its parser keeps an integer of 64 bits as it is and every other number as a float64. So an integer that fits in 64 bits and that float64 does
// not hold exactly (above 2^53, mostly) keeps its digits (#669); every other number is the float64 that it names, as it was before, which keeps
// the fingerprint of every tool whose numbers float64 holds. A decimal with more digits than float64 holds is not told apart from its neighbours:
// the gateway does not keep them either.
func normNumber(n json.Number) (any, bool) {
	s := string(n)
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, false // out of range
	}
	if strings.Trim(s, "-0123456789") != "" || len(s) > 25 { // not a plain integer (a 64-bit integer has at most 20 digits)
		return f, true
	}
	if _, err := strconv.ParseInt(s, 10, 64); err != nil {
		if _, err := strconv.ParseUint(s, 10, 64); err != nil {
			return f, true // beyond 64 bits: a float for the gateway too
		}
	}
	i, _ := new(big.Int).SetString(s, 10)
	if h, acc := new(big.Float).SetFloat64(f).Int(nil); acc == big.Exact && h.Cmp(i) == 0 {
		return f, true // float64 holds it: the same fingerprint as before
	}
	return n, true
}

// LegacyFingerprint is the fingerprint before 0.5.0: name, description and input schema only. Approvals stored in
// this form are moved to Fingerprint once, when the tool's legacy fingerprint still matches (pinTools).
func LegacyFingerprint(name, description string, inputSchema []byte) string {
	var v any
	canon := inputSchema
	if json.Unmarshal(inputSchema, &v) == nil {
		canon, _ = json.Marshal(v) // Go sorts map keys
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%s\n%s", name, description, canon)
	return hex.EncodeToString(h.Sum(nil))
}

// listToolsHTTP reads the tools of the server at endpoint over hc. The answers of tools/list are also read as raw JSON on the way
// (go-sdk decodes every number of a schema to float64, which loses digits), so the fingerprints are made from the same JSON that
// ambit-guard gets from the gateway.
func listToolsHTTP(ctx context.Context, endpoint, transport string, hc *http.Client) ([]v1.Tool, error) {
	capture := &toolCapture{}
	c := *hc // a copy: the caller's client is not changed
	next := c.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	c.Transport = captureTransport{c: capture, next: next}
	if transport == "sse" {
		return readTools(ctx, &mcp.SSEClientTransport{Endpoint: endpoint, HTTPClient: &c}, capture)
	}
	return readTools(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, MaxRetries: -1, DisableStandaloneSSE: true, HTTPClient: &c}, capture)
}

func listTools(ctx context.Context, t mcp.Transport) ([]v1.Tool, error) {
	return readTools(ctx, t, nil)
}

// readTools lists the tools over t. When capture holds the raw tools of the same answers (same count and names in the same order), each
// tool is fingerprinted from its raw JSON; otherwise from what go-sdk decoded, which is the same for every number that float64 holds.
func readTools(ctx context.Context, t mcp.Transport, capture *toolCapture) ([]v1.Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c := mcp.NewClient(&mcp.Implementation{Name: "ambit-controller", Version: v1.GroupVersion.Version}, nil)
	cs, err := c.Connect(ctx, t, nil)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	defer cs.Close()
	var tools []*mcp.Tool
	for tool, err := range cs.Tools(ctx, nil) { // follows pagination
		if err != nil {
			return nil, fmt.Errorf("tools/list: %w", err)
		}
		tools = append(tools, tool)
	}
	// What go-sdk decoded, as JSON: the description in status comes from it, so the fingerprint must be of the same tool.
	sdk := make([]map[string]json.RawMessage, len(tools))
	for i, tool := range tools {
		raw, err := json.Marshal(tool)
		if err == nil {
			err = json.Unmarshal(raw, &sdk[i])
		}
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", tool.Name, err)
		}
	}
	raws, ok := capture.defsFor(tools, sdk)
	if capture != nil && !ok {
		slog.Warn("tools: the raw tools/list answer is not the answer that was read; numbers beyond float64 are not seen", "tools", len(tools))
	}
	var out []v1.Tool
	listedBefore := map[string]int{}
	for i, tool := range tools {
		def := sdk[i] // the tool as JSON, as ambit-guard sees it
		if ok {
			def = raws[i]
		}
		vt := v1.Tool{Name: tool.Name, Description: tool.Description, Fingerprint: Fingerprint(tool.Name, def),
			LegacyFingerprint: LegacyFingerprint(tool.Name, tool.Description, def["inputSchema"])}
		// Without the raw capture the numbers are float64: two definitions of one name that differ only in an integer beyond 2^53 would have
		// one fingerprint and count as one (#686). A name that is listed again is then made different, so it counts as a clash and is hidden.
		if n := listedBefore[tool.Name]; n > 0 && !ok {
			vt.Fingerprint += "/listed-again-" + strconv.Itoa(n)
		}
		listedBefore[tool.Name]++
		if a := tool.Annotations; a != nil {
			ro := a.ReadOnlyHint
			vt.ReadOnlyHint = &ro
			vt.DestructiveHint = a.DestructiveHint
		}
		out = append(out, vt)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// dropDuplicateTools makes the list of a read have one entry per name (#675). The reconciler, the guard and the pins are all by name, so
// a name with two definitions has no one definition to approve. A name that is listed twice with the same fingerprint counts once. A name
// listed with different fingerprints is left out whole: it is not pinned, not shown for approval, and the gateway refuses calls to it; the
// names are returned (sorted) so the Server can say why.
func dropDuplicateTools(tools []v1.Tool) (kept []v1.Tool, clashing []string) {
	clash := ClashingNames(tools)
	seen := map[string]bool{}
	for _, t := range tools {
		if clash[t.Name] || seen[t.Name] {
			continue
		}
		seen[t.Name] = true
		kept = append(kept, t)
	}
	return kept, slices.Sorted(maps.Keys(clash))
}

// ClashingNames are the names that a list has more than once with different fingerprints.
func ClashingNames(tools []v1.Tool) map[string]bool {
	first := map[string]string{}
	clash := map[string]bool{}
	for _, t := range tools {
		if fp, ok := first[t.Name]; !ok {
			first[t.Name] = t.Fingerprint
		} else if fp != t.Fingerprint {
			clash[t.Name] = true
		}
	}
	return clash
}

// duplicateToolsMessage is the message of the ToolsRead condition when names were left out (the names come from the server: shown quoted
// and cut, at most five).
func duplicateToolsMessage(names []string) string {
	var shown []string
	for i, n := range names {
		if i == 5 {
			shown = append(shown, fmt.Sprintf("and %d more", len(names)-5))
			break
		}
		if len(n) > 60 {
			n = n[:60] + "..."
		}
		shown = append(shown, strconv.Quote(n))
	}
	return "the server lists these tool names more than once with different definitions, so they are hidden and cannot be approved: " + strings.Join(shown, ", ")
}

// toolCapture collects the tools of the tools/list answers that pass an HTTP client, as raw JSON objects, in the order of the answers.
type toolCapture struct {
	mu    sync.Mutex
	defs  []map[string]json.RawMessage
	bytes int
	bad   bool // an answer was too large, or too many tools came
}

const (
	maxCapturedAnswer = 16 << 20 // like go-sdk's longest frame
	maxCapturedTotal  = 16 << 20 // all the tools of all the pages, each counted with toolOverhead
	maxCapturedTools  = 10000    // all the tools of all the pages: a Server's status cannot hold many more
	toolOverhead      = 1 << 10  // what a decoded tool costs besides its text: 16 MiB of {} gave 588 MiB on the heap
)

// add reads one JSON-RPC message and keeps the tools of its result, if it has any. Only an answer is read (it has an id and no method):
// a notification is nothing to keep, as for go-sdk. A message that is not a result with a "tools" array of objects (the endpoint of an
// event stream, an error) is nothing to keep either. Keys are read exactly, like go-sdk reads them. The tools are read one by one, so
// that a message of many empty tools stops at maxCapturedTools and is not held in memory.
func (c *toolCapture) add(msg []byte) {
	c.mu.Lock()
	done := c.bad
	c.mu.Unlock()
	if done { // the capture is not used any more: read nothing more
		return
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(bytes.TrimSpace(msg), &m) != nil {
		return
	}
	if _, notification := m["method"]; notification || len(m["id"]) == 0 {
		return
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(m["result"], &result) != nil {
		return
	}
	dec := json.NewDecoder(bytes.NewReader(result["tools"]))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for dec.More() {
		var raw json.RawMessage
		var def map[string]json.RawMessage
		if dec.Decode(&raw) != nil || json.Unmarshal(raw, &def) != nil {
			c.bad, c.defs = true, nil
			return
		}
		// each tool counts its size and a fixed part for what a decoded tool costs in memory, whatever its size
		if c.bytes += len(raw) + toolOverhead; c.bytes > maxCapturedTotal || len(c.defs) >= maxCapturedTools {
			c.bad, c.defs = true, nil
			return
		}
		c.defs = append(c.defs, def)
	}
}

func (c *toolCapture) fail() {
	c.mu.Lock()
	c.bad, c.defs = true, nil
	c.mu.Unlock()
}

// defsFor gives the raw tools that belong to tools, or false. The raw tools are used only when every one of them is the tool that go-sdk
// read: the same name in the same order and, with the numbers of its schemas read as float64 (what go-sdk does), the same fingerprint.
// So the capture can differ from what go-sdk read only in the digits that float64 does not hold. A server can make the two parsers read
// different answers (an event at the end of a stream without its empty line, an unusual line end, bytes after a JSON body, a message that
// is a notification); then the capture is not used, and what the page shows and what is pinned come from one answer.
func (c *toolCapture) defsFor(tools []*mcp.Tool, sdk []map[string]json.RawMessage) ([]map[string]json.RawMessage, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.bad || len(c.defs) != len(tools) {
		return nil, false
	}
	for i, d := range c.defs {
		var name string
		if json.Unmarshal(d["name"], &name) != nil || name != tools[i].Name || Fingerprint(name, floatView(d)) != Fingerprint(name, sdk[i]) {
			return nil, false
		}
	}
	return c.defs, true
}

// floatView is a raw tool with the numbers of its schemas decoded to float64 and written again, as go-sdk reads them.
func floatView(def map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(def))
	for k, v := range def {
		out[k] = v
	}
	for _, field := range []string{"inputSchema", "outputSchema"} {
		var v any
		if raw := def[field]; len(raw) > 0 && json.Unmarshal(raw, &v) == nil {
			if b, err := json.Marshal(v); err == nil {
				out[field] = b
			}
		}
	}
	return out
}

type captureTransport struct {
	c    *toolCapture
	next http.RoundTripper
}

// RoundTrip passes everything on unchanged and reads a copy of the answers that are JSON or event streams.
func (t captureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(r)
	if err != nil || resp.StatusCode/100 != 2 || resp.Body == nil {
		return resp, err
	}
	switch mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt {
	case "application/json":
		resp.Body = &captureBody{ReadCloser: resp.Body, c: t.c, whole: true}
	case "text/event-stream":
		resp.Body = &captureBody{ReadCloser: resp.Body, c: t.c}
	}
	return resp, nil
}

// captureBody copies what is read. A JSON body is one message, read when it is complete; an event stream gives one message for each event
// that is complete (ends with an empty line) and has the type "message" or none, from its data lines. Read and Close may run at the same
// time (the SDK closes a stream that it is reading): the copy is guarded, the read of the underlying body is not.
type captureBody struct {
	io.ReadCloser
	c       *toolCapture
	whole   bool
	mu      sync.Mutex
	buf     []byte // whole: the body; else: the bytes of the line that is not complete
	scanned int    // event stream: the part of buf that has no newline
	data    []byte // event stream: the data lines of the event so far
	typ     string // event stream: the type of the event so far
	over    bool
	done    bool
}

func (b *captureBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.mu.Lock()
	defer b.mu.Unlock()
	if n > 0 && !b.over && !b.done {
		b.buf = append(b.buf, p[:n]...)
		if len(b.buf)+len(b.data) > maxCapturedAnswer {
			b.over, b.buf, b.data = true, nil, nil
			b.c.fail()
		} else if !b.whole {
			b.lines()
		}
	}
	if err != nil {
		b.finish()
	}
	return n, err
}

func (b *captureBody) Close() error {
	b.mu.Lock()
	b.finish()
	b.mu.Unlock()
	return b.ReadCloser.Close()
}

// finish reads a JSON body that is complete. What is not complete (a body that was closed in the middle, an event without its empty line)
// is nothing: the SDK did not read it as a message either.
func (b *captureBody) finish() {
	if b.done {
		return
	}
	b.done = true
	if b.whole && !b.over && json.Valid(b.buf) {
		b.c.add(b.buf)
	}
	b.buf, b.data = nil, nil
}

func (b *captureBody) lines() {
	for {
		i := bytes.IndexByte(b.buf[b.scanned:], '\n')
		if i < 0 {
			b.scanned = len(b.buf)
			return
		}
		b.line(bytes.TrimSuffix(b.buf[:b.scanned+i], []byte("\r")))
		b.buf = b.buf[b.scanned+i+1:]
		b.scanned = 0
	}
}

func (b *captureBody) line(l []byte) {
	if len(l) == 0 { // the event is complete
		if len(b.data) > 0 && (b.typ == "" || b.typ == "message") {
			b.c.add(b.data)
		}
		b.data, b.typ = nil, ""
		return
	}
	if v, ok := bytes.CutPrefix(l, []byte("event:")); ok {
		b.typ = string(bytes.TrimPrefix(v, []byte(" ")))
	} else if v, ok := bytes.CutPrefix(l, []byte("data:")); ok {
		v = bytes.TrimPrefix(v, []byte(" "))
		if len(b.data) > 0 {
			b.data = append(b.data, '\n')
		}
		b.data = append(b.data, v...)
	}
}

// PerPersonUnpinned reports a per-person server (spec.connection) whose tools no reader has read: nothing is approved and nothing was
// ever read, so its tools pass without pinning. Once a reader has read it (ToolPinningRequired) or an approval exists, it is pinned like a
// shared server: a tool without an approval is hidden and refused, whatever a later read returns.
func PerPersonUnpinned(s v1.Server) bool {
	return s.Spec.Connection != "" && len(s.Status.ApprovedTools) == 0 && !s.Status.ToolPinningRequired
}

// errToolsNotRead: this lister does not read the server's tools (per-user server, no console configured).
var errToolsNotRead = errors.New("tools are not read")

// ErrNoReader: a per-user server has no admin who agreed to have its tools read with their account.
var ErrNoReader = errors.New("no tool reader")

// ReaderChosenError: the console could not read a per-user server's tools, and an admin has chosen a reader for it (consent is stored).
// Status 503: the chosen reader cannot be used (Reason says why and what to do); another status: the read itself failed.
type ReaderChosenError struct {
	Status int
	Reason string
}

func (e *ReaderChosenError) Error() string { return fmt.Sprintf("console tools: status %d", e.Status) }

// CannotUse: the chosen reader cannot be used now (broken or offboarded account, server not bound), as opposed to a failed read.
func (e *ReaderChosenError) CannotUse() bool { return e.Status == http.StatusServiceUnavailable }

// ConsoleTools asks the console (port 8083) for a per-user server's tools; the console reads them with
// the consenting admin's grant and returns metadata only.
type ConsoleTools struct {
	URL  string // e.g. http://ambit-console.ambit-system.svc:8083
	HTTP *http.Client
}

// List returns ErrNoReader when the console has no reader for the server: 404 (no reader, or the
// console has not seen the Server yet) and 409 (not bound to its connection). When the console says that a reader was chosen it returns
// a *ReaderChosenError. Other failures are ordinary errors, so the controller retries.
func (c ConsoleTools) List(ctx context.Context, s v1.Server) ([]v1.Tool, error) {
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(c.URL, "/")+"/v1/tools/"+url.PathEscape(s.Name), nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	default:
		// The console says in a header when an admin chose a reader for the server: then the server is pinned from now on, whatever the
		// answer. The header comes before the body, so a body that is too long, or does not come, changes nothing.
		if resp.Header.Get("X-Ambit-Reader-Chosen") == "true" {
			var fail struct {
				Reason string `json:"reason"`
			}
			_ = json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&fail) // the text is a help; its failure is not an error
			return nil, &ReaderChosenError{Status: resp.StatusCode, Reason: fail.Reason}
		}
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusConflict {
			return nil, ErrNoReader
		}
		return nil, fmt.Errorf("console tools: status %d", resp.StatusCode)
	}
	var out struct {
		Tools []v1.Tool `json:"tools"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, err
	}
	return out.Tools, nil
}

// WithConsoleTools sends per-user servers to the console and every other server to base.
func WithConsoleTools(base ToolLister, c ConsoleTools) ToolLister {
	return func(ctx context.Context, s v1.Server) ([]v1.Tool, error) {
		if s.Spec.Connection != "" {
			return c.List(ctx, s)
		}
		return base(ctx, s)
	}
}
