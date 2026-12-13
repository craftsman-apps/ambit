package capture_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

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

// Review L7: a prefixed key name, a Basic header, a password in a URL and a named password.
func TestMaskingMoreSecretForms(t *testing.T) {
	for in, gone := range map[string]string{
		"export MY_AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY": "wJalrXUtnFEMI",
		"Authorization: Basic dXNlcjpwYXNzd29yZDEyMzQ1Ng==":                        "dXNlcjpwYXNz",
		"postgres://admin:s3cr3tpassw0rd@db.internal:5432/app":                     "s3cr3tpassw0rd",
		"password = hunter2hunter2":                                                "hunter2hunter2",
		"api_key: abcd1234efgh5678":                                                "abcd1234efgh5678",
		"DB_PASSWORD=hunter2hunter2":                                               "hunter2hunter2", // review N3: a prefixed name
		"OPENAI_API_KEY: abcd1234efgh5678":                                         "abcd1234efgh5678",
		"SMTP_PASSWORD: hunter2hunter2":                                            "hunter2hunter2",
	} {
		for _, lead := range []string{"", "x\n"} {
			b, _ := json.Marshal(map[string]string{"content": lead + in})
			got, n, err := capture.MaskText(context.Background(), realMasker, string(b))
			if err != nil || n == 0 || strings.Contains(got, gone) {
				t.Errorf("%q%q: not masked: %s (%d, %v)", lead, in, got, n, err)
			}
		}
	}
	for _, ok := range []string{"the password is stored in a vault", "a basic idea of the plan", "http://example.com/path@x"} {
		if got, n, _ := capture.MaskText(context.Background(), realMasker, `{"content":"`+ok+`"}`); n != 0 {
			t.Errorf("%q was changed: %s", ok, got)
		}
	}
}

// The structured form of a credential: the field name says what the value is (the patterns see a value without its name).
func TestMaskingMasksNamedFields(t *testing.T) {
	for _, in := range []string{
		`{"aws_secret_access_key":"wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}`,
		`[{"type":"text","text":"{\"password\":\"hunter2\",\"user\":\"bob\"}"}]`,
		`{"config":{"nested":[{"api_key":"abcd"}]}}`,
		`{"Authorization":"Basic dXNlcjpwYXNzd29yZDEyMzQ1Ng=="}`,
		`{"db_password":"hunter2"}`, // review N3: a prefixed name
		`{"github_token":"abcd"}`,
		`{"smtp.password":"hunter2"}`,
	} {
		got, n, err := capture.MaskText(context.Background(), realMasker, in)
		if err != nil || n == 0 || strings.Contains(got, "wJalr") || strings.Contains(got, "hunter2") || strings.Contains(got, "abcd") || strings.Contains(got, "dXNlcjpw") {
			t.Errorf("%s: %s (%d, %v)", in, got, n, err)
		}
		if !json.Valid([]byte(got)) {
			t.Errorf("%s: not JSON: %s", in, got)
		}
	}
}

// Go keeps the last of two equal keys; the first value must not stay in the stored text.
func TestMaskingDuplicateKeys(t *testing.T) {
	got, _, err := capture.MaskText(context.Background(), realMasker, `{"note":"AKIAIOSFODNN7EXAMPLE","note":"fine"}`)
	if err != nil || strings.Contains(got, "AKIAIOSFODNN7") {
		t.Fatalf("%s %v", got, err)
	}
	// Review N1: the same in a JSON document inside a string. The inner level found nothing else, and the earlier value stayed.
	inner, _ := json.Marshal(map[string]string{"content": `{"a":"AKIAIOSFODNN7EXAMPLE","a":"x"}`})
	if got, _, err := capture.MaskText(context.Background(), realMasker, string(inner)); err != nil || strings.Contains(got, "AKIAIOSFODNN7") || !json.Valid([]byte(got)) {
		t.Errorf("inner document: %s %v", got, err)
	}
	same := `{"a":{"b":1},"c":[{"b":2},{"b":3}],"d":"x"}` // the same key in different objects is not a duplicate
	if got, n, _ := capture.MaskText(context.Background(), realMasker, same); n != 0 || got != same {
		t.Errorf("%s %d", got, n)
	}
}

