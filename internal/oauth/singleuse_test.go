package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

// ---- the fallback limiter keeps the counters that are still live when it makes room (#422)

func TestMemLimiterTrimKeepsLiveCountersOfOtherBuckets(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 30, 0, time.UTC)
	l := &MemLimiter{Now: func() time.Time { return now }}
	ctx := context.Background()
	for i := 0; i < 10; i++ { // the hourly registration limit of one caller is used up
		if ok, _ := l.Allow(ctx, BucketRegister, "198.51.100.1", 10, time.Hour); !ok {
			t.Fatalf("registration %d refused", i+1)
		}
	}
	for i := 0; len(l.m) < 50000; i++ { // a flood of callers fills the map in this minute
		_, _ = l.Allow(ctx, BucketSignIn, "10.0."+itoa(int64(i/250))+"."+itoa(int64(i%250)), 300, time.Minute)
	}
	now = now.Add(time.Minute) // the minute ends: its counters may go, the hour's may not
	if ok, _ := l.Allow(ctx, BucketSignIn, "192.0.2.9", 300, time.Minute); !ok {
		t.Fatal("a new caller after the minute ended must find room")
	}
	if ok, _ := l.Allow(ctx, BucketRegister, "198.51.100.1", 10, time.Hour); ok {
		t.Fatal("making room dropped the live hourly counter: an 11th registration in the hour was allowed")
	}
	if len(l.m) > 3 {
		t.Fatalf("the ended minute's counters must be gone, %d entries left", len(l.m))
	}
}

func TestMemLimiterRefusesANewCallerWhenNothingEnded(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	l := &MemLimiter{Now: func() time.Time { return now }}
	for i := 0; len(l.m) < 50000; i++ {
		_, _ = l.Allow(context.Background(), BucketSignIn, "k"+itoa(int64(i)), 300, time.Minute)
	}
	if ok, _ := l.Allow(context.Background(), BucketSignIn, "new", 300, time.Minute); ok {
		t.Fatal("a full map with only live counters must refuse a new caller")
	}
	if ok, _ := l.Allow(context.Background(), BucketSignIn, "k1", 300, time.Minute); !ok {
		t.Fatal("a known caller keeps counting")
	}
}

// ---- one decision per sign-in step, whatever the spelling of the challenge (#421) and across a restart of Valkey (#403)

// hydraChallenge is a challenge as Hydra writes it (padded base64url), and another spelling that Hydra's decoder reads as the
// same bytes: other unused low bits in the last character, and a line break (Go's decoder skips \r and \n).
func hydraChallenge(t *testing.T, seed byte) (string, []string) {
	b := make([]byte, 61) // 61 bytes: the last group holds 1 byte, so the last character has 4 unused bits
	for i := range b {
		b[i] = seed + byte(i)
	}
	ch := base64.URLEncoding.EncodeToString(b)
	if !strings.HasSuffix(ch, "==") {
		t.Fatalf("want two padding characters: %s", ch)
	}
	last := ch[len(ch)-3]
	i := strings.IndexByte("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_", last)
	other := ch[:len(ch)-3] + string("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"[i|1]) + "=="
	if other == ch {
		other = ch[:len(ch)-3] + string("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"[i|2]) + "=="
	}
	for _, s := range []string{other, ch[:10] + "\n" + ch[10:]} {
		got, err := base64.URLEncoding.DecodeString(s)
		if err != nil || string(got) != string(b) {
			t.Fatalf("%q must decode to the same bytes as %q (as Hydra reads it): %v", s, ch, err)
		}
	}
	return ch, []string{other, ch[:10] + "\n" + ch[10:]}
}

func (e *env) callback(b *browser, st, who string) *testResponse {
	w := b.do("GET", "/callback?code="+who+"|"+url.QueryEscape(st)+"&state="+url.QueryEscape(st), nil, nil)
	return &testResponse{w.Code, loc(w)}
}

