package capture_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/craftsman-apps/ambit/internal/capture"
	"github.com/craftsman-apps/ambit/internal/guard"
)

// The real maskers of ambit-capture: Secrets, then the guard's built-in masker.
var realMasker = capture.Both{Personal: guard.Builtin{}}

// Review M1: the gateway writes a text as JSON, where a line break is \n. A value at the start of a line was not found by any pattern that
// starts at a word boundary. Each pattern, after \n and after \t, in a prompt and in a tool result.
func TestMaskingFindsAValueAtTheStartOfALine(t *testing.T) {
	values := map[string]string{
		"AWS key id":        "AKIAIOSFODNN7EXAMPLE",
		"AWS secret":        "aws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		"OpenAI style key":  "sk-abcdefghijklmnopqrstuvwxyz0123456789",
		"GitHub token":      "ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"Slack token":       "xoxb-123456789012-abcdefghijkl",
		"Google API key":    "AIzaSyA-1234567890abcdefghijklmnopqrstuv",
		"Ambit key":         "ambit_abcdefghijklmnopqrstuvwxyz012345",
		"JWT":               "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijk",
		"Bearer token":      "Bearer abcdefghijklmnopqrstuvwxyz0123456789",
		"card number":       "4111 1111 1111 1111",
		"social security":   "123-45-6789",
		"email":             "john.doe@example.com",
		"Azure storage key": "AccountKey=abcdefghijklmnopqrstuvwxyz0123456789ABCD",
	}
	secretText := map[string]string{ // what must not survive
		"AWS key id": "AKIAIOSFODNN7EXAMPLE", "AWS secret": "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "OpenAI style key": "abcdefghijklmnopqrstuvwxyz0123456789",
		"GitHub token": "abcdefghijklmnopqrstuvwxyz0123456789", "Slack token": "123456789012-abcdefghijkl", "Google API key": "1234567890abcdefghijklmnopqrstuv",
		"Ambit key": "abcdefghijklmnopqrstuvwxyz012345", "JWT": "abcdefghijk", "Bearer token": "abcdefghijklmnopqrstuvwxyz0123456789",
		"card number": "1111 1111 1111", "social security": "45-6789", "email": "john.doe", "Azure storage key": "abcdefghijklmnopqrstuvwxyz0123456789ABCD",
	}
	for name, v := range values {
		for _, lead := range []string{`\n`, `\t`, `\r\n`} {
			for shape, text := range map[string]string{
				"prompt message": `{"role":"user","content":"please read this:` + lead + v + `\nthanks"}`,
				"tool result":    `[{"type":"text","text":"file contents:` + lead + v + `"}]`,
			} {
				got, n, err := capture.MaskText(context.Background(), realMasker, text)
				if err != nil {
					t.Fatalf("%s %s: %v", name, shape, err)
				}
				if n == 0 || strings.Contains(got, secretText[name]) {
					t.Errorf("%s after %q in a %s was not masked: %s", name, lead, shape, got)
				}
				if !json.Valid([]byte(got)) {
					t.Errorf("%s after %q in a %s: the stored text is not JSON: %s", name, lead, shape, got)
				}
			}
		}
	}
}

// A credentials file and an .env file, as a person pastes them.
func TestMaskingMasksACredentialsFileAndAnEnvFile(t *testing.T) {
	creds := "[default]\naws_access_key_id = AKIAIOSFODNN7EXAMPLE\naws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY\n"
	env := "DATABASE_URL=postgres://db\nAMBIT_KEY=ambit_abcdefghijklmnopqrstuvwxyz012345\nGITHUB_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz0123456789\nSLACK=xoxb-123456789012-abcdefghijkl\n"
	for name, file := range map[string]string{"credentials": creds, "env": env} {
		for shape, wrap := range map[string]func(string) string{
			"prompt": func(f string) string {
				b, _ := json.Marshal(map[string]string{"role": "user", "content": f})
				return string(b)
			},
			"tool result": func(f string) string {
				b, _ := json.Marshal([]map[string]string{{"type": "text", "text": f}})
				return string(b)
			},
			"inner JSON": func(f string) string {
				in, _ := json.Marshal(map[string]string{"file": f})
				b, _ := json.Marshal([]map[string]string{{"type": "text", "text": string(in)}})
				return string(b)
			},
		} {
			got, _, err := capture.MaskText(context.Background(), realMasker, wrap(file))
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{"wJalrXUtnFEMI", "AKIAIOSFODNN7", "ambit_abcdef", "ghp_abcdef", "xoxb-1234"} {
				if strings.Contains(got, secret) {
					t.Errorf("%s as %s keeps %s: %s", name, shape, secret, got)
				}
			}
			if !json.Valid([]byte(got)) {
				t.Errorf("%s as %s: not JSON: %s", name, shape, got)
			}
		}
	}
}

