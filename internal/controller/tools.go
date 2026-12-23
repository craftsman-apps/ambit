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
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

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
	t := readParts(def)
	b, _ := json.Marshal([]any{"ambit-tool-v2", name, t.description, t.title, t.input, t.output,
		[]any{t.annTitle, t.readOnly, t.destructive, t.idempotent, t.openWorld}, t.bad})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// toolParts is what the fingerprint covers besides the name, read from the tool's JSON, with the MCP defaults of the hints written out.
type toolParts struct {
	description, title, annTitle                 string
	input, output                                any
	readOnly, destructive, idempotent, openWorld bool
	bad                                          []string // fields that could not be decoded, sorted; nil when all decoded
}

func readParts(def map[string]json.RawMessage) toolParts {
	var t toolParts
	bad := map[string]bool{}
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
	t.input, t.output = canonical("inputSchema"), canonical("outputSchema")
	for f := range bad { // nil, not empty, when all decoded: the fingerprint of a tool that decodes was made with null here
		t.bad = append(t.bad, f)
	}
	sort.Strings(t.bad)
	t.description, t.title, t.annTitle = description, title, annTitle
	t.readOnly, t.destructive, t.idempotent, t.openWorld = hint(readOnly, false), hint(destructive, true), hint(idempotent, false), hint(openWorld, true)
	return t
}

// Sizes of the definitions kept in a Server's status (Tool.Definition): one tool, and all tools of one server. The total counts each
// definition as it is stored: a definition is JSON text inside the JSON of the object, so its quotes are escaped (and "<", ">" and "&" take 6
// bytes each, as Kubernetes writes them). The tools and the approved tools each hold the definitions, so the status stays below 1 MiB for
// them (etcd refuses an object above about 1.5 MiB).
const (
	maxDefinition  = 32 << 10
	maxDefinitions = 512 << 10
	// maxReadDefinitions bounds the definitions of one read, before pinTools fits them to the pins: a server with thousands of tools of
	// 32 KiB must not fill the controller's memory, and the console's answer for a per-person server (read with a 4 MiB limit) must fit.
	maxReadDefinitions = 1536 << 10
)

// maxDescription is the longest description kept in a Server's status (Tool.Description, shown in lists). The full text is in the
// definition (as far as that is kept) and in the fingerprint, which are made from the whole tool.
const maxDescription = 2 << 10

// shortDescription cuts a description to maxDescription bytes at a character boundary and says so.
func shortDescription(d string) string {
	if len(d) <= maxDescription {
		return d
	}
	cut := maxDescription
	for cut > 0 && !utf8.RuneStart(d[cut]) {
		cut--
	}
	return d[:cut] + fmt.Sprintf(" [cut: the description has %d bytes]", len(d))
}

// DefinitionOmitted reports that a definition is the marker of one that was too large to keep.
func DefinitionOmitted(def string) bool {
	return strings.HasPrefix(def, `{"bytes":`) && strings.Contains(def, `"omitted"`)
}

// ToolDefinition is what Fingerprint covers (besides the name), as JSON for the screen that shows a change to an admin: the
// description, title, input and output schema, and the five annotations, read the same way. "invalid" names the fields that could not be
// decoded. A definition above max bytes is not kept: {"omitted":"too large","bytes":N}.
func ToolDefinition(def map[string]json.RawMessage, max int) string {
	t := readParts(def)
	m := map[string]any{"description": t.description, "title": t.title, "inputSchema": t.input, "outputSchema": t.output,
		"annotations": map[string]any{"title": t.annTitle, "readOnlyHint": t.readOnly, "destructiveHint": t.destructive, "idempotentHint": t.idempotent, "openWorldHint": t.openWorld}}
	if len(t.bad) > 0 {
		m["invalid"] = t.bad
	}
	// No HTML escaping: json.Marshal writes each "<", ">" and "&" as a 6-byte escape, which makes a definition up to 6 times the text of
	// the tool. The page shows the real characters. (The fingerprint is made apart, from the parts.)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(m) // a map of decoded JSON always encodes
	b := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	if len(b) > max {
		return omittedDefinition(len(b), DefaultsOnly(def))
	}
	return string(b)
}

// boundDefinitions keeps the definitions of a read up to maxReadDefinitions in total, the smallest first; the others become the marker of
// an omitted definition (their size is kept), which the approval screen says and which an approval refuses, like one above maxDefinition.
func boundDefinitions(tools []v1.Tool) {
	order := make([]int, len(tools))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { // equal sizes by name, so the same tools give the same definitions in any order
		la, lb := len(tools[order[a]].Definition), len(tools[order[b]].Definition)
		if la != lb {
			return la < lb
		}
		return tools[order[a]].Name < tools[order[b]].Name
	})
	used := 0
	for _, i := range order {
		d := tools[i].Definition
		if used+len(d) > maxReadDefinitions && !DefinitionOmitted(d) {
			_, covered := legacyApproved(d)
			d = omittedDefinition(len(d), covered)
		}
		used += len(d)
		tools[i].Definition = d
	}
}

