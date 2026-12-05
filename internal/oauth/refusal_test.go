package oauth

import (
	"errors"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/refusal"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
)

// records makes the server write its refusal records into a list of attribute maps (what reaches otel_logs).
func (e *env) records() *[]map[string]string {
	var got []map[string]string
	e.srv.Refusals = &refusal.Recorder{Now: func() time.Time { return e.now }, Send: func(r *logspb.LogRecord) {
		m := map[string]string{}
		for _, kv := range r.Attributes {
			m[kv.Key] = kv.Value.GetStringValue()
		}
		got = append(got, m)
	}}
	return &got
}

func wantRecord(t *testing.T, got *[]map[string]string, want map[string]string) {
	t.Helper()
	if len(*got) == 0 {
		t.Fatalf("no record, want %v", want)
	}
	last := (*got)[len(*got)-1]
	want["ambit.kind"] = "refusal"
	for k, v := range want {
		if last[k] != v {
			t.Errorf("%s = %q, want %q (record %v)", k, last[k], v, last)
		}
	}
}

// G6: a refused sign-in is recorded with the person, when the identity provider gave a usable address, and the reason.
func TestRefusedSignInsAreRecordedWithThePerson(t *testing.T) {
	for _, c := range []struct{ name, code, extra, actor, reason string }{
		{"offboarded person", "bob", "", "bob@acme.test", "offboarded"},
		{"email not verified: the address is only a claim, so no person", "carol", "", "", "email-unverified"},
		{"service account address", "svc", "", "x@svc.ambit.internal", "service-domain"},
		{"no usable email: no person to name", "noat", "", "", "no-email"},
		{"identity provider refused", "alice", "&error=access_denied", "", "idp-error"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			got := e.records()
			e.hydra.addLogin("A", goodRequestURL(""))
			b := e.browser()
			st := e.startLogin(t, b, "A")
			b.do("GET", "/callback?code="+c.code+"|"+url.QueryEscape(st)+"&state="+url.QueryEscape(st)+c.extra, nil, nil)
			wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-sign-in", "ambit.refusal": c.reason, "ambit.actor": c.actor})
			for k, v := range (*got)[0] { // reasons and names only: not the code, the state or the identity provider's text
				if strings.Contains(v, c.code+"|") || strings.Contains(v, st) {
					t.Errorf("%s holds the code or the state: %q", k, v)
				}
			}
		})
	}
}

func TestAnAllowedSignInWritesNoRefusal(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	e.hydra.addLogin("A", goodRequestURL(""))
	b := e.browser()
	st := e.startLogin(t, b, "A")
	if w := b.do("GET", "/callback?code=alice|"+url.QueryEscape(st)+"&state="+url.QueryEscape(st), nil, nil); w.Code != 302 {
		t.Fatal(w.Code)
	}
	if len(*got) != 0 {
		t.Errorf("records for an allowed sign-in: %v", *got)
	}
}

// G6: the offboarding list cannot be read: the sign-in is refused (fail closed) and the record names the person.
func TestUnreadableOffboardingListIsRecorded(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	e.hydra.addLogin("A", goodRequestURL(""))
	b := e.browser()
	st := e.startLogin(t, b, "A")
	e.deny.err = errors.New("stale")
	b.do("GET", "/callback?code=alice|"+url.QueryEscape(st)+"&state="+url.QueryEscape(st), nil, nil)
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-sign-in", "ambit.refusal": "deny-unreadable", "ambit.actor": "alice@acme.test", "ambit.refusal.status": "503"})
}

// G6: consent refusals name the person the sign-in was for and the client.
func TestConsentRefusalsAreRecorded(t *testing.T) {
	for name, tc := range map[string]struct {
		mut    func(f url.Values, b *browser)
		reason string
	}{
		"person pressed Deny":    {func(f url.Values, b *browser) { f.Set("action", "deny") }, "consent-denied"},
		"server not allowed":     {func(f url.Values, b *browser) { f.Add("server", "payroll") }, "server-not-allowed"},
		"connection not allowed": {func(f url.Values, b *browser) { f.Add("server", "crm"); f.Add("connection", "wiki-login") }, "connection-not-allowed"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			got := e.records()
			e.hydra.addConsent("C1", "alice@acme.test", goodRequestURL(""))
			b := e.browser()
			f := consentForm(t, b, "C1")
			f.Set("action", "allow")
			tc.mut(f, b)
			b.do("POST", "/consent", f, origin)
			wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-consent", "ambit.refusal": tc.reason, "ambit.actor": "alice@acme.test", "ambit.refusal.client": "c1"})
		})
	}
}

