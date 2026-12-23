package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeServer is an MCP server over HTTP that accepts the versions in speaks. With locks set, the version of the first
// request is the only one it accepts afterwards, as a stdio server does.
type fakeServer struct {
	mu     sync.Mutex
	speaks []string
	locks  bool
	locked string
	asked  []string // the version of every session-opening request
	down   bool
	answer string // the version of the initialize answer, when not the one asked for
	listed int    // a JSON-RPC error code for tools/list
}

func (f *fakeServer) restart() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.locked = ""
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		http.Error(w, "no answer", http.StatusBadGateway)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			ProtocolVersion string         `json:"protocolVersion"`
			Meta            map[string]any `json:"_meta"`
		} `json:"params"`
	}
	if r.Method != http.MethodPost || json.Unmarshal(body, &m) != nil {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if len(m.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	reply := func(key string, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, key: v})
	}
	refuse := func(asked string) {
		accepted := f.speaks
		if f.locked != "" {
			accepted = []string{f.locked}
		}
		reply("error", map[string]any{"code": -32022, "message": "the initialize handshake is not accepted", "data": map[string]any{"requested": asked, "supported": accepted}})
	}
	open := func(version string) bool {
		f.asked = append(f.asked, version)
		if !slices.Contains(f.speaks, version) || (f.locked != "" && f.locked != version) {
			refuse(version)
			return false
		}
		if f.locks {
			f.locked = version
		}
		return true
	}
	capabilities := map[string]any{"tools": map[string]any{}}
	info := map[string]any{"name": "fake", "version": "1"}
	switch m.Method {
	case "server/discover":
		v, _ := m.Params.Meta["io.modelcontextprotocol/protocolVersion"].(string)
		if open(v) {
			reply("result", map[string]any{"resultType": "complete", "supportedVersions": f.speaks, "capabilities": capabilities, "serverInfo": info, "ttlMs": 0, "cacheScope": "private"})
		}
	case "initialize":
		if open(m.Params.ProtocolVersion) {
			version := m.Params.ProtocolVersion
			if f.answer != "" {
				version = f.answer
			}
			reply("result", map[string]any{"protocolVersion": version, "capabilities": capabilities, "serverInfo": info})
		}
	case "tools/list":
		if f.listed != 0 {
			reply("error", map[string]any{"code": f.listed, "message": "no"})
			return
		}
		reply("result", map[string]any{"tools": []any{map[string]any{"name": "now", "description": "The time", "inputSchema": map[string]any{"type": "object"}}}})
	default:
		reply("error", map[string]any{"code": -32601, "message": "no such method"})
	}
}

func TestServersAreAskedInTheOlderVersionFirstAndOnly(t *testing.T) {
	for name, c := range map[string]struct {
		speaks []string
		locks  bool
		reads  bool
	}{
		"both versions, locks on the first request": {[]string{"2026-07-28", "2025-11-25"}, true, true},
		"only the old version":                      {[]string{"2025-11-25"}, false, true},
		"only the newest version":                   {[]string{"2026-07-28"}, false, false},
	} {
		f := &fakeServer{speaks: c.speaks, locks: c.locks}
		s := httptest.NewServer(f)
		defer s.Close()
		tools, err := ListTools(t.Context(), v1.Server{Spec: v1.ServerSpec{URL: s.URL, Transport: "streamable-http"}})
		if c.reads && (err != nil || len(tools) != 1) {
			t.Errorf("%s: tools %v, err %v", name, tools, err)
		}
		if !c.reads && !errors.Is(err, ErrVersionRefused) {
			t.Errorf("%s: err %v", name, err)
		}
		if !slices.Equal(f.asked, []string{ServerProtocolVersion}) {
			t.Errorf("%s: asked %v", name, f.asked)
		}
		if c.locks && f.locked != ServerProtocolVersion {
			t.Errorf("%s: locked to %q", name, f.locked)
		}
	}
}

// A server that another client locked to the newest version refuses like one that speaks only that.
func TestLockedServerRefusesTheVersion(t *testing.T) {
	f := &fakeServer{speaks: []string{"2026-07-28", "2025-11-25"}, locks: true, locked: "2026-07-28"}
	s := httptest.NewServer(f)
	defer s.Close()
	server := v1.Server{Spec: v1.ServerSpec{URL: s.URL, Transport: "streamable-http"}}
	if _, err := ListTools(t.Context(), server); !errors.Is(err, ErrVersionRefused) {
		t.Fatalf("err %v", err)
	}
	f.restart()
	if _, err := ListTools(t.Context(), server); err != nil {
		t.Fatal(err)
	}
	f.down = true
	if _, err := ListTools(t.Context(), server); err == nil || errors.Is(err, ErrVersionRefused) {
		t.Fatalf("a server that does not answer: %v", err)
	}
}

// The pins made from a read in the newest version stay good: the same tool has one fingerprint in both.
func TestFingerprintDoesNotDependOnTheVersion(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "s", Version: "1"}, nil)
	type args struct {
		Zone string `json:"zone" jsonschema:"the time zone"`
		At   int64  `json:"at,omitempty"`
	}
	type out struct {
		Time string `json:"time"`
	}
	mcp.AddTool(server, &mcp.Tool{Name: "now", Title: "Now", Description: "The time", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, _ *mcp.CallToolRequest, _ args) (*mcp.CallToolResult, out, error) {
			return nil, out{}, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	var mu sync.Mutex
	var bodies []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(b))
		handler.ServeHTTP(w, r)
	}))
	defer s.Close()
	read := func(version string) []v1.Tool {
		t.Helper()
		c := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil)
		cs, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: s.URL, DisableStandaloneSSE: true}, &mcp.ClientSessionOptions{ProtocolVersion: version})
		if err != nil {
			t.Fatal(err)
		}
		defer cs.Close()
		var tools []v1.Tool
		for tool, err := range cs.Tools(t.Context(), nil) {
			if err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(tool)
			var def map[string]json.RawMessage
			_ = json.Unmarshal(b, &def)
			tools = append(tools, v1.Tool{Name: tool.Name, Fingerprint: Fingerprint(tool.Name, def)})
		}
		return tools
	}
	newest := read("2026-07-28")
	mu.Lock()
	discovered := slices.ContainsFunc(bodies, func(b string) bool { return strings.Contains(b, "server/discover") })
	mu.Unlock()
	if old := read(ServerProtocolVersion); !discovered || len(newest) != 1 || !slices.Equal(newest, old) {
		t.Fatalf("discovered %v: newest %v, older %v", discovered, newest, old)
	}
}

// A newer version in the initialize answer is not spoken, and only the opening request's refusal counts.
func TestNegotiatedVersionAndLaterErrors(t *testing.T) {
	for name, f := range map[string]*fakeServer{
		"newer version in the answer":   {speaks: []string{"2025-11-25"}, answer: "2026-07-28"},
		"a refusal by tools/list alone": {speaks: []string{"2025-11-25"}, listed: -32022},
	} {
		s := httptest.NewServer(f)
		defer s.Close()
		if _, err := ListTools(t.Context(), v1.Server{Spec: v1.ServerSpec{URL: s.URL, Transport: "streamable-http"}}); err == nil || errors.Is(err, ErrVersionRefused) {
			t.Errorf("%s: err %v", name, err)
		}
	}
}
