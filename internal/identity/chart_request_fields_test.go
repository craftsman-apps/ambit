package identity

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/common/types/ref"
)

// The estimate of a streamed answer without token counts also reads three things from the request body: n, the field
// max_tokens (llm.params holds only one of the two maximum fields) and whether the request refers to input that is not in
// the body. The LLM route keeps them as text in request metadata; a client cannot set metadata.
func TestGatewayKeepsRequestFieldsForTheEstimate(t *testing.T) {
	var meta map[string]any
	for _, d := range render(t, "--set", "limits.enabled=true") {
		if d["kind"] == "AgentgatewayPolicy" && get(t, d, "metadata", "name") == "ambit-llm-auth" {
			meta = get(t, d, "spec", "traffic", "transformation", "request", "metadata").(map[string]any)
		}
	}
	keys := []string{}
	for k := range meta {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if want := []string{"ambit_max_tokens", "ambit_n", "ambit_requested_model", "ambit_stored_input"}; !slices.Equal(keys, want) {
		t.Fatalf("metadata keys %v", keys)
	}
	// toJson is the gateway's function.
	toJSON := cel.Function("toJson", cel.Overload("to_json_dyn", []*cel.Type{cel.DynType}, cel.StringType,
		cel.UnaryBinding(func(v ref.Val) ref.Val {
			n, err := v.ConvertToNative(reflect.TypeOf(map[string]any{}))
			if err != nil {
				return types.WrapErr(err)
			}
			b, err := json.Marshal(n)
			if err != nil {
				return types.WrapErr(err)
			}
			return types.String(b)
		})))
	env, err := cel.NewEnv(cel.Variable("llmRequest", cel.DynType), toJSON)
	if err != nil {
		t.Fatal(err)
	}
	eval := func(key, body string) (any, error) {
		ast, iss := env.Compile(meta[key].(string))
		if iss.Err() != nil {
			t.Fatal(iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatal(err)
		}
		var b map[string]any
		if err := json.Unmarshal([]byte(body), &b); err != nil {
			t.Fatal(err)
		}
		v, _, err := prg.Eval(map[string]any{"llmRequest": b})
		if err != nil {
			return nil, err
		}
		return v.Value(), nil
	}
	// A field that is not in the body: the expression fails, and the gateway then sets no key.
	for _, key := range []string{"ambit_n", "ambit_max_tokens"} {
		if v, err := eval(key, `{"model":"m"}`); err == nil {
			t.Errorf("%s without the field: %v", key, v)
		}
	}
	for _, c := range []struct{ key, body, want string }{
		{"ambit_n", `{"n":4}`, "4"},
		{"ambit_max_tokens", `{"max_tokens":500,"max_completion_tokens":1}`, "500"},
	} {
		// A JSON number is a float64 here and an integer in the gateway: both give the same text for a whole number.
		if v, err := eval(c.key, c.body); err != nil || v != c.want {
			t.Errorf("%s of %s: %v %v", c.key, c.body, v, err)
		}
	}
	stored := []struct{ name, body string }{
		{"an earlier response", `{"previous_response_id":"resp_1","input":"next"}`},
		{"a conversation id", `{"conversation":"conv_1"}`},
		{"a conversation object", `{"conversation":{"id":"conv_1"}}`},
		{"a stored prompt", `{"prompt":{"id":"pmpt_1"}}`},
		{"an item reference", `{"input":[{"type":"item_reference","id":"msg_1"}]}`},
		{"a file in a chat message", `{"messages":[{"role":"user","content":[{"type":"file","file":{"file_id":"file-1"}}]}]}`},
		{"a file by address", `{"input":[{"role":"user","content":[{"type":"input_file","file_url":"https://example.com/a.pdf"}]}]}`},
		{"an image by address, chat", `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"detail":"low","url":"HTTPS://example.com/a.png"}}]}]}`},
		{"an image by address, responses", `{"input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.com/a.png"}]}]}`},
		{"an image by address, messages", `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"https://example.com/a.png"}}]}]}`},
		{"a video by address", `{"messages":[{"role":"user","content":[{"type":"video_url","video_url":{"url":"https://example.com/a.mp4"}}]}]}`},
		{"audio by address", `{"messages":[{"role":"user","content":[{"type":"audio_url","audio_url":{"url":"https://example.com/a.mp3"}}]}]}`},
		{"an address in file_data", `{"messages":[{"role":"user","content":[{"type":"file","file":{"filename":"a.pdf","file_data":"https://example.com/a.pdf"}}]}]}`},
		{"an uploaded file, messages", `{"messages":[{"role":"user","content":[{"type":"document","source":{"type":"file","file_id":"file_1"}}]}]}`},
	}
	for _, c := range stored {
		if v, err := eval("ambit_stored_input", c.body); err != nil || v != "1" {
			t.Errorf("%s: %v %v, want 1", c.name, v, err)
		}
	}
	for _, c := range []struct{ name, body string }{
		{"text only", `{"messages":[{"role":"user","content":"hi"}]}`},
		{"no earlier response", `{"previous_response_id":null,"conversation":null,"prompt":null,"input":"hi"}`},
		{"an image in the body", `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]}]}`},
		{"a file in the body", `{"messages":[{"role":"user","content":[{"type":"file","file":{"filename":"a.pdf","file_data":"data:application/pdf;base64,AAAA"}}]}]}`},
		{"a video in the body", `{"messages":[{"role":"user","content":[{"type":"video_url","video_url":{"url":"data:video/mp4;base64,AAAA"}}]}]}`},
		{"the words in a text", `{"messages":[{"role":"user","content":"set \"file_id\":\"1\" and \"image_url\":\"https://example.com\""}]}`},
		{"a tool with a parameter called prompt and url", `{"tools":[{"type":"function","function":{"name":"draw","parameters":{"type":"object","properties":{"prompt":{"type":"string"},"url":{"type":"string"},"file_id":{"type":"string"}}}}}]}`},
		{"an address in a tool call", `{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"fetch","input":{"url":"https://example.com"}}]}]}`},
	} {
		if v, err := eval("ambit_stored_input", c.body); err != nil || v != "" {
			t.Errorf("%s: %v %v, want empty", c.name, v, err)
		}
	}
}

// A provider's 429 can leave the metadata of a Budget refusal unset; the body expression must not fail on it.
func TestRefusalBodyWithoutRefusalMetadata(t *testing.T) {
	p := find(t, render(t, "--set", "limits.enabled=true"), "AgentgatewayPolicy", "ambit-llm-route-headers")
	body := get(t, p, "spec", "traffic", "transformation", "response", "body").(string)
	env, err := cel.NewEnv(cel.Variable("metadata", cel.DynType), cel.Variable("request", cel.DynType), cel.Variable("response", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	ast, iss := env.Parse(body)
	if iss.Err() != nil {
		t.Fatal(iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	v, _, err := prg.Eval(map[string]any{"metadata": map[string]any{}, "request": map[string]any{"path": "/v1/chat/completions"},
		"response": map[string]any{"code": 429, "headers": map[string]any{}}})
	if err != nil || v != types.NullValue {
		t.Errorf("%v %v, want null", v, err)
	}
}
