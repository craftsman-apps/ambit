package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Fingerprints that were made before this change: a tool whose schema has only numbers that float64 holds exactly keeps its pin.
func TestFingerprintOfOrdinaryToolsIsUnchanged(t *testing.T) {
	for i, c := range []struct{ raw, want string }{
		{`{"description":"d","inputSchema":{"type":"object","properties":{"n":{"type":"integer","minimum":0,"maximum":100,"default":5},"p":{"type":"number","default":0.5,"multipleOf":0.01}}}}`,
			"947a08aec674e33d805b5ea6dabb6e5ac677de7a4a4d73af3549891a7cb58e72"},
		{`{"description":"d","title":"T","annotations":{"title":"A","readOnlyHint":true,"openWorldHint":false},"inputSchema":{"type":"object"},"outputSchema":{"type":"object","properties":{"x":{"type":"number","maximum":1e3}}}}`,
			"aaab86670d5e5174e643591087d416455a20100d977cc7a8734bcd68a8966d7e"},
		// 1.0, 1e3, 0.50 and -0 are other ways to write numbers that float64 holds: the same fingerprint as before.
		{`{"description":"d","inputSchema":{"type":"object","properties":{"a":{"default":1.0},"b":{"default":1e3},"c":{"default":0.50},"d":{"default":-0}}}}`,
			"2e440e9a18f0c29b8b9a1aae400904a1e200aaed391259734cf3a90d4d79e765"},
	} {
		if got := Fingerprint("tool", def(t, c.raw)); got != c.want {
			t.Errorf("case %d: %s, was %s", i, got, c.want)
		}
	}
}

// #669: a number with more digits than float64 holds is a part of the definition. Two such numbers that float64 rounds to one
// value are two definitions.
func TestFingerprintSeesNumbersBeyondFloat64(t *testing.T) {
	mk := func(n string) string {
		return Fingerprint("tool", def(t, `{"description":"d","inputSchema":{"type":"object","properties":{"id":{"type":"integer","default":`+n+`}}}}`))
	}
	if mk("1234567890123456789") == mk("1234567890123456800") {
		t.Error("two ids that differ beyond float64 have one fingerprint")
	}
	if mk("9007199254740993") == mk("9007199254740992") {
		t.Error("2^53+1 and 2^53 have one fingerprint")
	}
	if mk("0.1000000000000000055511151231257827") == mk("0.1") {
		t.Error("a decimal with more digits than float64 holds has the fingerprint of 0.1")
	}
	if mk("1234567890123456789") != mk("1234567890123456789") {
		t.Error("the same number has two fingerprints")
	}
	for _, huge := range []string{"1e999999999999", "1e400", "-1e400", "1e-400", strings.Repeat("9", 400)} { // out of range: no crash, a stable value
		if mk(huge) != mk(huge) || mk(huge) == mk("0") {
			t.Errorf("%s: unstable or equal to 0", huge[:min(len(huge), 12)])
		}
	}
}

// The annotations are read by their exact keys, like a client reads them: a key that differs in case is not the hint.
func TestFingerprintReadsAnnotationKeysExactly(t *testing.T) {
	mk := func(ann string) string {
		return Fingerprint("tool", def(t, `{"description":"d","inputSchema":{"type":"object"},"annotations":`+ann+`}`))
	}
	approved := mk(`{"readOnlyHint":false}`)
	if mk(`{"readOnlyHint":true,"READONLYHINT":false}`) == approved {
		t.Error("a key in other case hides readOnlyHint: true")
	}
	if mk(`{"READONLYHINT":false,"readOnlyHint":true}`) != mk(`{"readOnlyHint":true}`) {
		t.Error("a key in other case changes the fingerprint of the hint that a client reads")
	}
	if mk(`{"READONLYHINT":true}`) != mk(`{}`) || mk(`{"Title":"x"}`) != mk(`{}`) {
		t.Error("an unknown key (also one that differs in case only) must be ignored, as before")
	}
	if mk(`{"title":"x","readOnlyHint":true,"destructiveHint":false,"idempotentHint":true,"openWorldHint":false}`) == mk(`{}`) {
		t.Error("the five annotations are pinned")
	}
	if mk(`{"readOnlyHint":"yes"}`) == mk(`{}`) || mk(`[]`) == mk(`{}`) {
		t.Error("an annotation of the wrong type must make a fingerprint that no read produces")
	}
	if mk(`null`) != mk(`{}`) {
		t.Error("null annotations are no annotations")
	}
}

// rawMCP answers like an MCP server over streamable HTTP, but with tools/list pages written by hand, so that numbers are exact. asEvents:
// the answers are event streams, not JSON bodies.
func rawMCP(t *testing.T, asEvents bool, pages map[string]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusOK)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Cursor string `json:"cursor"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var result, rpcErr string
		switch req.Method {
		case "server/discover": // a server of before the stateless handshake: the client falls back to initialize
			rpcErr = `{"code":-32601,"message":"method not found"}`
		case "initialize":
			result = `{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"raw","version":"1"}}`
		case "tools/list":
			result = pages[req.Params.Cursor]
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		msg := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
		if rpcErr != "" {
			msg = fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":%s}`, req.ID, rpcErr)
		}
		if asEvents {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", msg)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, msg)
	}))
}

// The controller reads tools through go-sdk, which decodes numbers to float64. It must get the numbers of the raw tools/list answer, so
// that its fingerprint is the one that ambit-guard makes from the same answer: for a number beyond float64 and for one that is not,
// in JSON answers and in event streams, on every page.
func TestListToolsKeepsTheNumbersOfTheAnswer(t *testing.T) {
	const a = `{"name":"get_customer","description":"Look up","inputSchema":{"type":"object","properties":{"id":{"type":"integer","default":1234567890123456789,"maximum":1.0}}}}`
	const b = `{"name":"get_order","description":"Look up","inputSchema":{"type":"object","properties":{"n":{"type":"integer","default":9007199254740993}}},"annotations":{"readOnlyHint":true,"READONLYHINT":false}}`
	for name, events := range map[string]bool{"json answers": false, "event streams": true} {
		t.Run(name, func(t *testing.T) {
			srv := rawMCP(t, events, map[string]string{"": `{"tools":[` + a + `],"nextCursor":"p2"}`, "p2": `{"tools":[` + b + `]}`})
			defer srv.Close()
			got, err := listToolsHTTP(t.Context(), srv.URL, "streamable-http", noRedirects)
			if err != nil || len(got) != 2 {
				t.Fatalf("%v %+v", err, got)
			}
			for _, c := range []struct{ raw, name string }{{a, "get_customer"}, {b, "get_order"}} {
				if want := Fingerprint(c.name, def(t, c.raw)); got[map[string]int{"get_customer": 0, "get_order": 1}[c.name]].Fingerprint != want {
					t.Errorf("%s: controller %s, raw answer %s", c.name, got[map[string]int{"get_customer": 0, "get_order": 1}[c.name]].Fingerprint, want)
				}
			}
			rounded := strings.Replace(a, "1234567890123456789", "1234567890123456800", 1)
			if Fingerprint("get_customer", def(t, rounded)) == got[0].Fingerprint {
				t.Error("the rounded number has the fingerprint of the exact one")
			}
		})
	}
}
