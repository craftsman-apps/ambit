package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func adminPost(t *testing.T, srv *httptest.Server, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// rawToolsList asks the fixture for tools/list over plain HTTP: the override answers it directly, with the list bytes as set.
func rawToolsList(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	resp, err := srv.Client().Post(srv.URL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tools/list answered HTTP %d: %s", resp.StatusCode, b)
	}
	return string(b)
}

func connectCRM(t *testing.T, srv *httptest.Server) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "crm-test", Version: "1"}, nil)
	cs, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp", DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func toolNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(t.Context(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tl := range res.Tools {
		out = append(out, tl.Name)
	}
	return out
}

// The tool-list override changes tools/list only: the built-in tools still answer their normal call after an override,
// an invalid body leaves the previous list in place, and an empty body or DELETE restores the SDK list.
func TestAdminToolsOverrideAndReset(t *testing.T) {
	srv := httptest.NewServer(newHandler())
	defer srv.Close()
	cs := connectCRM(t, srv)
	call := func() string {
		t.Helper()
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_customer", Arguments: map[string]any{"id": "42"}})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Content) == 0 {
			t.Fatalf("no content: %+v", res)
		}
		text, ok := res.Content[0].(*mcp.TextContent)
		if !ok || !strings.Contains(text.Text, "900101-1234567") || !strings.Contains(text.Text, "Kim Minsu") {
			t.Fatalf("get_customer after the override did not return its normal result: %+v", res.Content)
		}
		return text.Text
	}
	if got := toolNames(t, cs); !contains(got, "get_customer") || !contains(got, "get_report") {
		t.Fatalf("original tool list: %v", got)
	}
	call()
	one := `[{"name":"only_tool","description":"Only tool.","inputSchema":{"type":"object"}}]`
	if code, body := adminPost(t, srv, http.MethodPost, "/admin/tools", one); code != http.StatusNoContent {
		t.Fatalf("POST /admin/tools: HTTP %d %s", code, body)
	}
	if got := toolNames(t, cs); len(got) != 1 || got[0] != "only_tool" {
		t.Fatalf("override list: %v", got)
	}
	call()
	// Rejected bodies leave the previous list in place.
	for name, body := range map[string]string{
		"null":         "null",
		"not an array": `{"name":"x"}`,
		"an element":   `[1]`,
		"an object":    `[{"description":"no name"}]`,
		"bad json":     `[`,
		"too large":    "[]" + strings.Repeat(" ", maxAdminToolsBody),
	} {
		want := http.StatusBadRequest
		if name == "too large" {
			want = http.StatusRequestEntityTooLarge
		}
		if code, _ := adminPost(t, srv, http.MethodPost, "/admin/tools", body); code != want {
			t.Errorf("%s: HTTP %d, want %d", name, code, want)
		}
		if got := rawToolsList(t, srv); !strings.Contains(got, `"only_tool"`) || strings.Contains(got, `"get_customer"`) {
			t.Errorf("%s changed the previous list: %s", name, got)
		}
	}
	// A body with the override list exact bytes: duplicate names and annotation keys keep their spelling.
	dup := `[{"name":"dup","description":"a","inputSchema":{"type":"object"},"annotations":{"READONLYHINT":true}},` +
		`{"name":"dup","description":"b","inputSchema":{"type":"object"}}]`
	if code, body := adminPost(t, srv, http.MethodPost, "/admin/tools", dup); code != http.StatusNoContent {
		t.Fatalf("duplicate list: HTTP %d %s", code, body)
	}
	if got := rawToolsList(t, srv); strings.Count(got, `"name":"dup"`) != 2 || !strings.Contains(got, `"READONLYHINT":true`) {
		t.Fatalf("tools/list did not pass the override through: %s", got)
	}
	// DELETE and an empty body both restore the SDK tool list.
	if code, body := adminPost(t, srv, http.MethodDelete, "/admin/tools", ""); code != http.StatusNoContent {
		t.Fatalf("DELETE /admin/tools: HTTP %d %s", code, body)
	}
	if got := toolNames(t, cs); !contains(got, "get_customer") || !contains(got, "get_report") {
		t.Fatalf("after DELETE: %v", got)
	}
	if code, body := adminPost(t, srv, http.MethodPost, "/admin/tools", one); code != http.StatusNoContent {
		t.Fatalf("POST again: HTTP %d %s", code, body)
	}
	if code, body := adminPost(t, srv, http.MethodPost, "/admin/tools", ""); code != http.StatusNoContent {
		t.Fatalf("POST empty body: HTTP %d %s", code, body)
	}
	if got := toolNames(t, cs); !contains(got, "get_customer") {
		t.Fatalf("after an empty body: %v", got)
	}
	// An empty list is a valid override.
	if code, body := adminPost(t, srv, http.MethodPost, "/admin/tools", "[]"); code != http.StatusNoContent {
		t.Fatalf("empty list: HTTP %d %s", code, body)
	}
	if got := rawToolsList(t, srv); !strings.Contains(got, `"tools":[]`) {
		t.Fatalf("empty override list: %s", got)
	}
}

// A request larger than the SDK's 4 MiB body limit is refused with 413 before the tools/list override reads it,
// with the override on and with no override set.
func TestMCPOversizedBodyRejectedWithAndWithoutOverride(t *testing.T) {
	srv := httptest.NewServer(newHandler())
	defer srv.Close()
	big := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}` + strings.Repeat(" ", maxMCPBody)
	post := func() (int, string) {
		t.Helper()
		resp, err := srv.Client().Post(srv.URL+"/mcp", "application/json", strings.NewReader(big))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := post(); code != http.StatusRequestEntityTooLarge || !strings.Contains(body, "too large") {
		t.Fatalf("oversized request without override: HTTP %d %s", code, body)
	}
	one := `[{"name":"only_tool","description":"Only tool.","inputSchema":{"type":"object"}}]`
	if code, body := adminPost(t, srv, http.MethodPost, "/admin/tools", one); code != http.StatusNoContent {
		t.Fatalf("override: HTTP %d %s", code, body)
	}
	if code, body := post(); code != http.StatusRequestEntityTooLarge || !strings.Contains(body, "too large") {
		t.Fatalf("oversized request with override: HTTP %d %s", code, body)
	}
	if got := rawToolsList(t, srv); !strings.Contains(got, `"only_tool"`) {
		t.Fatalf("the oversized request changed the override: %s", got)
	}
}

// The fixture counts every request that reaches its /mcp handler, and GET /admin/mcp-requests reads the count: a request
// the gateway refuses before forwarding leaves the count unchanged.
func TestAdminMCPRequestsCounter(t *testing.T) {
	srv := httptest.NewServer(newHandler())
	defer srv.Close()
	read := func() string {
		t.Helper()
		resp, err := srv.Client().Get(srv.URL + "/admin/mcp-requests")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return strings.TrimSpace(string(b))
	}
	before, err := strconv.Atoi(read())
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"tools/list", "tools/list"} {
		resp, err := srv.Client().Post(srv.URL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+method+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	after, err := strconv.Atoi(read())
	if err != nil {
		t.Fatal(err)
	}
	if after != before+2 {
		t.Fatalf("count after two requests %d, want %d", after, before+2)
	}
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
