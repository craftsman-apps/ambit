package identity

import (
	"testing"
	"time"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/ext"
)

// evalRequest evaluates expr for one request with the given headers and key metadata (cel-go, not agentgateway's CEL).
func evalRequest(t *testing.T, expr string, headers map[string]any, key map[string]any) any {
	t.Helper()
	m := cel.MapType(cel.StringType, cel.DynType)
	env, err := cel.NewEnv(ext.Strings(), cel.Variable("apiKey", m), cel.Variable("request", m))
	if err != nil {
		t.Fatal(err)
	}
	ast, iss := env.Compile(expr)
	if iss.Err() != nil {
		t.Fatalf("%s: %v", expr, iss.Err())
	}
	p, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	v, _, err := p.Eval(map[string]any{"apiKey": key, "request": map[string]any{"headers": headers,
		"startTime": types.Timestamp{Time: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}}})
	if err != nil {
		t.Fatalf("%s: %v", expr, err)
	}
	return v.Value()
}

// ambit.key_prefix is the displayed prefix of a presented key that is not valid, and nothing else: never the rest of a key,
// never a value that is not shaped like a key, and nothing for a valid key (it has its key ID).
func TestKeyPrefix(t *testing.T) {
	const secret = "ambit_Ab12CdEfGhIjKlMnOpQrStUvWxYz0123456789ABCDE" // 49 characters, the length of a key
	valid := map[string]any{"keyId": "k1", "until": "2027-01-01T00:00:00Z"}
	expired := map[string]any{"keyId": "k1", "until": "2025-01-01T00:00:00Z"}
	for _, c := range []struct {
		name    string
		headers map[string]any
		key     map[string]any
		want    string
	}{
		{"deleted key in x-api-key", map[string]any{"x-api-key": secret}, map[string]any{}, "ambit_Ab12"},
		{"deleted key as bearer", map[string]any{"authorization": "Bearer " + secret}, map[string]any{}, "ambit_Ab12"},
		{"expired key", map[string]any{"x-api-key": secret}, expired, "ambit_Ab12"},
		{"valid key has a key ID, not a prefix", map[string]any{"x-api-key": secret}, valid, ""},
		{"no key", map[string]any{}, map[string]any{}, ""},
		{"a token in x-api-key is not a key", map[string]any{"x-api-key": "eyJhbGciOiJSUzI1NiJ9.e30.sig"}, map[string]any{}, ""},
		{"a password is not read", map[string]any{"x-api-key": "hunter2-hunter2-hunter2"}, map[string]any{}, ""},
		{"too short to have a prefix", map[string]any{"x-api-key": "ambit_ab"}, map[string]any{}, ""},
		{"ten characters are no key: another system's text is not copied", map[string]any{"x-api-key": "ambit_ab12"}, map[string]any{}, ""},
		{"longer than a key", map[string]any{"x-api-key": secret + "x"}, map[string]any{}, ""},
		{"a repeated header is not a string", map[string]any{"x-api-key": []any{secret, secret}}, map[string]any{}, ""},
	} {
		got := evalRequest(t, KeyPrefix, c.headers, c.key)
		if got != c.want {
			t.Errorf("%s: %v, want %q", c.name, got, c.want)
		}
		if s, _ := got.(string); len(s) > 10 {
			t.Errorf("%s: %d characters of the key", c.name, len(s))
		}
	}
}
