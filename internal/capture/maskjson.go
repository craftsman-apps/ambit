package capture

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/craftsman-apps/ambit/internal/jsonwalk"
)

// BatchMasker masks many texts at once (Presidio takes a few calls for all of them). Both and the guard's maskers have it.
type BatchMasker interface {
	MaskAll(ctx context.Context, texts []string) (masked []string, found int, err error)
}

// maxInnerJSON is how many times a string that is itself a JSON document is opened (a tool result often holds one).
const maxInnerJSON = 3

// maskText masks one text of a call. The gateway writes the text as JSON (toJson), where a line break is the two characters \n and a
// quote is \": a pattern that starts at a word boundary does not see a value at the start of a line. So the text is decoded, every
// string and key is masked as the reader sees it, and the result is written as JSON again. A text that is not JSON (the gateway or
// the receiver cut it) is masked as text, with its escapes (\n, \t, \", \uXXXX) written as the characters they stand for, so that a line break is a boundary and an escaped letter is a letter.
func maskText(ctx context.Context, m Masker, s string) (string, int, error) {
	out, n, ok, err := maskJSON(ctx, m, s, 0)
	if err != nil {
		return "", 0, err
	}
	if ok {
		return out, n, nil
	}
	u, err := unescapeAll(s)
	if err != nil {
		return "", 0, err
	}
	return m.Mask(ctx, u)
}

// maskJSON masks the strings and keys of the JSON text s. ok is false when s is not one complete JSON value.
func maskJSON(ctx context.Context, m Masker, s string, depth int) (out string, found int, ok bool, err error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber() // a number keeps the digits it was written with, and a masker sees them
	var root any
	if dec.Decode(&root) != nil {
		return "", 0, false, nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", 0, false, nil
	}
	found = maskNamedFields(root)
	var ws jsonwalk.Strings
	ws.Walk(root, func(v any) { root = v }, false, true)
	// A string that holds a JSON document is opened and masked inside; the rest is masked as it is. A rest text that holds a JSON
	// document that could not be opened (too deep, or not valid), or a JSON escape (\n, \t, \r, \", \uXXXX) that the decoder left because
	// the text was written out twice, is masked with its escapes written out, so that a line break is a boundary for the patterns.
	// If the masker finds nothing in the written-out text, the text stays as it was.
	done := make([]bool, len(ws.Texts))
	var rest, written []string
	var restAt []int
	for i, t := range ws.Texts {
		if depth < maxInnerJSON && looksLikeJSON(t) {
			if inner, n, innerOK, err := maskJSON(ctx, m, t, depth+1); err != nil {
				return "", 0, false, err
			} else if innerOK {
				if n > 0 || inner != t { // inner != t: a duplicate key was dropped, the earlier value was never looked at
					ws.Set[i](inner)
					found += max(n, 1)
				}
				done[i] = true
				continue
			}
		}
		w, err := writeOut(t)
		if err != nil {
			return "", 0, false, err
		}
		rest, written, restAt = append(rest, t), append(written, w), append(restAt, i)
	}
	keys := make([]string, len(ws.Keys))
	for j, k := range ws.Keys {
		w, err := writeOut(k)
		if err != nil {
			return "", 0, false, err
		}
		keys[j] = w
	}
	all := append(append([]string{}, written...), keys...)
	masked, n, err := maskAll(ctx, m, all)
	if err != nil {
		return "", 0, false, err
	}
	found += n
	for j, i := range restAt {
		if masked[j] == written[j] && written[j] != rest[j] {
			continue // nothing found in the written-out text: the text stays as it was
		}
		ws.Set[i](masked[j])
	}
	for j, rename := range ws.Renames {
		k := masked[len(rest)+j]
		if k == keys[j] && keys[j] != ws.Keys[j] {
			k = ws.Keys[j]
		}
		if !rename(k) {
			return "", 0, false, errKeysCollide // two keys mask to the same text: store nothing
		}
	}
	for j, t := range all {
		if masked[j] != t {
			found = max(found, 1) // a masker that changed a text and counted nothing
		}
	}
	if found == 0 && !hasDuplicateKeys(s) {
		return s, 0, true, nil // nothing was found: the text stays as the gateway wrote it (a map writes its keys in another order)
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // <EMAIL> stays <EMAIL>
	if err := enc.Encode(root); err != nil {
		return "", 0, false, err
	}
	return strings.TrimSuffix(b.String(), "\n"), found, true, nil
}

var errKeysCollide = errors.New("two keys mask to the same text")

// writeOut is the text a masker sees for a decoded string or key: a JSON document that is not opened, and a text that holds a JSON escape,
// have their escapes written out (see unescapeAll). Any other text is returned as it is.
func writeOut(s string) (string, error) {
	if looksLikeJSON(s) || hasEscape(s) {
		return unescapeAll(s)
	}
	return s, nil
}

// jsonEscape is a JSON escape: \n \t \r \" \/ \b \f, or \u and four hexadecimal digits. A text that holds one after the decoder has run is
// written out twice (a log line that a tool returns as a JSON string): a pattern that starts at a word boundary misses a value that follows
// one of these (\n, \u000a) and a quoted value (\"password\": \"x\").
var jsonEscape = regexp.MustCompile(`\\(?:[ntr"/bf]|u[0-9a-fA-F]{4})`)

// hasEscape says whether s holds a JSON escape.
func hasEscape(s string) bool { return jsonEscape.MatchString(s) }

// maxUnescapeRounds is how many times unescapeAll writes out the escapes of a text. Each level of a document inside a string doubles its
// backslashes, so a text that needs more than this many rounds is not a document anyone wrote by hand.
const maxUnescapeRounds = 32

var errTooManyEscapes = errors.New("a text with too many levels of escapes")

// unescapeAll writes the escapes out (unescapeText) until the text does not change: a document that sits deeper than maxInnerJSON, or a
// text that was written out twice, has its line breaks as \\n or \\\\n, and one round leaves a \n behind. A text that still changes
// after maxUnescapeRounds rounds is an error: nothing is stored of it (the same as a text that cannot be masked).
func unescapeAll(s string) (string, error) {
	for i := 0; ; i++ {
		u := unescapeText(s)
		if u == s {
			return s, nil
		}
		if i == maxUnescapeRounds {
			return "", errTooManyEscapes
		}
		s = u
	}
}

func looksLikeJSON(s string) bool {
	t := strings.TrimLeft(s, " \t\r\n")
	return t != "" && (t[0] == '{' || t[0] == '[')
}

func maskAll(ctx context.Context, m Masker, texts []string) ([]string, int, error) {
	if len(texts) == 0 {
		return nil, 0, nil
	}
	if b, ok := m.(BatchMasker); ok {
		return b.MaskAll(ctx, texts)
	}
	out, total := make([]string, len(texts)), 0
	for i, t := range texts {
		r, n, err := m.Mask(ctx, t)
		if err != nil {
			return nil, 0, err
		}
		out[i], total = r, total+n
	}
	return out, total, nil
}

// secretFields are object keys whose string value is a secret whatever it looks like, also with a prefix (db_password, github_token).
var secretFields = regexp.MustCompile(`(?i)(?:^|[_.\-])(?:password|passwd|pwd|passphrase|secret|client_?secret|api_?key|x-api-key|secret_?key|secret_?access_?key|aws_?secret_?access_?key|access_?key|access_?token|auth_?token|refresh_?token|id_?token|token|private_?key|authorization)$`)

// maskNamedFields replaces the string value of a field with such a name (for example "password") and says how many it replaced. The
// patterns of Secrets see a value without its field name when the text is decoded, so the name is looked at here.
func maskNamedFields(v any) int {
	n := 0
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			n += maskNamedFields(e)
		}
	case map[string]any:
		for k, e := range x {
			if str, ok := e.(string); ok && str != "" && secretFields.MatchString(k) {
				x[k], n = "<SECRET>", n+1
				continue
			}
			n += maskNamedFields(e)
		}
	}
	return n
}

