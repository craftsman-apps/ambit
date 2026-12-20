package oauth

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/refusal"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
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
	(&PublicFront{Hydra: u, Resource: resource, Refusals: e.srv.Refusals}).Handler().ServeHTTP(w, r) // e.srv.Refusals: set by e.records()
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
		(&PublicFront{Hydra: u, Resource: resource, Refusals: e.srv.Refusals}).Handler().ServeHTTP(w, r)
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
	front := (&PublicFront{Hydra: u, Resource: resource}).Handler()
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
	authQuery := strings.TrimPrefix(validAuthPath(""), "/oauth2/auth?")
	front.ServeHTTP(w, httptest.NewRequest("GET", validAuthPath(""), nil))
	if w.Code != 302 || e.hydra.lastAuth != authQuery {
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

// #908: on /oauth2/token only the grants that Ambit uses pass (the list Grants); every other grant, none, and more than one are refused
// before Hydra, with a record.
func TestTokenFrontPassesOnlyTheGrantsOfAmbit(t *testing.T) {
	for _, g := range Grants {
		e := newEnv(t)
		if w := e.token("POST", "/oauth2/token", formType, "grant_type="+g+"&client_id=c1&code=ory_ac_a.b", nil); w.Code != 200 || e.hydra.tokenCalls != 1 {
			t.Errorf("grant %s: HTTP %d, %d Hydra calls", g, w.Code, e.hydra.tokenCalls)
		}
	}
	if fmt.Sprint(Grants) != "[authorization_code refresh_token]" {
		t.Fatalf("Grants is %v: the metadata and the registration use it, and a change is a change of the public API", Grants)
	}
	for _, tc := range []struct{ name, path, body string }{
		{"client_credentials", "/oauth2/token", "grant_type=client_credentials&client_id=c1"},
		{"password", "/oauth2/token", "grant_type=password&username=a&password=b&client_id=c1"},
		{"implicit", "/oauth2/token", "grant_type=implicit&client_id=c1"},
		{"device code", "/oauth2/token", "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Adevice_code&device_code=x&client_id=c1"},
		{"token exchange", "/oauth2/token", "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Atoken-exchange&subject_token=x"},
		{"no grant", "/oauth2/token", "client_id=c1&code=x"},
		{"an empty grant", "/oauth2/token", "grant_type=&client_id=c1"},
		{"another letter case", "/oauth2/token", "grant_type=Authorization_Code&client_id=c1"},
		{"a space after the name", "/oauth2/token", "grant_type=refresh_token%20&refresh_token=x"},
		{"a made-up grant", "/oauth2/token", "grant_type=x"},
		{"two grants, the second not allowed", "/oauth2/token", "grant_type=refresh_token&grant_type=password&refresh_token=x"},
		{"two grants, the first not allowed", "/oauth2/token", "grant_type=password&grant_type=refresh_token&refresh_token=x"},
		{"the same grant twice", "/oauth2/token", "grant_type=refresh_token&grant_type=refresh_token&refresh_token=x"},
		{"a grant in the query only", "/oauth2/token?grant_type=refresh_token", "refresh_token=x"},
		{"a second grant in the query", "/oauth2/token?grant_type=password", "grant_type=refresh_token&refresh_token=x"},
		{"with the path spelled with a slash", "/oauth2/token/", "grant_type=client_credentials"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			got := e.records()
			w := e.token("POST", tc.path, formType, tc.body, nil)
			if w.Code != 400 || !strings.Contains(w.Body.String(), `"error":"invalid_request"`) || e.hydra.tokenCalls != 0 {
				t.Fatalf("HTTP %d %q, %d Hydra calls", w.Code, w.Body.String(), e.hydra.tokenCalls)
			}
			wantRecord(t, got, map[string]string{"ambit.refusal.area": refusal.OAuthToken, "ambit.refusal": "grant-type", "ambit.refusal.status": "400"})
		})
	}
	// the revoke endpoint has no grant
	e := newEnv(t)
	if w := e.token("POST", "/oauth2/revoke", formType, "token=ory_rt_a.b&client_id=c1", nil); w.Code != 200 {
		t.Errorf("revoke: HTTP %d", w.Code)
	}
}

