package oauth

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/craftsman-apps/ambit/internal/refusal"
)

// tokenBodyMax is the largest body of a token or revoke request that the front passes on. A real request is a few hundred
// bytes (a code, a verifier, a redirect address, a client ID); a revoked access token is a JWT of a few KiB at most.
const tokenBodyMax = 32 << 10

// tokenContentType is the only media type that the front accepts, and the Content-Type value that it sends to Hydra for it: the caller's own
// header (its spelling, its parameters) is checked and not passed on.
const tokenContentType = "application/x-www-form-urlencoded"

// PublicFront is the container hydra-public of each Hydra pod: it listens on Hydra's public port (4444) and Hydra itself listens
// on the pod's loopback address, so nothing reaches Hydra's public API without passing here. It is the front of Hydra's
// /oauth2/token and /oauth2/revoke, as authorize is the front of /oauth2/auth. Ambit's clients use the client authentication
// methods none and client_secret_basic, so a request that carries a client assertion (client_assertion, client_assertion_type)
// or a grant assertion (assertion) is refused here: Hydra would parse that JWT before it looks up the client, and a crafted one
// costs it a lot of work. A revoke request whose token is a JWS that carries a key in its header (jwk) is refused for the same
// reason. The body is limited. Everything else on those two paths is passed on unchanged (the body bytes, the query and the
// headers that the OAuth endpoints use: Authorization, Accept and User-Agent; Content-Type is sent as a fixed value, see tokenContentType), and so is Hydra's answer. Every other request (the health endpoints for the kubelet,
// the key set of the Gateway's token check, ambit-auth's authorize front) is passed on as it is, without the baggage header; any other request
// answers 404.
//
// Each refusal is recorded like ambit-auth's refusals (area oauth-token): the reason, the caller's address as the Gateway wrote
// it, and the OAuth client ID when the request names one. Never the token, the assertion or any other value of the request.
type PublicFront struct {
	Hydra    *url.URL // Hydra's public API in this pod (loopback)
	Refusals *refusal.Recorder
	Log      *slog.Logger // nil: slog.Default()
	Client   *http.Client // nil: a client with a 15 second timeout that does not follow redirects

	once  sync.Once
	proxy *httputil.ReverseProxy
}

func (f *PublicFront) log() *slog.Logger {
	if f.Log != nil {
		return f.Log
	}
	return slog.Default()
}

// Handler is the front's HTTP handler.
func (f *PublicFront) Handler() http.Handler {
	f.once.Do(func() {
		if f.Client == nil {
			f.Client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		}
		f.proxy = &httputil.ReverseProxy{
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(f.Hydra)
				pr.Out.Header.Del("Baggage")
				// Rewrite mode drops the caller's X-Forwarded-* headers; Hydra needs the proto (ambit-auth and the Gateway set it).
				if v := pr.In.Header.Get("X-Forwarded-Proto"); v != "" {
					pr.Out.Header.Set("X-Forwarded-Proto", v)
				}
			},
			// Not the default error log: it quotes the address, and the query holds Hydra's challenges.
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				f.log().Error("hydra public front: Hydra did not answer", "path", r.URL.Path)
				http.Error(w, "Hydra did not answer", http.StatusBadGateway)
			},
		}
	})
	return http.HandlerFunc(f.serve)
}

// passed are the requests that go to Hydra as they are: the kubelet's and the Gateway's health checks, the key list, and ambit-auth's
// authorize front. Every other path answers 404, whatever its spelling: Hydra reads a path with a trailing slash like the one without,
// so a list of what is checked would be a list of spellings; a list of what passes is not.
var passed = map[string]bool{"/health/ready": true, "/health/alive": true, "/.well-known/jwks.json": true, "/oauth2/auth": true}

func (f *PublicFront) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	// the token and revoke paths with any number of trailing slashes (and no other spelling) are what Hydra routes to its handlers
	switch strings.TrimRight(path, "/") {
	case "/oauth2/token", "/oauth2/revoke":
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "use POST")
			return
		}
		r.URL.Path, r.URL.RawPath = strings.TrimRight(path, "/"), ""
		f.token(w, r)
	default:
		if !passed[path] || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			http.NotFound(w, r)
			return
		}
		f.proxy.ServeHTTP(w, r)
	}
}

func (f *PublicFront) token(w http.ResponseWriter, r *http.Request) {
	var client string
	refuse := func(status int, reason, msg string) {
		f.log().Info("token request refused", "reason", reason, "path", r.URL.Path)
		key, _ := ClientKeyBits(r, 64)
		if f.Refusals != nil {
			f.Refusals.Refused(refusal.Event{Area: refusal.OAuthToken, Reason: strings.ReplaceAll(reason, "_", "-"), Source: key, Client: client, Status: status})
		}
		oauthError(w, status, "invalid_request", msg)
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != tokenContentType {
		refuse(http.StatusBadRequest, "content_type", "the request must be application/x-www-form-urlencoded")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, tokenBodyMax))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			refuse(http.StatusRequestEntityTooLarge, "body_size", "the request is too large")
		} else {
			refuse(http.StatusBadRequest, "body", "the request body cannot be read")
		}
		return
	}
	client = requestClientID(r, body)
	if reason, msg := checkTokenRequest(r.URL.Path, r.URL.RawQuery, body); reason != "" {
		refuse(http.StatusBadRequest, reason, msg)
		return
	}
	target := f.Hydra.String() + r.URL.Path
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, bytes.NewReader(body))
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "bad request")
		return
	}
	// The headers of the OAuth endpoints: the form type (a fixed value, not the caller's header), and the client's Basic credentials, Accept and
	// User-Agent as the caller sent them. Nothing else of the caller's request (no cookie, no forwarded address, no trace or baggage header) reaches Hydra.
	req.Header.Set("Content-Type", tokenContentType)
	for _, h := range []string{"Authorization", "Accept", "User-Agent"} {
		if v := r.Header.Values(h); len(v) > 0 {
			req.Header[h] = v
		}
	}
	req.Header.Set("X-Forwarded-Proto", "https") // the Gateway ends TLS: Hydra must know the request came in over HTTPS
	resp, err := f.Client.Do(req)
	if err != nil {
		f.log().Error("token: Hydra did not answer")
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

// clientIDForm is the shape of the client IDs that Hydra makes (a UUID): the only IDs that a record repeats.
var clientIDForm = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// requestClientID is the OAuth client ID that a token or revoke request names (the client_id field, or the user name of the Basic
// credentials), for the record of a refusal. The request is not authenticated yet and may be made up, and a caller may have put a key
// or a token in that field: only a UUID, which is what Hydra makes for the clients of ambit-auth, is repeated; any other value is "(not shown)".
func requestClientID(r *http.Request, body []byte) string {
	id := ""
	if form, err := url.ParseQuery(string(body)); err == nil {
		id = form.Get("client_id")
	}
	if id == "" {
		if u, _, ok := r.BasicAuth(); ok {
			id, _ = url.QueryUnescape(u)
		}
	}
	if id == "" {
		return ""
	}
	if !clientIDForm.MatchString(id) {
		return "(not shown)"
	}
	return id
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