func TestConsentOpenedInAnotherBrowserIsRecorded(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	e.hydra.addConsent("C1", "alice@acme.test", goodRequestURL(""))
	b := e.browser() // no bind cookie
	if w := b.do("GET", "/consent?consent_challenge=C1", nil, nil); w.Code != 403 {
		t.Fatal(w.Code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-consent", "ambit.refusal": "not-bound", "ambit.actor": "alice@acme.test", "ambit.refusal.status": "403"})
}

func TestConsentRefusedByTheConsoleIsRecorded(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	e.be.refuse = "you have 10 agents already"
	e.hydra.addConsent("C1", "alice@acme.test", goodRequestURL(""))
	b := e.browser()
	f := consentForm(t, b, "C1")
	f.Set("action", "allow")
	b.do("POST", "/consent", f, origin)
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-consent", "ambit.refusal": "agent-refused", "ambit.actor": "alice@acme.test"})
}

// G6: a refused token request names the person, the agent and the grant.
func TestRefusedTokenRequestsAreRecorded(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	grant := NewGrantID(e.now.Add(-time.Hour))
	sess := func(agent, grant, email string) map[string]any {
		return map[string]any{"subject": email, "extra": map[string]any{"ambit_agent": agent, "ambit_grant": grant, "email": email}}
	}
	e.deny.stopA["a2"] = true
	e.be.inactive["a6"] = true
	for _, c := range []struct {
		sess   map[string]any
		reason string
		actor  string
		agent  string
		status string
	}{
		{sess("a2", grant, "alice@acme.test"), "agent-stopped", "alice@acme.test", "a2", "403"},
		{sess("a4", grant, "bob@acme.test"), "offboarded", "bob@acme.test", "a4", "403"},
		{sess("a1", NewGrantID(e.now.Add(-31*24*time.Hour)), "alice@acme.test"), "grant-too-old", "alice@acme.test", "a1", "403"},
		{sess("a6", grant, "alice@acme.test"), "agent-inactive", "alice@acme.test", "a6", "403"},
		{sess("a1", "", "alice@acme.test"), "incomplete", "alice@acme.test", "a1", "403"},
	} {
		hook(e, c.sess)
		wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-token", "ambit.refusal": c.reason, "ambit.actor": c.actor,
			"ambit.agent": c.agent, "ambit.refusal.client": "c1", "ambit.refusal.status": c.status})
	}
	if last := (*got)[len(*got)-2]; last["ambit.grant_id"] != grant {
		t.Errorf("grant ID %q, want %q", last["ambit.grant_id"], grant)
	}
	n := len(*got)
	hook(e, sess("a5", grant, "alice@acme.test")) // an allowed refresh writes nothing
	if len(*got) != n {
		t.Error("an allowed refresh was recorded as a refusal")
	}
	e.deny.err = errors.New("stale") // fail closed
	hook(e, sess("a1", grant, "alice@acme.test"))
	wantRecord(t, got, map[string]string{"ambit.refusal": "unreadable", "ambit.refusal.status": "503", "ambit.actor": "alice@acme.test"})
}