type testResponse struct {
	code int
	loc  string
}

func TestLoginChallengeSpellingsShareOneDecision(t *testing.T) {
	e := newEnv(t)
	ch, others := hydraChallenge(t, 1)
	e.hydra.addLogin(ch, goodRequestURL(""))
	for _, o := range others { // the fake Hydra knows each spelling, as the real one reads them all as one request
		e.hydra.addLogin(o, goodRequestURL(""))
	}
	b := e.browser()
	if r := e.callback(b, e.startLogin(t, b, ch), "alice"); r.code != 302 {
		t.Fatalf("first decision: %d", r.code)
	}
	for _, o := range others {
		r := e.callback(b, e.startLogin(t, b, o), "alice")
		if r.code != 400 || e.hydra.accepted[o] != nil || e.hydra.rejected[o] != "" {
			t.Fatalf("another spelling of a decided challenge was decided again: %d, accepted %v", r.code, e.hydra.accepted[o])
		}
	}
}

// Hydra makes a new consent challenge string for the same sign-in (a login verifier used again): it carries the same bind id
// in its context, and only one of them is decided.
func TestConsentChallengesOfOneSignInShareOneDecision(t *testing.T) {
	e := newEnv(t)
	e.hydra.addConsent("C1", "alice@acme.test", goodRequestURL(""))
	e.hydra.addConsent("C2", "alice@acme.test", goodRequestURL(""))
	e.hydra.consents["C2"].Context["bind"] = "bind-of-C1"
	b := e.browser()
	f := consentForm(t, b, "C1")
	f.Set("action", "deny")
	if w := b.do("POST", "/consent", f, origin); w.Code != 302 {
		t.Fatalf("deny: %d", w.Code)
	}
	f2 := consentForm(t, b, "C2")
	f2.Set("action", "allow")
	f2.Add("server", "crm")
	if w := b.do("POST", "/consent", f2, origin); w.Code != 400 || len(e.be.created) != 0 || e.hydra.accepted["C2"] != nil {
		t.Fatalf("the second challenge of a decided sign-in: %d, agents %d", w.Code, len(e.be.created))
	}
}

// restartValkey forgets every ticket, as a restart of the bundled Valkey (no persistence) does.
func (e *env) restartValkey() { e.srv.Clients = &MemRegistry{} }

func TestADecidedConsentStaysDecidedAfterValkeyRestarts(t *testing.T) {
	e := newEnv(t)
	e.hydra.addConsent("C1", "alice@acme.test", goodRequestURL(""))
	b := e.browser()
	f := consentForm(t, b, "C1")
	f.Set("action", "deny")
	if w := b.do("POST", "/consent", f, origin); w.Code != 302 {
		t.Fatalf("deny: %d", w.Code)
	}
	e.restartValkey()
	e.hydra.used["C1"] = false // Hydra v26.2.0 serves a rejected consent request again, and would accept it
	f = consentForm(t, b, "C1")
	f.Set("action", "allow")
	f.Add("server", "crm")
	if w := b.do("POST", "/consent", f, origin); w.Code != 400 || len(e.be.created) != 0 || e.hydra.accepted["C1"] != nil {
		t.Fatalf("a consent that was denied before Valkey restarted was decided again: %d, agents %d", w.Code, len(e.be.created))
	}
}

func TestADecidedLoginStaysDecidedAfterValkeyRestarts(t *testing.T) {
	e := newEnv(t)
	e.hydra.addLogin("A", goodRequestURL(""))
	b := e.browser()
	if r := e.callback(b, e.startLogin(t, b, "A"), "alice"); r.code != 302 {
		t.Fatalf("first decision: %d", r.code)
	}
	e.restartValkey()
	e.hydra.used["A"] = false
	if r := e.callback(b, e.startLogin(t, b, "A"), "alice"); r.code != 400 {
		t.Fatalf("a login decided before Valkey restarted was decided again: %d", r.code)
	}
}

