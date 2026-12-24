package identity

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/cel-go/cel"
	"sigs.k8s.io/yaml"
)

// A streamed answer without token counts is charged from the request's length. The model router rewrites bodies and drops
// Content-Length, so the Gateway keeps the client's value in request metadata before that (PreRouting). It is a number for
// the spending limit only: no other policy, access log or export reads it.
func TestGatewayKeepsTheRequestLength(t *testing.T) {
	docs := render(t, "--set", "limits.enabled=true")
	p := find(t, docs, "AgentgatewayPolicy", "ambit-llm-route-headers")
	if phase := get(t, p, "spec", "traffic", "phase"); phase != "PreRouting" {
		t.Fatalf("phase %v", phase)
	}
	req := get(t, p, "spec", "traffic", "transformation", "request").(map[string]any)
	// The headers this policy removes stay the same.
	want := []any{"x-ambit-route", "x-ambit-route-reason", "x-ambit-config", "x-ambit-classifier-input-tokens", "x-ambit-classifier-output-tokens"}
	if remove, _ := req["remove"].([]any); !slices.Equal(remove, want) || len(req) != 2 {
		t.Fatalf("request transformation %v", req)
	}
	meta, _ := req["metadata"].(map[string]any)
	expr, _ := meta["ambit_content_length"].(string)
	if len(meta) != 1 || expr == "" {
		t.Fatalf("metadata %v", meta)
	}
	env, err := cel.NewEnv(cel.Variable("request", cel.DynType))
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
	for _, c := range []struct {
		name    string
		headers map[string]any
		want    any // nil: the expression fails, and the gateway then sets no key and serves the request
	}{
		{"the client's Content-Length", map[string]any{"content-length": "4096"}, "4096"},
		{"a compressed body looks too small", map[string]any{"content-length": "40", "content-encoding": "gzip"}, ""},
		{"a client's own header of the metadata's name", map[string]any{"content-length": "4096", "ambit_content_length": "1"}, "4096"},
		{"no Content-Length (chunked upload)", map[string]any{"ambit_content_length": "1"}, nil},
	} {
		v, _, err := prg.Eval(map[string]any{"request": map[string]any{"headers": c.headers, "body": `{"metadata":{"ambit_content_length":"1"}}`}})
		switch {
		case c.want == nil && err == nil:
			t.Errorf("%s: %v, want no value", c.name, v.Value())
		case c.want != nil && (err != nil || v.Value() != c.want):
			t.Errorf("%s: %v %v, want %v", c.name, v, err, c.want)
		}
	}
	// Nothing else in the install reads it, so it reaches neither Audit, the access log nor the OTLP copy.
	uses := 0
	for _, d := range docs {
		b, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		uses += strings.Count(string(b), "ambit_content_length")
	}
	if uses != 1 {
		t.Errorf("%d uses of the request's length in the chart", uses)
	}
}

// The access log marks a streamed answer that has no token counts or no finish reason, so that Usage and Audit do not show
// its counts as 0 (or, for Anthropic messages, as the first counts of the stream).
func TestAccessLogMarksUnknownCounts(t *testing.T) {
	var spec map[string]any
	for _, d := range render(t) {
		if d["kind"] == "ConfigMap" && get(t, d, "metadata", "name") == "ambit-access-log-base" {
			if err := yaml.Unmarshal([]byte(get(t, d, "data", "spec.yaml").(string)), &spec); err != nil {
				t.Fatal(err)
			}
		}
	}
	var expr string
	for _, a := range get(t, spec, "frontend", "accessLog", "attributes", "add").([]any) {
		if get(t, a, "name") == "ambit.counts_unknown" {
			expr = get(t, a, "expression").(string)
		}
	}
	if expr == "" {
		t.Fatal("the access log has no ambit.counts_unknown")
	}
	env, err := cel.NewEnv(cel.Variable("llm", cel.DynType), cel.Variable("response", cel.DynType))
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
	done := []any{"stop"}
	for _, c := range []struct {
		name string
		llm  map[string]any
		code int64
		want string
	}{
		{"not a model call", map[string]any{}, 200, ""},
		{"complete", map[string]any{"streaming": true, "inputTokens": 5, "outputTokens": 2, "finishReasons": done}, 200, ""},
		{"ended before any count", map[string]any{"streaming": true}, 200, "true"},
		{"the finish chunk, not the usage chunk", map[string]any{"streaming": true, "finishReasons": done}, 200, "true"},
		{"Anthropic messages, the first counts only", map[string]any{"streaming": true, "inputTokens": 5, "outputTokens": 1}, 200, "true"},
		{"a usage object with no counts in it", map[string]any{"streaming": true, "inputTokens": 0, "outputTokens": 0, "finishReasons": done}, 200, "true"},
		{"refused", map[string]any{"streaming": true}, 429, ""},
		{"not streamed", map[string]any{"streaming": false}, 200, ""},
	} {
		v, _, err := prg.Eval(map[string]any{"llm": c.llm, "response": map[string]any{"code": c.code}})
		if err != nil || v.Value() != c.want {
			t.Errorf("%s: %v %v, want %q", c.name, v, err, c.want)
		}
	}
}