// G6: the sign-in rate limit is recorded with the caller's address and no person.
func TestRateLimitedRequestIsRecorded(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	e.lim.Rates[BucketSignIn] = Rate{Limit: 2, Window: time.Minute}
	b := e.browser()
	for i := 0; i < 4; i++ {
		b.do("GET", "/consent?consent_challenge=none", nil, nil)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-limit", "ambit.refusal": "signin", "ambit.refusal.source": "203.0.113.7", "ambit.refusal.status": "429", "ambit.actor": ""})
}

// S3: the refusals that name no person are recorded too: the parameters of /oauth2/auth, a consent POST from another site or
// without the CSRF token, a registration that is refused, and the client cap. Each has the caller's address (as the Gateway wrote it).
func TestRefusalsWithoutAPersonAreRecorded(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	b := e.browser()
	if w := b.do("GET", "/oauth2/auth?response_type=token&client_id=c1&redirect_uri=https%3A%2F%2Fchatgpt.com%2Fcb&state=state-0123", nil, nil); w.Code != 400 {
		t.Fatal(w.Code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-authorize", "ambit.refusal": "response-type", "ambit.refusal.status": "400", "ambit.actor": ""})
	if (*got)[len(*got)-1]["ambit.refusal.source"] == "" {
		t.Error("no caller address")
	}
	if w := b.do("POST", "/consent", url.Values{"challenge": {"C1"}, "action": {"allow"}}, map[string]string{"Origin": "https://evil.example.com"}); w.Code != 403 {
		t.Fatal(w.Code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-consent", "ambit.refusal": "bad-origin", "ambit.refusal.status": "403"})
	if w := b.do("POST", "/consent", url.Values{"challenge": {"C1"}, "action": {"allow"}, "csrf": {"AAAA"}}, origin); w.Code != 403 {
		t.Fatal(w.Code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-consent", "ambit.refusal": "bad-csrf"})
	r := httptest.NewRequest("POST", "/register", strings.NewReader("{"))
	r.Header.Set(ClientAddrHeader, b.addr)
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-register", "ambit.refusal": "bad-json"})
	if w, _ := post(b, map[string]any{"client_name": "x", "redirect_uris": []string{}, "application_type": "web"}, nil); w.Code != 400 {
		t.Fatal(w.Code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-register", "ambit.refusal": "redirect-count"})
	for _, rec := range *got {
		if rec["ambit.actor"] != "" {
			t.Errorf("a refusal that names no person has an actor: %v", rec)
		}
	}
}

func TestTheClientCapAndTheGlobalRegistrationLimitAreRecorded(t *testing.T) {
	e := newEnv(t) // cap 3
	got := e.records()
	e.lim.Rates[BucketRegister] = Rate{Limit: 1000, Window: time.Hour}
	b := e.browser()
	for i := 0; i < 3; i++ {
		post(b, reg("https://chatgpt.com/cb"), nil)
	}
	if w, _ := post(b, reg("https://chatgpt.com/cb"), nil); w.Code != 400 {
		t.Fatal(w.Code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-register", "ambit.refusal": "cap"})
	e.srv.Cfg.MaxClients = 500
	e.lim.Rates[BucketRegisterAll] = Rate{Limit: 1, Window: time.Hour}
	post(b, reg("https://chatgpt.com/cb"), nil)
	if w, _ := post(b, reg("https://chatgpt.com/cb"), nil); w.Code != 429 {
		t.Fatalf("the global limit: %d", w.Code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-limit", "ambit.refusal": BucketRegisterAll, "ambit.refusal.status": "429"})
}

func TestACallbackWithoutASignInIsRecordedWithTheCallersAddress(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	b := e.browser()
	if w := b.do("GET", "/callback?code=x&state=y", nil, nil); w.Code != 400 {
		t.Fatal(w.Code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-sign-in", "ambit.refusal": "no-transaction", "ambit.refusal.source": b.addr})
	if w := b.do("GET", "/callback?state=a&state=b", nil, nil); w.Code != 400 {
		t.Fatal(w.Code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-sign-in", "ambit.refusal": "bad-callback"})
}

// #582: the record holds the status that the person got. A refusal that Hydra took is a redirect (302); when Hydra does not
// take it, the person gets 400 and the record says 400.
func TestRefusalRecordsHoldTheStatusThePersonGot(t *testing.T) {
	for _, hydraFails := range []bool{false, true} {
		want := "302"
		if hydraFails {
			want = "400"
		}
		t.Run("sign-in, hydra fails "+want, func(t *testing.T) {
			e := newEnv(t)
			got := e.records()
			e.hydra.failRejt = hydraFails
			e.hydra.addLogin("A", goodRequestURL(""))
			b := e.browser()
			st := e.startLogin(t, b, "A")
			w := b.do("GET", "/callback?code=alice|"+url.QueryEscape(st)+"&state="+url.QueryEscape(st)+"&error=access_denied", nil, nil)
			if strconv.Itoa(w.Code) != want {
				t.Fatalf("the person got %d, want %s", w.Code, want)
			}
			wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-sign-in", "ambit.refusal": "idp-error", "ambit.refusal.status": want})
		})
		t.Run("consent denied, hydra fails "+want, func(t *testing.T) {
			e := newEnv(t)
			got := e.records()
			e.hydra.failRejt = hydraFails
			e.hydra.addConsent("C1", "alice@acme.test", goodRequestURL(""))
			b := e.browser()
			f := consentForm(t, b, "C1")
			f.Set("action", "deny")
			if w := b.do("POST", "/consent", f, origin); strconv.Itoa(w.Code) != want {
				t.Fatalf("the person got %d, want %s", w.Code, want)
			}
			wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-consent", "ambit.refusal": "consent-denied", "ambit.refusal.status": want})
		})
		t.Run("agent refused, hydra fails "+want, func(t *testing.T) {
			e := newEnv(t)
			got := e.records()
			e.hydra.failRejt = hydraFails
			e.be.refuse = "you have 10 agents already"
			e.hydra.addConsent("C1", "alice@acme.test", goodRequestURL(""))
			b := e.browser()
			f := consentForm(t, b, "C1")
			f.Set("action", "allow")
			if w := b.do("POST", "/consent", f, origin); strconv.Itoa(w.Code) != want {
				t.Fatalf("the person got %d, want %s", w.Code, want)
			}
			wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-consent", "ambit.refusal": "agent-refused", "ambit.refusal.status": want})
		})
	}
}

// A sign-in link with a bad resource: the first use is rejected at Hydra (302); a second use of the same link gets 400, and
// so does its record.
func TestBadResourceSignInRecordsWhatThePersonGot(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	e.hydra.addLogin("A", "https://auth.test/oauth2/auth?client_id=c1&resource=https%3A%2F%2Felsewhere.test%2Fmcp&resource=x")
	b := e.browser()
	w := b.do("GET", "/login?login_challenge=A", nil, nil)
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-sign-in", "ambit.refusal": "bad-resource", "ambit.refusal.status": strconv.Itoa(w.Code)})
	if w.Code != 302 {
		t.Fatalf("first use: %d", w.Code)
	}
	e.hydra.used["A"] = false // Hydra v26.2.0 can read a rejected request again; the claim makes the second use single
	w = b.do("GET", "/login?login_challenge=A", nil, nil)
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-sign-in", "ambit.refusal": "bad-resource", "ambit.refusal.status": strconv.Itoa(w.Code)})
	if w.Code != 400 {
		t.Fatalf("second use: %d", w.Code)
	}
}

// The consent page of a request whose resource is wrong, on the page (GET) and on the decision (POST): the record holds the
// status the person got, 302 when Hydra took the rejection and 400 when it did not.
func TestBadResourceConsentRecordsWhatThePersonGot(t *testing.T) {
	bad := "https://auth.example.com/oauth2/auth?client_id=c1&response_type=code&resource=" + url.QueryEscape("https://elsewhere.test/mcp")
	for _, hydraFails := range []bool{false, true} {
		want := map[bool]string{false: "302", true: "400"}[hydraFails]
		for _, where := range []string{"page", "decision"} {
			t.Run(where+" hydra fails "+want, func(t *testing.T) {
				e := newEnv(t)
				got := e.records()
				if where == "page" {
					e.hydra.addConsent("C1", "alice@acme.test", bad)
					e.hydra.failRejt = hydraFails
					b := e.browser()
					e.bind(b, "C1")
					if w := b.do("GET", "/consent?consent_challenge=C1", nil, nil); strconv.Itoa(w.Code) != want {
						t.Fatalf("the person got %d, want %s", w.Code, want)
					}
				} else {
					e.hydra.addConsent("C1", "alice@acme.test", goodRequestURL(""))
					b := e.browser()
					f := consentForm(t, b, "C1")
					f.Set("action", "allow")
					e.hydra.consents["C1"].RequestURL = bad // the request changed at Hydra after the page was shown
					e.hydra.failRejt = hydraFails
					if w := b.do("POST", "/consent", f, origin); strconv.Itoa(w.Code) != want {
						t.Fatalf("the person got %d, want %s", w.Code, want)
					}
				}
				wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-consent", "ambit.refusal": "bad-resource", "ambit.refusal.status": want})
			})
		}
	}
}