// #908: a request to /oauth2/auth that ambit-auth refuses is refused by the front with the same status and body, before Hydra, and with a
// record of the same area and reason.
func TestPublicFrontChecksAuthorizeLikeAmbitAuth(t *testing.T) {
	q := func(mod func(url.Values)) string {
		v, _ := url.ParseQuery(strings.TrimPrefix(validAuthPath(""), "/oauth2/auth?"))
		mod(v)
		return "/oauth2/auth?" + v.Encode()
	}
	for name, target := range map[string]string{
		"a repeated parameter": q(func(v url.Values) { v.Add("state", "other") }),
		"a request object":     q(func(v url.Values) { v.Set("request", "x.y.z") }),
		"a request URI":        q(func(v url.Values) { v.Set("request_uri", "https://evil.example/r") }),
		"id_token_hint":        q(func(v url.Values) { v.Set("id_token_hint", "x.y.z") }),
		"response_type token":  q(func(v url.Values) { v.Set("response_type", "token") }),
		"no PKCE":              q(func(v url.Values) { v.Del("code_challenge"); v.Del("code_challenge_method") }),
		"PKCE plain":           q(func(v url.Values) { v.Set("code_challenge_method", "plain") }),
		"response_mode":        q(func(v url.Values) { v.Set("response_mode", "fragment") }),
		"no client":            q(func(v url.Values) { v.Del("client_id") }),
		"no redirect address":  q(func(v url.Values) { v.Del("redirect_uri") }),
		"another resource":     q(func(v url.Values) { v.Set("resource", "https://evil.example/mcp") }),
		"two resources":        q(func(v url.Values) { v.Add("resource", resource) }),
		"no resource":          q(func(v url.Values) { v.Del("resource") }),
		"a scope of another":   q(func(v url.Values) { v.Set("scope", "mcp admin") }),
		"no query":             "/oauth2/auth",
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			u, _ := url.Parse(e.hsrv.URL)
			frontRecords := e.records()
			front := (&PublicFront{Hydra: u, Resource: resource, Refusals: e.srv.Refusals}).Handler()
			r := httptest.NewRequest("GET", target, nil)
			r.Header.Set(ClientAddrHeader, "203.0.113.7")
			fw := httptest.NewRecorder()
			front.ServeHTTP(fw, r)
			if e.hydra.lastAuth != "" {
				t.Fatalf("the front passed the request to Hydra: %q", e.hydra.lastAuth)
			}
			// the same request to ambit-auth
			authRecords := e.records()
			aw := e.browser().do("GET", target, nil, nil)
			if aw.Code != 400 || fw.Code != aw.Code || fw.Body.String() != aw.Body.String() {
				t.Fatalf("ambit-auth: %d %q, front: %d %q", aw.Code, aw.Body.String(), fw.Code, fw.Body.String())
			}
			f, a := (*frontRecords)[0], (*authRecords)[0]
			for _, k := range []string{"ambit.refusal.area", "ambit.refusal", "ambit.refusal.status", "ambit.refusal.source"} {
				if f[k] != a[k] || f[k] == "" {
					t.Errorf("%s: front %q, ambit-auth %q", k, f[k], a[k])
				}
			}
			if f["ambit.refusal.area"] != refusal.OAuthAuthorize {
				t.Errorf("area %q", f["ambit.refusal.area"])
			}
		})
	}
	// the other direction: what ambit-auth passes on (it sends the checked query, with the scope added) passes the front
	e := newEnv(t)
	got := e.records()
	u, _ := url.Parse(e.hsrv.URL)
	front := (&PublicFront{Hydra: u, Resource: resource, Refusals: e.srv.Refusals}).Handler()
	for _, extra := range []string{"", "&login_verifier=abc", "&consent_verifier=abc", "&prompt=none&nonce=n"} {
		w := httptest.NewRecorder()
		front.ServeHTTP(w, httptest.NewRequest("GET", validAuthPath(extra), nil))
		if w.Code != 302 {
			t.Errorf("a request that ambit-auth passes on (%q): HTTP %d", extra, w.Code)
		}
	}
	if len(*got) != 0 {
		t.Errorf("records for requests that passed: %v", *got)
	}
}

