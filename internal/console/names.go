package console

// Display names and the object names the console derives from them (issue #474).
//
// A person types a name with any characters ("z-ai/glm-5.3", "Zürich team", "日本語"). The console keeps it as the
// display name and makes a valid Kubernetes name (a DNS label) from it: "z-ai-glm-5-3". When that name is taken, a
// short suffix is added. web/src/lib/forms.ts has the same slug function so the form can show the name before it is
// saved; testdata/names.json holds the cases both implementations must agree on. Both read the Unicode tables of their
// own runtime (Go's golang.org/x/text, the browser's String.normalize). A character added in a newer Unicode version
// than one of them knows can give a different name; the server's name is the one that counts. The fixture has
// characters from Unicode 16 (U+1CCD6 and others), so an older toolchain fails the tests and the update is made on purpose.

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// maxDisplayNameRunes is the longest display name, counted in characters.
const maxDisplayNameRunes = 100

// fieldError is an input mistake in one field of a form. Field is the form's field key; Msg says what is wrong and
// what to do, in plain words. The browser shows it next to the field.
type fieldError struct{ Field, Msg string }

func (e *fieldError) Error() string { return e.Msg }

// Is makes every field error an ErrBadInput, so the key and agent code that tests for it keeps working.
func (e *fieldError) Is(target error) bool { return target == ErrBadInput }

func badField(field, format string, args ...any) *fieldError {
	return &fieldError{Field: field, Msg: fmt.Sprintf(format, args...)}
}

// writeFieldErr answers a 400 whose reason belongs to one field.
func writeFieldErr(w http.ResponseWriter, err *fieldError) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Msg, "field": err.Field})
}

// writeInputErr answers an input mistake: with the field when the error names one. An ErrBadInput with no reason of
// its own gets a plain sentence, never "invalid key request".
func writeInputErr(w http.ResponseWriter, err error) {
	var fe *fieldError
	if errors.As(err, &fe) {
		writeFieldErr(w, fe)
		return
	}
	msg := strings.TrimPrefix(err.Error(), ErrBadInput.Error()+": ")
	if msg == ErrBadInput.Error() {
		msg = "A value in the form is not valid. Check the fields and try again."
	}
	writeErr(w, http.StatusBadRequest, sentence(msg))
}

// sentence starts a message with a capital letter and ends it with a full stop.
func sentence(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return msg
	}
	r, n := utf8.DecodeRuneInString(msg)
	msg = string(unicode.ToUpper(r)) + msg[n:]
	if !strings.HasSuffix(msg, ".") && !strings.HasSuffix(msg, "?") && !strings.HasSuffix(msg, "!") {
		msg += "."
	}
	return msg
}

// checkKeyRequest checks what the key forms send: a name (a label: any characters, 1 to 100), what the key is for,
// and the end date in days (30, 90 or 365, at most maxDays).
func checkKeyRequest(name string, scope Scope, days, maxDays int) (string, error) {
	name, err := checkDisplayName("name", "key name", name)
	if err != nil {
		return "", err
	}
	// A pasted key would be stored in the key's record and listed as its name: refuse it.
	if strings.Contains(strings.ToLower(name), "ambit_") {
		return "", badField("name", "The key name looks like a key (it has \"ambit_\" in it). Never type a key into the console. Give the key a name that tells what it is for.")
	}
	if scope != ScopeLLM && scope != ScopeMCP && scope != ScopeBoth {
		return "", badField("scope", "Choose what the key is for: LLM calls, MCP calls, or both.")
	}
	if !slices.Contains([]int{30, 90, 365}, days) {
		return "", badField("days", "Choose an end date: 30, 90 or 365 days from now.")
	}
	if days > maxDays {
		return "", badField("days", "The longest end date this install allows is %d days. Choose a shorter one.", maxDays)
	}
	return name, nil
}

// checkDisplayName trims a display name and checks it: 1 to 100 characters, valid text, no control characters. The
// returned error names the field.
func checkDisplayName(field, label, name string) (string, *fieldError) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", badField(field, "Give a %s.", label)
	case !utf8.ValidString(name):
		return "", badField(field, "The %s is not valid text. Type it again.", label)
	case utf8.RuneCountInString(name) > maxDisplayNameRunes:
		return "", badField(field, "The %s is too long: at most %d characters (you typed %d).", label, maxDisplayNameRunes, utf8.RuneCountInString(name))
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return "", badField(field, "The %s has a line break or another control character. Remove it.", label)
	}
	return name, nil
}

// slugName makes a Kubernetes name part from a display name: accents are dropped (é becomes e), letters are lower
// case, every run of other characters becomes one dash, and the result is cut to max characters. It is empty when
// the display name has no letter or digit that can be used (for example Chinese or Arabic only).
func slugName(display string, max int) string {
	var b strings.Builder
	dash := false
	for _, r := range norm.NFKD.String(display) {
		switch {
		case r >= 'A' && r <= 'Z':
			r += 'a' - 'A'
			fallthrough
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case unicode.Is(unicode.Mn, r):
			// an accent that NFKD split off its letter: dropped, the letter stays
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	s := b.String()
	if len(s) > max {
		s = s[:max]
	}
	return strings.Trim(s, "-")
}

// suffixLen is the length of the random part of a suffixed name ("-k3x9").
const suffixLen = 4

// nameCandidates returns the object names to try for a display name, in order: the plain name, then the name with
// each suffix. A display name with nothing usable in it ("日本語") starts from the fallback word and always takes the
// first suffix, so the name still tells apart two such objects. Every name is at most max characters.
func nameCandidates(display string, max int, fallback string, suffixes []string) []string {
	base := slugName(display, max)
	var out []string
	if base != "" {
		out = append(out, base)
	} else {
		base = fallback
	}
	for _, s := range suffixes {
		b := base
		if len(b) > max-len(s)-1 {
			b = strings.Trim(b[:max-len(s)-1], "-")
		}
		out = append(out, b+"-"+s)
	}
	return out
}

// randomSuffixes returns n suffixes of lower-case letters and digits.
func randomSuffixes(n int) []string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	out := make([]string, n)
	for i := range out {
		b := make([]byte, suffixLen)
		if _, err := rand.Read(b); err != nil {
			panic(err) // the system's random source failed; nothing safe can continue
		}
		for j := range b {
			b[j] = alphabet[int(b[j])%len(alphabet)]
		}
		out[i] = string(b)
	}
	return out
}

// pickName returns the first candidate name for which taken reports false. A lookup that fails stops the search.
func pickName(candidates []string, taken func(name string) (bool, error)) (string, error) {
	for _, c := range candidates {
		t, err := taken(c)
		if err != nil {
			return "", err
		}
		if !t {
			return c, nil
		}
	}
	return "", errNoFreeName
}

var errNoFreeName = errors.New("the console could not find a free name for this one; try a different name")
