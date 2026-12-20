package console

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The step-up (capture_stepup.go): a fresh sign-in measured by the console, because Dex sends no auth_time.

type stepFix struct {
	t     *testing.T
	ts    *httptest.Server
	c     *http.Client
	f     *fakeIssuer
	clock *capClock
}

func newStepFix(t *testing.T, dex bool) *stepFix {
	t.Helper()
	f := newFakeIssuer(t)
	f.connector, f.email, f.groups = "okta", "sec.lead@corp.example", []string{"ambit-admins"}
	ts, c := newTestServer(t, f)
	clock := &capClock{t: time.Now()}
	testAuth.now = clock.Now
	testAuth.authTimeOptional = dex
	return &stepFix{t: t, ts: ts, c: c, f: f, clock: clock}
}

func (s *stepFix) session() Session {
	s.t.Helper()
	u, _ := url.Parse(s.ts.URL)
	for _, ck := range s.c.Jar.Cookies(u) {
		if ck.Name == SessionCookie {
			var sess Session
			if err := testAuth.codec.Decode(ck.Value, &sess); err != nil {
				s.t.Fatal(err)
			}
			return sess
		}
	}
	s.t.Fatal("not signed in")
	return Session{}
}

// begin opens the step-up and returns the authorize URL's query; the fake issuer learns the challenge and the nonce.
func (s *stepFix) begin(ret string) url.Values {
	s.t.Helper()
	r := get(s.t, s.c, s.ts.URL+"/auth/login?stepup=1&return="+url.QueryEscape(ret))
	if r.StatusCode != http.StatusFound {
		s.t.Fatalf("login: %d", r.StatusCode)
	}
	loc, _ := url.Parse(r.Header.Get("Location"))
	q := loc.Query()
	s.f.mu.Lock()
	s.f.challenge, s.f.nonce = q.Get("code_challenge"), q.Get("nonce")
	s.f.mu.Unlock()
	return q
}

func (s *stepFix) callback(q url.Values) *http.Response {
	return get(s.t, s.c, s.ts.URL+"/auth/callback?code=abc&state="+url.QueryEscape(q.Get("state")))
}

func (s *stepFix) fresh() bool {
	_, err := testAuth.Fresh(s.session())
	return err == nil
}

func TestStepUpMakesTheSessionFreshAgain(t *testing.T) {
	s := newStepFix(t, true)
	if r := signIn(t, s.ts, s.c, s.f, false); r.StatusCode != http.StatusFound {
		t.Fatalf("sign-in: %d", r.StatusCode)
	}
	id := s.session().ID
	if !s.fresh() { // a sign-in is a fresh sign-in
		t.Fatal("a sign-in just made is not fresh")
	}
	s.clock.add(StepUpWindow + time.Second)
	if s.fresh() {
		t.Fatal("a sign-in of 301 seconds ago is fresh")
	}
	q := s.begin("/settings/capture/cw-abc")
	if q.Get("max_age") != "300" || q.Get("prompt") != "login" {
		t.Fatalf("the step-up asks for max_age and prompt: %v", q)
	}
	r := s.callback(q)
	if r.StatusCode != http.StatusFound || r.Header.Get("Location") != "/settings/capture/cw-abc" {
		t.Fatalf("%d %s", r.StatusCode, r.Header.Get("Location"))
	}
	if !s.fresh() || s.session().ID != id {
		t.Fatal("the same session must be fresh again")
	}
}

func TestStepUpRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		dex    bool
		claims map[string]any
		ago    time.Duration // auth_time is this long before the callback (0: the token has none)
		after  time.Duration
		state  string
		nonce  string
		want   int
	}{
		"callback after 300 s":         {dex: true, after: 301 * time.Second, want: http.StatusBadRequest},
		"callback at 299 s":            {dex: true, after: 299 * time.Second, want: http.StatusFound},
		"another subject":              {dex: true, claims: map[string]any{"sub": "someone-else"}, want: http.StatusForbidden},
		"another email":                {dex: true, claims: map[string]any{"email": "other@corp.example"}, want: http.StatusForbidden},
		"wrong state":                  {dex: true, state: "forged", want: http.StatusBadRequest},
		"wrong nonce":                  {dex: true, nonce: "forged", want: http.StatusBadRequest},
		"stale auth_time":              {dex: true, ago: 10 * time.Minute, want: http.StatusForbidden},
		"fresh auth_time":              {dex: true, ago: 30 * time.Second, want: http.StatusFound},
		"no auth_time on the Dex path": {dex: true, want: http.StatusFound},
		"no auth_time elsewhere":       {dex: false, want: http.StatusForbidden},
		"fresh auth_time elsewhere":    {dex: false, ago: 30 * time.Second, want: http.StatusFound},
	} {
		s := newStepFix(t, tc.dex)
		signIn(t, s.ts, s.c, s.f, false)
		s.clock.add(StepUpWindow + time.Second) // not fresh any more
		before := s.session()
		q := s.begin("/settings/capture")
		s.f.mu.Lock()
		s.f.claims = tc.claims
		if tc.nonce != "" {
			s.f.nonce = tc.nonce
		}
		s.f.mu.Unlock()
		s.clock.add(tc.after)
		if tc.ago != 0 {
			s.f.mu.Lock()
			s.f.claims = map[string]any{"auth_time": s.clock.Now().Add(-tc.ago).Unix()}
			s.f.mu.Unlock()
		}
		if tc.state != "" {
			q.Set("state", tc.state)
		}
		r := s.callback(q)
		if r.StatusCode != tc.want {
			t.Errorf("%s: %d, want %d", name, r.StatusCode, tc.want)
		}
		if got := s.fresh(); got != (tc.want == http.StatusFound) {
			t.Errorf("%s: fresh %v after status %d", name, got, r.StatusCode)
		}
		if s.session().ID != before.ID {
			t.Errorf("%s: the session changed", name)
		}
	}
}

// A step-up without a session is an ordinary sign-in (no max_age), and a return address of another site is not followed.
func TestStepUpWithoutASessionAndTheReturnAddress(t *testing.T) {
	s := newStepFix(t, true)
	r := get(t, s.c, s.ts.URL+"/auth/login?stepup=1")
	loc, _ := url.Parse(r.Header.Get("Location"))
	if loc.Query().Get("max_age") != "" {
		t.Fatalf("a step-up without a session asked for max_age: %s", loc)
	}
	signIn(t, s.ts, s.c, s.f, false)
	for _, bad := range []string{"//evil.example/x", "https://evil.example", `/\evil`, "", "x", "/a\r\nb", "/" + strings.Repeat("a", 1100)} {
		s.clock.add(time.Second)
		q := s.begin(bad)
		if r := s.callback(q); r.Header.Get("Location") != "/settings/capture" {
			t.Errorf("%q went to %q", bad, r.Header.Get("Location"))
		}
	}
}

// A held address with characters that need URL encoding fits the step-up return path of the Offboarding dialog (UI1).
func TestSafeReturnAllowsTheHeldAddressReturnPath(t *testing.T) {
	email := strings.Repeat("a&", 120) + "@example.com" // 254 bytes; QueryEscape turns each & into %26
	ret := "/settings/offboarding?held=" + url.QueryEscape(email)
	if len(ret) <= 300 || len(ret) > 1024 {
		t.Fatalf("test address return length %d", len(ret))
	}
	if got := safeReturn(ret); got != ret {
		t.Fatalf("safeReturn dropped a valid held-address return path: %q", got)
	}
	if got := safeReturn("/" + strings.Repeat("a", 1100)); got != "/settings/capture" {
		t.Fatalf("a path over the limit was kept: %q", got)
	}
}

// A session that signed in through the identity provider with an old auth_time (a silent sign-in) is not fresh.
func TestSignInWithAnOldAuthTimeIsNotFresh(t *testing.T) {
	s := newStepFix(t, true)
	s.f.claims = map[string]any{"auth_time": time.Now().Add(-time.Hour).Unix()}
	signIn(t, s.ts, s.c, s.f, false)
	if s.fresh() {
		t.Fatal("a silent sign-in of an hour ago is fresh")
	}
}

