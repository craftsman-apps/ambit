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
			if got := lines[0].attrs["reason"]; got != tc.reason {
				t.Fatalf("reason %q, want %q", got, tc.reason)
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
	if n := len(c.all()); n != 1 {
		t.Fatalf("8 refusals of one reason: %d log lines, want 1", n)
	}
	if body := c.text(); strings.Contains(body, "49") || strings.Contains(body, "left out") || strings.Contains(body, "more") {
		t.Fatalf("the log counts the refusals that were left out: %q", body)
	}
	// another reason in the same ten seconds
	if code := guardCall(h, "unbound-auth"); code != 401 { // no pod
		t.Fatalf("unbound token: HTTP %d", code)
	}
	if n := len(c.all()); n != 2 {
		t.Fatalf("a second reason: %d log lines, want 2", n)
	}
	// just before the ten seconds the same reason is still left out
	now = now.Add(guardLogEvery - time.Millisecond)
	if guardCall(h, "bad-token") != 401 || len(c.all()) != 2 {
		t.Fatalf("before %v: %d log lines, want 2", guardLogEvery, len(c.all()))
	}
	now = now.Add(time.Millisecond)
	if guardCall(h, "bad-token") != 401 {
		t.Fatal("refused call failed")
	}
	if n := len(c.all()); n != 3 {
		t.Fatalf("after %v: %d log lines, want 3", guardLogEvery, n)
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
