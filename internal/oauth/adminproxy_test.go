package oauth

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
)

const (
	authSA    = "system:serviceaccount:ambit-system:ambit-auth"
	consoleSA = "system:serviceaccount:ambit-system:ambit-console"
)

// fakeReview is the API server's TokenReview: tokens maps a token to the user name and the audiences it was made for.
type fakeReview struct {
	tokens map[string]struct {
		user string
		aud  []string
	}
	err   error
	calls int
	mu    sync.Mutex
}

func (f *fakeReview) review(_ context.Context, tr *authnv1.TokenReview) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return f.err
	}
	t, ok := f.tokens[tr.Spec.Token]
	if !ok {
		return nil // not authenticated
	}
	var aud []string
	for _, a := range tr.Spec.Audiences {
		for _, b := range t.aud {
			if a == b {
				aud = append(aud, a)
			}
		}
	}
	if len(aud) == 0 {
		return nil // the API server refuses a token that has none of the asked audiences
	}
	tr.Status.Authenticated = true
	tr.Status.User.Username = t.user
	tr.Status.Audiences = aud
	if !strings.HasPrefix(tr.Spec.Token, "unbound-") { // a projected token is bound to its pod
		tr.Status.User.Extra = map[string]authnv1.ExtraValue{podNameExtra: {"ambit-auth-1"}}
	}
	return nil
}

func newFakeReview() *fakeReview {
	f := &fakeReview{tokens: map[string]struct {
		user string
		aud  []string
	}{}}
	f.tokens["auth-token"] = struct {
		user string
		aud  []string
	}{authSA, []string{AdminAudience}}
	f.tokens["console-token"] = struct {
		user string
		aud  []string
	}{consoleSA, []string{AdminAudience}}
	f.tokens["auth-console-aud"] = struct {
		user string
		aud  []string
	}{authSA, []string{"ambit-console"}}
	f.tokens["other-sa"] = struct {
		user string
		aud  []string
	}{"system:serviceaccount:ambit-system:ambit-controller", []string{AdminAudience}}
	f.tokens["unbound-auth"] = struct {
		user string
		aud  []string
	}{authSA, []string{AdminAudience}}
	f.tokens["other-ns"] = struct {
		user string
		aud  []string
	}{"system:serviceaccount:evil:ambit-auth", []string{AdminAudience}}
	return f
}

// hydraBehind is Hydra's admin API behind the proxy: it records what reached it.
type hydraBehind struct {
	got  *http.Request
	body string
	host string // its address
}

func (h *hydraBehind) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.got = r
	b, _ := io.ReadAll(r.Body)
	h.body = string(b)
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/admin/clients" {
		_, _ = w.Write([]byte(`[]`))
		return
	}
	_, _ = w.Write([]byte(`{"keys":[]}`))
}

func newProxy(t *testing.T, rv *fakeReview) (*hydraBehind, *httptest.Server) {
	t.Helper()
	hb := &hydraBehind{}
	hs := httptest.NewServer(hb)
	hb.host = strings.TrimPrefix(hs.URL, "http://")
	t.Cleanup(hs.Close)
	target, _ := url.Parse(hs.URL)
	g := ServiceAccountGuard{Review: rv.review, Audience: AdminAudience, Subjects: []string{authSA, consoleSA}}
	ps := httptest.NewServer(AdminProxy(target, g))
	t.Cleanup(ps.Close)
	return hb, ps
}

