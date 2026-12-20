package oauth

import (
	"bytes"
	"cmp"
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
	"slices"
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
// reason. The body is limited, and so is the number of requests in progress (frontMaxInFlight: more get 503). On /oauth2/token only the
// grants of Grants are passed on. Everything else on those two paths is passed on unchanged (the body bytes, the query and the
// headers that the OAuth endpoints use: Authorization, Accept and User-Agent; Content-Type is sent as a fixed value, see tokenContentType), and so is Hydra's answer. Every other request (the health endpoints for the kubelet,
// the key set of the Gateway's token check, ambit-auth's authorize front) is passed on as it is, without the baggage header; any other request
// answers 404.
//
// A request to /oauth2/auth is checked here again the way ambit-auth checks its parameters (CheckAuthorize), with the same answer. The
// signature of a continuation, the sign-in start limit and the login ticket are not checked here (see docs/oauth.md).
//
// Each refusal is recorded like ambit-auth's refusals (area oauth-token, oauth-authorize, or oauth-limit for a request over the limit
// in progress): the reason, the caller's address as the Gateway wrote it, and the OAuth client ID when the request names one. Never
// the token, the assertion or any other value of the request. The record writes the one log line of the refusal.
type PublicFront struct {
	Hydra    *url.URL // Hydra's public API in this pod (loopback)
	Resource string   // the one MCP URL that a token is for (ambit-auth's AMBIT_AUTH_RESOURCE): the check of /oauth2/auth needs it
	Refusals *refusal.Recorder
	Log      *slog.Logger // nil: slog.Default()
	Client   *http.Client // nil: a client with a 15 second timeout that does not follow redirects
	// MaxInFlight is the most requests that are served at once (the health endpoints are not counted); 0 is frontMaxInFlight.
	MaxInFlight int

	once     sync.Once
	proxy    *httputil.ReverseProxy
	inFlight chan struct{} // the requests in progress
	probes   chan struct{} // the health requests in progress: their own places, so a flood cannot take the probes' and a probe flood cannot take the others'
}

// frontMaxInFlight is the default of PublicFront.MaxInFlight. A request holds at most its body (32 KiB) and a few goroutines, so 128
// of them stay far below the container's 64Mi, and a token exchange of 50 ms still allows more than 2,000 a second. The bodies that are
// still being read (5 seconds at most) are not counted in these places: issue #1081 asks for a limit on them.
const frontMaxInFlight = 128

// frontMaxProbes is the most health requests served at once (the kubelet and the Gateway make a few a second): a Hydra that is slow to answer
// them must not let a caller of port 4444 pile up requests without end.
const frontMaxProbes = 16

// frontBodyTimeout is the time a token or revoke request has to send its body (32 KiB at most).
const frontBodyTimeout = 5 * time.Second

func (f *PublicFront) log() *slog.Logger {
	if f.Log != nil {
		return f.Log
	}
	return slog.Default()
}

// Handler is the front's HTTP handler.
func (f *PublicFront) Handler() http.Handler {
	f.once.Do(func() {
		f.inFlight = make(chan struct{}, cmp.Or(f.MaxInFlight, frontMaxInFlight))
		f.probes = make(chan struct{}, frontMaxProbes)
		if f.Client == nil {
			f.Client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		}
		f.proxy = &httputil.ReverseProxy{
			// Hydra is on the pod's loopback address: a Hydra that does not send its headers in 15 s (the time of the token client) is stuck,
			// and the request must not keep its place.
			Transport: &http.Transport{IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: 15 * time.Second},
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

// refuse answers a request that the front does not pass on, and records it (the record writes the pod log line, too: one line for
// each refusal). Without a recorder (tests) the front writes the line itself.
func (f *PublicFront) refuse(w http.ResponseWriter, r *http.Request, ev refusal.Event, oauthCode, msg string) {
	ev.Reason = strings.ReplaceAll(ev.Reason, "_", "-")
	ev.Source, _ = ClientKeyBits(r, 64)
	if f.Refusals != nil {
		f.Refusals.Refused(ev)
	} else {
		f.log().Info("refused", "area", ev.Area, "reason", ev.Reason, "client", ev.Client, "source", ev.Source, "status", ev.Status)
	}
	oauthError(w, ev.Status, oauthCode, msg)
}

func (f *PublicFront) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	tokenPath := strings.TrimRight(path, "/") // the token and revoke paths with any number of trailing slashes (and no other spelling) are what Hydra routes to its handlers
	isToken := tokenPath == "/oauth2/token" || tokenPath == "/oauth2/revoke"
	if isToken && r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "use POST")
		return
	}
	// The body of a token or revoke request is read before the request takes a place, and within a few seconds: a caller that sends it
	// slowly holds a goroutine of its own, not one of the places that the other callers need. (The body is 32 KiB at most.)
	var body []byte
	var bodyErr error
	if isToken {
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(frontBodyTimeout))
		body, bodyErr = io.ReadAll(http.MaxBytesReader(w, r.Body, tokenBodyMax))
	}
	places := f.inFlight
	if path == "/health/ready" || path == "/health/alive" {
		places = f.probes // the probes of the kubelet and the Gateway are answered whatever the other requests do
	}
	select {
	case places <- struct{}{}:
		defer func() { <-places }()
	default:
		w.Header().Set("Retry-After", "1")
		f.refuse(w, r, refusal.Event{Area: refusal.OAuthLimit, Reason: "in-progress", Status: http.StatusServiceUnavailable}, "temporarily_unavailable", "the server is busy")
		return
	}
	if isToken {
		r.URL.Path, r.URL.RawPath = tokenPath, ""
		f.token(w, r, body, bodyErr)
		return
	}
	if !passed[path] || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		http.NotFound(w, r)
		return
	}
	if path == "/oauth2/auth" {
		if reason, msg := CheckAuthorize(r.URL.Query(), f.Resource); reason != "" {
			f.refuse(w, r, refusal.Event{Area: refusal.OAuthAuthorize, Reason: reason, Status: http.StatusBadRequest}, "invalid_request", msg)
			return
		}
	}
	// These are GET and HEAD requests with no body. Hydra reads the form fields of a body too (a multipart body can carry parameters
	// that the check above did not see), so a body is not passed on. The client address that ambit-auth sends to this front is for the
	// record of a refusal only: Hydra does not get it.
	r.Body, r.ContentLength, r.TransferEncoding = http.NoBody, 0, nil
	r.Header.Del("Content-Type")
	r.Header.Del(ClientAddrHeader)
	f.proxy.ServeHTTP(w, r)
}

func (f *PublicFront) token(w http.ResponseWriter, r *http.Request, body []byte, bodyErr error) {
	var client string
	refuse := func(status int, reason, msg string) {
		f.refuse(w, r, refusal.Event{Area: refusal.OAuthToken, Reason: reason, Client: client, Status: status}, "invalid_request", msg)
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != tokenContentType {
		refuse(http.StatusBadRequest, "content_type", "the request must be application/x-www-form-urlencoded")
		return
	}
	if err := bodyErr; err != nil {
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
	if path == "/oauth2/token" {
		// Hydra reads the grant from the body: exactly one value there, and none in the query that a reader with another rule could use
		if g := form["grant_type"]; len(g) != 1 || query.Has("grant_type") || !slices.Contains(Grants, g[0]) {
			return "grant_type", "grant_type must be one of: " + strings.Join(Grants, ", ")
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
