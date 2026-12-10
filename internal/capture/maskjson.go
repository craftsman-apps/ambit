package capture

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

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
// the receiver cut it) is masked as text, with its \n, \t and \r written as the characters they stand for, so that they are a boundary.
func maskText(ctx context.Context, m Masker, s string) (string, int, error) {
	out, n, ok, err := maskJSON(ctx, m, s, 0)
	if err != nil {
		return "", 0, err
	}
	if ok {
		return out, n, nil
	}
	return m.Mask(ctx, unescapeLineBreaks(s))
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
	var ws jsonwalk.Strings
	ws.Walk(root, func(v any) { root = v }, false, true)
	// A string that holds a JSON document is opened and masked inside; the rest is masked as it is.
	done := make([]bool, len(ws.Texts))
	var rest []string
	var restAt []int
	for i, t := range ws.Texts {
		if depth < maxInnerJSON && looksLikeJSON(t) {
			if inner, n, innerOK, err := maskJSON(ctx, m, t, depth+1); err != nil {
				return "", 0, false, err
			} else if innerOK {
				if n > 0 {
					ws.Set[i](inner)
					found += n
				}
				done[i] = true
				continue
			}
		}
		rest, restAt = append(rest, t), append(restAt, i)
	}
	all := append(rest, ws.Keys...)
	masked, n, err := maskAll(ctx, m, all)
	if err != nil {
		return "", 0, false, err
	}
	found += n
	for j, i := range restAt {
		ws.Set[i](masked[j])
	}
	for j, rename := range ws.Renames {
		if !rename(masked[len(rest)+j]) {
			return "", 0, false, errKeysCollide // two keys mask to the same text: store nothing
		}
	}
	for j, t := range all {
		if masked[j] != t {
			found = max(found, 1) // a masker that changed a text and counted nothing
		}
	}
	if found == 0 {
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

// unescapeLineBreaks writes the JSON escapes \n, \t and \r as the characters, so that they are a boundary for the patterns. A
// backslash that is itself escaped (\\n) is left as it is.
func unescapeLineBreaks(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			default:
				b.WriteByte('\\')
				b.WriteByte(s[i+1])
			}
			i++
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
