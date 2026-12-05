package connect

import "testing"

// A model ID is one argument in every shell (#547). The cases are shared with the console: web/scripts/tool-setup.test.mjs.
func TestQuoteArg(t *testing.T) {
	cases := []struct {
		name string
		sh   Shell
		id   string
		want string
	}{
		{"plain id", Zsh, "google/gemma-4-31b-it:free", "google/gemma-4-31b-it:free"},
		{"equal sign inside", Zsh, "a=b", "a=b"},
		{"leading equal sign: zsh expands =name", Zsh, "=x", `'=x'`},
		{"leading equal sign in bash", Bash, "=x", `'=x'`},
		{"space", Bash, "a b", `'a b'`},
		{"apostrophe in bash", Bash, "it's", `'it'\''s'`},
		{"apostrophe in zsh", Zsh, "it's", `'it'\''s'`},
		{"apostrophe in PowerShell", PowerShell, "it's", `'it''s'`},
		{"curly apostrophe in PowerShell", PowerShell, "it’s", `'it’’s'`},
		{"space in PowerShell", PowerShell, "a b", `'a b'`},
		{"backslash in bash", Bash, `a\b`, `'a\b'`},
		{"backslash in fish", Fish, `a\b`, `'a\\b'`},
		{"apostrophe in fish", Fish, "it's", `'it\'s'`},
		{"backslash then apostrophe in fish", Fish, `a\'b`, `'a\\\'b'`},
		{"dollar in fish", Fish, "$HOME", `'$HOME'`},
		{"empty", Bash, "", `''`},
		{"a Cloudflare id starts with @: PowerShell splats @name", PowerShell, "@cf/meta/llama-3", `'@cf/meta/llama-3'`},
		{"an @ inside is plain", Zsh, "meta@v2", "meta@v2"},
		{"== in zsh with MAGIC_EQUAL_SUBST", Zsh, "a==ls", `'a==ls'`},
		{"no shell known", NoShell, "a b", `'a b'`},
	}
	for _, c := range cases {
		if got := QuoteArg(c.sh, c.id); got != c.want {
			t.Errorf("%s: QuoteArg(%s, %q) = %s, want %s", c.name, c.sh, c.id, got, c.want)
		}
	}
}