// #908: more requests in progress than the limit get 503, are not passed on, and are counted in a record; the health checks are always
// answered; and the slots are free again when the requests end.
func TestPublicFrontLimitsTheRequestsInProgress(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 8)
	hydra := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/jwks.json" {
			entered <- struct{}{}
			<-release
		}
		w.WriteHeader(200)
	}))
	defer hydra.Close()
	u, _ := url.Parse(hydra.URL)
	var mu sync.Mutex
	var recs []map[string]string
	rec := &refusal.Recorder{Send: func(r *logspb.LogRecord) {
		m := map[string]string{}
		for _, kv := range r.Attributes {
			m[kv.Key] = kv.Value.GetStringValue()
		}
		mu.Lock()
		recs = append(recs, m)
		mu.Unlock()
	}}
	front := (&PublicFront{Hydra: u, Resource: resource, Refusals: rec, MaxInFlight: 2}).Handler()
	do := func(method, path, ctype, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", ctype)
		r.Header.Set(ClientAddrHeader, "203.0.113.7")
		w := httptest.NewRecorder()
		front.ServeHTTP(w, r)
		return w
	}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); do("GET", "/.well-known/jwks.json", "", "") }()
	}
	<-entered
	<-entered // both slots are in use
	for _, tc := range [][3]string{{"POST", "/oauth2/token", "grant_type=refresh_token&refresh_token=x"}, {"POST", "/oauth2/revoke", "token=x"}, {"GET", validAuthPath(""), ""}, {"GET", "/.well-known/jwks.json", ""}} {
		w := do(tc[0], tc[1], formType, tc[2])
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "temporarily_unavailable") {
			t.Errorf("%s %s over the limit: HTTP %d %q", tc[0], tc[1], w.Code, w.Body.String())
		}
	}
	for _, p := range []string{"/health/ready", "/health/alive"} {
		if w := do("GET", p, "", ""); w.Code != 200 {
			t.Errorf("%s while the limit is reached: HTTP %d", p, w.Code)
		}
	}
	mu.Lock()
	n := len(recs)
	first := recs[0]
	mu.Unlock()
	if n != 4 || first["ambit.refusal.area"] != refusal.OAuthLimit || first["ambit.refusal"] != "in-progress" || first["ambit.refusal.status"] != "503" || first["ambit.refusal.source"] != "203.0.113.7" {
		t.Errorf("%d records, the first %v", n, first)
	}
	close(release)
	wg.Wait()
	if w := do("POST", "/oauth2/revoke", formType, "token=x"); w.Code != 200 {
		t.Errorf("after the requests ended: HTTP %d, want the slots free again", w.Code)
	}
}

// #908: each refusal is one log line, whichever way it is recorded; the line names the area and the reason, never the request.
func TestPublicFrontWritesOneLogLinePerRefusal(t *testing.T) {
	e := newEnv(t)
	u, _ := url.Parse(e.hsrv.URL)
	for _, withRecorder := range []bool{true, false} {
		var buf bytes.Buffer
		lg := slog.New(slog.NewTextHandler(&buf, nil))
		f := &PublicFront{Hydra: u, Resource: resource, Log: lg}
		if withRecorder {
			f.Refusals = &refusal.Recorder{Log: lg, Now: func() time.Time { return e.now }}
		}
		h := f.Handler()
		n := 0
		for _, tc := range [][3]string{
			{"POST", "/oauth2/token", "grant_type=password&password=topsecret-value"},
			{"POST", "/oauth2/token", "grant_type=refresh_token&client_assertion=eyJabc.def.ghi"},
			{"POST", "/oauth2/revoke", "token=" + jws(map[string]any{"jwk": 1})},
			{"GET", "/oauth2/auth?response_type=token", ""},
		} {
			r := httptest.NewRequest(tc[0], tc[1], strings.NewReader(tc[2]))
			r.Header.Set("Content-Type", formType)
			r.Header.Set(ClientAddrHeader, "203.0.113.7")
			h.ServeHTTP(httptest.NewRecorder(), r)
			n++
		}
		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		if len(lines) != n {
			t.Errorf("recorder %v: %d log lines for %d refusals:\n%s", withRecorder, len(lines), n, buf.String())
		}
		if strings.Contains(buf.String(), "topsecret") || strings.Contains(buf.String(), "eyJ") {
			t.Errorf("a log line repeats the request:\n%s", buf.String())
		}
	}
}

// #908: a body is never passed on to Hydra with a request that the front passes (Hydra reads the fields of a multipart body too, and the check of
// /oauth2/auth looks at the query only).
func TestPublicFrontDropsTheBodyOfPassedRequests(t *testing.T) {
	var got struct {
		body, ctype, cl, te string
		query, addr         string
	}
	hydra := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.body, got.ctype, got.cl, got.te, got.query = string(b), r.Header.Get("Content-Type"), r.Header.Get("Content-Length"), strings.Join(r.TransferEncoding, ","), r.URL.RawQuery
		got.addr = r.Header.Get(ClientAddrHeader)
		w.WriteHeader(200)
	}))
	defer hydra.Close()
	u, _ := url.Parse(hydra.URL)
	front := (&PublicFront{Hydra: u, Resource: resource}).Handler()
	for _, path := range []string{validAuthPath(""), "/.well-known/jwks.json", "/health/ready"} {
		got.body, got.ctype = "x", "x"
		r := httptest.NewRequest("GET", path, strings.NewReader("--b\r\nContent-Disposition: form-data; name=\"id_token_hint\"\r\n\r\nx.y.z\r\n--b--\r\n"))
		r.Header.Set("Content-Type", "multipart/form-data; boundary=b")
		r.Header.Set(ClientAddrHeader, "203.0.113.7")
		w := httptest.NewRecorder()
		front.ServeHTTP(w, r)
		if got.addr != "" {
			t.Errorf("%s: Hydra got the client address %q", path, got.addr)
		}
		if w.Code != 200 || got.body != "" || got.ctype != "" || (got.cl != "" && got.cl != "0") {
			t.Errorf("%s: HTTP %d, Hydra got body %q, Content-Type %q, Content-Length %q", path, w.Code, got.body, got.ctype, got.cl)
		}
	}
}

