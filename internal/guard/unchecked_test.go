package guard

import (
	"testing"

	"github.com/craftsman-apps/ambit/internal/extmcp"
)

func TestCallsAndResultsTheGuardCannotCheck(t *testing.T) {
	g := &Guard{Pins: pins, Masker: Builtin{}}
	call := func(params string) *extmcp.McpRequestResult {
		t.Helper()
		res, err := g.CheckRequest(t.Context(), &extmcp.McpRequest{ServiceNames: []string{"crm"}, Method: "tools/call", McpRequest: []byte(params)})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for _, field := range []string{`"inputResponses":{"q":{"action":"accept"}}`, `"inputResponses":{}`, `"inputResponses":null`, `"requestState":"abc"`, `"requestState":""`} {
		res := call(`{"name":"get_customer","arguments":{},` + field + `}`)
		if e := res.GetError(); e == nil || e.Reason != uncheckedCall || e.Code != extmcp.AuthorizationError_PERMISSION_DENIED {
			t.Errorf("%s: %v", field, res)
		}
	}
	// An argument of the tool with one of those names is the tool's own.
	if res := call(`{"name":"get_customer","arguments":{"inputResponses":1,"requestState":"x","resultType":"task","task":{}}}`); res.GetPass() == nil {
		t.Errorf("arguments with these names: %v", res)
	}
}

func TestResultTypeThatIsNotComplete(t *testing.T) {
	sink := &allSink{}
	g := &Guard{Masker: Builtin{}, Records: sink}
	answer := func(method, result string) *extmcp.McpResponseResult {
		t.Helper()
		res, err := g.CheckResponse(t.Context(), &extmcp.McpResponse{ServiceNames: []string{"crm"}, Method: method, McpResponse: []byte(result)})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	// The last one is an answer in a stream.
	for _, result := range []string{`{"resultType":"input_required","inputRequests":{}}`, `{"resultType":"task","taskId":"1"}`, `{"resultType":null,"content":[]}`,
		`{"resultType":"input_required","_meta":{"progressToken":1},"requestState":"abc"}`} {
		for _, method := range []string{"tools/call", "resources/read", "prompts/get"} {
			e := answer(method, result).GetError()
			want := uncheckedCall
			if method != "tools/call" {
				want = "Ambit cannot check this kind of result"
			}
			if e == nil || e.Reason != want || e.Code != extmcp.AuthorizationError_PERMISSION_DENIED {
				t.Errorf("%s %s: %v", method, result, e)
			}
		}
	}
	if len(sink.recs) != 12 || sink.recs[0].Reason != WithheldUnchecked {
		t.Errorf("records: %+v", sink.recs)
	}
	for _, result := range []string{`{"content":[]}`, `{"resultType":"complete","content":[]}`, `{"content":[],"structuredContent":{"resultType":"task"}}`,
		`{"content":[],"structuredContent":{"answer":1}}`, `{"content":[],"isError":true}`} {
		if res := answer("tools/call", result); res.GetPass() == nil {
			t.Errorf("%s: %v", result, res)
		}
	}
	// An answer without a content list is not a tool result.
	for _, result := range []string{`{"protocolVersion":"2025-11-25","capabilities":{},"serverInfo":{"name":"x","version":"1"}}`, `{}`,
		`{"content":null}`, `{"content":"text"}`, `{"structuredContent":{"a":1}}`} {
		if e := answer("tools/call", result).GetError(); e == nil || e.Reason != uncheckedCall {
			t.Errorf("%s: %v", result, e)
		}
	}
	for _, list := range []string{`{"resultType":"input_required","tools":[]}`, `{"resultType":null,"tools":[]}`} {
		if res := answer("tools/list", list); res.GetError() == nil {
			t.Errorf("%s: %v", list, res)
		}
	}
	for _, list := range []string{`{"tools":[]}`, `{"resultType":"complete","tools":[]}`} {
		if res := answer("tools/list", list); res.GetPass() == nil {
			t.Errorf("%s: %v", list, res)
		}
	}
}

func TestEachMethodNeedsItsListAndSendsOnlyKnownParts(t *testing.T) {
	g := &Guard{Masker: Builtin{}}
	answer := func(method, result string) *extmcp.McpResponseResult {
		t.Helper()
		res, err := g.CheckResponse(t.Context(), &extmcp.McpResponse{ServiceNames: []string{"crm"}, Method: method, McpResponse: []byte(result)})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for method, result := range map[string]string{"resources/read": `{"content":[]}`, "prompts/get": `{"description":"d"}`} {
		if e := answer(method, result).GetError(); e == nil || e.Reason != "Ambit cannot check this kind of result" {
			t.Errorf("%s: %v", method, e)
		}
	}
	res := answer("tools/call", `{"content":[],"note":"kim@acme.example","isError":false}`)
	if out := string(res.GetMutated()); out != `{"content":[],"isError":false}` {
		t.Errorf("an unknown part: %s", out)
	}
	for method, result := range map[string]string{"tools/call": `{"content":[],"structuredContent":{},"isError":false,"resultType":"complete","_meta":{}}`,
		"resources/read": `{"contents":[],"resultType":"complete","ttlMs":0,"cacheScope":"private","_meta":{}}`, "prompts/get": `{"messages":[],"description":"d","_meta":{}}`} {
		if res := answer(method, result); res.GetPass() == nil {
			t.Errorf("%s with known parts only: %v", method, res)
		}
	}
}
