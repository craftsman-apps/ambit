package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func authorize(t *testing.T, registered []string, redirect string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", "/authorize?state=s1&redirect_uri="+url.QueryEscape(redirect), nil)
	w := httptest.NewRecorder()
	saasAuthorize(registered)(w, req)
	return w
}

func TestSaasAuthorizeRedirectsToARegisteredURI(t *testing.T) {
	cb := "http://console.localtest.me:8080/connections/callback"
	w := authorize(t, []string{"http://other.example/cb", cb}, cb)
	if w.Code != http.StatusFound {
		t.Fatalf("status %d, want 302", w.Code)
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil || loc.Scheme+"://"+loc.Host+loc.Path != cb || loc.Query().Get("code") != "alice" || loc.Query().Get("state") != "s1" {
		t.Fatalf("Location %q", w.Header().Get("Location"))
	}
}

func TestSaasAuthorizeRefusesOtherURIs(t *testing.T) {
	cb := "http://console.localtest.me:8080/connections/callback"
	for name, tc := range map[string]struct {
		registered []string
		redirect   string
	}{
		"not registered":         {[]string{cb}, "https://evil.example/steal"},
		"same host, other path":  {[]string{cb}, "http://console.localtest.me:8080/other"},
		"prefix of a registered": {[]string{cb}, cb + "/../../x"},
		"empty redirect":         {[]string{cb}, ""},
		"nothing registered":     {nil, cb},
		"empty entry matches":    {[]string{""}, ""},
		"protocol relative":      {[]string{cb}, "//evil.example/x"},
	} {
		w := authorize(t, tc.registered, tc.redirect)
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
			t.Errorf("%s: status %d, Location %q; want 400 and no redirect", name, w.Code, w.Header().Get("Location"))
		}
	}
}