// #908: the health requests have places of their own (frontMaxProbes): a caller cannot pile them up, and they do not take the places of the
// token requests.
func TestPublicFrontLimitsTheProbesToo(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, frontMaxProbes+1)
	hydra := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health/ready" {
			entered <- struct{}{}
			<-release
		}
		w.WriteHeader(200)
	}))
	defer hydra.Close()
	u, _ := url.Parse(hydra.URL)
	front := (&PublicFront{Hydra: u, Resource: resource, MaxInFlight: 1}).Handler()
	var wg sync.WaitGroup
	for i := 0; i < frontMaxProbes; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			front.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/health/ready", nil))
		}()
	}
	for i := 0; i < frontMaxProbes; i++ {
		<-entered
	}
	if w := httptest.NewRecorder(); func() int { front.ServeHTTP(w, httptest.NewRequest("GET", "/health/ready", nil)); return w.Code }() != http.StatusServiceUnavailable {
		t.Errorf("a probe over the limit: HTTP %d, want 503", w.Code)
	}
	w := httptest.NewRecorder()
	front.ServeHTTP(w, httptest.NewRequest("GET", "/.well-known/jwks.json", nil))
	if w.Code != 200 {
		t.Errorf("a request that is not a probe while every probe place is in use: HTTP %d", w.Code)
	}
	close(release)
	wg.Wait()
}

// #908: repeated refusals of one kind are written as the recorder writes them (the first five, then a summary every 10 seconds): never two
// lines for one refusal, and never more lines than refusals.
func TestPublicFrontLogLinesUnderRepeatedRefusals(t *testing.T) {
	e := newEnv(t)
	u, _ := url.Parse(e.hsrv.URL)
	var buf bytes.Buffer
	lg := slog.New(slog.NewTextHandler(&buf, nil))
	h := (&PublicFront{Hydra: u, Resource: resource, Log: lg, Refusals: &refusal.Recorder{Log: lg, Now: func() time.Time { return e.now }}}).Handler()
	const n = 12
	for i := 0; i < n; i++ {
		r := httptest.NewRequest("POST", "/oauth2/token", strings.NewReader("grant_type=password"))
		r.Header.Set("Content-Type", formType)
		r.Header.Set(ClientAddrHeader, "203.0.113.7")
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	individual := strings.Count(buf.String(), "msg=refused ")
	if individual != 5 || len(lines) > n || len(lines) != 6 {
		t.Errorf("%d refusals: %d individual lines and %d lines in all, want 5 and 6:\n%s", n, individual, len(lines), buf.String())
	}
}

// #909: ambit-auth sends the caller's address (as the Gateway wrote it) with the authorize request that it passes to Hydra's front, so that a
// refusal there records the caller and not the pod of ambit-auth.
func TestAuthorizeSendsTheClientAddressToHydrasFront(t *testing.T) {
	e := newEnv(t)
	e.hydra.authLoc = "https://auth.example.com/login?login_challenge=x"
	if w := e.browser().do("GET", validAuthPath(""), nil, nil); w.Code >= 500 || e.hydra.authAddr != "203.0.113.7" {
		t.Fatalf("HTTP %d, Hydra's front got the address %q", w.Code, e.hydra.authAddr)
	}
}

// A caller that sends the body of a token request slowly does not take one of the places of the other callers: the body is read before
// the request takes a place, and within frontBodyTimeout.
func TestPublicFrontSlowBodiesDoNotTakeThePlaces(t *testing.T) {
	hydra := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer hydra.Close()
	u, _ := url.Parse(hydra.URL)
	front := httptest.NewServer((&PublicFront{Hydra: u, Resource: resource, MaxInFlight: 1}).Handler())
	defer front.Close()
	for i := 0; i < 5; i++ { // more slow callers than places
		c, err := net.Dial("tcp", front.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		fmt.Fprintf(c, "POST /oauth2/token HTTP/1.1\r\nHost: x\r\nContent-Type: %s\r\nContent-Length: 40\r\n\r\ngrant_type=", formType) // the rest of the body never comes
	}
	time.Sleep(100 * time.Millisecond)
	res, err := http.Get(front.URL + "/.well-known/jwks.json")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Errorf("a request while 5 bodies are slow: HTTP %d, want 200", res.StatusCode)
	}
}
