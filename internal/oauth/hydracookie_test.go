package oauth

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
)

// flowPath is an authorization request of client c1 with its own PKCE challenge: each sign-in has one.
func flowPath(challenge string) string {
	return strings.Replace(validAuthPath(""), strings.Repeat("a", 43), challenge, 1)
}

var (
	chA = strings.Repeat("A", 43)
	chB = strings.Repeat("B", 43)
)

// hydraCookies are the Hydra cookies that a request to Hydra carried, by name.
func hydraCookies(header string) map[string]string {
	r := &http.Request{Header: http.Header{"Cookie": {header}}}
	out := map[string]string{}
	for _, c := range r.Cookies() {
		out[c.Name] = c.Value
	}
	return out
}

func csrfNames(b *browser) []string {
	var n []string
	for k := range b.cookies {
		if strings.HasPrefix(k, "ory_hydra_") {
			n = append(n, k)
		}
	}
	sort.Strings(n)
	return n
}

// Two sign-ins of the same client in one browser: Hydra names its CSRF cookie after the client, so the second sign-in would
// replace the first one's cookie. The front keeps one cookie per sign-in, and gives Hydra the cookie of this sign-in only.
func TestHydraCSRFCookieIsKeptPerSignIn(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	e.hydra.authSet = []string{"ory_hydra_login_csrf_1234=value-A; Path=/; Max-Age=3600; HttpOnly; Secure; SameSite=Lax"}
	if w := b.do("GET", flowPath(chA), nil, nil); w.Code != 302 {
		t.Fatalf("A: %d %s", w.Code, w.Body.String())
	}
	e.hydra.authSet = []string{"ory_hydra_login_csrf_1234=value-B; Path=/; HttpOnly; Secure; SameSite=Lax"}
	if w := b.do("GET", flowPath(chB), nil, nil); w.Code != 302 {
		t.Fatalf("B: %d %s", w.Code, w.Body.String())
	}
	names := csrfNames(b)
	if len(names) != 2 || names[0] == names[1] || !strings.HasPrefix(names[0], "ory_hydra_login_csrf_1234__") {
		t.Fatalf("two sign-ins must have two cookies of their own: %v", names)
	}
	// B's cookie had no lifetime: it gets that of a sign-in step (10 minutes); A's is cut to that.
	e.hydra.authSet = nil
	// A comes back from the sign-in: Hydra gets A's cookie under its own name, and nothing of B.
	if w := b.do("GET", e.continuation(flowPath(chA)+"&login_verifier=v-A"), nil, nil); w.Code != 302 {
		t.Fatalf("A return: %d %s", w.Code, w.Body.String())
	}
	got := hydraCookies(e.hydra.authCook)
	if got["ory_hydra_login_csrf_1234"] != "value-A" || len(got) != 1 {
		t.Fatalf("A's return gave Hydra %v", got)
	}
	// And B, after A.
	b.do("GET", e.continuation(flowPath(chB)+"&login_verifier=v-B"), nil, nil)
	if got := hydraCookies(e.hydra.authCook); got["ory_hydra_login_csrf_1234"] != "value-B" || len(got) != 1 {
		t.Fatalf("B's return gave Hydra %v", got)
	}
}

func TestHydraCSRFCookieAttributes(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	e.hydra.authSet = []string{
		"ory_hydra_login_csrf_1234=value-A; Path=/; Max-Age=3600; HttpOnly; Secure; SameSite=Lax",
		"ory_hydra_consent_csrf_1234=c-A; Path=/; HttpOnly; Secure; SameSite=Lax",
		"ory_hydra_session=s; Path=/; HttpOnly; Secure",
	}
	w := b.do("GET", flowPath(chA), nil, nil)
	byName := map[string]*http.Cookie{}
	for _, c := range w.Result().Cookies() {
		byName[c.Name] = c
	}
	if byName["ory_hydra_session"] == nil {
		t.Errorf("another Hydra cookie must pass unchanged: %v", byName)
	}
	n := 0
	for name, c := range byName {
		if !strings.Contains(name, "_csrf_") {
			continue
		}
		n++
		if !strings.Contains(name, "__") || c.MaxAge != 600 || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
			t.Errorf("%s: %+v", name, c)
		}
	}
	if n != 2 {
		t.Errorf("both CSRF cookies (login and consent) are renamed: %v", byName)
	}
	// Hydra removes a used cookie: the removal reaches this sign-in's cookie, not another one.
	e.hydra.authSet = []string{"ory_hydra_login_csrf_1234=; Path=/; Max-Age=0; HttpOnly; Secure; SameSite=Lax"}
	before := csrfNames(b)
	b.do("GET", e.continuation(flowPath(chA)+"&login_verifier=v-A"), nil, nil)
	after := csrfNames(b)
	if len(after) != len(before)-1 || strings.Contains(strings.Join(after, " "), "login_csrf") {
		t.Errorf("the removal must reach A's login cookie: %v -> %v", before, after)
	}
}