func call(t *testing.T, base, method, path, auth, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestAdminProxyRefusesWithoutTheRightToken(t *testing.T) {
	rv := newFakeReview()
	hb, ps := newProxy(t, rv)
	for name, auth := range map[string]string{
		"no header":                 "",
		"not a bearer token":        "Basic YWRtaW46YWRtaW4=",
		"empty bearer":              "Bearer ",
		"unknown token":             "Bearer made-up",
		"the console's audience":    "Bearer auth-console-aud",
		"another service account":   "Bearer other-sa",
		"ambit-auth of another ns":  "Bearer other-ns",
		"not bound to a pod":        "Bearer unbound-auth",
		"a token over 16 KiB":       "Bearer " + strings.Repeat("a", 16<<10+1),
		"lower-case scheme, no tok": "bearer",
	} {
		code, body := call(t, ps.URL, "GET", "/admin/keys/hydra.jwt.access-token", auth, "")
		if code != 401 || hb.got != nil || strings.Contains(body, "keys") {
			t.Errorf("%s: HTTP %d %q, Hydra reached: %v", name, code, body, hb.got != nil)
		}
	}
	// The health paths need the token too: no path is open.
	if code, _ := call(t, ps.URL, "GET", "/health/ready", "", ""); code != 401 || hb.got != nil {
		t.Errorf("health without a token: HTTP %d", code)
	}
}

func TestAdminProxyClosesTheConnectionAfterARefusal(t *testing.T) {
	rv := newFakeReview()
	_, ps := newProxy(t, rv)
	for name, auth := range map[string]string{"no token (401)": "", "unknown token (401)": "Bearer made-up"} {
		req, _ := http.NewRequest("GET", ps.URL+"/admin/keys/hydra.jwt.access-token", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := ps.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 || !resp.Close {
			t.Errorf("%s: HTTP %d, connection closed: %v; want 401 and the connection closed", name, resp.StatusCode, resp.Close)
		}
	}
	rv.err = errors.New("the API server is down")
	req, _ := http.NewRequest("GET", ps.URL+"/admin/keys/hydra.jwt.access-token", nil)
	req.Header.Set("Authorization", "Bearer auth-token")
	resp, err := ps.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 503 || !resp.Close {
		t.Errorf("cannot check: HTTP %d, closed %v; want 503 and the connection closed", resp.StatusCode, resp.Close)
	}
}

func TestAdminProxyPassesAmbitAuthAndTheConsole(t *testing.T) {
	for _, tok := range []string{"auth-token", "console-token"} {
		rv := newFakeReview()
		hb, ps := newProxy(t, rv)
		code, body := call(t, ps.URL, "PUT", "/admin/clients/dcr-1?x=1&y=two", "Bearer "+tok, `{"client_name":"ChatGPT"}`)
		if code != 200 || body != `{"keys":[]}` {
			t.Fatalf("%s: HTTP %d %q", tok, code, body)
		}
		if hb.got.Method != "PUT" || hb.got.URL.Path != "/admin/clients/dcr-1" || hb.got.URL.RawQuery != "x=1&y=two" || hb.body != `{"client_name":"ChatGPT"}` {
			t.Errorf("%s: Hydra got %s %s %q", tok, hb.got.Method, hb.got.URL, hb.body)
		}
		if hb.got.Header.Get("Authorization") != "" {
			t.Errorf("%s: the token reached Hydra", tok)
		}
		if rv.calls != 1 {
			t.Errorf("%s: %d token reviews, want 1", tok, rv.calls)
		}
	}
}

func TestAdminProxyFailsClosedWhenTheAPIServerCannotBeAsked(t *testing.T) {
	rv := newFakeReview()
	rv.err = errors.New("connection refused")
	hb, ps := newProxy(t, rv)
	if code, _ := call(t, ps.URL, "GET", "/admin/keys/x", "Bearer auth-token", ""); code != 503 || hb.got != nil {
		t.Errorf("HTTP %d, Hydra reached: %v", code, hb.got != nil)
	}
}

func TestAdminProxyLimitsTheBody(t *testing.T) {
	hb, ps := newProxy(t, newFakeReview())
	code, _ := call(t, ps.URL, "POST", "/admin/clients", "Bearer auth-token", strings.Repeat("x", 1<<20+1))
	if code == 200 && len(hb.body) > 1<<20 {
		t.Errorf("a body over 1 MiB reached Hydra whole (HTTP %d)", code)
	}
}

func TestHydraAdminSendsTheTokenOfItsFile(t *testing.T) {
	_, ps := newProxy(t, newFakeReview())
	dir := t.TempDir()
	file := filepath.Join(dir, "token")
	if err := os.WriteFile(file, []byte("auth-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &HydraAdmin{Base: ps.URL, TokenFile: file}
	if _, err := h.KeySet(context.Background(), "hydra.jwt.access-token"); err != nil {
		t.Fatalf("with the token: %v", err)
	}
	// every admin call sends it, also the paged list of clients (the clean-up of unused clients)
	if err := h.ListClients(context.Background(), func(Client) error { return nil }); err != nil {
		t.Fatalf("list clients with the token: %v", err)
	}
	// The kubelet replaces the file: the next call reads the new token.
	if err := os.WriteFile(file, []byte("made-up"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.KeySet(context.Background(), "hydra.jwt.access-token"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("with a refused token: %v", err)
	}
	// A missing file is a clear error, and nothing is sent.
	h.TokenFile = filepath.Join(dir, "missing")
	if _, err := h.KeySet(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("missing token file: %v", err)
	}
	// Without a token file nothing is added (tests, and Hydra on loopback in the same pod).
	h = &HydraAdmin{Base: ps.URL}
	if _, err := h.KeySet(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("no token file: %v", err)
	}
}

// guardCall sends one request with the token through the guard g to a handler that answers 200.
func guardCall(h http.Handler, token string) int {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/admin/clients", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	h.ServeHTTP(w, r)
	return w.Code
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
}

// The guard keeps an accepted review for a short time (the callers send the same token for an hour, on every admin call), so a
// burst of calls does not become a burst of TokenReviews. A refusal or an error is never kept.
func TestGuardKeepsAnAcceptedReviewOnly(t *testing.T) {
	rv := newFakeReview()
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	g := ServiceAccountGuard{Review: rv.review, Audience: AdminAudience, Subjects: []string{authSA, consoleSA}, Now: func() time.Time { return now }}
	h := g.Wrap(okHandler())
	for i := 0; i < 5; i++ {
		if c := guardCall(h, "auth-token"); c != 200 {
			t.Fatalf("call %d: HTTP %d", i, c)
		}
	}
	if rv.calls != 1 {
		t.Fatalf("5 calls with one accepted token made %d TokenReviews, want 1", rv.calls)
	}
	// a refused token is reviewed every time
	for i := 0; i < 3; i++ {
		if c := guardCall(h, "other-sa"); c != 401 {
			t.Fatalf("refused token: HTTP %d", c)
		}
	}
	if rv.calls != 4 {
		t.Fatalf("3 calls with a refused token: %d TokenReviews in all, want 4", rv.calls)
	}
	// an error of the API server is not kept: the next call asks again and passes
	rv.err = errors.New("api server down")
	if c := guardCall(h, "console-token"); c != 503 {
		t.Fatalf("API server down: HTTP %d", c)
	}
	rv.err = nil
	if c := guardCall(h, "console-token"); c != 200 || rv.calls != 6 {
		t.Fatalf("after the error: HTTP %d, %d TokenReviews, want 200 and 6", c, rv.calls)
	}
	// the kept review ends after guardKeep: the token is reviewed again
	now = now.Add(guardKeep + time.Second)
	if c := guardCall(h, "auth-token"); c != 200 || rv.calls != 7 {
		t.Fatalf("after %v: HTTP %d, %d TokenReviews, want 200 and 7", guardKeep, c, rv.calls)
	}
}

// A token that expires before guardKeep is kept only until it expires (exp of the token).
func TestGuardKeepsAReviewNoLongerThanTheToken(t *testing.T) {
	rv := newFakeReview()
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, now.Add(5*time.Second).Unix())))
	tok := "eyJhbGciOiJSUzI1NiJ9." + payload + ".c2ln"
	rv.tokens[tok] = struct {
		user string
		aud  []string
	}{authSA, []string{AdminAudience}}
	g := ServiceAccountGuard{Review: rv.review, Audience: AdminAudience, Subjects: []string{authSA}, Now: func() time.Time { return now }}
	h := g.Wrap(okHandler())
	guardCall(h, tok)
	guardCall(h, tok)
	if rv.calls != 1 {
		t.Fatalf("kept review not used: %d TokenReviews", rv.calls)
	}
	now = now.Add(6 * time.Second)
	guardCall(h, tok)
	if rv.calls != 2 {
		t.Fatalf("a review was kept past the token's expiry: %d TokenReviews, want 2", rv.calls)
	}
}

// Many calls at the same time with a valid token all pass.
func TestGuardManyCallsAtOnce(t *testing.T) {
	rv := newFakeReview()
	h := ServiceAccountGuard{Review: rv.review, Audience: AdminAudience, Subjects: []string{authSA, consoleSA}}.Wrap(okHandler())
	var wg sync.WaitGroup
	codes := make([]int, 200)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tok := "auth-token"
			if i%2 == 1 {
				tok = "console-token"
			}
			codes[i] = guardCall(h, tok)
		}(i)
	}
	wg.Wait()
	for i, c := range codes {
		if c != 200 {
			t.Fatalf("call %d: HTTP %d", i, c)
		}
	}
}

// guardCallFrom is guardCall from one source address.
func guardCallFrom(h http.Handler, token, addr string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/admin/clients", nil)
	r.RemoteAddr = addr + ":40000"
	r.Header.Set("Authorization", "Bearer "+token)
	h.ServeHTTP(w, r)
	return w
}

// #880: the API server answers "authenticated" but lists no audience: the guard refuses it, and keeps nothing.
func TestGuardRefusesAnAuthenticatedReviewWithNoAudience(t *testing.T) {
	calls := 0
	review := func(_ context.Context, tr *authnv1.TokenReview) error {
		calls++
		tr.Status.Authenticated = true
		tr.Status.User.Username = authSA
		tr.Status.User.Extra = map[string]authnv1.ExtraValue{podNameExtra: {"ambit-auth-1"}}
		return nil // no tr.Status.Audiences
	}
	reached := false
	h := ServiceAccountGuard{Review: review, Audience: AdminAudience, Subjects: []string{authSA}}.Wrap(
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	for i := 0; i < 2; i++ {
		if c := guardCall(h, "any-token"); c != 401 || reached {
			t.Fatalf("call %d: HTTP %d, handler reached: %v", i, c, reached)
		}
	}
	if calls != 2 {
		t.Fatalf("%d reviews for 2 calls: a refusal must not be kept", calls)
	}
}

// rawRequest sends the bytes as they are (the Go client cannot write an absolute-form URI to a server, a second Authorization
// header or a CONNECT with a path) and returns the status line.
func rawRequest(t *testing.T, base, request string) string {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(conn).ReadString('\n')
	return strings.TrimSpace(line)
}

// #880: only the first Authorization header counts, and none of them reaches Hydra.
func TestAdminProxyWithSeveralAuthorizationHeaders(t *testing.T) {
	hb, ps := newProxy(t, newFakeReview())
	two := func(first, second string) string {
		return "GET /admin/clients HTTP/1.1\r\nHost: x\r\nAuthorization: " + first + "\r\nAuthorization: " + second + "\r\nConnection: close\r\n\r\n"
	}
	if st := rawRequest(t, ps.URL, two("Bearer made-up", "Bearer auth-token")); !strings.Contains(st, " 401 ") || hb.got != nil {
		t.Fatalf("a valid token as the second header: %q, Hydra reached: %v", st, hb.got != nil)
	}
	if st := rawRequest(t, ps.URL, two("Bearer auth-token", "Bearer made-up")); !strings.Contains(st, " 200 ") {
		t.Fatalf("a valid first header: %q", st)
	}
	if v := hb.got.Header.Values("Authorization"); len(v) != 0 {
		t.Fatalf("Hydra got Authorization headers: %d", len(v))
	}
}

// #880: whatever the request line, the Host header and the headers say, the request goes only to the fixed target, and the token not.
func TestAdminProxyGoesOnlyToTheFixedTarget(t *testing.T) {
	other := 0
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { other++ }))
	defer elsewhere.Close()
	otherHost := strings.TrimPrefix(elsewhere.URL, "http://")
	for name, c := range map[string]struct{ req, path string }{
		"absolute-form URI": {"GET http://" + otherHost + "/admin/clients HTTP/1.1\r\nHost: " + otherHost + "\r\nAuthorization: Bearer auth-token\r\nConnection: close\r\n\r\n", "/admin/clients"},
		"another Host":      {"GET /admin/clients HTTP/1.1\r\nHost: " + otherHost + "\r\nAuthorization: Bearer auth-token\r\nConnection: close\r\n\r\n", "/admin/clients"},
		"X-Forwarded-Host":  {"GET /admin/clients HTTP/1.1\r\nHost: x\r\nX-Forwarded-Host: " + otherHost + "\r\nAuthorization: Bearer auth-token\r\nConnection: close\r\n\r\n", "/admin/clients"},
		"hop-by-hop: Connection names Authorization": {"GET /admin/clients HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer auth-token\r\nConnection: Authorization, X-Hop\r\nX-Hop: 1\r\n\r\n", "/admin/clients"},
		"CONNECT": {"CONNECT " + otherHost + " HTTP/1.1\r\nHost: " + otherHost + "\r\nAuthorization: Bearer auth-token\r\nConnection: close\r\n\r\n", ""},
	} {
		hb, ps := newProxy(t, newFakeReview())
		st := rawRequest(t, ps.URL, c.req)
		if other != 0 {
			t.Fatalf("%s: a request reached another server (%q)", name, st)
		}
		if hb.got == nil {
			if name != "CONNECT" { // Go's server may answer a CONNECT itself: also fine
				t.Errorf("%s: the request did not reach Hydra: %q", name, st)
			}
			continue
		}
		if hb.got.Host != hb.host {
			t.Errorf("%s: Hydra saw the Host %q, want its own address %q", name, hb.got.Host, hb.host)
		}
		if hb.got.Header.Get("Authorization") != "" || hb.got.Header.Get("X-Hop") != "" || hb.got.Header.Get("X-Forwarded-Host") != "" {
			t.Errorf("%s: a header reached Hydra: %v", name, hb.got.Header)
		}
		if hb.got.URL.Host != "" && hb.got.URL.Host != hb.got.Host {
			t.Errorf("%s: Hydra's request names the host %q", name, hb.got.URL.Host)
		}
		if c.path != "" && hb.got.URL.Path != c.path {
			t.Errorf("%s: Hydra got the path %q", name, hb.got.URL.Path)
		}
	}
}

