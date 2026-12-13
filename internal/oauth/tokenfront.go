package oauth

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/craftsman-apps/ambit/internal/refusal"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// tokenBodyMax is the largest body of a token or revoke request that the front passes on. A real request is a few hundred
// bytes (a code, a verifier, a redirect address, a client ID); a revoked access token is a JWT of a few KiB at most.
const tokenBodyMax = 32 << 10

var mTokenFront = promauto.NewCounterVec(prometheus.CounterOpts{Name: "ambit_auth_token_refused_total",
	Help: "Token and revoke requests refused before Hydra, by reason."}, []string{"reason"})

// tokenFront is the front of Hydra's /oauth2/token and /oauth2/revoke, as authorize is the front of /oauth2/auth. Ambit's
// clients use the client authentication methods none and client_secret_basic, so a request that carries a client assertion
// (client_assertion, client_assertion_type) or a grant assertion (assertion) is refused here: Hydra would parse that JWT
// before it looks up the client, and a crafted one costs it a lot of work. A revoke request whose token is a JWS that
// carries a key in its header (jwk) is refused for the same reason. The body is limited. Everything else is passed on
// unchanged (the body bytes, the query and the headers that the OAuth endpoints use), and so is Hydra's answer.
func (s *Server) tokenFront(w http.ResponseWriter, r *http.Request) {
	refuse := func(status int, reason, code, msg string) {
		mTokenFront.WithLabelValues(reason).Inc()
		s.log().Info("token request refused", "reason", reason, "path", r.URL.Path)
		s.refuseAt(r, refusal.OAuthToken, reason, status)
		oauthError(w, status, code, msg)
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" {
		refuse(http.StatusBadRequest, "content_type", "invalid_request", "the request must be application/x-www-form-urlencoded")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, tokenBodyMax))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			refuse(http.StatusRequestEntityTooLarge, "body_size", "invalid_request", "the request is too large")
		} else {
			refuse(http.StatusBadRequest, "body", "invalid_request", "the request body cannot be read")
		}
		return
	}
	if reason, msg := checkTokenRequest(r.URL.Path, r.URL.RawQuery, body); reason != "" {
		refuse(http.StatusBadRequest, reason, "invalid_request", msg)
		return
	}
	target := s.HydraPub + r.URL.Path
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, bytes.NewReader(body))
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "bad request")
		return
	}
	// The headers of the OAuth endpoints: the form, and the client's Basic credentials. Nothing else of the caller's request
	// (no cookie, no forwarded address, no trace or baggage header) reaches Hydra.
	for _, h := range []string{"Content-Type", "Authorization", "Accept", "User-Agent"} {
		if v := r.Header.Values(h); len(v) > 0 {
			req.Header[h] = v
		}
	}
	req.Header.Set("X-Forwarded-Proto", "https") // the Gateway ends TLS: Hydra must know the request came in over HTTPS
	resp, err := s.front.Do(req)
	if err != nil {
		s.log().Error("token: Hydra did not answer")
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "the authorization server is not available")
		return
	}
	defer resp.Body.Close()
	for k, v := range resp.Header {
		if k == "Content-Length" {
			continue
		}
		w.Header()[k] = v
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 1<<20))
}

// checkTokenRequest returns a short reason (a metric label) and a message for a token or revoke request that is refused, or "".
// It reads the parameters the way Hydra does (Go's form parser, the body and the query); a parameter that cannot be read is refused.
func checkTokenRequest(path, rawQuery string, body []byte) (string, string) {
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return "bad_form", "the request body is not a valid form"
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "bad_form", "the request address has an invalid query"
	}
	for _, v := range []url.Values{form, query} {
		if v.Has("client_assertion") || v.Has("client_assertion_type") {
			return "client_assertion", "client assertions are not supported: use client_secret_basic or none"
		}
		if v.Has("assertion") {
			return "assertion", "assertion grants are not supported"
		}
		if path == "/oauth2/revoke" {
			for _, tok := range v["token"] {
				if jwsWithKey(tok) {
					return "jwk_header", "the token is not one that this server issued"
				}
			}
		}
	}
	return "", ""
}

// jwsWithKey reports whether tok is something a JWS parser (go-jose, which Hydra uses) would take, other than a plain JWS
// with a header it can read and no key in it: the JSON serialization (it starts with "{"; a parser skips white space first),
// a compact JWS whose header is not readable, and a compact JWS whose header has a jwk member (names are compared without
// regard to case, so a reader with another rule cannot be fooled). Hydra's own tokens are opaque (one dot) or compact JWTs
// with the header {alg, kid, typ}, so none of them is refused.
func jwsWithKey(tok string) bool {
	t := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, tok)
	if strings.HasPrefix(t, "{") {
		return true
	}
	if strings.Count(t, ".") != 2 {
		return false
	}
	head, _, _ := strings.Cut(t, ".")
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(head, "="))
	if err != nil {
		return true
	}
	var h map[string]json.RawMessage
	if json.Unmarshal(raw, &h) != nil {
		return true
	}
	for k := range h {
		if strings.EqualFold(k, "jwk") {
			return true
		}
	}
	return false
}
