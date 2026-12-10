// Package jsonwalk finds the texts inside a decoded JSON value, so that a masker sees the text a reader sees and not the JSON
// spelling of it (in JSON a line break is the two characters \n, and a word character in front of a value hides it from every
// pattern that starts at a word boundary). The guard (results of tools) and ambit-capture (content of calls) use the same walk.
package jsonwalk

import (
	"encoding/json"
	"strconv"
)

// Strings collects the strings, the numbers (as text) and, when asked, the object keys of a decoded value, each with the function that
// puts a masked text back. Decode with json.Number (Decoder.UseNumber) when a number may hold more than 15 digits.
type Strings struct {
	Texts   []string
	Set     []func(string)      // Set[i] puts the masked Texts[i] back
	Keys    []string            // object keys, when Walk was called with withKeys
	Renames []func(string) bool // Renames[i] renames Keys[i]; false: the masked key is taken by another key
}

// Walk visits v. put replaces v in its parent. item: v holds MCP content items, whose "type" and "mimeType" are structure and are
// skipped. withKeys: the object keys are collected too. A masked number becomes its placeholder text; an unchanged one stays.
func (w *Strings) Walk(v any, put func(any), item, withKeys bool) {
	number := func(text string) {
		w.Texts, w.Set = append(w.Texts, text), append(w.Set, func(s string) {
			if s != text {
				put(s)
			}
		})
	}
	switch x := v.(type) {
	case string:
		w.Texts, w.Set = append(w.Texts, x), append(w.Set, func(s string) { put(s) })
	case float64: // exact for integers up to 2^53, which holds 16-digit card numbers
		number(strconv.FormatFloat(x, 'f', -1, 64))
	case json.Number: // the digits the server wrote (issue 360)
		number(NumberText(string(x)))
	case []any:
		for i := range x {
			w.Walk(x[i], func(s any) { x[i] = s }, item, withKeys)
		}
	case map[string]any:
		for k, e := range x {
			if item && (k == "type" || k == "mimeType") { // structure of a content item
				continue
			}
			w.Walk(e, func(s any) { x[k] = s }, item, withKeys)
			if withKeys {
				w.Keys, w.Renames = append(w.Keys, k), append(w.Renames, func(m string) bool {
					if m == k {
						return true
					}
					if _, taken := x[m]; taken {
						return false
					}
					x[m] = x[k]
					delete(x, k)
					return true
				})
			}
		}
	}
}