// A sign-in that is open while Valkey restarts cannot be finished: the person starts again (fail closed).
func TestSignInsOpenDuringAValkeyRestartAreRefused(t *testing.T) {
	e := newEnv(t)
	e.hydra.addLogin("A", goodRequestURL(""))
	e.hydra.addConsent("C1", "alice@acme.test", goodRequestURL(""))
	b := e.browser()
	st := e.startLogin(t, b, "A")
	f := consentForm(t, b, "C1")
	f.Set("action", "allow")
	e.restartValkey()
	if r := e.callback(b, st, "alice"); r.code != 400 || e.hydra.accepted["A"] != nil {
		t.Fatalf("login: %d", r.code)
	}
	if w := b.do("POST", "/consent", f, origin); w.Code != 400 || len(e.be.created) != 0 {
		t.Fatalf("consent: %d, agents %d", w.Code, len(e.be.created))
	}
}

// The ticket of a login is written when Hydra creates the challenge (the answer to the first authorization request goes
// through the front); a challenge that did not come that way is never decided.
func TestOnlyAChallengeBornAtTheFrontIsDecided(t *testing.T) {
	e := newEnv(t)
	e.hydra.onAdd = nil
	ch, _ := hydraChallenge(t, 7)
	e.hydra.authLoc = pubURL + "/login?login_challenge=" + url.QueryEscape(ch)
	e.hydra.addLogin(ch, goodRequestURL(""))
	e.hydra.addLogin("NOT-BORN-HERE", goodRequestURL(""))
	b := e.browser()
	if r := e.callback(b, e.startLogin(t, b, "NOT-BORN-HERE"), "alice"); r.code != 400 {
		t.Fatalf("a challenge that no first request made: %d", r.code)
	}
	if w := b.do("GET", validAuthPath(""), nil, nil); w.Code != 302 {
		t.Fatalf("first request: %d", w.Code)
	}
	r := e.callback(b, e.startLogin(t, b, ch), "alice")
	if r.code != 302 || e.hydra.accepted[ch] == nil {
		t.Fatalf("a challenge made by a first request: %d", r.code)
	}
	// the callback writes the consent ticket of the sign-in: its consent is decided once
	bind, _ := e.hydra.accepted[ch]["context"].(map[string]any)["bind"].(string)
	e.hydra.addConsent("C1", "alice@acme.test", goodRequestURL(""))
	e.hydra.consents["C1"].Context["bind"] = bind
	f := consentForm(t, b, "C1")
	f.Set("action", "allow")
	if w := b.do("POST", "/consent", f, origin); w.Code != 302 || e.hydra.accepted["C1"] == nil {
		t.Fatalf("the consent of that sign-in: %d", w.Code)
	}
}

func TestTicketsNeedValkey(t *testing.T) {
	e := newEnv(t)
	e.srv.Clients = &failingRegistry{}
	if w := e.browser().do("GET", validAuthPath(""), nil, nil); w.Code != 503 {
		t.Fatalf("a first request whose ticket cannot be written: %d, want 503", w.Code)
	}
}

// failingRegistry is a store whose ticket calls fail with err (default: a timeout).
type failingRegistry struct {
	MemRegistry
	err error
}

func (f *failingRegistry) fail() error {
	if f.err != nil {
		return f.err
	}
	return context.DeadlineExceeded
}
func (f *failingRegistry) Open(context.Context, string, time.Duration) error { return f.fail() }
func (f *failingRegistry) Take(context.Context, string) (bool, error)        { return false, f.fail() }

// ---- the request that comes back with a verifier is the request that started the sign-in (#420, RFC 9700)