// The step-up makes fresh only the session that asked for it, and only when the new token still maps to the role of that session.
func TestStepUpIsBoundToTheSessionAndItsRole(t *testing.T) {
	t.Run("the role of the new token is another one", func(t *testing.T) {
		s := newStepFix(t, true)
		signIn(t, s.ts, s.c, s.f, false)
		s.clock.add(StepUpWindow + time.Second)
		q := s.begin("/settings/capture")
		s.f.mu.Lock()
		s.f.groups = nil // the person left the admin group in the meantime: the token maps to viewer
		s.f.mu.Unlock()
		if r := s.callback(q); r.StatusCode != http.StatusForbidden {
			t.Fatalf("a new token with another role: %d", r.StatusCode)
		}
		if s.fresh() {
			t.Fatal("the admin session became fresh with a token that is not an admin's")
		}
	})
	t.Run("another session of the same person holds the cookie at the callback", func(t *testing.T) {
		s := newStepFix(t, true)
		signIn(t, s.ts, s.c, s.f, false)
		s.clock.add(StepUpWindow + time.Second)
		q := s.begin("/settings/capture")
		other := s.session()
		other.ID = randomString()
		testAuth.Sessions.Add(other.ID, other.Email, other.Exp)
		u, _ := url.Parse(s.ts.URL)
		s.c.Jar.SetCookies(u, []*http.Cookie{{Name: SessionCookie, Value: testAuth.codec.Encode(other), Path: "/"}})
		if r := s.callback(q); r.StatusCode != http.StatusForbidden {
			t.Fatalf("a session that did not ask: %d", r.StatusCode)
		}
		if s.fresh() {
			t.Fatal("a session that did not ask for the step-up became fresh")
		}
	})
}

// A token without auth_time (this install's own Dex): the fresh time is the start of the step-up, not the time of the callback. A step-up
// that took 4 minutes then gives a sign-in that is 4 minutes old, and it is no longer fresh 1 minute later.
func TestStepUpWithoutAuthTimeCountsFromItsStart(t *testing.T) {
	s := newStepFix(t, true)
	if r := signIn(t, s.ts, s.c, s.f, false); r.StatusCode != http.StatusFound {
		t.Fatalf("sign-in: %d", r.StatusCode)
	}
	s.clock.add(StepUpWindow + time.Second)
	q := s.begin("/settings/capture")
	start := s.clock.Now()
	s.clock.add(4 * time.Minute)
	if r := s.callback(q); r.StatusCode != http.StatusFound {
		t.Fatalf("callback: %d", r.StatusCode)
	}
	p, ok := testAuth.Sessions.Proof(s.session().ID)
	if !ok || p.Fresh.Unix() != start.Unix() {
		t.Fatalf("the fresh time is %v, the step-up started at %v", p.Fresh, start)
	}
	if !s.fresh() {
		t.Fatal("a sign-in of 4 minutes ago is not fresh")
	}
	s.clock.add(time.Minute + 2*time.Second)
	if s.fresh() {
		t.Fatal("the proof counts from the callback: it is still fresh 5 minutes after the start")
	}
}

// A token with auth_time keeps using it.
func TestStepUpWithAuthTimeKeepsItsTime(t *testing.T) {
	s := newStepFix(t, true)
	if r := signIn(t, s.ts, s.c, s.f, false); r.StatusCode != http.StatusFound {
		t.Fatalf("sign-in: %d", r.StatusCode)
	}
	s.clock.add(StepUpWindow + time.Second)
	q := s.begin("/settings/capture")
	s.clock.add(3 * time.Minute)
	at := s.clock.Now().Add(-90 * time.Second).Unix()
	s.f.mu.Lock()
	s.f.claims = map[string]any{"auth_time": at}
	s.f.mu.Unlock()
	if r := s.callback(q); r.StatusCode != http.StatusFound {
		t.Fatalf("callback: %d", r.StatusCode)
	}
	if p, ok := testAuth.Sessions.Proof(s.session().ID); !ok || p.Fresh.Unix() != at {
		t.Fatalf("the fresh time is %v, auth_time is %v", p.Fresh, time.Unix(at, 0))
	}
}