// An email right after a line break used to take the n of \n and break the JSON.
func TestMaskingAnEmailAfterALineBreakKeepsTheJSONValid(t *testing.T) {
	got, n, err := capture.MaskText(context.Background(), realMasker, `{"role":"user","content":"x\njohn.doe@example.com wrote"}`)
	if err != nil || n != 1 || !json.Valid([]byte(got)) || strings.Contains(got, "john.doe") {
		t.Fatalf("got %q, %d, %v", got, n, err)
	}
	var m map[string]string
	_ = json.Unmarshal([]byte(got), &m)
	if m["content"] != "x\n<EMAIL> wrote" {
		t.Errorf("content = %q", m["content"])
	}
}

// A text that is cut is not JSON: it is masked as text, and \n, \t and \r are boundaries there too.
func TestMaskingACutTextTreatsEscapedLineBreaksAsBoundaries(t *testing.T) {
	got, n, err := capture.MaskText(context.Background(), realMasker, `[{"role":"user","content":"keys:\nAKIAIOSFODNN7EXAMPLE\n\tghp_abcdefghijklmnopqrstuvwxyz0123456789\nand more te`)
	if err != nil || n < 2 || strings.Contains(got, "AKIAIOSFODNN7") || strings.Contains(got, "ghp_abcdef") {
		t.Fatalf("got %q, %d, %v", got, n, err)
	}
}

// Keys are masked too, and a number that is a card number is found from its digits.
func TestMaskingKeysNumbersAndAnEscapedBackslash(t *testing.T) {
	got, _, err := capture.MaskText(context.Background(), realMasker, `{"john.doe@example.com":1,"card":4111111111111111,"path":"C:\\new\\table"}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "john.doe") || strings.Contains(got, "4111111111111111") {
		t.Errorf("not masked: %s", got)
	}
	if !strings.Contains(got, `C:\\new\\table`) {
		t.Errorf("an escaped backslash was changed: %s", got)
	}
}

// Nothing to mask: the text is stored as the gateway wrote it (same key order).
func TestMaskingLeavesAnUnchangedTextAlone(t *testing.T) {
	in := `{"role":"user","content":"hello \"there\"\nbye"}`
	if got, n, err := capture.MaskText(context.Background(), realMasker, in); err != nil || n != 0 || got != in {
		t.Fatalf("got %q, %d, %v", got, n, err)
	}
}

// A masker that fails stores nothing, also inside an inner document; two keys that mask to the same text store nothing.
func TestMaskingFailsClosed(t *testing.T) {
	boom := failing{}
	for _, in := range []string{`{"a":"x"}`, `[{"text":"{\"a\":\"x\"}"}]`, `not json`} {
		if _, _, err := capture.MaskText(context.Background(), boom, in); err == nil {
			t.Errorf("%s: no error", in)
		}
	}
	if _, _, err := capture.MaskText(context.Background(), realMasker, `{"a@example.com":1,"b@example.com":2}`); err == nil {
		t.Error("two keys that mask to the same text were stored")
	}
}

type failing struct{}

func (failing) Mask(context.Context, string) (string, int, error) {
	return "", 0, context.DeadlineExceeded
}