func TestContinuationMustBeTheFirstRequest(t *testing.T) {
	e := newEnv(t)
	start := pubURL + validAuthPath("")
	e.hydra.addLogin("A", start)
	b := e.browser()
	r := e.callback(b, e.startLogin(t, b, "A"), "alice")
	u, err := url.Parse(r.loc)
	if r.code != 302 || err != nil || u.Query().Get("login_verifier") != "A" || u.Query().Get(sigParam) == "" {
		t.Fatalf("the continuation must carry the verifier and the signature: %d %q", r.code, r.loc)
	}
	path := strings.TrimPrefix(r.loc, pubURL)
	for name, change := range map[string]func(q url.Values){
		"redirect_uri": func(q url.Values) {
			q.Set("redirect_uri", "https://chatgpt.com/connector_platform_oauth_redirect/other")
		},
		"code_challenge": func(q url.Values) { q.Set("code_challenge", strings.Repeat("b", 43)) },
		"scope":          func(q url.Values) { q.Set("scope", "mcp") },
		"client_id":      func(q url.Values) { q.Set("client_id", "c2") },
		"state":          func(q url.Values) { q.Set("state", "state-other") },
		"added":          func(q url.Values) { q.Set("prompt", "none") },
		"no signature":   func(q url.Values) { q.Del(sigParam) },
		"other verifier": func(q url.Values) { q.Set("login_verifier", "B") },
		"consent kind":   func(q url.Values) { q.Set("consent_verifier", q.Get("login_verifier")); q.Del("login_verifier") },
	} {
		q := u.Query()
		change(q)
		e.hydra.lastAuth = ""
		if w := b.do("GET", "/oauth2/auth?"+q.Encode(), nil, nil); w.Code != 400 || e.hydra.lastAuth != "" {
			t.Errorf("%s changed after the sign-in: %d, Hydra saw %q", name, w.Code, e.hydra.lastAuth)
		}
	}
	got := e.records()
	q := u.Query()
	q.Set("redirect_uri", "https://chatgpt.com/connector_platform_oauth_redirect/other")
	b.do("GET", "/oauth2/auth?"+q.Encode(), nil, nil)
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-authorize", "ambit.refusal": "continuation", "ambit.refusal.status": "400",
		"ambit.refusal.source": "203.0.113.7", "ambit.actor": ""})
	if w := b.do("GET", path, nil, nil); w.Code != 302 {
		t.Fatalf("the unchanged continuation: %d %s", w.Code, w.Body.String())
	}
	sent, _ := url.ParseQuery(e.hydra.lastAuth)
	if sent.Has(sigParam) || sent.Get("login_verifier") != "A" || sent.Get("code_challenge") != strings.Repeat("a", 43) {
		t.Fatalf("what Hydra got: %q", e.hydra.lastAuth)
	}
	// the consent step's answer is signed the same way
	e.hydra.addConsent("C1", "alice@acme.test", start)
	f := consentForm(t, b, "C1")
	f.Set("action", "allow")
	w := b.do("POST", "/consent", f, origin)
	cu, _ := url.Parse(loc(w))
	if w.Code != 302 || cu.Query().Get("consent_verifier") != "C1" || cu.Query().Get(sigParam) == "" {
		t.Fatalf("consent continuation: %d %q", w.Code, loc(w))
	}
	q = cu.Query()
	q.Set("redirect_uri", "https://chatgpt.com/connector_platform_oauth_redirect/other")
	if w := b.do("GET", "/oauth2/auth?"+q.Encode(), nil, nil); w.Code != 400 {
		t.Fatalf("redirect_uri changed after consent: %d", w.Code)
	}
	if w := b.do("GET", strings.TrimPrefix(loc(w), pubURL), nil, nil); w.Code != 302 {
		t.Fatalf("the unchanged consent continuation: %d", w.Code)
	}
}

func TestAFirstRequestWithASignatureIsRefused(t *testing.T) {
	e := newEnv(t)
	if w := e.browser().do("GET", validAuthPath("&"+sigParam+"=x"), nil, nil); w.Code != 400 || e.hydra.lastAuth != "" {
		t.Fatalf("%d", w.Code)
	}
}

// ---- review findings

