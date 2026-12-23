package oauth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	authnv1 "k8s.io/api/authentication/v1"
)

// logEntry is one record that the guard wrote through slog.
type logEntry struct {
	msg   string
	attrs map[string]string
}

// logCapture collects the records of one logger.
type logCapture struct {
	mu    sync.Mutex
	lines []logEntry
}

func (c *logCapture) Enabled(context.Context, slog.Level) bool { return true }
func (c *logCapture) Handle(_ context.Context, r slog.Record) error {
	e := logEntry{msg: r.Message, attrs: map[string]string{}}
	r.Attrs(func(a slog.Attr) bool { e.attrs[a.Key] = a.Value.String(); return true })
	c.mu.Lock()
	c.lines = append(c.lines, e)
	c.mu.Unlock()
	return nil
}
func (c *logCapture) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *logCapture) WithGroup(string) slog.Handler      { return c }

func (c *logCapture) all() []logEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]logEntry(nil), c.lines...)
}

func (c *logCapture) text() string {
	var b strings.Builder
	for _, e := range c.all() {
		b.WriteString(e.msg)
		for k, v := range e.attrs {
			b.WriteString(" " + k + "=" + v)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// guardWithLog is a guard that logs to a capture, with a fixed clock.
func guardWithLog(rv *fakeReview, now *time.Time, c *logCapture) http.Handler {
	return ServiceAccountGuard{Review: rv.review, Audience: AdminAudience, Subjects: []string{authSA, consoleSA},
		Now: func() time.Time { return *now }, log: slog.New(c)}.Wrap(okHandler())
}

// Every refusal is logged with its reason; an answer to the caller and its body are unchanged.
func TestGuardLogsTheReasonOfEachRefusal(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		auth    string
		review  func(context.Context, *authnv1.TokenReview) error
		code    int
		body    string
		reason  string
		errText string
	}{
		{name: "no token", auth: "", code: 401, body: "no token\n", reason: "no token"},
		{name: "not a bearer token", auth: "Basic abc", code: 401, body: "no token\n", reason: "no token"},
		{name: "not authenticated", auth: "Bearer bad-token", code: 401, body: "not allowed\n", reason: "not authenticated"},
		{name: "wrong audience", auth: "Bearer right-audience-token", code: 401, body: "not allowed\n", reason: "wrong audience",
			review: func(_ context.Context, tr *authnv1.TokenReview) error {
				tr.Status.Authenticated = true
				tr.Status.User.Username = authSA
				tr.Status.User.Extra = map[string]authnv1.ExtraValue{podNameExtra: {"ambit-auth-1"}}
				return nil // no audiences
			}},
		{name: "other account", auth: "Bearer other-sa", code: 401, body: "not allowed\n", reason: "other account"},
		{name: "no pod binding", auth: "Bearer unbound-auth", code: 401, body: "not allowed\n", reason: "no pod"},
		{name: "cannot check", auth: "Bearer error-token", code: 503, body: "cannot check the token\n", reason: "cannot check", errText: "the API server is down"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &logCapture{}
			rv := newFakeReview()
			review := rv.review
			if tc.review != nil {
				review = tc.review
			}
			if tc.name == "cannot check" {
				rv.err = errors.New(tc.errText)
			}
			g := ServiceAccountGuard{Review: review, Audience: AdminAudience, Subjects: []string{authSA, consoleSA},
				Now: func() time.Time { return now }, log: slog.New(c)}
			h := g.Wrap(okHandler())
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", "/admin/clients", nil)
			if tc.auth != "" {
				r.Header.Set("Authorization", tc.auth)
			}
			h.ServeHTTP(w, r)
			if w.Code != tc.code || w.Body.String() != tc.body {
				t.Fatalf("answer HTTP %d %q, want %d %q", w.Code, w.Body.String(), tc.code, tc.body)
			}
			lines := c.all()
			if len(lines) != 1 {
				t.Fatalf("%d log lines, want 1: %+v", len(lines), lines)
			}
			if lines[0].msg != "service account token refused" {
				t.Fatalf("message %q, want the neutral one", lines[0].msg)
			}
			if got := lines[0].attrs["reason"]; got != tc.reason {
				t.Fatalf("reason %q, want %q", got, tc.reason)
			}
			if got := lines[0].attrs["audience"]; got != AdminAudience {
				t.Fatalf("audience %q, want %q", got, AdminAudience)
			}
			if got := lines[0].attrs["left_out"]; got != "0" {
				t.Fatalf("left_out %q, want 0 on the first line", got)
			}
			if got := lines[0].attrs["error"]; got != tc.errText {
				t.Fatalf("error %q, want %q", got, tc.errText)
			}
		})
	}
}

// A TokenReview answer that is not authenticated carries the API server's text as it is.
func TestGuardLogsTokenReviewStatusError(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	c := &logCapture{}
	review := func(_ context.Context, tr *authnv1.TokenReview) error {
		tr.Status.Authenticated = false
		tr.Status.Error = "service account token has been invalidated"
		return nil
	}
	g := ServiceAccountGuard{Review: review, Audience: AdminAudience, Subjects: []string{authSA},
		Now: func() time.Time { return now }, log: slog.New(c)}
	if code := guardCall(g.Wrap(okHandler()), "some-token"); code != 401 {
		t.Fatalf("HTTP %d, want 401", code)
	}
	lines := c.all()
	if len(lines) != 1 || lines[0].attrs["error"] != "service account token has been invalidated" || lines[0].attrs["reason"] != "not authenticated" {
		t.Fatalf("log lines %+v", lines)
	}
}

// At most one log line for each reason in guardLogEvery: repeated refusals are left out, not counted. Another reason is logged
// at once, and after guardLogEvery the same reason is logged again.
func TestGuardLogsOneLineForEachReasonInTenSeconds(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	c := &logCapture{}
	rv := newFakeReview()
	h := guardWithLog(rv, &now, c)
	for i := 0; i < 8; i++ {
		if code := guardCall(h, "bad-token"); code != 401 { // not authenticated
			t.Fatalf("call %d: HTTP %d", i, code)
		}
	}
	if lines := c.all(); len(lines) != 1 || lines[0].attrs["left_out"] != "0" {
		t.Fatalf("8 refusals of one reason: log lines %+v, want 1 with left_out 0", lines)
	}
	// one more before the ten seconds is left out too, and is counted in the next line of that reason
	now = now.Add(guardLogEvery - 2*time.Millisecond)
	if guardCall(h, "bad-token") != 401 {
		t.Fatal("refused call failed")
	}
	// another reason in the same ten seconds is logged at once
	if code := guardCall(h, "unbound-auth"); code != 401 { // no pod
		t.Fatalf("unbound token: HTTP %d", code)
	}
	if lines := c.all(); len(lines) != 2 || lines[1].attrs["reason"] != "no pod" {
		t.Fatalf("a second reason: log lines %+v, want 2", lines)
	}
	now = now.Add(2 * time.Millisecond) // ten seconds after the first line
	if guardCall(h, "bad-token") != 401 {
		t.Fatal("refused call failed")
	}
	lines := c.all()
	if len(lines) != 3 || lines[2].attrs["reason"] != "not authenticated" || lines[2].attrs["left_out"] != "8" {
		t.Fatalf("after %v: log lines %+v, want a third line for not authenticated with left_out 8", guardLogEvery, lines)
	}
	// once logged again the count starts from zero: 2 left out, then the next line says 2
	guardCall(h, "bad-token")
	guardCall(h, "bad-token")
	now = now.Add(guardLogEvery)
	if guardCall(h, "bad-token") != 401 {
		t.Fatal("refused call failed")
	}
	lines = c.all()
	if len(lines) != 4 || lines[3].attrs["left_out"] != "2" {
		t.Fatalf("log lines %+v, want a fourth line with left_out 2", lines)
	}
}

// The busy limit is logged with its reason too, once in ten seconds.
func TestGuardLogsBusyOnce(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	c := &logCapture{}
	rv := newFakeReview()
	h := guardWithLog(rv, &now, c)
	for i := 0; i < guardReviewBurst; i++ {
		guardCallFrom(h, "bad-"+strings.Repeat("x", i+1), "10.0.0.9")
	}
	for i := 0; i < 3; i++ {
		if w := guardCallFrom(h, "bad-new", "10.0.0.9"); w.Code != 429 || w.Body.String() != "too many requests\n" {
			t.Fatalf("over the limit: HTTP %d %q", w.Code, w.Body.String())
		}
	}
	var busy int
	for _, l := range c.all() {
		if l.attrs["reason"] == "busy" {
			busy++
		}
	}
	if busy != 1 {
		t.Fatalf("%d busy log lines, want 1: %+v", busy, c.all())
	}
}

// The API server's text is cut to 200 characters and logged as a value: in a text log it stays one line, even with newlines in it.
func TestGuardLogsStatusErrorCutAndOnOneLine(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	long := strings.Repeat("é", 150) + "\nsecond line\n" + strings.Repeat("x", 100) + "\nlast line"
	want := string([]rune(long)[:guardLogErrorMax])
	var buf bytes.Buffer
	review := func(_ context.Context, tr *authnv1.TokenReview) error {
		tr.Status.Authenticated = false
		tr.Status.Error = long
		return nil
	}
	g := ServiceAccountGuard{Review: review, Audience: AdminAudience, Subjects: []string{authSA},
		Now: func() time.Time { return now }, log: slog.New(slog.NewTextHandler(&buf, nil))}
	if code := guardCall(g.Wrap(okHandler()), "some-token"); code != 401 {
		t.Fatalf("HTTP %d, want 401", code)
	}
	out := buf.String()
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("the log line was split into several lines: %q", out)
	}
	if !utf8.ValidString(out) {
		t.Fatalf("the log line is not valid UTF-8: %q", out)
	}
	if !strings.Contains(out, `reason="not authenticated"`) {
		t.Fatalf("no reason in %q", out)
	}
	// the value holds the first 200 characters, with its newlines written as values (\n escapes), never as lines
	quoted := strings.ReplaceAll(strings.ReplaceAll(want, `\`, `\\`), "\n", `\n`)
	if !strings.Contains(out, `error="`+quoted+`"`) {
		t.Fatalf("error value not the first %d characters of the API server's text: %q", guardLogErrorMax, out)
	}
}

// No log line, for any reason, holds the token or a part of it.
func TestGuardLogNeverHoldsTheToken(t *testing.T) {
	const tok = "S3cr3t-token-value-7f3a9c2e1b"
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	refused := func(set func(*authnv1.TokenReview)) func(context.Context, *authnv1.TokenReview) error {
		return func(_ context.Context, tr *authnv1.TokenReview) error { set(tr); return nil }
	}
	cases := []struct {
		name   string
		header string
		review func(context.Context, *authnv1.TokenReview) error
	}{
		{"no token", "Basic " + tok, nil},
		{"not authenticated", "Bearer " + tok, refused(func(tr *authnv1.TokenReview) {
			tr.Status.Authenticated = false
			tr.Status.Error = "service account token has been invalidated"
		})},
		{"wrong audience", "Bearer " + tok, refused(func(tr *authnv1.TokenReview) {
			tr.Status.Authenticated = true
			tr.Status.User.Username = authSA
			tr.Status.User.Extra = map[string]authnv1.ExtraValue{podNameExtra: {"ambit-auth-1"}}
		})},
		{"other account", "Bearer " + tok, refused(func(tr *authnv1.TokenReview) {
			tr.Status.Authenticated = true
			tr.Status.Audiences = []string{AdminAudience}
			tr.Status.User.Username = "system:serviceaccount:ambit-system:ambit-controller"
			tr.Status.User.Extra = map[string]authnv1.ExtraValue{podNameExtra: {"ambit-auth-1"}}
		})},
		{"no pod", "Bearer " + tok, refused(func(tr *authnv1.TokenReview) {
			tr.Status.Authenticated = true
			tr.Status.Audiences = []string{AdminAudience}
			tr.Status.User.Username = authSA
		})},
		{"cannot check", "Bearer " + tok, func(context.Context, *authnv1.TokenReview) error {
			return errors.New("the API server is down")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			review := tc.review
			if review == nil {
				review = newFakeReview().review
			}
			g := ServiceAccountGuard{Review: review, Audience: AdminAudience, Subjects: []string{authSA, consoleSA},
				Now: func() time.Time { return now }, log: slog.New(slog.NewTextHandler(&buf, nil))}
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", "/admin/clients", nil)
			r.Header.Set("Authorization", tc.header)
			g.Wrap(okHandler()).ServeHTTP(w, r)
			if w.Code == 200 {
				t.Fatal("the call was not refused")
			}
			out := buf.String()
			if out == "" {
				t.Fatal("no log line at all")
			}
			for i := 0; i+8 <= len(tok); i += 4 {
				if strings.Contains(out, tok[i:i+8]) {
					t.Fatalf("the log holds a part of the token: %q", out)
				}
			}
			if strings.Contains(out, tok) {
				t.Fatalf("the log holds the token: %q", out)
			}
		})
	}
	// the busy limit, after ten reviews from one address, logs nothing of the token that hit it either
	var buf bytes.Buffer
	rv := newFakeReview()
	g := ServiceAccountGuard{Review: rv.review, Audience: AdminAudience, Subjects: []string{authSA, consoleSA},
		Now: func() time.Time { return now }, log: slog.New(slog.NewTextHandler(&buf, nil))}
	h := g.Wrap(okHandler())
	for i := 0; i < guardReviewBurst; i++ {
		guardCallFrom(h, "warm-"+strings.Repeat("w", i+1), "10.0.0.9")
	}
	if w := guardCallFrom(h, tok, "10.0.0.9"); w.Code != 429 || strings.Contains(buf.String(), tok) {
		t.Fatalf("busy: HTTP %d, log %q", w.Code, buf.String())
	}
}

// The token is replaced in the API server's text before the cut to guardLogErrorMax, also where the text is cut.
func TestGuardLogReplacesTheTokenInStatusErrorBeforeTheCut(t *testing.T) {
	const tok = "made-up-token-XyZ-0123456789"
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	long := strings.Repeat("a", guardLogErrorMax-len(tok)/2) + tok + " tail " + tok + strings.Repeat("b", 30)
	var buf bytes.Buffer
	review := func(_ context.Context, tr *authnv1.TokenReview) error {
		tr.Status.Authenticated = false
		tr.Status.Error = long
		return nil
	}
	g := ServiceAccountGuard{Review: review, Audience: AdminAudience, Subjects: []string{authSA},
		Now: func() time.Time { return now }, log: slog.New(slog.NewTextHandler(&buf, nil))}
	if code := guardCall(g.Wrap(okHandler()), tok); code != 401 {
		t.Fatalf("HTTP %d, want 401", code)
	}
	out := buf.String()
	if strings.Contains(out, tok) {
		t.Fatalf("the log holds the token: %q", out)
	}
	for i := 0; i+8 <= len(tok); i += 4 {
		if strings.Contains(out, tok[i:i+8]) {
			t.Fatalf("the log holds a part of the token across the cut: %q", out)
		}
	}
	// the replacement is in the text, counted before the cut
	replaced := strings.ReplaceAll(long, tok, "[token]")
	want := string([]rune(replaced)[:guardLogErrorMax])
	quoted := strings.ReplaceAll(strings.ReplaceAll(want, `\`, `\\`), "\n", `\n`)
	if !strings.Contains(out, `error="`+quoted+`"`) {
		t.Fatalf("error value not the cut text with the token replaced: want %q in %q", quoted, out)
	}
}

// The guard logs its expected audience and the same neutral message for every proxy that uses it.
func TestGuardLogNamesItsAudience(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for _, audience := range []string{AdminAudience, "ambit-dex-api", "ambit-console"} {
		c := &logCapture{}
		review := func(_ context.Context, tr *authnv1.TokenReview) error {
			tr.Status.Authenticated = false
			return nil
		}
		g := ServiceAccountGuard{Review: review, Audience: audience, Subjects: []string{authSA},
			Now: func() time.Time { return now }, log: slog.New(c)}
		g.Wrap(okHandler()).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
		// no token at all is refused before the review
		lines := c.all()
		if len(lines) != 1 || lines[0].msg != "service account token refused" || lines[0].attrs["audience"] != audience {
			t.Fatalf("audience %q: log lines %+v", audience, lines)
		}
	}
}

// One refusal and ten thousand refusals of the same reason do not look the same: the next line gives the number left out.
func TestGuardLogCountsManyRefusalsLeftOut(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	c := &logCapture{}
	rv := newFakeReview()
	h := guardWithLog(rv, &now, c)
	for i := 0; i < 10001; i++ {
		guardCall(h, "") // no token: no review, no limit, only the log limit
	}
	if lines := c.all(); len(lines) != 1 || lines[0].attrs["left_out"] != "0" {
		t.Fatalf("log lines %+v, want one line with left_out 0", lines)
	}
	now = now.Add(guardLogEvery)
	guardCall(h, "")
	lines := c.all()
	if len(lines) != 2 || lines[1].attrs["left_out"] != "10000" {
		t.Fatalf("log lines %+v, want a second line with left_out 10000", lines)
	}
}