// omittedDefinition is the marker of a definition that is not kept. defaultsOnly says that the tool has the default title, output schema and
// annotations (DefaultsOnly): a legacy approval covers such a tool completely, so it can still move to the new fingerprint (#676).
func omittedDefinition(n int, defaultsOnly bool) string {
	m := map[string]any{"omitted": "too large", "bytes": n}
	if defaultsOnly {
		m["defaultsOnly"] = true
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// fitDefinitions keeps the definitions of a server's tools up to a total (maxDefinitions, each counted as it is stored, with its escapes) and replaces
// the others with the marker that says they are too large. The tools that wait for approval (changed or new) come first, the smallest
// first, so that a server cannot use up the room with large tools and leave a small changed tool without its definition; the tools that
// are approved and unchanged come after (their definition is only kept to show a later change); so do the tools that an upgrade of an old
// approval covers (covered: name and fingerprint), which need no approval.
func fitDefinitions(s *v1.Server, covered map[string]bool) {
	pinned := map[string]map[string]bool{}
	for _, p := range s.Status.ApprovedTools {
		if pinned[p.Name] == nil {
			pinned[p.Name] = map[string]bool{}
		}
		pinned[p.Name][p.Fingerprint] = true
	}
	waiting := func(t v1.Tool) bool { // with nothing approved yet, all tools are pinned as they are read (trust on first use)
		return len(s.Status.ApprovedTools) > 0 && !pinned[t.Name][t.Fingerprint] && !covered[t.Name+"\x00"+t.Fingerprint]
	}
	order := make([]int, len(s.Status.Tools))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		ta, tb := s.Status.Tools[order[a]], s.Status.Tools[order[b]]
		if wa, wb := waiting(ta), waiting(tb); wa != wb {
			return wa
		}
		return len(ta.Definition) < len(tb.Definition)
	})
	used := 0
	for _, i := range order {
		t := &s.Status.Tools[i]
		if t.Definition == "" {
			continue
		}
		if !DefinitionOmitted(t.Definition) && used+storedSize(t.Definition) > maxDefinitions {
			_, covered := legacyApproved(t.Definition)
			t.Definition = omittedDefinition(len(t.Definition), covered)
		}
		used += storedSize(t.Definition)
	}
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
	cs, err := ConnectServer(ctx, c, t)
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
		vt := v1.Tool{Name: tool.Name, Description: shortDescription(tool.Description), Fingerprint: Fingerprint(tool.Name, def),
			LegacyFingerprint: LegacyFingerprint(tool.Name, tool.Description, def["inputSchema"])}
		// Without the raw capture the numbers are float64: two definitions of one name that differ only in an integer beyond 2^53 would have
		// one fingerprint and count as one (#686). A name that is listed again is then made different, so it counts as a clash and is hidden.
		if n := listedBefore[tool.Name]; n > 0 && !ok {
			vt.Fingerprint += "/listed-again-" + strconv.Itoa(n)
		}
		listedBefore[tool.Name]++
		vt.Definition = ToolDefinition(def, maxDefinition) // the total for a server is kept by fitDefinitions, which knows the pins
		if a := tool.Annotations; a != nil {
			ro := a.ReadOnlyHint
			vt.ReadOnlyHint = &ro
			vt.DestructiveHint = a.DestructiveHint
		}
		out = append(out, vt)
	}
	boundDefinitions(out)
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

// mergeClashing returns the sorted union of names whose definitions clashed in earlier and current reads, so a
// status written before ClashingTools existed keeps them known to the guard until a read lists them cleanly.
func mergeClashing(old, current []string) []string {
	if len(current) == 0 {
		return old
	}
	all := map[string]bool{}
	for _, n := range old {
		all[n] = true
	}
	for _, n := range current {
		all[n] = true
	}
	return slices.Sorted(maps.Keys(all))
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
	Status         int
	Reason         string
	VersionRefused bool // the server does not accept ServerProtocolVersion
}

func (e *ReaderChosenError) Is(target error) bool {
	return target == ErrVersionRefused && e.VersionRefused
}

func (e *ReaderChosenError) Error() string { return fmt.Sprintf("console tools: status %d", e.Status) }