// During a rolling upgrade from 0.7.0 an old replica marks a step by its challenge text; a new replica must not decide it again,
// and the mark it writes stops an old replica.
func TestAStepDecidedByAnOldReplicaIsNotDecidedAgain(t *testing.T) {
	e := newEnv(t)
	e.hydra.addConsent("C1", "alice@acme.test", goodRequestURL(""))
	h := sha256.Sum256([]byte("C1"))
	if ok, _ := e.reg.Once(context.Background(), "challenge:consent:"+hex.EncodeToString(h[:16]), ticketTTL); !ok {
		t.Fatal("the old mark")
	}
	b := e.browser()
	f := consentForm(t, b, "C1")
	f.Set("action", "allow")
	if w := b.do("POST", "/consent", f, origin); w.Code != 400 || len(e.be.created) != 0 {
		t.Fatalf("a consent an old replica decided: %d, agents %d", w.Code, len(e.be.created))
	}
	e.hydra.addLogin("A", goodRequestURL(""))
	if r := e.callback(b, e.startLogin(t, b, "A"), "alice"); r.code != 302 {
		t.Fatalf("login: %d", r.code)
	}
	h = sha256.Sum256([]byte("A"))
	if ok, _ := e.reg.Once(context.Background(), "challenge:login:"+hex.EncodeToString(h[:16]), ticketTTL); ok {
		t.Fatal("a new replica must write the mark that old replicas read")
	}
}

func TestBadResourceConsentPageDecidesOnce(t *testing.T) {
	e := newEnv(t)
	e.hydra.addConsent("C1", "alice@acme.test", "https://auth.example.com/oauth2/auth?client_id=c1&resource=x")
	b := e.browser()
	e.bind(b, "C1")
	if w := b.do("GET", "/consent?consent_challenge=C1", nil, nil); w.Code != 302 {
		t.Fatalf("first: %d", w.Code)
	}
	e.hydra.used["C1"] = false
	if w := b.do("GET", "/consent?consent_challenge=C1", nil, nil); w.Code != 400 {
		t.Fatalf("second: %d, want 400", w.Code)
	}
}

// Only Hydra's own redirect to the login page (login_challenge and nothing else) gets a ticket.
func TestOnlyHydrasLoginRedirectGetsATicket(t *testing.T) {
	e := newEnv(t)
	e.hydra.onAdd = nil
	e.hydra.addLogin("L1", goodRequestURL(""))
	e.hydra.authLoc = pubURL + "/login?login_challenge=L1&error=access_denied&state=s"
	b := e.browser()
	b.do("GET", validAuthPath(""), nil, nil)
	if r := e.callback(b, e.startLogin(t, b, "L1"), "alice"); r.code != 400 {
		t.Fatalf("a redirect with other parameters opened a ticket: %d", r.code)
	}
}

func TestBadResourceLoginWithTheStoreDown(t *testing.T) {
	e := newEnv(t)
	e.hydra.addLogin("A", "https://auth.example.com/oauth2/auth?client_id=c1&resource=x")
	e.srv.Clients = &failingRegistry{}
	if w := e.browser().do("GET", "/login?login_challenge=A", nil, nil); w.Code != 503 {
		t.Fatalf("%d, want 503", w.Code)
	}
}

// ---- the owner's decision on S1: a limit on first requests per public address, and a recorded reason when no ticket can be written