// A cut text, a text with data after it and a document that is too deep are masked as text, with their escapes written out: an escaped
// letter is a letter.
func TestMaskingEscapedLettersInTextThatIsNotJSON(t *testing.T) {
	for name, in := range map[string]string{
		"cut":           `[{"role":"user","content":"key AKIAIOSFODNN7EXAMPLE and more`,
		"trailing data": `{"content":"AKIAIOSFODNN7EXAMPLE"} {"x":1}`,
		"too deep":      `{"a":"{\"a\":\"{\\\"a\\\":\\\"{\\\\\\\"a\\\\\\\":\\\\\\\"[\\\\\\\\\\\\\\\"AKIAIOSFODNN7EXAMPLE\\\\\\\\\\\\\\\"]\\\\\\\"}\\\"}\"}"}`,
		"surrogates":    `{"a":"x"} ["😀 AKIAIOSFODNN7EXAMPLE"`,
	} {
		got, n, err := capture.MaskText(context.Background(), realMasker, in)
		if err != nil || n == 0 || strings.Contains(got, "KIAIOSFODNN7") {
			t.Errorf("%s: %s (%d, %v)", name, got, n, err)
		}
	}
}

// #795: a string that the decoder left with the two characters \n (the text was written out twice, as a log line with a quoted value is
// when a tool returns it) hides a value that starts a line from every pattern that starts at a word boundary.
func TestMaskingFindsAValueAfterAnEscapedLineBreakThatTheDecoderLeft(t *testing.T) {
	for name, c := range map[string]struct{ in, gone string }{
		"quoted value after a line break": {
			in:   `[{"type":"text","text":"2026-12-14 INFO started\\nsk-abcdefghijklmnopqrstuvwxyz0123456789 \"used\"\\nlevel=info"}]`,
			gone: "abcdefghijklmnopqrstuvwxyz0123456789"},
		"key after a quoted line": {
			in:   `{"log":"msg=\"deploy\"\\nAKIAIOSFODNN7EXAMPLE"}`,
			gone: "AKIAIOSFODNN7EXAMPLE"},
		"card number after a tab": {
			in:   `{"output":"id\\t4111 1111 1111 1111\\tok"}`,
			gone: "4111 1111 1111 1111"},
		"after a carriage return": {
			in:   `{"output":"a\\r\\nghp_abcdefghijklmnopqrstuvwxyz0123456789"}`,
			gone: "abcdefghijklmnopqrstuvwxyz0123456789"},
		"in a key": {
			in:   `{"x\\nAKIAIOSFODNN7EXAMPLE":1}`,
			gone: "AKIAIOSFODNN7EXAMPLE"},
		"written out three times": {
			in:   `{"output":"a\\\\nsk-abcdefghijklmnopqrstuvwxyz0123456789"}`,
			gone: "abcdefghijklmnopqrstuvwxyz0123456789"},
	} {
		got, n, err := capture.MaskText(context.Background(), realMasker, c.in)
		if err != nil || n == 0 || strings.Contains(got, c.gone) || !json.Valid([]byte(got)) {
			t.Errorf("%s: %s (%d, %v)", name, got, n, err)
		}
	}
}

// nest writes doc as a string inside an object, levels times: each level doubles the backslashes.
func nest(doc string, levels int) string {
	for i := 0; i < levels; i++ {
		b, _ := json.Marshal(map[string]string{"d": doc})
		doc = string(b)
	}
	return doc
}

// A document nested deeper than the limit of inner documents is masked with its escapes written out, at any depth.
func TestMaskingADocumentNestedDeeperThanTheLimit(t *testing.T) {
	leaf, _ := json.Marshal(map[string]string{"k": "line\nAKIAIOSFODNN7EXAMPLE\nthe end"})
	for levels := 1; levels <= 12; levels++ {
		in := nest(string(leaf), levels)
		got, n, err := capture.MaskText(context.Background(), realMasker, in)
		if err != nil || n == 0 || strings.Contains(got, "AKIAIOSFODNN7") || !json.Valid([]byte(got)) {
			t.Errorf("%d levels: %.200s (%d, %v)", levels, got, n, err)
		}
	}
}

// Texts that have nothing to find are not changed, with or without escapes; a text with a Windows path is not damaged by another finding.
func TestMaskingPlainTextsStayUnchanged(t *testing.T) {
	for _, in := range []string{
		`{"role":"user","content":"a plain line, no escapes at all"}`,
		`{"role":"user","content":"a line\\nwith an escaped break and nothing to find"}`,
		`[{"type":"text","text":"C:\\new\\table.txt"}]`,
		`{"a":"{\"b\":\"x\\\\ny\"}"}`,
	} {
		if got, n, err := capture.MaskText(context.Background(), realMasker, in); err != nil || n != 0 || got != in {
			t.Errorf("%s: got %q, %d, %v", in, got, n, err)
		}
	}
	got, _, err := capture.MaskText(context.Background(), realMasker, `{"john.doe@example.com":1,"path":"C:\\new\\table"}`)
	if err != nil || !strings.Contains(got, `C:\\new\\table`) {
		t.Errorf("a path next to a finding was changed: %s (%v)", got, err)
	}
}

