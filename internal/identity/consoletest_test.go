package identity

import "testing"

// The console test key (docs/maintainers/console-test-key.md): the clause lets a test key reach only the tools in its
// target list, and fails closed for a key that has the mark and no usable list.
func TestConsoleTestScope(t *testing.T) {
	tk := func(targets any) map[string]any {
		k := map[string]any{"keyId": "k", "email": "a@x.com", "consoleTest": true}
		if targets != nil {
			k["consoleTestTargets"] = targets
		}
		return k
	}
	for _, c := range []struct {
		name         string
		key, jwt     map[string]any
		target, tool string
		want         bool
	}{
		{"a personal key is not limited", map[string]any{"keyId": "k", "email": "a@x.com"}, nil, "crm", "delete", true},
		{"a token is not limited", map[string]any{}, map[string]any{"sub": "u"}, "crm", "delete", true},
		{"the listed tool", tk([]any{"tool:crm/read"}), nil, "crm", "read", true},
		{"another tool of the same server", tk([]any{"tool:crm/read"}), nil, "crm", "delete", false},
		{"the same tool name on another server", tk([]any{"tool:crm/read"}), nil, "wiki", "read", false},
		{"a server entry does not match a tool", tk([]any{"crm"}), nil, "crm", "read", false},
		{"an agent-scope style entry does not match", tk([]any{"crm/read"}), nil, "crm", "read", false},
		{"an empty list matches nothing", tk([]any{}), nil, "crm", "read", false},
		{"a missing list matches nothing", tk(nil), nil, "crm", "read", false},
		{"a string as list matches nothing", tk("tool:crm/read"), nil, "crm", "read", false},
		{"a map as list matches nothing, although `in` finds its keys", tk(map[string]any{"tool:crm/read": true}), nil, "crm", "read", false},
		{"the mark is not true", map[string]any{"keyId": "k", "consoleTest": false, "consoleTestTargets": []any{"tool:crm/read"}}, nil, "crm", "read", false},
		{"the mark is a string", map[string]any{"keyId": "k", "consoleTest": "true", "consoleTestTargets": []any{"tool:crm/read"}}, nil, "crm", "read", false},
	} {
		jwt := c.jwt
		if jwt == nil {
			jwt = map[string]any{}
		}
		if got := evalAgent(t, ConsoleTestMCPScope, c.key, jwt, c.target, c.tool); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A route that is not made for test keys refuses a key with the mark, whatever its other fields say.
func TestConsoleTestRefusal(t *testing.T) {
	for _, c := range []struct {
		name string
		key  map[string]any
		want bool
	}{
		{"personal key", map[string]any{"keyId": "k"}, true},
		{"test key", map[string]any{"keyId": "k", "consoleTest": true}, false},
		{"test key with the mark false", map[string]any{"keyId": "k", "consoleTest": false}, false},
	} {
		if got := evalAgent(t, NoConsoleTest, c.key, map[string]any{}, "", ""); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// The audit mark is read only from a valid key, never from a header.
func TestConsoleTestAttr(t *testing.T) {
	for _, c := range []struct {
		name string
		key  map[string]any
		want string
	}{
		{"valid test key", map[string]any{"keyId": "k", "until": "2026-12-02T00:00:00Z", "consoleTest": true}, "1"},
		{"expired test key", map[string]any{"keyId": "k", "until": "2026-11-30T00:00:00Z", "consoleTest": true}, ""},
		{"personal key", map[string]any{"keyId": "k", "until": "2026-12-02T00:00:00Z"}, ""},
	} {
		if got := evalAgent(t, ConsoleTestAttr, c.key, map[string]any{}, "", ""); got != c.want {
			t.Errorf("%s: %v, want %q", c.name, got, c.want)
		}
	}
}
