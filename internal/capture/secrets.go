package capture

import (
	"context"
	"regexp"
)

// Masker replaces text that must not be stored. It has the shape of the guard's Masker (internal/guard imports this package through
// the controller, so ambit-capture passes the guard's masker in and this package cannot import it).
type Masker interface {
	Mask(ctx context.Context, text string) (masked string, found int, err error)
}

// Secrets masks credentials: cloud access keys, private key blocks, bearer tokens, API keys and Ambit's own keys. It is the second
// masker of ambit-capture (after the guard's masker, which finds personal data). It needs no service, so it cannot be down.
// The patterns know the common forms; a secret in another form is not found (the docs say masking is pattern-based).
type Secrets struct{}

var secretRules = []struct {
	re    *regexp.Regexp
	label string
}{
	// A private key block, also one that the cut left without its END line (the match then runs to the end of the text).
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z0-9 ]*-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY[A-Z0-9 ]*-----|\z)`), "<PRIVATE_KEY>"},
	// AWS access key IDs and their secret when it is named.
	{regexp.MustCompile(`\b(?:AKIA|ASIA|AGPA|AIDA|AROA|ANPA|ANVA|AIPA)[0-9A-Z]{16}\b`), "<CLOUD_ACCESS_KEY>"},
	// Also with a prefix (MY_AWS_SECRET_ACCESS_KEY=...).
	{regexp.MustCompile(`(?i)aws_?secret_?(?:access_?)?key\b[\\"'\s:=]{1,12}[A-Za-z0-9/+=]{40}`), "<CLOUD_ACCESS_KEY>"},
	// Google API key; Azure storage and Service Bus keys.
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{35}`), "<CLOUD_ACCESS_KEY>"},
	{regexp.MustCompile(`(?i)\b(?:AccountKey|SharedAccessKey)=[A-Za-z0-9+/=]{20,}`), "<CLOUD_ACCESS_KEY>"},
	// A JSON web token (three parts), and a bearer token of any form.
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`), "<TOKEN>"},
	// The texts are JSON: a line break between the word and the token is the two characters \n, not a white space.
	{regexp.MustCompile(`(?i)\bbearer(?:\s|\\[nrt])+[A-Za-z0-9._~+/\-]{16,}=*`), "<TOKEN>"},
	// A Basic authorization header, a password in a URL, and an assignment of a named password or key (also with a prefix: DB_PASSWORD=).
	{regexp.MustCompile(`(?i)\bbasic(?:\s|\\[nrt])+[A-Za-z0-9+/]{16,}={0,2}`), "<TOKEN>"},
	{regexp.MustCompile(`://[^\s/:@"'\\]+:[^\s/@"'\\]+@`), "://<CREDENTIALS>@"},
	{regexp.MustCompile(`(?i)(?:password|passwd|pwd|client_?secret|api_?key|secret_?key|access_?token|auth_?token)\b["']?[ \t]*[:=][ \t]*["']?[^\s"',;&\\]{8,}`), "<SECRET>"},
	// Ambit's keys, and the keys of common providers and code hosts.
	{regexp.MustCompile(`\bambit_[A-Za-z0-9_\-]{16,}`), "<AMBIT_KEY>"},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}|\bgithub_pat_[A-Za-z0-9_]{40,}`), "<API_KEY>"},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9\-]{10,}`), "<API_KEY>"},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{20,}`), "<API_KEY>"},
}

// Mask replaces each secret with its label and returns how many places it changed.
func (Secrets) Mask(_ context.Context, text string) (string, int, error) {
	n := 0
	for _, r := range secretRules {
		if !r.re.MatchString(text) {
			continue
		}
		text = r.re.ReplaceAllStringFunc(text, func(string) string { n++; return r.label })
	}
	return text, n, nil
}

// Both masks with Secrets first and then with the guard's masker (personal data). An error from either is returned and the caller
// stores nothing: the same rule as the guard's (fail closed).
type Both struct{ Personal Masker }

func (b Both) Mask(ctx context.Context, text string) (string, int, error) {
	if b.Personal == nil {
		return "", 0, errNoMasker
	}
	// Secrets first: a key must not reach a Presidio service (which may log what it is sent) before it is masked.
	text, m, err := Secrets{}.Mask(ctx, text)
	if err != nil {
		return "", 0, err
	}
	masked, n, err := b.Personal.Mask(ctx, text)
	return masked, n + m, err
}

// MaskAll masks each text with Secrets and then all of them with the personal masker in one call when it can take many (Presidio does).
func (b Both) MaskAll(ctx context.Context, texts []string) ([]string, int, error) {
	if b.Personal == nil {
		return nil, 0, errNoMasker
	}
	pre, total := make([]string, len(texts)), 0
	for i, t := range texts {
		m, n, _ := Secrets{}.Mask(ctx, t) // never fails
		pre[i], total = m, total+n
	}
	out, n, err := maskAll(ctx, b.Personal, pre)
	return out, total + n, err
}

var errNoMasker = &maskError{"no masker"}

type maskError struct{ s string }

func (e *maskError) Error() string { return e.s }

// Failed is the reason text of a step whose masking failed.
const Failed = "content not stored: masking failed"