// hasDuplicateKeys says whether an object in the JSON text has the same key twice. A decoder keeps the last value only, so the text
// is not returned as it is then: the earlier value was never looked at.
func hasDuplicateKeys(s string) bool {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var stack []map[string]bool // one set of keys per open object; nil for an array
	var wantKey []bool
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{':
				stack, wantKey = append(stack, map[string]bool{}), append(wantKey, true)
			case '[':
				stack, wantKey = append(stack, nil), append(wantKey, false)
			default:
				stack, wantKey = stack[:len(stack)-1], wantKey[:len(wantKey)-1]
				if len(wantKey) > 0 && stack[len(stack)-1] != nil {
					wantKey[len(wantKey)-1] = true // the value of that key is complete
				}
			}
			continue
		}
		if len(stack) == 0 {
			continue
		}
		top := len(stack) - 1
		if stack[top] != nil && wantKey[top] { // a key
			k, _ := tok.(string)
			if stack[top][k] {
				return true
			}
			stack[top][k], wantKey[top] = true, false
			continue
		}
		if stack[top] != nil {
			wantKey[top] = true // a scalar value
		}
	}
}

// unescapeText writes the JSON escapes (\n \t \r \" \\ \/ \b \f \uXXXX) as the characters they stand for. It is for a text that cannot be
// decoded as JSON (the gateway or the receiver cut it): there a line break must be a boundary for the patterns, and an escaped letter
// must be a letter. An escape that is not valid is left as it is.
func unescapeText(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 >= len(s) {
			b.WriteByte(c)
			continue
		}
		switch e := s[i+1]; e {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case '"', '\\', '/':
			b.WriteByte(e)
		case 'u':
			if r, n := hex4(s[i+2:]); n > 0 {
				end := i + 5 // the last of the 4 digits
				if utf16.IsSurrogate(r) {
					d := utf8.RuneError
					if len(s) >= i+12 && s[i+6] == '\\' && s[i+7] == 'u' {
						if r2, n2 := hex4(s[i+8:]); n2 > 0 {
							d = utf16.DecodeRune(r, r2)
							if d != utf8.RuneError {
								end = i + 11
							}
						}
					}
					r = d
				}
				b.WriteRune(r)
				i = end
				continue
			}
			b.WriteString(`\u`)
		default:
			b.WriteByte('\\')
			b.WriteByte(e)
		}
		i++
	}
	return b.String()
}

// hex4 reads 4 hexadecimal digits at the start of s.
func hex4(s string) (rune, int) {
	if len(s) < 4 {
		return 0, 0
	}
	var r rune
	for _, c := range []byte(s[:4]) {
		switch {
		case c >= '0' && c <= '9':
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, 0
		}
	}
	return r, 4
}