func TestFirstRequestsAreLimitedPerPublicAddress(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	limit := DefaultRates()[BucketSignInStart].Limit
	b := e.browser()
	b.addr = "198.51.100.20"
	for i := 0; i < limit; i++ {
		if w := b.do("GET", validAuthPath(""), nil, nil); w.Code != 302 {
			t.Fatalf("first request %d: %d", i+1, w.Code)
		}
	}
	e.hydra.lastAuth = ""
	if w := b.do("GET", validAuthPath(""), nil, nil); w.Code != 429 || e.hydra.lastAuth != "" {
		t.Fatalf("one first request over the limit: %d, Hydra saw %q", w.Code, e.hydra.lastAuth)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-limit", "ambit.refusal": "signin-start", "ambit.refusal.source": "198.51.100.20", "ambit.refusal.status": "429"})
	// a continuation is not a first request: it is not counted here
	if w := b.do("GET", e.continuation(validAuthPath("&login_verifier=v")), nil, nil); w.Code != 302 {
		t.Fatalf("a continuation from the same address: %d", w.Code)
	}
	// another public address has its own count; an IPv6 caller counts by its /48
	other := e.browser()
	other.addr = "2001:db8:1:2::1"
	for i := 0; i < limit; i++ {
		other.do("GET", validAuthPath(""), nil, nil)
	}
	other.addr = "2001:db8:1:ffff::9"
	if w := other.do("GET", validAuthPath(""), nil, nil); w.Code != 429 {
		t.Fatalf("another /64 in the same /48: %d, want 429", w.Code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal": "signin-start", "ambit.refusal.source": "2001:db8:1::/48"})
	// private and shared addresses are not counted by this limit (many callers can share one): the sign-in bucket still is
	for _, a := range []string{"10.1.2.3", "100.64.0.9", "::ffff:192.168.1.1", "fd00::1"} {
		p := e.browser()
		p.addr = a
		for i := 0; i <= limit; i++ {
			if w := p.do("GET", validAuthPath(""), nil, nil); w.Code != 302 {
				t.Fatalf("%s request %d: %d", a, i+1, w.Code)
			}
		}
	}
}

func TestATicketThatCannotBeWrittenIsARecordedRefusal(t *testing.T) {
	for _, c := range []struct {
		err    error
		reason string
	}{
		{errors.New("OOM command not allowed when used memory > 'maxmemory'."), "store-full"},
		{context.DeadlineExceeded, "store-unavailable"},
	} {
		e := newEnv(t)
		got := e.records()
		e.srv.Clients = &failingRegistry{err: c.err}
		if w := e.browser().do("GET", validAuthPath(""), nil, nil); w.Code != 503 {
			t.Fatalf("%s: %d", c.reason, w.Code)
		}
		wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-authorize", "ambit.refusal": c.reason, "ambit.refusal.status": "503"})
	}
	// the consent ticket at the callback: the record names the person
	e := newEnv(t)
	got := e.records()
	e.hydra.addLogin("A", goodRequestURL(""))
	b := e.browser()
	st := e.startLogin(t, b, "A")
	reg := &onlyTake{}
	_ = e.reg.Open(context.Background(), loginTicket("A"), ticketTTL)
	reg.MemRegistry = e.reg
	e.srv.Clients = reg
	if r := e.callback(b, st, "alice"); r.code != 503 || e.hydra.accepted["A"] != nil {
		t.Fatalf("callback: %d", r.code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-sign-in", "ambit.refusal": "store-full", "ambit.actor": "alice@acme.test", "ambit.refusal.status": "503"})
}

// onlyTake is a full store: what is there can be used up, nothing new can be written.
type onlyTake struct{ *MemRegistry }

func (*onlyTake) Open(context.Context, string, time.Duration) error {
	return errors.New("OOM command not allowed when used memory > 'maxmemory'.")
}

// A ticket that a full Valkey removed (volatile-ttl) refuses its step, and the refusal is recorded.
func TestARemovedTicketRefusesTheStepWithARecord(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	e.hydra.addLogin("A", goodRequestURL(""))
	b := e.browser()
	st := e.startLogin(t, b, "A")
	if ok, _ := e.reg.Take(context.Background(), loginTicket("A")); !ok { // Valkey removed it to make room
		t.Fatal("no ticket")
	}
	if r := e.callback(b, st, "alice"); r.code != 400 || e.hydra.accepted["A"] != nil {
		t.Fatalf("callback: %d", r.code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-sign-in", "ambit.refusal": "challenge-used", "ambit.refusal.status": "400"})
}
