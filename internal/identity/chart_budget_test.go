package identity

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/ext"
)

// A Budget refusal (429) from agentgateway v1.6.0 has an empty body and x-ratelimit-* headers in the ratelimit
// service's units ($0.00001 for dollars). The gateway's response transformation gives it an error body in the API's
// format and removes those headers; other responses keep their body and content type.
func TestBudgetRefusalHasAnErrorBody(t *testing.T) {
	if r := budgetResponse(t, render(t)); len(get(t, r, "metadata").(map[string]any)) != 2 || contains(r["remove"], "x-ratelimit-limit") {
		t.Fatal("without limits.enabled the gateway must only rewrite unknown-path and no-key refusals")
	}
	r := budgetResponse(t, render(t, "--set", "limits.enabled=true"))
	if r == nil {
		t.Fatal("with limits.enabled the gateway has no response transformation for Budget refusals")
	}
	for _, h := range []string{"x-ratelimit-limit", "x-ratelimit-remaining", "x-ratelimit-reset"} {
		if !contains(r["remove"], h) {
			t.Errorf("remove lacks %s: %v", h, r["remove"])
		}
	}
	meta := get(t, r, "metadata").(map[string]any)
	if len(meta) != 4 {
		t.Fatalf("metadata %v", meta)
	}
	flagExpr := meta["ambitBudgetRefusal"].(string)
	// The limit that Audit records follows the same rule.
	if l := meta["ambitLimit"].(string); !strings.Contains(l, `response.headers["retry-after"].matches("^[0-9]+$")`) {
		t.Errorf("ambitLimit accepts a Retry-After that is not a number: %s", l)
	}
	var ctExpr string
	for _, h := range get(t, r, "set").([]any) {
		if get(t, h, "name") == "content-type" {
			ctExpr = get(t, h, "value").(string)
		}
	}
	if ctExpr == "" {
		t.Fatalf("set has no content-type: %v", r["set"])
	}
	bodyExpr := get(t, r, "body").(string)

	env, err := cel.NewEnv(ext.Strings(), cel.Variable("request", cel.DynType), cel.Variable("response", cel.DynType), cel.Variable("metadata", cel.DynType), cel.Variable("destination", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	eval := func(expr string, in map[string]any) any {
		t.Helper()
		// Parse only: agentgateway's CEL does not type-check, so a ternary may mix a string and null.
		ast, iss := env.Parse(expr)
		if iss.Err() != nil {
			t.Fatalf("does not parse: %v\n%s", iss.Err(), expr)
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatal(err)
		}
		v, _, err := prg.Eval(in)
		if err != nil {
			// agentgateway turns a failed body expression into a 500: every expression must evaluate.
			t.Fatalf("evaluation failed: %v\n%s\ninput %v", err, expr, in)
		}
		if v.Type() == types.NullType {
			return nil
		}
		n, err := v.ConvertToNative(reflect.TypeOf(map[string]any{}))
		if err == nil {
			return n
		}
		return v.Value()
	}
	refusal := map[string]any{"x-ratelimit-limit": "100", "x-ratelimit-remaining": "0", "x-ratelimit-reset": "56493", "retry-after": "56493"}
	cases := []struct {
		name    string
		code    int64
		headers map[string]any
		want    bool
	}{
		{"budget refusal", 429, refusal, true},
		{"budget refusal of a per-minute limit", 429, merge(refusal, map[string]any{"retry-after": "60"}), true},
		{"a provider's 429 with a date as Retry-After (Ambit's own is a number)", 429, merge(refusal, map[string]any{"retry-after": "Wed, 21 Oct 2026 07:28:00 GMT"}), false},
		{"provider 429 (has a body and its content type)", 429, merge(refusal, map[string]any{"content-type": "application/json"}), false},
		{"provider 429 without our headers", 429, map[string]any{"retry-after": "20"}, false},
		{"answer", 200, map[string]any{"content-type": "application/json", "x-ratelimit-remaining": "0"}, false},
		{"MCP stream", 200, map[string]any{"content-type": "text/event-stream"}, false},
	}
	for _, c := range cases {
		// Only the LLM endpoints get an error body; never /v1/models or any other path (the MCP host included).
		llm := map[string]bool{"/v1/chat/completions": true, "/v1/completions": true, "/v1/responses": true, "/v1/embeddings": true, "/v1/messages": true}
		for _, path := range []string{"/v1/chat/completions", "/v1/completions", "/v1/responses", "/v1/embeddings", "/v1/messages", "/v1/models", "/v2/unknown", "/mcp"} {
			want := c.want && llm[path]
			in := map[string]any{"request": map[string]any{"path": path}, "response": map[string]any{"code": c.code, "headers": c.headers}}
			flag := eval(flagExpr, in)
			if flag != want {
				t.Fatalf("%s %s: flag %v, want %v", c.name, path, flag, want)
			}
			in["metadata"] = map[string]any{"ambitBudgetRefusal": flag, "ambitUnknownPath": false}
			ct, body := eval(ctExpr, in), eval(bodyExpr, in)
			if !want {
				if body != nil || ct != c.headers["content-type"] && !(ct == nil && c.headers["content-type"] == nil) {
					t.Fatalf("%s %s: changed: content-type %v, body %v", c.name, path, ct, body)
				}
				continue
			}
			if ct != "application/json" {
				t.Fatalf("%s %s: content-type %v", c.name, path, ct)
			}
			b, _ := json.Marshal(body)
			s := string(b)
			// Issue 1200: the message says what was reached and how long to wait. The gateway passes on a number only, so one
			// text names every kind of limit and window. A coding tool that shows no headers shows the message.
			for _, part := range []string{"A Budget limit was reached: a request or spending limit per minute, day, week or month, for you or for your group.", "Try again in "} {
				if !strings.Contains(s, part) {
					t.Fatalf("%s %s: message lacks %q: %s", c.name, path, part, s)
				}
			}
			anthropic := strings.Contains(s, `"type":"error"`) && strings.Contains(s, `"type":"rate_limit_error"`)
			openai := strings.Contains(s, `"code":"budget_exceeded"`) && strings.Contains(s, `"type":"insufficient_quota"`)
			if (path == "/v1/messages") != anthropic || anthropic == openai {
				t.Fatalf("%s %s: not in the API's error format: %s", c.name, path, s)
			}
		}
	}
	// The wait in the message is the Retry-After number, with a unit a person can read, rounded up so that nobody tries too
	// early. No value of digits may fail the expression: agentgateway would answer 500.
	for _, w := range []struct{ after, want string }{
		{"0", "Try again in 0 seconds."},
		{"1", "Try again in 1 second."},
		{"40", "Try again in 40 seconds."},
		{"60", "Try again in 60 seconds."},
		{"61", "Try again in about 2 minutes (61 seconds)."},
		{"7200", "Try again in about 120 minutes (7200 seconds)."},
		{"7201", "Try again in about 3 hours (7201 seconds)."},
		{"18000", "Try again in about 5 hours (18000 seconds)."},
		{"86400", "Try again in about 24 hours (86400 seconds)."},
		{"172801", "Try again in about 3 days (172801 seconds)."},
		{"2160000", "Try again in about 25 days (2160000 seconds)."},
		{"2678400", "Try again in about 31 days (2678400 seconds)."},
		{"999999999", "Try again in about 11575 days (999999999 seconds)."},
		{"1234567890123456789012345", "Try again in 1234567890123456789012345 seconds."},
	} {
		for _, path := range []string{"/v1/chat/completions", "/v1/messages"} {
			in := map[string]any{"request": map[string]any{"path": path}, "response": map[string]any{"code": int64(429), "headers": merge(refusal, map[string]any{"retry-after": w.after})}}
			in["metadata"] = map[string]any{"ambitBudgetRefusal": eval(flagExpr, in), "ambitUnknownPath": false}
			var body struct{ Error struct{ Message string } }
			raw, _ := json.Marshal(eval(bodyExpr, in))
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatalf("Retry-After %s %s: body %s: %v", w.after, path, raw, err)
			}
			if want := "A Budget limit was reached: a request or spending limit per minute, day, week or month, for you or for your group. " + w.want; body.Error.Message != want {
				t.Errorf("Retry-After %s %s: message %q, want %q", w.after, path, body.Error.Message, want)
			}
		}
	}
}

// The ratelimit service begins a week on Monday and a month on its first day, as internal/budget computes the counter
// keys. They are not values: a change would set every week and month count to 0.
func TestRateLimitServiceWindows(t *testing.T) {
	d := find(t, render(t, "--set", "limits.enabled=true"), "Deployment", "ambit-ratelimit")
	containers := fmt.Sprint(get(t, d, "spec", "template", "spec", "containers"))
	for _, env := range []string{"map[name:WEEK_RATE_LIMIT_RESET_DAY value:Monday]", "map[name:USE_CALENDAR_MONTH_RATE_LIMIT value:true]"} {
		if !strings.Contains(containers, env) {
			t.Errorf("the ratelimit service lacks %s", env)
		}
	}
}

func merge(a, b map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// budgetResponse is the response side of the Gateway's PreRouting transformation (empty when there is none).
func budgetResponse(t *testing.T, docs []doc) map[string]any {
	t.Helper()
	p := find(t, docs, "AgentgatewayPolicy", "ambit-llm-route-headers")
	r, _ := get(t, p, "spec", "traffic", "transformation").(map[string]any)["response"].(map[string]any)
	return r
}

// #115: a refusal for a path the LLM host does not serve becomes a 404 that names the path; known paths keep their
// 401/403 and every other host and status is untouched. Parse-only CEL, like the Budget test.
// destinationHostname is destination.hostname as agentgateway v1.8.1 sets it from the Host header (httpproxy.rs): no port, no trailing dot,
// lower case. The chart reads it instead of request.host (#940); test/stepkeys.sh 1b checks on a real Gateway that it is set.
func destinationHostname(host string) string {
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func TestUnknownLLMPathAnswers404(t *testing.T) {
	r := budgetResponse(t, render(t, "--set", "llm.host=llm.example.com"))
	flagExpr := get(t, r, "metadata", "ambitUnknownPath").(string)
	var statusExpr string
	for _, h := range get(t, r, "set").([]any) {
		if get(t, h, "name") == ":status" {
			statusExpr = get(t, h, "value").(string)
		}
	}
	bodyExpr := get(t, r, "body").(string)
	env, err := cel.NewEnv(ext.Strings(), cel.Variable("request", cel.DynType), cel.Variable("response", cel.DynType), cel.Variable("metadata", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	eval := func(expr string, in map[string]any) any {
		t.Helper()
		ast, iss := env.Parse(expr)
		if iss.Err() != nil {
			t.Fatalf("does not parse: %v\n%s", iss.Err(), expr)
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatal(err)
		}
		v, _, err := prg.Eval(in)
		if err != nil {
			t.Fatalf("evaluation failed (agentgateway would answer 500): %v\n%s\ninput %v", err, expr, in)
		}
		if v.Type() == types.NullType {
			return nil
		}
		if n, err := v.ConvertToNative(reflect.TypeOf(map[string]any{})); err == nil {
			return n
		}
		return v.Value()
	}
	cases := []struct {
		name, host, path string
		code             int64
		want             bool
	}{
		{"doubled base URL, valid key", "llm.example.com:8443", "/v1/v1/messages", 403, true},
		{"doubled base URL, no key", "llm.example.com", "/v1/v1/messages", 401, true},
		{"count_tokens is not served", "llm.example.com", "/v1/messages/count_tokens", 403, true},
		{"root", "llm.example.com", "/", 403, true},
		{"messages, no key", "llm.example.com", "/v1/messages", 401, false},
		{"chat completions, model refused", "llm.example.com", "/v1/chat/completions", 403, false},
		{"responses", "llm.example.com", "/v1/responses", 403, false},
		{"embeddings", "llm.example.com", "/v1/embeddings", 403, false},
		{"models", "llm.example.com", "/v1/models", 401, false},
		{"unknown path, but a 404 from elsewhere", "llm.example.com", "/nope", 404, false},
		{"console host", "console.example.com", "/api/me", 401, false},
		{"MCP host", "mcp.example.com", "/mcp", 403, false},
	}
	for _, c := range cases {
		in := map[string]any{"request": map[string]any{"path": c.path, "host": c.host}, "destination": map[string]any{"hostname": destinationHostname(c.host)},
			"response": map[string]any{"code": c.code, "headers": map[string]any{}}}
		flag := eval(flagExpr, in)
		if flag != c.want {
			t.Errorf("%s: flag %v, want %v", c.name, flag, c.want)
		}
		in["metadata"] = map[string]any{"ambitUnknownPath": flag, "ambitBudgetRefusal": false}
		status, body := eval(statusExpr, in), eval(bodyExpr, in)
		if !c.want {
			if status != nil || body != nil {
				t.Errorf("%s: changed: status %v, body %v", c.name, status, body)
			}
			continue
		}
		b, _ := json.Marshal(body)
		if fmt.Sprint(status) != "404" || !strings.Contains(string(b), `"type":"not_found"`) || !strings.Contains(string(b), "no such path on the Ambit LLM gateway: "+c.path) {
			t.Errorf("%s: status %v, body %s", c.name, status, b)
		}
	}
	// No metadata key (its expression failed) must not make the others fail: agentgateway would answer 503.
	empty := map[string]any{"request": map[string]any{"path": "/x"}, "response": map[string]any{"code": int64(403), "headers": map[string]any{}}, "metadata": map[string]any{"ambitBudgetRefusal": false}}
	if eval(statusExpr, empty) != nil || eval(bodyExpr, empty) != nil {
		t.Error("without the metadata key the response must be left alone")
	}
}

// #303 and the issue of this change: a 403 for a known LLM path whose request carried no key and no token (or only an
// empty one, as opencode 2's service sent) gets a body that says so and how to fix it, in the API's error format. The
// status stays 403 (docs/upgrading.md). Invalid keys, invalid tokens and access-rule refusals keep their answer.
func TestNoKeyRefusalSaysSo(t *testing.T) {
	for _, limits := range []string{"false", "true"} {
		r := budgetResponse(t, render(t, "--set", "llm.host=llm.example.com", "--set", "console.url=https://console.example.com", "--set", "limits.enabled="+limits))
		flagExpr := get(t, r, "metadata", "ambitNoKey").(string)
		var statusExpr, ctExpr string
		for _, h := range get(t, r, "set").([]any) {
			switch get(t, h, "name") {
			case ":status":
				statusExpr = get(t, h, "value").(string)
			case "content-type":
				ctExpr = get(t, h, "value").(string)
			}
		}
		bodyExpr := get(t, r, "body").(string)
		env, err := cel.NewEnv(ext.Strings(), cel.Variable("request", cel.DynType), cel.Variable("response", cel.DynType),
			cel.Variable("metadata", cel.DynType), cel.Variable("destination", cel.DynType), cel.Variable("jwt", cel.DynType), cel.Variable("apiKey", cel.DynType))
		if err != nil {
			t.Fatal(err)
		}
		eval := func(expr string, in map[string]any) any {
			t.Helper()
			ast, iss := env.Parse(expr)
			if iss.Err() != nil {
				t.Fatalf("does not parse: %v\n%s", iss.Err(), expr)
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatal(err)
			}
			v, _, err := prg.Eval(in)
			if err != nil {
				t.Fatalf("evaluation failed (agentgateway would answer 500): %v\n%s\ninput %v", err, expr, in)
			}
			if v.Type() == types.NullType {
				return nil
			}
			if n, err := v.ConvertToNative(reflect.TypeOf(map[string]any{})); err == nil {
				return n
			}
			return v.Value()
		}
		none := map[string]any{}
		key := map[string]any{"keyId": "k1", "email": "user01@example.com"}
		claims := map[string]any{"sub": "u1", "email": "user01@example.com"}
		cases := []struct {
			name, host, path string
			code             int64
			headers, jwt     map[string]any
			apiKey           map[string]any
			want             bool
		}{
			{"no headers", "llm.example.com", "/v1/chat/completions", 403, none, none, none, true},
			{"empty Bearer (opencode 2 service)", "llm.example.com:8443", "/v1/chat/completions", 403, map[string]any{"authorization": "Bearer "}, none, none, true},
			{"Bearer only", "llm.example.com", "/v1/responses", 403, map[string]any{"authorization": "Bearer"}, none, none, true},
			{"empty x-api-key", "llm.example.com", "/v1/messages", 403, map[string]any{"x-api-key": " "}, none, none, true},
			{"models list", "llm.example.com", "/v1/models", 403, none, none, none, true},
			{"invalid key", "llm.example.com", "/v1/chat/completions", 403, map[string]any{"authorization": "Bearer ambit_wrong"}, none, none, false},
			{"invalid x-api-key", "llm.example.com", "/v1/messages", 403, map[string]any{"x-api-key": "ambit_wrong"}, none, none, false},
			{"invalid token", "llm.example.com", "/v1/chat/completions", 403, map[string]any{"authorization": "Bearer eyJ.bad.sig"}, none, none, false},
			{"valid key, model refused by the access rules", "llm.example.com", "/v1/chat/completions", 403, none, none, key, false},
			{"valid token, model refused by the access rules", "llm.example.com", "/v1/chat/completions", 403, none, claims, none, false},
			{"no key, but not a 403", "llm.example.com", "/v1/chat/completions", 401, none, none, none, false},
			{"no key, unknown path (the 404 rewrite)", "llm.example.com", "/v1/v1/messages", 403, none, none, none, false},
			{"MCP host", "mcp.example.com", "/v1/chat/completions", 403, none, none, none, false},
			{"answer", "llm.example.com", "/v1/chat/completions", 200, none, none, none, false},
		}
		for _, c := range cases {
			name := c.name + " (limits.enabled=" + limits + ")"
			in := map[string]any{"request": map[string]any{"path": c.path, "host": c.host, "headers": c.headers},
				"destination": map[string]any{"hostname": destinationHostname(c.host)},
				"response":    map[string]any{"code": c.code, "headers": map[string]any{"content-type": "text/plain"}}, "jwt": c.jwt, "apiKey": c.apiKey}
			flag := eval(flagExpr, in)
			if flag != c.want {
				t.Fatalf("%s: flag %v, want %v", name, flag, c.want)
			}
			in["metadata"] = map[string]any{"ambitNoKey": flag, "ambitUnknownPath": false, "ambitBudgetRefusal": false}
			status, ct, body := eval(statusExpr, in), eval(ctExpr, in), eval(bodyExpr, in)
			if status != nil {
				t.Fatalf("%s: status changed to %v; it must stay %d", name, status, c.code)
			}
			if !c.want {
				if body != nil || ct != "text/plain" {
					t.Fatalf("%s: changed: content-type %v, body %v", name, ct, body)
				}
				continue
			}
			b, _ := json.Marshal(body)
			s := string(b)
			if ct != "application/json" || !strings.Contains(s, "no Ambit key or token was sent") ||
				!strings.Contains(s, "https://console.example.com/keys") || !strings.Contains(s, "ambit connect") {
				t.Fatalf("%s: content-type %v, body %s", name, ct, s)
			}
			anthropic := strings.Contains(s, `"type":"error"`) && strings.Contains(s, `"type":"authentication_error"`)
			openai := strings.Contains(s, `"code":"no_api_key"`) && strings.Contains(s, `"type":"invalid_request_error"`)
			if (c.path == "/v1/messages") != anthropic || anthropic == openai {
				t.Fatalf("%s: not in the API's error format: %s", name, s)
			}
		}
		// A refusal without a request snapshot fails the flag expression, so agentgateway leaves the key out of
		// metadata: the response must stay as it is.
		empty := map[string]any{"request": map[string]any{"path": "/v1/chat/completions"}, "response": map[string]any{"code": int64(403), "headers": map[string]any{}},
			"metadata": map[string]any{"ambitBudgetRefusal": false}}
		if eval(statusExpr, empty) != nil || eval(bodyExpr, empty) != nil {
			t.Fatal("without the metadata key the response must be left alone")
		}
	}
}

// #564: the response policy copies the number of the limit that refused into the metadata the access log reads
// (ambit.limit), for a Budget refusal only; the client still gets no x-ratelimit-* header.
func TestBudgetRefusalCopiesTheLimitForTheAccessLog(t *testing.T) {
	r := budgetResponse(t, render(t, "--set", "limits.enabled=true"))
	expr := get(t, r, "metadata", "ambitLimit").(string)
	env, err := cel.NewEnv(ext.Strings(), cel.Variable("request", cel.DynType), cel.Variable("response", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	ast, iss := env.Compile(expr)
	if iss.Err() != nil {
		t.Fatal(iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	refusal := map[string]any{"x-ratelimit-limit": "100", "x-ratelimit-remaining": "0", "x-ratelimit-reset": "56493", "retry-after": "56493"}
	for _, c := range []struct {
		name    string
		code    int64
		path    string
		headers map[string]any
		want    string
	}{
		{"budget refusal", 429, "/v1/chat/completions", refusal, "100"},
		{"budget refusal of an embeddings request", 429, "/v1/embeddings", refusal, "100"},
		{"a provider's 429 has a content type", 429, "/v1/chat/completions", merge(refusal, map[string]any{"content-type": "application/json"}), ""},
		{"a provider's 429 without the remaining header", 429, "/v1/chat/completions", map[string]any{"retry-after": "20", "x-ratelimit-limit": "9"}, ""},
		{"an answer", 200, "/v1/chat/completions", merge(refusal, map[string]any{"content-type": "application/json"}), ""},
		{"another path", 429, "/mcp", refusal, ""},
	} {
		v, _, err := prg.Eval(map[string]any{"request": map[string]any{"path": c.path}, "response": map[string]any{"code": c.code, "headers": c.headers}})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if v.Value() != c.want {
			t.Errorf("%s: %v, want %q", c.name, v.Value(), c.want)
		}
	}
}