// A sign-in that started before the upgrade has Hydra's own cookie name: it still finishes.
func TestHydraCSRFCookieOfAnOlderSignInStillWorks(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.cookies["ory_hydra_login_csrf_1234"] = "old-value"
	b.cookies["__Host-ambit_tx_abc"] = "ours"
	b.do("GET", e.continuation(flowPath(chA)+"&login_verifier=v-A"), nil, nil)
	got := hydraCookies(e.hydra.authCook)
	if got["ory_hydra_login_csrf_1234"] != "old-value" || got["__Host-ambit_tx_abc"] != "ours" {
		t.Fatalf("Hydra got %v", got)
	}
	// With a cookie of this sign-in there too, Hydra gets this sign-in's value, once.
	e.hydra.authSet = []string{"ory_hydra_login_csrf_1234=new-value; Path=/; Max-Age=600; HttpOnly; Secure; SameSite=Lax"}
	b.do("GET", flowPath(chA), nil, nil)
	e.hydra.authSet = nil
	b.do("GET", e.continuation(flowPath(chA)+"&login_verifier=v-A"), nil, nil)
	if c := strings.Count(e.hydra.authCook, "ory_hydra_login_csrf_1234="); c != 1 || hydraCookies(e.hydra.authCook)["ory_hydra_login_csrf_1234"] != "new-value" {
		t.Fatalf("Hydra got %q", e.hydra.authCook)
	}
}

// Many unfinished sign-ins cannot fill the cookie header of the sign-in host: above 10, a new sign-in removes them.
func TestHydraCSRFCookiesAreBounded(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	for i := 0; i < 11; i++ {
		b.cookies[fmt.Sprintf("ory_hydra_login_csrf_1234__%012x", i)] = "v"
	}
	e.hydra.authSet = []string{"ory_hydra_login_csrf_1234=value-A; Path=/; Max-Age=600; HttpOnly; Secure; SameSite=Lax"}
	b.do("GET", flowPath(chA), nil, nil)
	if n := csrfNames(b); len(n) != 1 {
		t.Fatalf("after a new sign-in with 11 open ones: %v", n)
	}
	if got := hydraCookies(e.hydra.authCook); len(got) != 0 {
		t.Errorf("a first request gives Hydra no cookie of another sign-in: %v", got)
	}
	// Ten are kept.
	b = e.browser()
	for i := 0; i < 10; i++ {
		b.cookies[fmt.Sprintf("ory_hydra_login_csrf_1234__%012x", i)] = "v"
	}
	b.do("GET", flowPath(chA), nil, nil)
	if n := csrfNames(b); len(n) != 11 {
		t.Fatalf("10 open sign-ins and a new one: %d cookies", len(n))
	}
}

// Hydra checks its CSRF cookies but does not remove them: when a sign-in ends (the answer goes back to the platform, with a code or
// an error), the front removes that sign-in's cookies, and only those.
func TestHydraCSRFCookiesAreRemovedWhenTheSignInEnds(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	for _, ch := range []string{chA, chB} {
		e.hydra.authSet = []string{"ory_hydra_login_csrf_1234=login-" + ch[:1] + "; Path=/; Max-Age=600; HttpOnly; Secure; SameSite=Lax",
			"ory_hydra_consent_csrf_1234=consent-" + ch[:1] + "; Path=/; Max-Age=600; HttpOnly; Secure; SameSite=Lax"}
		b.do("GET", flowPath(ch), nil, nil)
	}
	e.hydra.authSet = nil
	if n := csrfNames(b); len(n) != 4 {
		t.Fatalf("two sign-ins, two cookies each: %v", n)
	}
	e.hydra.authLoc = "https://chatgpt.com/cb?code=abc&state=s"
	if w := b.do("GET", e.continuation(flowPath(chA)+"&consent_verifier=v-A"), nil, nil); w.Code != 302 {
		t.Fatalf("A ends: %d %s", w.Code, w.Body.String())
	}
	n := csrfNames(b)
	if len(n) != 2 || hydraCookies(e.hydra.authCook)["ory_hydra_consent_csrf_1234"] != "consent-A" {
		t.Fatalf("after A: %v (Hydra got %q)", n, e.hydra.authCook)
	}
	for _, name := range n {
		if b.cookies[name] != "login-B" && b.cookies[name] != "consent-B" {
			t.Fatalf("A's end removed B's cookie: %v", b.cookies)
		}
	}
	// a step inside the sign-in (to the consent page) removes nothing
	e.hydra.authLoc = pubURL + "/consent?consent_challenge=x"
	b.do("GET", e.continuation(flowPath(chB)+"&login_verifier=v-B"), nil, nil)
	if n := csrfNames(b); len(n) != 2 {
		t.Fatalf("a step inside B removed cookies: %v", n)
	}
	e.hydra.authLoc = "https://chatgpt.com/cb?error=access_denied&state=s"
	b.do("GET", e.continuation(flowPath(chB)+"&consent_verifier=v-B"), nil, nil)
	if n := csrfNames(b); len(n) != 0 {
		t.Fatalf("B ended with an error: %v left", n)
	}
}