// A very long text with escapes is masked in a short time, one made to keep changing is refused, and nothing is stored of it.
func TestMaskingVeryLongEscapedTexts(t *testing.T) {
	long := strings.Repeat("a log line with a \\\"quoted\\\" value\\n", 10000) + "AKIAIOSFODNN7EXAMPLE" // about 360 KiB
	for name, in := range map[string]string{
		"in a string":     `{"output":"` + long + `"}`,
		"as a cut text":   `[{"role":"user","content":"` + long,
		"backslashes":     `{"output":"` + strings.Repeat(`\\`, 500000) + `\\nAKIAIOSFODNN7EXAMPLE"}`,
		"in a doc string": nest(`{"k":"`+long+`"}`, 5),
	} {
		start := time.Now()
		got, n, err := capture.MaskText(context.Background(), realMasker, in)
		if err != nil || n == 0 || strings.Contains(got, "AKIAIOSFODNN7") {
			t.Errorf("%s: %d, %v", name, n, err)
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%s: took %s", name, d)
		}
	}
	// \u005c is a backslash that makes the next escape: one escape is written out in each round.
	endless := `\u005c` + strings.Repeat(`u005c`, 100) + ` AKIAIOSFODNN7EXAMPLE`
	if _, _, err := capture.MaskText(context.Background(), realMasker, `[{"a":"`+endless); err == nil {
		t.Error("a text that needs more than 32 rounds of unescaping was stored")
	}
}

// A text that was written out twice holds \uXXXX and \" as well as \n: a value after them is found too.
func TestMaskingFindsAValueAfterOtherEscapesThatTheDecoderLeft(t *testing.T) {
	for name, c := range map[string]struct{ in, gone string }{
		"card after \\u000a":           {`{"o":"log\\u000a4111111111111111"}`, "4111111111111111"},
		"card after \\u0009":           {`{"o":"log\\u00094111111111111111"}`, "4111111111111111"},
		"cloud key after \\u000a":      {`{"o":"x\\u000aAKIAIOSFODNN7EXAMPLE"}`, "AKIAIOSFODNN7EXAMPLE"},
		"national id (US)":             {`{"o":"id\\u000a123-45-6789"}`, "123-45-6789"},
		"national id (KR)":             {`{"o":"id\\u000a900101-1234567"}`, "1234567"},
		"bearer token":                 {`{"o":"x\\u000aBearer abcdefghijklmnopqrstuvwxyz"}`, "abcdefghijklmnopqrstuvwxyz"},
		"email after a no-break space": {`{"o":"mail\\u00a0john@example.com"}`, "john@example.com"},
		"password in a quoted log":     {`{"o":"log: {\\\"password\\\": \\\"hunter2hunter2\\\"} done"}`, "hunter2hunter2"},
		"api key in a quoted log":      {`{"o":"cfg api_key=\\\"abcd1234efgh5678\\\""}`, "abcd1234efgh5678"},
		"card in a key":                {`{"x\\u000a4111111111111111":1}`, "4111111111111111"},
		"escaped slash":                {`{"o":"x\\/AKIAIOSFODNN7EXAMPLE"}`, "AKIAIOSFODNN7EXAMPLE"},
	} {
		got, n, err := capture.MaskText(context.Background(), realMasker, c.in)
		if err != nil || n == 0 || strings.Contains(got, c.gone) || !json.Valid([]byte(got)) {
			t.Errorf("%s: %s (%d, %v)", name, got, n, err)
		}
	}
	// No escape, or nothing to find: the text stays as it was.
	for _, in := range []string{`{"o":"a plain log line"}`, `{"o":"quoted \\\"word\\\" and \\u00e9 only"}`, `{"o":"C:\\new\\table"}`} {
		if got, n, err := capture.MaskText(context.Background(), realMasker, in); err != nil || n != 0 || got != in {
			t.Errorf("%s: got %q, %d, %v", in, got, n, err)
		}
	}
}
