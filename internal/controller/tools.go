package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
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
	if s.Spec.Transport == "sse" {
		return listTools(ctx, &mcp.SSEClientTransport{Endpoint: endpoint, HTTPClient: noRedirects})
	}
	return listTools(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, MaxRetries: -1, DisableStandaloneSSE: true, HTTPClient: noRedirects})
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
	hc := BearerClient(base, endpoint, bearer)
	if transport == "sse" {
		return listTools(ctx, &mcp.SSEClientTransport{Endpoint: endpoint, HTTPClient: hc})
	}
	return listTools(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, MaxRetries: -1, DisableStandaloneSSE: true, HTTPClient: hc})
}

// Fingerprint identifies a tool definition as clients see it (issue 299): the name, description, title, input schema,
// output schema and the standard annotations (title, readOnlyHint, destructiveHint, idempotentHint, openWorldHint,
// with the MCP defaults for missing hints). def is the tool's JSON object as the server sends it; name is passed apart
// because the gateway's tools/list prefixes it. Values are compared decoded, so key order, spacing and a default
// written out do not change it. _meta, icons and unknown annotations are not pinned. A field of the wrong type makes a
// fingerprint that no read by the controller produces, so the tool stays hidden. ambit-guard computes the same value
// from the gateway's tools/list response.
func Fingerprint(name string, def map[string]json.RawMessage) string {
	var bad []string // fields that could not be decoded
	var description, title string
	var ann struct {
		Title                                                        string
		ReadOnlyHint, DestructiveHint, IdempotentHint, OpenWorldHint *bool
	}
	for field, v := range map[string]any{"description": &description, "title": &title, "annotations": &ann} {
		if raw := def[field]; len(raw) > 0 && json.Unmarshal(raw, v) != nil {
			bad = append(bad, field)
		}
	}
	hint := func(b *bool, dflt bool) bool {
		if b == nil {
			return dflt
		}
		return *b
	}
	canonical := func(field string) any {
		var v any
		if raw := def[field]; len(raw) > 0 && json.Unmarshal(raw, &v) != nil {
			bad = append(bad, field)
		}
		return v // decoded: json.Marshal sorts map keys
	}
	in, out := canonical("inputSchema"), canonical("outputSchema")
	sort.Strings(bad)
	b, _ := json.Marshal([]any{"ambit-tool-v2", name, description, title, in, out,
		[]any{ann.Title, hint(ann.ReadOnlyHint, false), hint(ann.DestructiveHint, true), hint(ann.IdempotentHint, false), hint(ann.OpenWorldHint, true)}, bad})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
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

func listTools(ctx context.Context, t mcp.Transport) ([]v1.Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c := mcp.NewClient(&mcp.Implementation{Name: "ambit-controller", Version: v1.GroupVersion.Version}, nil)
	cs, err := c.Connect(ctx, t, nil)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	defer cs.Close()
	var out []v1.Tool
	for tool, err := range cs.Tools(ctx, nil) { // follows pagination
		if err != nil {
			return nil, fmt.Errorf("tools/list: %w", err)
		}
		var def map[string]json.RawMessage // the tool as JSON, as ambit-guard sees it
		raw, err := json.Marshal(tool)
		if err == nil {
			err = json.Unmarshal(raw, &def)
		}
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", tool.Name, err)
		}
		vt := v1.Tool{Name: tool.Name, Description: tool.Description, Fingerprint: Fingerprint(tool.Name, def),
			LegacyFingerprint: LegacyFingerprint(tool.Name, tool.Description, def["inputSchema"])}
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

// errToolsNotRead: this lister does not read the server's tools (per-user server, no console configured).
var errToolsNotRead = errors.New("tools are not read")

// ErrNoReader: a per-user server has no admin who agreed to have its tools read with their account.
var ErrNoReader = errors.New("no tool reader")

// ConsoleTools asks the console (port 8083) for a per-user server's tools; the console reads them with
// the consenting admin's grant and returns metadata only.
type ConsoleTools struct {
	URL  string // e.g. http://ambit-console.ambit-system.svc:8083
	HTTP *http.Client
}

// List returns ErrNoReader when the console has no reader for the server: 404 (no reader, or the
// console has not seen the Server yet) and 409 (not bound to its connection). Other failures are
// ordinary errors, so the controller retries.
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
	case http.StatusNotFound, http.StatusConflict:
		return nil, ErrNoReader
	default:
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
