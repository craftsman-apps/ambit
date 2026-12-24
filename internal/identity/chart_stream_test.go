package identity

import (
	"reflect"
	"testing"

	"github.com/google/cel-go/cel"
)

// The gateway charges a streamed chat completion by the token counts in the stream. So that they come once, at the end,
// it sends exactly {"include_usage": true} as stream_options of such a request. Ambit answers /v1/responses requests
// directly, so one that asks for background is sent with background false. Every other request keeps both fields as the
// client sent them (or without them).
func TestStreamedChatAsksForCountsOnce(t *testing.T) {
	// Every install has the policy, with and without the prompt guard.
	var spec map[string]any
	for _, args := range [][]string{nil, {"--set", "llm.promptGuard.enabled=true"}, {"--set", "limits.enabled=true"}} {
		spec = nil
		for _, d := range render(t, args...) {
			if d["kind"] != "AgentgatewayPolicy" {
				continue
			}
			ai, _ := dig(d, "spec", "backend", "ai").(map[string]any)
			if _, ok := ai["transformations"]; ok {
				if spec != nil {
					t.Fatalf("%v: two policies set request transformations on the LLM route: only the older one would apply", args)
				}
				spec = d["spec"].(map[string]any)
			}
		}
		if spec == nil {
			t.Fatalf("%v: no policy sets stream_options", args)
		}
	}
	if ref := spec["targetRefs"].([]any)[0].(map[string]any); ref["kind"] != "HTTPRoute" || ref["name"] != "ambit-llm" {
		t.Fatalf("target %v", ref)
	}
	ai := spec["backend"].(map[string]any)["ai"].(map[string]any)
	xs := ai["transformations"].([]any)
	if len(ai) != 1 || len(xs) != 2 || xs[0].(map[string]any)["field"] != "stream_options" || xs[1].(map[string]any)["field"] != "background" {
		t.Fatalf("ai %v", ai)
	}
	env, err := cel.NewEnv(cel.Variable("request", cel.DynType), cel.Variable("llmRequest", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	// Parse only: agentgateway's CEL does not type-check, so a ternary may mix two map types.
	ast, iss := env.Parse(xs[0].(map[string]any)["expression"].(string))
	if iss.Err() != nil {
		t.Fatal(iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	own := map[string]any{"include_usage": false, "include_obfuscation": false}
	once := map[string]any{"include_usage": true}
	for _, c := range []struct {
		name, path string
		body       map[string]any
		want       map[string]any // nil: the expression fails, and the gateway then sends no stream_options
	}{
		{"streamed chat, no options", "/v1/chat/completions", map[string]any{"stream": true}, once},
		{"streamed chat, the client's own options are dropped", "/v1/chat/completions", map[string]any{"stream": true, "stream_options": own}, once},
		{"chat, stream false", "/v1/chat/completions", map[string]any{"stream": false}, nil},
		{"chat, no stream field", "/v1/chat/completions", map[string]any{}, nil},
		{"chat, not streamed, options as sent", "/v1/chat/completions", map[string]any{"stream_options": own}, own},
		{"messages", "/v1/messages", map[string]any{"stream": true}, nil},
		{"responses", "/v1/responses", map[string]any{"stream": true}, nil},
		{"responses, its own options", "/v1/responses", map[string]any{"stream": true, "stream_options": own}, own},
		{"embeddings", "/v1/embeddings", map[string]any{}, nil},
	} {
		v, _, err := prg.Eval(map[string]any{"request": map[string]any{"path": c.path}, "llmRequest": c.body})
		if c.want == nil {
			if err == nil {
				t.Errorf("%s: %v, want no field", c.name, v.Value())
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		got, err := v.ConvertToNative(reflect.TypeOf(map[string]any{}))
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v %v, want %v", c.name, got, err, c.want)
		}
	}
}

// The second transformation of the same policy.
func TestResponsesAreNotAnsweredInTheBackground(t *testing.T) {
	var expr string
	for _, d := range render(t) {
		if d["kind"] == "AgentgatewayPolicy" && get(t, d, "metadata", "name") == "ambit-llm-stream-usage" {
			for _, x := range get(t, d, "spec", "backend", "ai", "transformations").([]any) {
				if get(t, x, "field") == "background" {
					expr = get(t, x, "expression").(string)
				}
			}
		}
	}
	env, err := cel.NewEnv(cel.Variable("request", cel.DynType), cel.Variable("llmRequest", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	ast, iss := env.Parse(expr)
	if iss.Err() != nil {
		t.Fatal(iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, path string
		body       map[string]any
		want       any // "absent": the expression fails, and the gateway then sends no field
	}{
		{"true", "/v1/responses", map[string]any{"background": true}, false},
		{"false", "/v1/responses", map[string]any{"background": false}, false},
		{"not sent", "/v1/responses", map[string]any{}, "absent"},
		{"chat, as sent", "/v1/chat/completions", map[string]any{"background": true}, true},
		{"chat, not sent", "/v1/chat/completions", map[string]any{}, "absent"},
	} {
		v, _, err := prg.Eval(map[string]any{"request": map[string]any{"path": c.path}, "llmRequest": c.body})
		switch {
		case c.want == "absent" && err == nil:
			t.Errorf("%s: %v, want no field", c.name, v.Value())
		case c.want != "absent" && (err != nil || v.Value() != c.want):
			t.Errorf("%s: %v %v, want %v", c.name, v, err, c.want)
		}
	}
}

// dig is get without a failure for a key that is missing.
func dig(v any, path ...string) any {
	for _, k := range path {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	return v
}