// #880: 50 calls with one new token at the same moment make one TokenReview.
func TestGuardOneReviewForManyCallsWithOneNewToken(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	release := make(chan struct{})
	review := func(_ context.Context, tr *authnv1.TokenReview) error {
		mu.Lock()
		calls++
		mu.Unlock()
		<-release // the API server is slow: every call arrives while the first review runs
		tr.Status.Authenticated = true
		tr.Status.User.Username = authSA
		tr.Status.Audiences = []string{AdminAudience}
		tr.Status.User.Extra = map[string]authnv1.ExtraValue{podNameExtra: {"ambit-auth-1"}}
		return nil
	}
	h := ServiceAccountGuard{Review: review, Audience: AdminAudience, Subjects: []string{authSA}}.Wrap(okHandler())
	var wg sync.WaitGroup
	codes := make([]int, 50)
	for i := range codes {
		wg.Add(1)
		go func() { defer wg.Done(); codes[i] = guardCall(h, "new-token") }()
	}
	time.Sleep(200 * time.Millisecond)
	close(release)
	wg.Wait()
	for i, c := range codes {
		if c != 200 {
			t.Fatalf("call %d: HTTP %d", i, c)
		}
	}
	if calls != 1 {
		t.Fatalf("50 calls with one new token made %d TokenReviews, want 1", calls)
	}
}