// CannotUse: the chosen reader cannot be used now (broken or offboarded account, server not bound), as opposed to a failed read.
func (e *ReaderChosenError) CannotUse() bool { return e.Status == http.StatusServiceUnavailable }

// VersionRefusedHeader says on a failed answer of the console's tool reader that the server does not accept
// ServerProtocolVersion: the answer's text is the vendor's and is not read for it.
const VersionRefusedHeader = "X-Ambit-Protocol-Refused"

// ConsoleTools asks the console (port 8083) for a per-user server's tools; the console reads them with
// the consenting admin's grant and returns metadata only.
type ConsoleTools struct {
	URL  string // e.g. http://ambit-console.ambit-system.svc:8083
	HTTP *http.Client
}

// maxConsoleAnswer is the most that the controller reads of the console's answer: up to 1.5 MiB of definitions (maxReadDefinitions, which
// escaping can double) and, for 300 or more tools, their descriptions of 2 KiB (escaped too) and the rest of each tool.
const maxConsoleAnswer = 16 << 20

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
		refused := resp.Header.Get(VersionRefusedHeader) == "true"
		if resp.Header.Get("X-Ambit-Reader-Chosen") == "true" {
			var fail struct {
				Reason string `json:"reason"`
			}
			_ = json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&fail) // the text is a help; its failure is not an error
			return nil, &ReaderChosenError{Status: resp.StatusCode, Reason: fail.Reason, VersionRefused: refused}
		}
		if refused {
			return nil, fmt.Errorf("console tools: %w", ErrVersionRefused)
		}
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusConflict {
			return nil, ErrNoReader
		}
		return nil, fmt.Errorf("console tools: status %d", resp.StatusCode)
	}
	var out struct {
		Tools []v1.Tool `json:"tools"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxConsoleAnswer)).Decode(&out); err != nil {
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

// legacyApproved says what an approval in the legacy form covered, of the tool whose definition is def: the definition with the title,
// the output schema and the annotations at their defaults (they were not approved), and whether the tool has only those defaults, so that
// the legacy approval covers it all. It gives "" and false when def is not known (not recorded, not readable). A definition that was too
// large to keep says in its marker whether the tool has only the defaults: then it gives "" and that answer.
func legacyApproved(def string) (approved string, covered bool) {
	var m map[string]json.RawMessage
	if DefinitionOmitted(def) {
		var o struct {
			DefaultsOnly bool `json:"defaultsOnly"`
		}
		_ = json.Unmarshal([]byte(def), &o)
		return "", o.DefaultsOnly
	}
	if def == "" || json.Unmarshal([]byte(def), &m) != nil {
		return "", false
	}
	defaults := map[string]any{"title": "", "readOnlyHint": false, "destructiveHint": true, "idempotentHint": false, "openWorldHint": true}
	var title string
	var ann map[string]any
	var output any
	covered = json.Unmarshal(m["title"], &title) == nil && title == "" &&
		json.Unmarshal(m["outputSchema"], &output) == nil && output == nil &&
		json.Unmarshal(m["annotations"], &ann) == nil && reflect.DeepEqual(ann, defaults) && m["invalid"] == nil
	m["title"], m["outputSchema"] = json.RawMessage(`""`), json.RawMessage(`null`)
	b, _ := json.Marshal(defaults)
	m["annotations"] = b
	// Written as ToolDefinition writes a definition, without HTML escaping: the page compares the two texts.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(m)
	return string(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))), covered
}

// How many pins of tools that are not listed an approval keeps (the newest ones). A pin without its definition is small (a name and a
// fingerprint), so many are kept: maxKeptPins pins, and at most maxKeptPinBytes of their names and fingerprints (a tool name has no length
// limit of its own), so that they stay within the size budget of the object. The definitions of the kept pins have their own budget
// (maxDefinitions) and are dropped first.
const (
	maxKeptPins     = 2000
	maxKeptPinBytes = 256 << 10
	pinOverhead     = 32 // the JSON around a pin's name and fingerprint
)

// ApprovedAfter is the approved list after an admin approved the tools in shown (#677). listed are all the tools of the last read: a listed
// tool that is not in shown waits for approval (its definition is not shown) and keeps its earlier pin, outside the cap below, so that it
// never loses its pin. A pin of a tool that is not listed at all (the server stopped listing it for a moment) is kept too, so that a tool
// that comes back shows what changed since its approval; at most maxKeptPins of those are kept, the newest (and within maxKeptPinBytes). A
// server that lists and removes more tools than that can push older unlisted pins out: such a tool comes back as new, as does a tool that
// the server renamed (a new name is a new tool). The definitions of kept pins
// are kept only up to the room that the shown tools leave in the budget (the waiting ones first); a pin without its definition still holds
// the fingerprint. Only the last pin of a name is kept (the guard takes it).
func ApprovedAfter(approved []v1.ToolPin, listed, shown []v1.Tool) []v1.ToolPin {
	inList, inShown := map[string]bool{}, map[string]bool{}
	for _, t := range listed {
		inList[t.Name] = true
	}
	for _, t := range shown {
		inShown[t.Name] = true
	}
	last := map[string]int{}
	for i, p := range approved {
		last[p.Name] = i
	}
	var waiting, unlisted []v1.ToolPin
	for i, p := range approved {
		switch {
		case last[p.Name] != i || inShown[p.Name]:
		case inList[p.Name]:
			waiting = append(waiting, p)
		default:
			unlisted = append(unlisted, p)
		}
	}
	unlisted = newestPins(unlisted)
	// The room for definitions goes first to the tools that wait (the tool as it was approved is not read again), then to the shown tools, then
	// to the unlisted ones. A shown pin without definition gets it at a later read only when there is room.
	used := 0
	keep := func(p v1.ToolPin) v1.ToolPin {
		if n := storedSize(p.Definition); used+n > maxDefinitions {
			p.Definition = ""
		} else {
			used += n
		}
		return p
	}
	for i, p := range waiting {
		waiting[i] = keep(p)
	}
	// Then the pins of the tools that are shown (listed and approved): they keep their definition at every approval, which an unlisted pin
	// must not take away. Their definition comes back at a later read only when there is room, and the unlisted pins would hold it.
	pins := make([]v1.ToolPin, 0, len(shown))
	for _, t := range shown {
		pins = append(pins, keep(v1.ToolPin{Name: t.Name, Fingerprint: t.Fingerprint, Definition: t.Definition}))
	}
	for i, p := range unlisted {
		unlisted[i] = keep(p)
	}
	// The unlisted pins are written before the waiting ones: a pin that waits is then newer than they are, so a server cannot make it the
	// oldest, which the limit drops first, by listing the tool for one read.
	out := make([]v1.ToolPin, 0, len(unlisted)+len(waiting)+len(shown))
	out = append(append(out, unlisted...), waiting...)
	out = append(out, pins...)
	return out
}

// storedSize is how many bytes a string takes in the stored object: its JSON form, with the escapes (a quote takes 2, "<", ">" and "&" take 6,
// as Kubernetes writes them). The budgets of the definitions count this, so that escaping cannot make the object larger than the budget.
func storedSize(s string) int {
	b, err := json.Marshal(s)
	if err != nil {
		return 6 * len(s)
	}
	return len(b)
}

// pinSize is what a pin without definition takes in the stored object: its name as stored, its fingerprint, and the JSON around them.
func pinSize(p v1.ToolPin) int { return storedSize(p.Name) + len(p.Fingerprint) + pinOverhead }

// newestPins keeps the newest pins (the end of the list) up to maxKeptPins and maxKeptPinBytes; the oldest are dropped first. A pin that does
// not fit in what is left is skipped, and the next older one is tried: one very long name does not drop every older pin.
func newestPins(pins []v1.ToolPin) []v1.ToolPin {
	keep := make([]bool, len(pins))
	used, n := 0, 0
	for i := len(pins) - 1; i >= 0 && n < maxKeptPins; i-- {
		if size := pinSize(pins[i]); used+size <= maxKeptPinBytes {
			used += size
			keep[i] = true
			n++
		}
	}
	out := make([]v1.ToolPin, 0, n)
	for i, p := range pins {
		if keep[i] {
			out = append(out, p)
		}
	}
	return out
}

// DroppedPins counts the tools whose pin is in before and not in after (by name): the approvals that an approval let go because of the
// limits (maxKeptPins, maxKeptPinBytes). The console tells the admin, so that the loss of the comparison with an earlier definition is not silent.
func DroppedPins(before, after []v1.ToolPin) int {
	kept := map[string]bool{}
	for _, p := range after {
		kept[p.Name] = true
	}
	gone := map[string]bool{}
	for _, p := range before {
		if !kept[p.Name] {
			gone[p.Name] = true
		}
	}
	return len(gone)
}

// DefaultsOnly reports that a tool (as ambit-guard gets it from the gateway) has the default title, output schema and annotations: what an
// approval in the legacy form (name, description, input schema) covers completely. For such a tool only, the guard accepts the legacy
// fingerprint until the controller moves the pin; a tool with more must be approved again (#676).
func DefaultsOnly(def map[string]json.RawMessage) bool {
	t := readParts(def)
	return t.title == "" && t.output == nil && t.annTitle == "" && !t.readOnly && t.destructive && !t.idempotent && t.openWorld && len(t.bad) == 0
}
