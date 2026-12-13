package oauth

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Hydra's CSRF cookies of the login and the consent step. Hydra names them after the client (ory_hydra_login_csrf_<n>), so two
// sign-ins of the same client in one browser would share one, and the second would make the first fail with request_forbidden.
// The authorize front keeps one cookie per sign-in instead: Hydra's name, csrfTagSep and the sign-in's tag. Hydra itself only ever
// sees its own name, with the value of the sign-in that the request belongs to.
var hydraCSRF = []string{"ory_hydra_login_csrf", "ory_hydra_consent_csrf"}

const (
	csrfTagSep  = "__"
	csrfMaxAge  = 600 // seconds: ttl.login_consent_request of Hydra's configuration (charts/ambit/templates/oauth.yaml)
	csrfMaxOpen = 10  // more open sign-ins than this in one browser: a new one removes them (the cookie header stays small)
)

func isHydraCSRF(name string) bool {
	for _, p := range hydraCSRF {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// signInTag names one sign-in by its client and its PKCE challenge. Every request of a sign-in to /oauth2/auth carries both (the
// front checks them, and signs them for the returns from login and consent), so the first request and the returns agree.
func signInTag(q url.Values) string {
	h := sha256.Sum256([]byte(q.Get("client_id") + "\n" + q.Get("code_challenge")))
	return hex.EncodeToString(h[:6])
}

// hydraCookieHeader is the Cookie header for Hydra: this sign-in's CSRF cookies under Hydra's own names, no CSRF cookie of another
// sign-in, and every other cookie as it is. A CSRF cookie with Hydra's own name comes from a sign-in that started before Ambit kept
// one per sign-in: it is passed on unless this sign-in has its own. others are the names of the other sign-ins' CSRF cookies.
func hydraCookieHeader(r *http.Request, tag string) (header string, others []string) {
	cs := r.Cookies()
	mine, seen := map[string]bool{}, false
	for _, c := range cs {
		if isHydraCSRF(c.Name) {
			seen = true
			if base, t, ok := strings.Cut(c.Name, csrfTagSep); ok && t == tag {
				mine[base] = true
			}
		}
	}
	if !seen {
		return strings.Join(r.Header.Values("Cookie"), "; "), nil
	}
	var parts []string
	for _, c := range cs {
		name := c.Name
		if isHydraCSRF(name) {
			base, t, tagged := strings.Cut(name, csrfTagSep)
			switch {
			case tagged && t != tag:
				others = append(others, name)
				continue
			case tagged:
				name = base
			case mine[name]:
				continue
			}
		}
		parts = append(parts, name+"="+c.Value)
	}
	return strings.Join(parts, "; "), others
}

// renameHydraCSRF gives Hydra's CSRF cookies in its answer the name of this sign-in, and a life of at most csrfMaxAge. A removal
// (Max-Age 0 or an expiry in the past) stays a removal, of this sign-in's cookie. Other cookies pass unchanged.
func renameHydraCSRF(set []string, tag string, now time.Time) []string {
	out := make([]string, 0, len(set))
	for _, line := range set {
		c, err := http.ParseSetCookie(line)
		if err != nil || !isHydraCSRF(c.Name) || strings.Contains(c.Name, csrfTagSep) {
			out = append(out, line)
			continue
		}
		c.Name += csrfTagSep + tag
		switch {
		case c.MaxAge < 0 || (!c.Expires.IsZero() && !c.Expires.After(now)):
			c.MaxAge = -1
		case c.MaxAge == 0 || c.MaxAge > csrfMaxAge:
			c.MaxAge = csrfMaxAge
		}
		c.Expires = time.Time{} // Max-Age decides
		out = append(out, c.String())
	}
	return out
}

// usedCSRF are the names of this sign-in's CSRF cookie that Hydra checks in this request: the login cookie on the return from
// the login step (login_verifier), the consent cookie on the return from the consent step (consent_verifier). Hydra does not
// remove them, so the front does, after Hydra's answer. Only the one just checked: two tabs of the same link share a tag, and the
// other tab may still need its cookie of the other step.
func usedCSRF(r *http.Request, q url.Values, tag string) []string {
	base := ""
	switch {
	case q.Has("login_verifier"):
		base = hydraCSRF[0]
	case q.Has("consent_verifier"):
		base = hydraCSRF[1]
	default:
		return nil
	}
	var out []string
	for _, c := range r.Cookies() {
		if n, t, ok := strings.Cut(c.Name, csrfTagSep); ok && t == tag && strings.HasPrefix(n, base) {
			out = append(out, c.Name)
		}
	}
	return out
}

// expireCookies removes cookies that the front set (renameHydraCSRF keeps Hydra's path and flags: Path=/, Secure, HttpOnly, Lax).
func expireCookies(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, (&http.Cookie{Name: n, Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode}).String())
	}
	return out
}
