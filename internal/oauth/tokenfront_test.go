package oauth

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/craftsman-apps/ambit/internal/refusal"
)

const formType = "application/x-www-form-urlencoded"

func jws(header map[string]any) string {
	h, _ := json.Marshal(header)
	return base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"x"}`)) + ".c2ln"
}

// rawJWS is a compact JWS with the header text as given (not marshalled): for a header that is not valid JSON, or that spells a name oddly.
func rawJWS(header string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(header)) + ".e30.c2ln"
}

func (e *env) token(method, path, ctype, body string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if ctype != "" {
		r.Header.Set("Content-Type", ctype)
	}
	r.Header.Set(ClientAddrHeader, "203.0.113.7")
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	u, _ := url.Parse(e.hsrv.URL)
	(&PublicFront{Hydra: u, Refusals: e.srv.Refusals}).Handler().ServeHTTP(w, r) // e.srv.Refusals: set by e.records()
	return w
}

// The normal flows pass: the code exchange of a public client, the refresh of a client with a secret, and the revoke of a refresh token and of an
// access token (a JWT with the header Hydra writes). Hydra gets the body and the query as they came, the client's credentials and the form
// type, the proto header, and nothing else of the caller's request; the caller gets Hydra's answer as it is.
func TestTokenFrontPassesTheNormalFlows(t *testing.T) {
	access := jws(map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"})
	for _, tc := range []struct{ name, path, body, wantBody string }{
		{"code exchange, public client", "/oauth2/token", "grant_type=authorization_code&client_id=c1&code=ory_ac_abc.def&redirect_uri=https%3A%2F%2Fchatgpt.com%2Fcb&code_verifier=" + strings.Repeat("v", 64), `"access_token":"at"`},
		{"refresh, client with a secret", "/oauth2/token", "grant_type=refresh_token&refresh_token=ory_rt_abc.def", `"access_token":"at"`},
		{"revoke a refresh token", "/oauth2/revoke", "token=ory_rt_abc.def&token_type_hint=refresh_token&client_id=c1", ""},
		{"revoke an access token", "/oauth2/revoke", "token=" + access + "&token_type_hint=access_token&client_id=c1", ""},
		{"revoke a token with a JWT-looking value that has other header members", "/oauth2/revoke", "token=" + jws(map[string]any{"alg": "RS256", "kid": "k", "typ": "at+jwt", "x5t": "t"}), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			w := e.token("POST", tc.path, formType+"; charset=utf-8", tc.body, map[string]string{"Authorization": "Basic YzE6c2VjcmV0", "Accept": "application/json",
				"Cookie": "a=b", "Baggage": "k=v", "Traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "X-Forwarded-For": "198.51.100.9"})
			if w.Code != 200 || !strings.Contains(w.Body.String(), tc.wantBody) {
				t.Fatalf("got %d %q", w.Code, w.Body.String())
			}
			got := e.hydra.lastToken
			if e.hydra.tokenCalls != 1 || got.Path != tc.path || got.Body != tc.body {
				t.Errorf("Hydra got %d calls, last %s %q, want 1 call, %s %q", e.hydra.tokenCalls, got.Path, got.Body, tc.path, tc.body)
			}
			if got.Header.Get("Authorization") != "Basic YzE6c2VjcmV0" || got.Header.Get("Content-Type") != formType || got.Header.Get("X-Forwarded-Proto") != "https" {
				t.Errorf("Hydra got headers %v", got.Header)
			}
			for _, h := range []string{"Cookie", "Baggage", "Traceparent", "X-Forwarded-For", ClientAddrHeader} {
				if v := got.Header.Get(h); v != "" {
					t.Errorf("Hydra got %s: %q", h, v)
				}
			}
			if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Pragma") != "no-cache" {
				t.Errorf("the caller's answer lost Hydra's cache headers: %v", w.Header())
			}
		})
	}
}

// The caller's Content-Type header is checked and not passed on: Hydra gets the fixed value for every accepted spelling, and never an extra parameter,
// a different letter case or white space. Every such request still works.
func TestTokenFrontSendsAFixedContentType(t *testing.T) {
	for _, ctype := range []string{
		formType,
		formType + "; charset=utf-8",
		formType + ";charset=ISO-8859-1",
		formType + " ; charset=utf-8 ; boundary=x",
		formType + "; a=b; c=\"d;e\"",
		formType + ";",
		"Application/X-WWW-Form-Urlencoded",
		"APPLICATION/X-WWW-FORM-URLENCODED; CHARSET=UTF-8",
		"  " + formType + "  ",
		"\t" + formType + "\t;\tcharset=utf-8",
	} {
		t.Run(ctype, func(t *testing.T) {
			e := newEnv(t)
			body := "grant_type=refresh_token&refresh_token=ory_rt_abc.def"
			w := e.token("POST", "/oauth2/token", ctype, body, nil)
			if w.Code != 200 || e.hydra.tokenCalls != 1 {
				t.Fatalf("got %d, Hydra calls %d: %q", w.Code, e.hydra.tokenCalls, w.Body.String())
			}
			got := e.hydra.lastToken
			if v := got.Header.Values("Content-Type"); len(v) != 1 || v[0] != formType {
				t.Errorf("Hydra got Content-Type %q, want exactly %q", v, formType)
			}
			if got.Body != body {
				t.Errorf("Hydra got the body %q, want %q", got.Body, body)
			}
		})
	}
	t.Run("a header sent twice", func(t *testing.T) {
		e := newEnv(t)
		r := httptest.NewRequest("POST", "/oauth2/token", strings.NewReader("grant_type=refresh_token&refresh_token=ory_rt_abc.def"))
		r.Header["Content-Type"] = []string{formType + "; charset=utf-8", "text/plain"}
		u, _ := url.Parse(e.hsrv.URL)
		w := httptest.NewRecorder()
		(&PublicFront{Hydra: u, Refusals: e.srv.Refusals}).Handler().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("got %d: %q", w.Code, w.Body.String())
		}
		if v := e.hydra.lastToken.Header.Values("Content-Type"); len(v) != 1 || v[0] != formType {
			t.Errorf("Hydra got Content-Type %q, want exactly %q", v, formType)
		}
	})
}

// Hydra's refusals reach the client unchanged: the status, the error body and the challenge for the client's credentials.
func TestTokenFrontPassesHydrasAnswers(t *testing.T) {
	for _, status := range []int{400, 401, 500} {
		e := newEnv(t)
		e.hydra.tokenStatus = status
		w := e.token("POST", "/oauth2/token", formType, "grant_type=refresh_token&refresh_token=ory_rt_a.b", nil)
		want := "invalid_grant"
		if status == 401 {
			want = "invalid_client"
			if w.Header().Get("WWW-Authenticate") == "" {
				t.Errorf("401: the challenge of Hydra is lost")
			}
		}
		if w.Code != status || !strings.Contains(w.Body.String(), want) {
			t.Errorf("Hydra %d: the caller got %d %q", status, w.Code, w.Body.String())
		}
	}
}

// What Ambit's clients never use is refused before Hydra sees it, and nothing reaches Hydra. Every refusal is counted and recorded
// with the reason (area oauth-token) and the caller's address.
func TestTokenFrontRefusesBeforeHydra(t *testing.T) {
	big := "token=ory_rt_a.b&padding=" + strings.Repeat("x", tokenBodyMax)
	for _, tc := range []struct {
		name, path, ctype, body string
		status                  int
		reason                  string
	}{
		{"client assertion", "/oauth2/token", formType, "grant_type=authorization_code&client_assertion=" + jws(map[string]any{"alg": "RS256"}), 400, "client-assertion"},
		{"client assertion type alone", "/oauth2/token", formType, "grant_type=authorization_code&client_assertion_type=urn%3Aietf%3Aparams%3Aoauth%3Aclient-assertion-type%3Ajwt-bearer", 400, "client-assertion"},
		{"client assertion on revoke", "/oauth2/revoke", formType, "token=ory_rt_a.b&client_assertion=x", 400, "client-assertion"},
		{"assertion grant", "/oauth2/token", formType, "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Ajwt-bearer&assertion=" + jws(map[string]any{"alg": "RS256"}), 400, "assertion"},
		{"assertion twice, the second one", "/oauth2/token", formType, "assertion=&assertion=x", 400, "assertion"},
		{"client assertion in the query", "/oauth2/token?client_assertion=x", formType, "grant_type=refresh_token&refresh_token=ory_rt_a.b", 400, "client-assertion"},
		{"assertion in the query", "/oauth2/token?assertion=x", formType, "grant_type=refresh_token&refresh_token=ory_rt_a.b", 400, "assertion"},
		{"revoke: a JWS with a key in its header", "/oauth2/revoke", formType, "token=" + jws(map[string]any{"alg": "RS256", "jwk": map[string]any{"kty": "RSA", "n": "AQAB", "e": "AQAB", "d": "AQAB"}}), 400, "jwk-header"},
		{"revoke: the member name in capitals", "/oauth2/revoke", formType, "token=" + jws(map[string]any{"alg": "RS256", "JWK": map[string]any{"kty": "RSA"}}), 400, "jwk-header"},
		{"revoke: the member name escaped in JSON", "/oauth2/revoke", formType, "token=" + rawJWS(`{"alg":"RS256","jwk":{"kty":"RSA"}}`), 400, "jwk-header"},
		{"revoke: a JWS with a key, in the query", "/oauth2/revoke?token=" + url.QueryEscape(jws(map[string]any{"alg": "RS256", "jwk": map[string]any{"kty": "RSA"}})), formType, "token=ory_rt_a.b", 400, "jwk-header"},
		{"revoke: a good token first, a bad one second", "/oauth2/revoke", formType, "token=ory_rt_a.b&token=" + jws(map[string]any{"jwk": map[string]any{}}), 400, "jwk-header"},
		{"revoke: the JSON serialization", "/oauth2/revoke", formType, "token=" + url.QueryEscape(`{"payload":"e30","signatures":[{"protected":"e30","signature":"c2ln"}]}`), 400, "jwk-header"},
		{"revoke: white space before the JSON serialization", "/oauth2/revoke", formType, "token=" + url.QueryEscape("\n\t {\"payload\":\"e30\"}"), 400, "jwk-header"},
		{"revoke: a header that is not base64", "/oauth2/revoke", formType, "token=%21%21%21.e30.c2ln", 400, "jwk-header"},
		{"revoke: a header that is not JSON", "/oauth2/revoke", formType, "token=" + rawJWS("not json"), 400, "jwk-header"},
		{"revoke: a header that is a JSON list", "/oauth2/revoke", formType, "token=" + rawJWS(`[{"jwk":1}]`), 400, "jwk-header"},
		{"revoke: padding in the header", "/oauth2/revoke", formType, "token=" + base64.URLEncoding.EncodeToString([]byte(`{"alg":"x","jwk":{}}`)) + ".e30.c2ln", 400, "jwk-header"},
		{"a body of more than the limit", "/oauth2/revoke", formType, big, 413, "body-size"},
		{"not a form: JSON", "/oauth2/token", "application/json", `{"grant_type":"refresh_token"}`, 400, "content-type"},
		{"not a form: no type", "/oauth2/token", "", "grant_type=refresh_token", 400, "content-type"},
		{"form type with a broken parameter", "/oauth2/token", formType + "; charset", "grant_type=refresh_token", 400, "content-type"},
		{"form type with a second type after it", "/oauth2/token", formType + ", text/plain", "grant_type=refresh_token", 400, "content-type"},
		{"not a form: multipart", "/oauth2/token", "multipart/form-data; boundary=x", "--x--", 400, "content-type"},
		{"a form that cannot be read", "/oauth2/token", formType, "grant_type=%zz", 400, "bad-form"},
		{"a semicolon in the form", "/oauth2/token", formType, "grant_type=refresh_token;client_assertion=x", 400, "bad-form"},
		{"a query that cannot be read", "/oauth2/token?a=%zz", formType, "grant_type=refresh_token", 400, "bad-form"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			got := e.records()
			w := e.token("POST", tc.path, tc.ctype, tc.body, nil)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), `"error":"invalid_request"`) {
				t.Fatalf("got %d %q, want %d invalid_request", w.Code, w.Body.String(), tc.status)
			}
			if e.hydra.tokenCalls != 0 {
				t.Errorf("Hydra got %d calls: the request was not refused before it", e.hydra.tokenCalls)
			}
			wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-token", "ambit.refusal": tc.reason, "ambit.refusal.source": "203.0.113.7"})
			for _, v := range (*got)[0] { // reasons and addresses only: nothing of the request
				if strings.Contains(v, "client_assertion") || strings.Contains(v, "eyJ") {
					t.Errorf("the record repeats the request: %v", (*got)[0])
				}
			}
		})
	}
}

// A body at the limit passes; the limit is on the body, so a big header or query is Gateway business.
func TestTokenFrontBodyLimit(t *testing.T) {
	e := newEnv(t)
	body := "token=ory_rt_a.b&padding=" + strings.Repeat("x", tokenBodyMax-len("token=ory_rt_a.b&padding="))
	if len(body) != tokenBodyMax {
		t.Fatal(len(body))
	}
	if w := e.token("POST", "/oauth2/revoke", formType, body, nil); w.Code != 200 || e.hydra.tokenCalls != 1 {
		t.Errorf("a body of exactly the limit: %d, Hydra calls %d", w.Code, e.hydra.tokenCalls)
	}
}

// What is not a token or revoke request passes only if it is on the list: the health endpoints (the kubelet's probes and ambit-auth's
// readiness), the key set and the authorize front. They go to Hydra as they are, without the baggage header and with the proto header.
func TestPublicFrontPassesOnlyTheListed(t *testing.T) {
	e := newEnv(t)
	u, _ := url.Parse(e.hsrv.URL)
	front := (&PublicFront{Hydra: u}).Handler()
	for _, p := range []string{"/health/ready", "/health/alive", "/.well-known/jwks.json"} {
		r := httptest.NewRequest("GET", p+"?x=1", nil)
		r.Header.Set("Baggage", "k=v")
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		front.ServeHTTP(w, r)
		got := e.hydra.lastPass
		if w.Code != 200 || got.Path != p || got.Query != "x=1" || got.Header.Get("Baggage") != "" || got.Header.Get("X-Forwarded-Proto") != "https" || got.Header.Get("Accept") != "application/json" {
			t.Errorf("%s: %d, Hydra got %+v", p, w.Code, got)
		}
	}
	// ambit-auth's authorize front: a GET with its query, and Hydra's redirect and cookies come back as they are
	w := httptest.NewRecorder()
	front.ServeHTTP(w, httptest.NewRequest("GET", "/oauth2/auth?client_id=c1&state=s", nil))
	if w.Code != 302 || e.hydra.lastAuth != "client_id=c1&state=s" {
		t.Errorf("/oauth2/auth: %d, Hydra got %q", w.Code, e.hydra.lastAuth)
	}
	e.hydra.tokenCalls = 0
	for _, tc := range []struct{ method, path string }{
		{"POST", "/health/ready"}, {"GET", "/health/ready/"}, {"GET", "/health/ready//"}, {"GET", "/HEALTH/ready"}, {"GET", "/oauth2/introspect"}, {"POST", "/oauth2/introspect"},
		{"GET", "/userinfo"}, {"POST", "/oauth2/register"}, {"GET", "/.well-known/openid-configuration"}, {"GET", "/oauth2/sessions/logout"}, {"GET", "/oauth2/device/auth"},
		{"GET", "/admin/keys/hydra.jwt.access-token"}, {"GET", "/oauth2/auth/"}, {"GET", "/OAUTH2/token"}, {"POST", "/oauth2/./token"}, {"POST", "/oauth2/x/../token"},
		{"POST", "//oauth2/token"}, {"POST", "/oauth2//token"}, {"GET", "/"}, {"GET", "/oauth2/auth/../../admin/clients"},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader("token=x"))
		r.Header.Set("Content-Type", formType)
		front.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d, want 404", tc.method, tc.path, w.Code)
		}
	}
	if e.hydra.tokenCalls != 0 {
		t.Errorf("Hydra got %d token calls from requests that are not on the list", e.hydra.tokenCalls)
	}
	// the token paths take POST only
	if w := e.token("GET", "/oauth2/token", "", "", nil); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /oauth2/token: %d, want 405", w.Code)
	}
}

// Hydra reads /oauth2/token/ like /oauth2/token, so the front must check both, and Hydra gets the path without the slashes.
func TestTokenFrontChecksTrailingSlashes(t *testing.T) {
	bad := "grant_type=authorization_code&client_assertion=" + jws(map[string]any{"alg": "RS256"})
	for _, path := range []string{"/oauth2/token/", "/oauth2/token//", "/oauth2/revoke/", "/oauth2/%74oken", "/oauth2/%74oken/"} {
		e := newEnv(t)
		if w := e.token("POST", path, formType, bad, nil); w.Code != 400 || e.hydra.tokenCalls != 0 {
			t.Errorf("%s with an assertion: %d, Hydra calls %d", path, w.Code, e.hydra.tokenCalls)
		}
		e = newEnv(t)
		if w := e.token("POST", path, formType, "grant_type=refresh_token&refresh_token=ory_rt_a.b", nil); w.Code != 200 || e.hydra.tokenCalls != 1 || strings.Contains(e.hydra.lastToken.Path, "//") ||
			(e.hydra.lastToken.Path != "/oauth2/token" && e.hydra.lastToken.Path != "/oauth2/revoke") {
			t.Errorf("%s normal request: %d, Hydra calls %d, path %q", path, w.Code, e.hydra.tokenCalls, e.hydra.lastToken.Path)
		}
	}
}

// The record of a refusal has the OAuth client ID when the request names one (the form field, or the user name of the Basic
// credentials), and never the assertion, the token or the secret. An ID that is not a plain short ID is not shown.
func TestPublicFrontRecordsTheClient(t *testing.T) {
	bad := "grant_type=authorization_code&client_assertion=" + jws(map[string]any{"alg": "RS256"})
	for _, tc := range []struct {
		name, body, auth, want string
	}{
		{"field", bad + "&client_id=0b1c2d3e-aaaa-bbbb-cccc-1234567890ab", "", "0b1c2d3e-aaaa-bbbb-cccc-1234567890ab"},
		{"basic", bad, "Basic " + base64.StdEncoding.EncodeToString([]byte("0b1c2d3e-aaaa-bbbb-cccc-1234567890ab:s3cr3t-value")), "0b1c2d3e-aaaa-bbbb-cccc-1234567890ab"},
		{"an API key as the ID", bad + "&client_id=ambit_live_abcdef0123456789", "", "(not shown)"},
		{"a plain name that is not a UUID", bad + "&client_id=c1", "", "(not shown)"},
		{"none", bad, "", ""},
		{"not a plain ID", bad + "&client_id=" + url.QueryEscape("a b<script>"), "", "(not shown)"},
		{"a token as the ID", bad + "&client_id=ory_rt_abc.def", "", "(not shown)"},
		{"too long", bad + "&client_id=" + strings.Repeat("a", 101), "", "(not shown)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			got := e.records()
			hdr := map[string]string{}
			if tc.auth != "" {
				hdr["Authorization"] = tc.auth
			}
			if w := e.token("POST", "/oauth2/token", formType, tc.body, hdr); w.Code != 400 {
				t.Fatalf("got %d", w.Code)
			}
			wantRecord(t, got, map[string]string{"ambit.refusal.area": refusal.OAuthToken, "ambit.refusal": "client-assertion", "ambit.refusal.client": tc.want, "ambit.refusal.source": "203.0.113.7"})
			for k, v := range (*got)[0] {
				if strings.Contains(v, "eyJ") || strings.Contains(v, "s3cr3t") || strings.Contains(v, "ory_rt_") {
					t.Errorf("the record repeats the request in %s: %q", k, v)
				}
			}
		})
	}
}

func TestTokenFrontHydraDown(t *testing.T) {
	e := newEnv(t)
	e.hsrv.Close()
	w := e.token("POST", "/oauth2/token", formType, "grant_type=refresh_token&refresh_token=ory_rt_a.b", nil)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "temporarily_unavailable") {
		t.Errorf("got %d %q", w.Code, w.Body.String())
	}
}

// The JWS check on its own: what Hydra issues passes; what carries a key, or what a parser could read differently, does not.
func TestJWSWithKey(t *testing.T) {
	for tok, want := range map[string]bool{
		"":               false,
		"ory_rt_abc.def": false,
		"ory_at_abc":     false,
		"a.b.c.d.e":      false, // five parts: a JWE, which a signed-token parser refuses at once
		jws(map[string]any{"alg": "RS256", "kid": "k", "typ": "JWT"}): false,
		jws(map[string]any{"alg": "RS256", "jwk": nil}):               true,
		jws(map[string]any{"alg": "RS256", "Jwk": 1}):                 true,
		" " + jws(map[string]any{"alg": "RS256", "jwk": 1}):           true,
		"{}":     true,
		" \r\n{": true,
		"a.b.c":  true, // the header is not base64 of JSON
	} {
		if got := jwsWithKey(tok); got != want {
			t.Errorf("jwsWithKey(%.40q) = %v, want %v", tok, got, want)
		}
	}
}
