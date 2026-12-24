package console

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// A provider whose token endpoint repeats what it got puts neither the app's client secret, in any form, nor the tokens or
// the code of the request into what Ambit keeps, sends to the gateway or logs: at the exchange of a code and at a renewal,
// also where a long text is cut.
func TestTokenErrorsNeverContainWhatTheProviderEchoes(t *testing.T) {
	const secret = `conn secret/+="x`
	basic := base64.StdEncoding.EncodeToString([]byte("ambit:" + url.QueryEscape(secret)))
	quoted, _ := json.Marshal(secret)
	mustNot := []string{secret, "conn secret", "conn+secret", url.QueryEscape(secret)[:10], string(quoted[1 : len(quoted)-1]), basic[:12], "rt-user01", "the-code-42"}
	for _, padding := range []int{0, 120, 160, 185} {
		echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, s, _ := r.BasicAuth()
			s, _ = url.QueryUnescape(s)
			r.ParseForm()
			if s == "" {
				s = r.PostForm.Get("client_secret")
			}
			q, _ := json.Marshal(s)
			text := strings.Repeat("x", padding) + " " + s + " " + url.QueryEscape(s) + " " + string(q) + " " + r.Header.Get("Authorization") +
				" " + r.PostForm.Get("refresh_token") + " " + r.PostForm.Get("code")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": text, "error_description": text})
		}))
		t.Cleanup(echo.Close)
		saas := newFakeSaaS(t)
		conns, c := connFixture(t, saas)
		connect(t, conns, testAuthOnly(), "user01@example.com", "user01")

		var sec corev1.Secret
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: "ambit-grants", Name: "ambit-conn-jira"}, &sec); err != nil {
			t.Fatal(err)
		}
		sec.Data["clientSecret"] = []byte(secret)
		if err := c.Update(t.Context(), &sec); err != nil {
			t.Fatal(err)
		}
		var conn v1.Connection
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn); err != nil {
			t.Fatal(err)
		}
		conn.Spec.TokenURL = echo.URL + "/token"
		if err := c.Update(t.Context(), &conn); err != nil {
			t.Fatal(err)
		}
		logs := captureLogs(t)
		clean := func(where, text string) {
			t.Helper()
			for _, part := range mustNot {
				if strings.Contains(text, part) {
					t.Errorf("padding %d, %s holds %q: %s", padding, where, part, text)
				}
			}
		}

		// The first exchange of a code.
		connect(t, conns, testAuthOnly(), "user02@example.com", "the-code-42")
		clean("the log of the code exchange", logs.String())

		// A renewal.
		conns.CheckAll(t.Context(), true)
		g, err := conns.Store.GetAny(t.Context(), "user01@example.com", "jira")
		if err != nil || g.State != grantBrokenState || g.Error == "" {
			t.Fatalf("the grant is not broken: %+v %v", g, err)
		}
		clean("the grant", g.Error)
		clean("the log", logs.String())
	}
}

// The console's own sign-in: the library puts the identity provider's answer into its error, which is logged.
func TestSignInLogNeverContainsWhatTheProviderEchoes(t *testing.T) {
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		_, s, _ := r.BasicAuth()
		if s == "" {
			s = r.PostForm.Get("client_secret")
		}
		http.Error(w, s+" "+r.Header.Get("Authorization")+" "+r.PostForm.Get("code")+" "+r.PostForm.Get("code_verifier"), http.StatusBadRequest)
	}))
	t.Cleanup(echo.Close)
	f := newFakeIssuer(t)
	ts, c := newTestServer(t, f)
	testAuth.oauth.Endpoint.TokenURL = echo.URL
	logs := captureLogs(t)
	if r := signIn(t, ts, c, f, false); r.StatusCode != http.StatusBadRequest {
		t.Fatal(r.StatusCode)
	}
	for _, part := range []string{"s3cret", base64.StdEncoding.EncodeToString([]byte("ambit-console:s3cret"))[:12], " abc "} {
		if strings.Contains(logs.String(), part) {
			t.Errorf("the log holds %q: %s", part, logs.String())
		}
	}
	if !strings.Contains(logs.String(), "code exchange") {
		t.Errorf("the failure is not logged: %s", logs.String())
	}
}

// A provider can put what it got into a JSON text, which writes some characters in another way.
func TestClientSecretIsRemovedFromEveryJSONWriting(t *testing.T) {
	const secret = `ab/cd<ef&gh"ij\kl`
	for name, written := range map[string]string{
		"raw":                  secret,
		"HTML characters \\u":  `ab/cd\u003cef\u0026gh\"ij\\kl`,
		"HTML characters kept": `ab/cd<ef&gh\"ij\\kl`,
		"slash escaped":        `ab\/cd<ef&gh\"ij\\kl`,
	} {
		got := redactClient(`{"error_description":"bad secret `+written+`"}`, "client", secret)
		if got != `{"error_description":"bad secret [key]"}` {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// A provider can write what it got as a part of a URL: as a query or a path value, with the hex digits of either case.
func TestProviderTextLosesEveryURLWriting(t *testing.T) {
	const secret, token = `s3cret/a b+c=d`, `rt/x y+z=w`
	written := func(v string) []string {
		q, p := url.QueryEscape(v), url.PathEscape(v)
		low := strings.NewReplacer("%2F", "%2f", "%2B", "%2b", "%3D", "%3d")
		return []string{v, q, p, low.Replace(q), low.Replace(p)}
	}
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		text := strings.Join(append(written(secret), written(token)...), " | ")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant", "error_description": text})
	}))
	t.Cleanup(echo.Close)
	conn := &v1.Connection{Spec: v1.ConnectionSpec{ClientID: "client", TokenURL: echo.URL}}
	_, err := TokenRequest(t.Context(), echo.Client(), conn, secret, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}}, t0)
	var te *TokenError
	if !errors.As(err, &te) {
		t.Fatal(err)
	}
	if want := "[key] | [key] | [key] | [key] | [key] | [key] | [key] | [key] | [key] | [key]"; te.Description != want {
		t.Errorf("%s", te.Description)
	}
}