// #880: a slow review of one token does not hold up a token that is kept, and one source address that sends many new tokens does not
// hold up the new token of another.
func TestGuardSlowReviewsDoNotBlockOtherCallers(t *testing.T) {
	rv := newFakeReview()
	slow := make(chan struct{})
	review := func(ctx context.Context, tr *authnv1.TokenReview) error {
		if tr.Spec.Token == "slow-token" {
			<-slow
			return nil
		}
		return rv.review(ctx, tr)
	}
	h := ServiceAccountGuard{Review: review, Audience: AdminAudience, Subjects: []string{authSA, consoleSA}}.Wrap(okHandler())
	if c := guardCallFrom(h, "auth-token", "10.0.0.1").Code; c != 200 { // kept now
		t.Fatalf("first call: HTTP %d", c)
	}
	go guardCallFrom(h, "slow-token", "10.0.0.9") // a review that does not end
	time.Sleep(100 * time.Millisecond)
	done := make(chan int, 2)
	go func() { done <- guardCallFrom(h, "auth-token", "10.0.0.1").Code }()
	go func() { done <- guardCallFrom(h, "console-token", "10.0.0.2").Code }() // a new token, from another address
	for i := 0; i < 2; i++ {
		select {
		case c := <-done:
			if c != 200 {
				t.Fatalf("HTTP %d while another review is slow", c)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("a call waited for a slow review of another token")
		}
	}
	close(slow)
}

// #880: the reviews of new tokens are limited for each source address; the limit answers 429 at once, and the refused calls cost
// no review. Another address is not affected.
func TestGuardLimitsReviewsOfNewTokensByAddress(t *testing.T) {
	rv := newFakeReview()
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	h := ServiceAccountGuard{Review: rv.review, Audience: AdminAudience, Subjects: []string{authSA, consoleSA}, Now: func() time.Time { return now }}.Wrap(okHandler())
	busy := 0
	for i := 0; i < 40; i++ {
		w := guardCallFrom(h, fmt.Sprintf("made-up-%d", i), "10.0.0.66")
		switch w.Code {
		case 401:
		case 429:
			busy++
			if w.Header().Get("Retry-After") == "" {
				t.Fatal("429 without Retry-After")
			}
		default:
			t.Fatalf("HTTP %d", w.Code)
		}
	}
	if rv.calls != guardReviewBurst || busy != 40-guardReviewBurst {
		t.Fatalf("40 new tokens from one address: %d reviews (want %d), %d refused as busy (want %d)", rv.calls, guardReviewBurst, busy, 40-guardReviewBurst)
	}
	if c := guardCallFrom(h, "auth-token", "10.0.0.7").Code; c != 200 {
		t.Fatalf("a valid new token from another address: HTTP %d", c)
	}
	// the budget comes back with time
	now = now.Add(2 * time.Second)
	if c := guardCallFrom(h, "console-token", "10.0.0.66").Code; c != 200 {
		t.Fatalf("a valid token from the busy address after 2 seconds: HTTP %d", c)
	}
}

// A caller that leaves while a review runs does not fail the others that wait for the same review.
func TestGuardReviewSurvivesTheFirstCallerLeaving(t *testing.T) {
	release := make(chan struct{})
	review := func(ctx context.Context, tr *authnv1.TokenReview) error {
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		tr.Status.Authenticated = true
		tr.Status.User.Username = authSA
		tr.Status.Audiences = []string{AdminAudience}
		tr.Status.User.Extra = map[string]authnv1.ExtraValue{podNameExtra: {"ambit-auth-1"}}
		return nil
	}
	h := ServiceAccountGuard{Review: review, Audience: AdminAudience, Subjects: []string{authSA}}.Wrap(okHandler())
	ctx, leave := context.WithCancel(context.Background())
	go func() {
		r := httptest.NewRequest("GET", "/x", nil).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer shared-token")
		h.ServeHTTP(httptest.NewRecorder(), r)
	}()
	time.Sleep(100 * time.Millisecond)
	got := make(chan int, 1)
	go func() { got <- guardCall(h, "shared-token") }()
	time.Sleep(100 * time.Millisecond)
	leave()
	time.Sleep(50 * time.Millisecond)
	close(release)
	if c := <-got; c != 200 {
		t.Fatalf("HTTP %d for a call that waited for the review of a caller who left", c)
	}
}

// The console's internal API has three routes behind one guard: a token kept by a call to one route is kept for the others, and the review
// limit of an address is one limit, not one for each route.
func TestGuardMiddlewareSharesItsStateBetweenHandlers(t *testing.T) {
	rv := newFakeReview()
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	mw := ServiceAccountGuard{Review: rv.review, Audience: AdminAudience, Subjects: []string{authSA}, Now: func() time.Time { return now }}.Middleware()
	h1, h2 := mw(okHandler()), mw(okHandler())
	if guardCall(h1, "auth-token") != 200 || guardCall(h2, "auth-token") != 200 || rv.calls != 1 {
		t.Fatalf("one token on two handlers: %d reviews, want 1", rv.calls)
	}
	for i := 0; i < guardReviewBurst; i++ { // half of the burst on each handler, from one address
		h := h1
		if i%2 == 1 {
			h = h2
		}
		guardCallFrom(h, fmt.Sprintf("made-up-%d", i), "10.0.0.66")
	}
	if w := guardCallFrom(h2, "made-up-x", "10.0.0.66"); w.Code != 429 {
		t.Fatalf("the burst of one address is used up on two handlers together: HTTP %d, want 429", w.Code)
	}
}
