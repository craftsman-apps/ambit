package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/controller"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const jiraMCP = "https://mcp.jira.test/mcp"

// readerSession is a session of email carrying the person the fixture bound for it.
func readerSession(t *testing.T, tr *ToolReader, email string) Session {
	t.Helper()
	p, _, err := tr.keys().CurrentPerson(t.Context(), email)
	if err != nil || p == "" {
		t.Fatalf("reader fixture has no person for %s: %q %v", email, p, err)
	}
	return Session{Email: email, Person: p}
}

func readerFixture(t *testing.T) (*ToolReader, client.Client, *[]string) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	var conn v1.Connection
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
	conn.Spec.ServerURL = jiraMCP
	_ = c.Update(t.Context(), &conn)
	connect(t, conns, testAuthOnly(), "admin@example.com", "admin")
	connect(t, conns, testAuthOnly(), "user06@example.com", "user06")
	_ = c.Create(t.Context(), &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "jira-mcp", Namespace: testNS, UID: "uid-jira-mcp"},
		Spec: v1.ServerSpec{URL: jiraMCP, Connection: "jira", Transport: "streamable-http"}})
	var mu sync.Mutex
	var used []string
	tr := &ToolReader{Conns: conns, Namespace: testNS, TTL: time.Minute,
		List: func(_ context.Context, _ *http.Client, endpoint, _, bearer string) ([]v1.Tool, error) {
			mu.Lock()
			used = append(used, endpoint+" "+bearer)
			mu.Unlock()
			return []v1.Tool{{Name: "get_issue"}}, nil
		}}
	return tr, c, &used
}

func TestReaderReadsWithOwnGrantOnly(t *testing.T) {
	tr, _, used := readerFixture(t)
	if _, err := tr.Tools(t.Context(), "jira-mcp"); !errors.Is(err, ErrNoReader) {
		t.Fatalf("no reader yet: %v", err)
	}
	if err := tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp"); err != nil {
		t.Fatal(err)
	}
	res, err := tr.Tools(t.Context(), "jira-mcp")
	if err != nil || res.Reader != "admin@example.com" || len(res.Tools) != 1 || (*used)[0] != jiraMCP+" at-admin" {
		t.Fatalf("res %+v err %v used %v", res, err, *used)
	}
	if err := tr.SetReader(t.Context(), readerSession(t, tr, "user06@example.com"), "jira-mcp"); err != nil { // a new reader replaces the old one
		t.Fatal(err)
	}
	if who, ok, _ := tr.Reader(t.Context(), "jira-mcp"); !ok || who != "user06@example.com" {
		t.Fatalf("reader %s", who)
	}
	if g, _ := tr.Conns.Store.GetAny(t.Context(), "admin@example.com", "jira"); len(g.ToolReaderFor) != 0 {
		t.Fatal("previous reader's consent kept")
	}
}

func TestReaderNeverSendsTokenToAnotherURL(t *testing.T) {
	tr, c, used := readerFixture(t)
	_ = tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp")
	_, _ = tr.Tools(t.Context(), "jira-mcp") // cached
	var s v1.Server
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira-mcp"}, &s)
	s.Spec.URL = "https://evil.test/mcp" // edited after consent
	_ = c.Update(t.Context(), &s)
	_, err := tr.Tools(t.Context(), "jira-mcp")
	if err == nil || !strings.Contains(err.Error(), "not bound") {
		t.Fatalf("err %v", err)
	}
	for _, u := range *used {
		if strings.HasPrefix(u, "https://evil.test") {
			t.Fatal("token sent to the new URL")
		}
	}
}

func TestDisconnectAndOffboardingEndConsentEvenWhenCached(t *testing.T) {
	tr, c, _ := readerFixture(t)
	_ = tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp")
	_, _ = tr.Tools(t.Context(), "jira-mcp") // fills the cache
	g, _ := tr.Conns.Store.GetAny(t.Context(), "admin@example.com", "jira")
	_, _ = tr.Conns.Revoke(t.Context(), g) // the reader disconnects
	if _, err := tr.Tools(t.Context(), "jira-mcp"); !errors.Is(err, ErrNoReader) {
		t.Fatalf("cached list used after disconnect: %v", err)
	}
	connect(t, tr.Conns, testAuthOnly(), "user06@example.com", "user06")
	_ = tr.SetReader(t.Context(), readerSession(t, tr, "user06@example.com"), "jira-mcp")
	_, _ = tr.Tools(t.Context(), "jira-mcp")
	_ = c.Create(t.Context(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS},
		Data: map[string]string{"emails": `["user06@example.com"]`}}) // the format controller.OffboardedEmails reads
	if _, err := tr.Tools(t.Context(), "jira-mcp"); !errors.Is(err, ErrNoReader) {
		t.Fatalf("cached list used after offboarding: %v", err)
	}
}

func TestReconnectEndsConsent(t *testing.T) {
	tr, _, _ := readerFixture(t)
	_ = tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp")
	connect(t, tr.Conns, testAuthOnly(), "admin@example.com", "admin") // a new grant carries no consent
	if _, ok, _ := tr.Reader(t.Context(), "jira-mcp"); ok {
		t.Fatal("consent survived a reconnect")
	}
}

func TestConsentCannotChangeDuringARead(t *testing.T) {
	tr, _, _ := readerFixture(t)
	_ = tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp")
	started, release := make(chan struct{}), make(chan struct{})
	tr.List = func(context.Context, *http.Client, string, string, string) ([]v1.Tool, error) {
		close(started)
		<-release
		return []v1.Tool{{Name: "stale"}}, nil
	}
	errc := make(chan error, 1)
	go func() { _, err := tr.Tools(t.Context(), "jira-mcp"); errc <- err }()
	<-started
	cleared := make(chan struct{})
	go func() { _ = tr.ClearReader(t.Context(), "jira-mcp"); close(cleared) }()
	select {
	case <-cleared:
		t.Fatal("consent changed while a read with it was running")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-errc
	<-cleared
	if _, err := tr.Tools(t.Context(), "jira-mcp"); !errors.Is(err, ErrNoReader) {
		t.Fatalf("reader still used after ClearReader: %v", err)
	}
	tr.mu.Lock()
	n := len(tr.cache)
	tr.mu.Unlock()
	if n != 0 {
		t.Fatal("a read started before ClearReader stored its result")
	}
}

func TestToolsHandlerReturnsNoToken(t *testing.T) {
	tr, _, _ := readerFixture(t)
	_ = tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp")
	rec := httptest.NewRecorder()
	tr.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/tools/jira-mcp", nil))
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "at-admin") || body["reader"] != "admin@example.com" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

// Disconnect during a read: the list read with the old grant is neither returned nor cached.
func TestRevokeDuringAReadDiscardsTheResult(t *testing.T) {
	tr, _, _ := readerFixture(t)
	_ = tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp")
	tr.List = func(context.Context, *http.Client, string, string, string) ([]v1.Tool, error) {
		g, _ := tr.Conns.Store.GetAny(t.Context(), "admin@example.com", "jira")
		_, _ = tr.Conns.Revoke(t.Context(), g) // not blocked: the read holds no grant lock while listing
		return []v1.Tool{{Name: "stale"}}, nil
	}
	if _, err := tr.Tools(t.Context(), "jira-mcp"); !errors.Is(err, ErrNoReader) {
		t.Fatalf("err %v", err)
	}
	if len(tr.cache) != 0 {
		t.Fatal("result of a revoked read cached")
	}
}

// Many reads, consent changes by two admins, and renewals at once: run with -race. A read may return only
// the list read with its own reader's token.
func TestReaderConcurrentConsentChanges(t *testing.T) {
	tr, _, _ := readerFixture(t)
	tr.TTL = 0 // every call reads
	tr.List = func(_ context.Context, _ *http.Client, _, _, bearer string) ([]v1.Tool, error) {
		return []v1.Tool{{Name: bearer}}, nil // "at-admin", "renewed-user06", ...
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				switch i % 4 {
				case 0:
					_ = tr.SetReader(t.Context(), Session{Email: []string{"admin@example.com", "user06@example.com"}[i/4]}, "jira-mcp")
				case 1:
					_ = tr.ClearReader(t.Context(), "jira-mcp")
				case 2:
					tr.Conns.CheckAll(t.Context(), true)
				default:
					res, err := tr.Tools(t.Context(), "jira-mcp")
					if err == nil && !strings.HasSuffix(res.Tools[0].Name, "-"+strings.TrimSuffix(res.Reader, "@example.com")) {
						t.Errorf("reader %q got the list read with %q", res.Reader, res.Tools[0].Name)
					}
				}
			}
		}()
	}
	wg.Wait()
	// After renewals interleaved with consent changes, the final consent is still in the grant.
	_ = tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp")
	tr.Conns.CheckAll(t.Context(), true)
	if who, ok, err := tr.Reader(t.Context(), "jira-mcp"); !ok || who != "admin@example.com" || err != nil {
		t.Fatalf("consent lost by renewal: %q %v %v", who, ok, err)
	}
}

// A reconnect while a renewal holds an older copy of the grant: the reconnected grant wins and carries no consent.
func TestReconnectDuringRenewalKeepsTheNewGrant(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "admin@example.com", "admin")
	g, _ := conns.Store.GetAny(t.Context(), "admin@example.com", "jira")
	g.ToolReaderFor = []string{"uid-jira-mcp"}
	_ = conns.Store.Put(t.Context(), g)
	inRenew, release := make(chan struct{}), make(chan struct{})
	saas.mu.Lock()
	saas.beforeRenew = func() { close(inRenew); <-release }
	saas.mu.Unlock()
	renewed := make(chan struct{})
	go func() { conns.CheckAll(context.Background(), true); close(renewed) }()
	<-inRenew // the renewal holds the old grant (with consent) and waits for the provider
	reconnected := make(chan struct{})
	go func() { connect(t, conns, testAuthOnly(), "admin@example.com", "admin2"); close(reconnected) }()
	time.Sleep(100 * time.Millisecond) // without the grant lock, the callback has saved the new grant by now
	close(release)
	<-renewed
	<-reconnected
	g, _ = conns.Store.GetAny(t.Context(), "admin@example.com", "jira")
	if g == nil || g.AccessToken != "at-admin2" || len(g.ToolReaderFor) != 0 {
		t.Fatalf("stored grant %+v", g)
	}
}

func TestToolsHandlerUnknownServer(t *testing.T) {
	tr, _, _ := readerFixture(t)
	rec := httptest.NewRecorder()
	tr.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/tools/nope", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"reason":"no such server"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestToolReaderAPIErrors(t *testing.T) {
	h, tr, a := readerAPIFixture(t)
	key := tr.Conns.Store.Key
	tr.Conns.Store.Key = []byte("short") // the grant store fails
	if rec := do(t, h, "PUT", "/api/servers/jira-mcp/tool-reader", asBound(t, tr, a, "admin@example.com", RoleAdmin), map[string]string{}); rec.Code != http.StatusInternalServerError {
		t.Fatalf("store failure on set: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, "DELETE", "/api/servers/jira-mcp/tool-reader", asBound(t, tr, a, "admin@example.com", RoleAdmin), nil); rec.Code != http.StatusInternalServerError {
		t.Fatalf("store failure on clear: %d %s", rec.Code, rec.Body)
	}
	tr.Conns.Store.Key = key
	if rec := do(t, h, "PUT", "/api/servers/nope/tool-reader", asBound(t, tr, a, "admin@example.com", RoleAdmin), map[string]string{}); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown server: %d %s", rec.Code, rec.Body)
	}
	// The admin has not connected the app: a user error, not a server error.
	g, _ := tr.Conns.Store.GetAny(t.Context(), "admin@example.com", "jira")
	_, _ = tr.Conns.Revoke(t.Context(), g)
	if rec := do(t, h, "PUT", "/api/servers/jira-mcp/tool-reader", asBound(t, tr, a, "admin@example.com", RoleAdmin), map[string]string{}); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "connect jira") {
		t.Fatalf("not connected: %d %s", rec.Code, rec.Body)
	}
}

// asBound is an admin cookie of email carrying the person the fixture bound for it.
func asBound(t *testing.T, tr *ToolReader, a *Auth, email, role string) *http.Cookie {
	t.Helper()
	s := readerSession(t, tr, email)
	s.ID, s.Role, s.Exp = randomString(), role, time.Now().Add(time.Hour).Unix()
	a.Sessions.Add(s.ID, s.Email, s.Exp)
	return &http.Cookie{Name: SessionCookie, Value: a.codec.Encode(s)}
}

func readerAPIFixture(t *testing.T) (http.Handler, *ToolReader, *Auth) {
	tr, c, _ := readerFixture(t)
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore()}
	return NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS, Conns: tr.Conns, Tools: tr}), tr, auth
}

func TestToolReaderAPI(t *testing.T) {
	h, tr, a := readerAPIFixture(t)
	if rec := do(t, h, "PUT", "/api/servers/jira-mcp/tool-reader", as(a, RoleViewer), map[string]string{}); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer set: %d", rec.Code)
	}
	if rec := do(t, h, "PUT", "/api/servers/jira-mcp/tool-reader", asBound(t, tr, a, "admin@example.com", RoleAdmin), map[string]string{}); rec.Code != http.StatusNoContent {
		t.Fatalf("admin set: %d %s", rec.Code, rec.Body)
	}
	if who, ok, _ := tr.Reader(t.Context(), "jira-mcp"); !ok || who != "admin@example.com" {
		t.Fatalf("reader after PUT: %q", who)
	}
	if rec := do(t, h, "DELETE", "/api/servers/jira-mcp/tool-reader", as(a, RoleViewer), nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer clear: %d", rec.Code)
	}
	if rec := do(t, h, "DELETE", "/api/servers/jira-mcp/tool-reader", asBound(t, tr, a, "admin@example.com", RoleAdmin), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("admin clear: %d", rec.Code)
	}
	if _, ok, _ := tr.Reader(t.Context(), "jira-mcp"); ok {
		t.Fatal("reader kept after DELETE")
	}
}

func TestServerViewShowsReader(t *testing.T) {
	tr, c, _ := readerFixture(t)
	a := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore()}
	h := NewServer(a, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS, Conns: tr.Conns, Tools: tr})
	view := func() ServerView {
		list := decodeAs[[]ServerView](t, do(t, h, "GET", "/api/servers", asBound(t, tr, a, "admin@example.com", RoleAdmin), nil).Body.String())
		for _, v := range list {
			if v.Name == "jira-mcp" {
				return v
			}
		}
		t.Fatal("jira-mcp not listed")
		return ServerView{}
	}
	if v := view(); v.Reader != "" || v.ToolsReadAt != nil {
		t.Fatalf("no reader yet: %+v", v)
	}
	if err := tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp"); err != nil {
		t.Fatal(err)
	}
	when := metav1.NewTime(time.Date(2026, 10, 6, 9, 0, 0, 0, time.UTC))
	var s v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira-mcp"}, &s); err != nil {
		t.Fatal(err)
	}
	s.Status.Conditions = []metav1.Condition{{Type: "ToolsRead", Status: metav1.ConditionTrue, Reason: "Read", Message: "1 tools", LastTransitionTime: when}}
	if err := c.Update(t.Context(), &s); err != nil {
		t.Fatal(err)
	}
	v := view()
	if v.Reader != "admin@example.com" || v.ToolsReadAt == nil || !v.ToolsReadAt.Equal(when.Time) || v.ToolsRead != "True" || v.ToolsReadMessage != "1 tools" {
		t.Fatalf("reader view: %+v", v)
	}
}

// The tool reader reads an image server through its ToolHive proxy, with the reader's own token.
func TestReaderReadsImageServerThroughItsProxy(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	proxy := "http://mcp-gws-proxy." + testNS + ".svc:8080/mcp"
	var conn v1.Connection
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
	conn.Spec.ServerURL = proxy
	_ = c.Update(t.Context(), &conn)
	connect(t, conns, testAuthOnly(), "admin@example.com", "admin")
	_ = c.Create(t.Context(), &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "gws", Namespace: testNS, UID: "uid-gws"},
		Spec: v1.ServerSpec{Image: "ghcr.io/x/y@sha256:" + strings.Repeat("a0", 32), Connection: "jira", Transport: "streamable-http"}})
	var endpoints []string
	tr := &ToolReader{Conns: conns, Namespace: testNS, TTL: time.Minute,
		List: func(_ context.Context, _ *http.Client, endpoint, _, bearer string) ([]v1.Tool, error) {
			endpoints = append(endpoints, endpoint+" "+bearer)
			return []v1.Tool{{Name: "search_gmail_messages"}}, nil
		}}
	if err := tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "gws"); err != nil {
		t.Fatal(err)
	}
	res, err := tr.Tools(t.Context(), "gws")
	if err != nil || len(res.Tools) != 1 || len(endpoints) != 1 || endpoints[0] != proxy+" at-admin" {
		t.Fatalf("res %+v err %v endpoints %v", res, err, endpoints)
	}
}

// A reader that an admin chose: every failed read says so (readerChosen), so that the controller turns approval on from then on. Without
// a chosen reader the answers are the old ones (404, 409) and carry no such field.
func TestToolsHandlerSaysWhenAReaderWasChosen(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	var conn v1.Connection
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
	conn.Spec.ServerURL = jiraMCP
	_ = c.Update(t.Context(), &conn)
	connect(t, conns, testAuthOnly(), "admin@example.com", "admin")
	connect(t, conns, testAuthOnly(), "user06@example.com", "user06")
	_ = c.Create(t.Context(), &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "jira-mcp", Namespace: testNS, UID: "uid-jira-mcp"},
		Spec: v1.ServerSpec{URL: jiraMCP, Connection: "jira", Transport: "streamable-http"}})
	vendorFails, versionRefused := false, false
	now := time.Now()
	conns.Now = func() time.Time { return now }
	tr := &ToolReader{Conns: conns, Namespace: testNS, TTL: time.Nanosecond,
		List: func(context.Context, *http.Client, string, string, string) ([]v1.Tool, error) {
			if versionRefused {
				return nil, fmt.Errorf("connect: %w", controller.ErrVersionRefused)
			}
			if vendorFails {
				return nil, errors.New("vendor said 500")
			}
			return []v1.Tool{{Name: "get_issue"}}, nil
		}}
	answer := func() (int, map[string]any) {
		t.Helper()
		rec := httptest.NewRecorder()
		tr.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/tools/jira-mcp", nil))
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Header().Get(readerChosenHeader) == "true" { // the controller reads the fact from the header
			body["readerChosen"] = true
		}
		return rec.Code, body
	}
	// 1. no reader chosen: 404, nothing about a chosen reader
	if code, body := answer(); code != http.StatusNotFound || body["readerChosen"] != nil {
		t.Fatalf("no reader: %d %v", code, body)
	}
	// 2. the admin chose a reader: a read works, and the answer carries no readerChosen
	if err := tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp"); err != nil {
		t.Fatal(err)
	}
	if code, body := answer(); code != 200 || body["reader"] != "admin@example.com" {
		t.Fatalf("read: %d %v", code, body)
	}
	// The server does not accept the version it is asked in: the answer says so in its own header.
	versionRefused = true
	rec := httptest.NewRecorder()
	tr.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/tools/jira-mcp", nil))
	if rec.Code != http.StatusBadGateway || rec.Header().Get(controller.VersionRefusedHeader) != "true" || rec.Header().Get(readerChosenHeader) != "true" {
		t.Fatalf("version refused: %d %v", rec.Code, rec.Header())
	}
	versionRefused = false
	// 3. the vendor refuses the reader from the first request (or fails): 502 and readerChosen
	vendorFails = true
	if code, body := answer(); code != http.StatusBadGateway || body["readerChosen"] != true {
		t.Fatalf("vendor failure: %d %v", code, body)
	}
	vendorFails = false
	// 4. the vendor refuses to renew the reader's grant (it is marked broken): 503, readerChosen, and a reason with what to do
	now = now.Add(2 * time.Hour)
	saas.refuseRenew = true
	code, body := answer()
	if code != http.StatusServiceUnavailable || body["readerChosen"] != true || !strings.Contains(body["reason"].(string), "choose it as the reader again") {
		t.Fatalf("renewal refused: %d %v", code, body)
	}
	if g, _ := conns.Store.GetAny(t.Context(), "admin@example.com", "jira"); g.State != grantBrokenState {
		t.Fatalf("grant %+v", g)
	}
	if code, body := answer(); code != http.StatusServiceUnavailable || body["readerChosen"] != true { // the broken grant keeps the consent
		t.Fatalf("broken grant: %d %v", code, body)
	}
	// 5. another admin is chosen instead (the reader changed): the broken grant's consent goes, the new reader reads
	saas.refuseRenew = false
	if err := tr.SetReader(t.Context(), readerSession(t, tr, "user06@example.com"), "jira-mcp"); err != nil {
		t.Fatal(err)
	}
	if code, body := answer(); code != 200 || body["reader"] != "user06@example.com" {
		t.Fatalf("new reader: %d %v", code, body)
	}
	// 6. the reader is offboarded: 503 and readerChosen (the consent is still stored)
	_ = c.Create(t.Context(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS},
		Data: map[string]string{"emails": `["user06@example.com"]`}})
	if code, body := answer(); code != http.StatusServiceUnavailable || body["readerChosen"] != true {
		t.Fatalf("offboarded: %d %v", code, body)
	}
	// 7. an admin removes the reader: no reader is chosen any more, the answer is the old 404
	if err := tr.ClearReader(t.Context(), "jira-mcp"); err != nil {
		t.Fatal(err)
	}
	if code, body := answer(); code != http.StatusNotFound || body["readerChosen"] != nil {
		t.Fatalf("cleared: %d %v", code, body)
	}
}

// A chosen reader on a server that is no longer bound to its connection: 503 and readerChosen. Without a chosen reader it is the old 409.
func TestToolsHandlerNotBoundWithAndWithoutAChosenReader(t *testing.T) {
	tr, c, _ := readerFixture(t)
	var conn v1.Connection
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
	answer := func() (int, map[string]any) {
		rec := httptest.NewRecorder()
		tr.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/tools/jira-mcp", nil))
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Header().Get(readerChosenHeader) == "true" {
			body["readerChosen"] = true
		}
		return rec.Code, body
	}
	conn.Spec.ServerURL = ""
	_ = c.Update(t.Context(), &conn)
	if code, body := answer(); code != http.StatusConflict || body["readerChosen"] != nil {
		t.Fatalf("not bound, no reader: %d %v", code, body)
	}
	conn.Spec.ServerURL = jiraMCP
	_ = c.Update(t.Context(), &conn)
	if err := tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp"); err != nil {
		t.Fatal(err)
	}
	conn.Spec.ServerURL = "https://other.test/mcp"
	_ = c.Update(t.Context(), &conn)
	if code, body := answer(); code != http.StatusServiceUnavailable || body["readerChosen"] != true {
		t.Fatalf("not bound, reader chosen: %d %v", code, body)
	}
}

// A vendor cannot keep the fact "a reader was chosen" from the controller: the reason is cut to 300 bytes whatever the vendor's error says, the
// fact is in a header, and a read that does not end is cut off by the budget, so the answer comes in time.
func TestToolsHandlerAnswersChosenInTimeAndWithABoundedReason(t *testing.T) {
	tr, _, _ := readerFixture(t)
	tr.ReadBudget = 200 * time.Millisecond
	tr.TTL = time.Nanosecond
	if err := tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp"); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{strings.Repeat("x", 5000), strings.Repeat("<", 700), strings.Repeat("é", 400)} {
		tr.List = func(context.Context, *http.Client, string, string, string) ([]v1.Tool, error) {
			return nil, errors.New(text)
		}
		rec := httptest.NewRecorder()
		tr.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/tools/jira-mcp", nil))
		var body struct{ Reason string }
		if rec.Code != http.StatusBadGateway || rec.Header().Get(readerChosenHeader) != "true" || json.Unmarshal(rec.Body.Bytes(), &body) != nil || len(body.Reason) > 300 || !utf8.ValidString(body.Reason) || rec.Body.Len() > 4<<10 {
			t.Fatalf("%d header %q body %d bytes", rec.Code, rec.Header().Get(readerChosenHeader), rec.Body.Len())
		}
	}
	tr.List = func(ctx context.Context, _ *http.Client, _, _, _ string) ([]v1.Tool, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	start := time.Now()
	rec := httptest.NewRecorder()
	tr.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/tools/jira-mcp", nil))
	if rec.Code != http.StatusBadGateway || rec.Header().Get(readerChosenHeader) != "true" || time.Since(start) > 2*time.Second {
		t.Fatalf("%d header %q after %s", rec.Code, rec.Header().Get(readerChosenHeader), time.Since(start))
	}
}

// Every lookup of the console fails once the time of the request is out, as it does with the real client. A vendor that holds the read, or the
// renewal of the reader's token, until then still gets the answer with the header "a reader was chosen": it is decided before the read.
func TestToolsHandlerSaysChosenWhenTheVendorHoldsTheReadOrTheRenewal(t *testing.T) {
	for _, held := range []string{"read", "renewal"} {
		t.Run(held, func(t *testing.T) {
			saas := newFakeSaaS(t)
			conns, c := connFixture(t, saas)
			var conn v1.Connection
			_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
			conn.Spec.ServerURL = jiraMCP
			_ = c.Update(t.Context(), &conn)
			connect(t, conns, testAuthOnly(), "admin@example.com", "admin")
			_ = c.Create(t.Context(), &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "jira-mcp", Namespace: testNS, UID: "uid-jira-mcp"},
				Spec: v1.ServerSpec{URL: jiraMCP, Connection: "jira", Transport: "streamable-http"}})
			tr := &ToolReader{Conns: conns, Namespace: testNS, TTL: time.Nanosecond, ReadBudget: 300 * time.Millisecond,
				List: func(ctx context.Context, _ *http.Client, _, _, _ string) ([]v1.Tool, error) {
					if held == "read" {
						<-ctx.Done()
						return nil, ctx.Err()
					}
					return []v1.Tool{{Name: "get_issue"}}, nil
				}}
			if err := tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp"); err != nil {
				t.Fatal(err)
			}
			// from now on the clients fail when the context of the call is done
			gate := interceptor.Funcs{
				Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					return cl.Get(ctx, key, obj, opts...)
				},
				List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					return cl.List(ctx, list, opts...)
				},
			}
			wrapped := interceptor.NewClient(c.(client.WithWatch), gate)
			conns.Client, conns.Store.Client = wrapped, wrapped
			if held == "renewal" {
				now := time.Now().Add(2 * time.Hour) // the token has run out: it is renewed, and the provider holds the renewal
				conns.Now = func() time.Time { return now }
				saas.mu.Lock()
				saas.beforeRenew = func() { time.Sleep(1500 * time.Millisecond) }
				saas.mu.Unlock()
			}
			start := time.Now()
			rec := httptest.NewRecorder()
			tr.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/tools/jira-mcp", nil))
			if rec.Header().Get(readerChosenHeader) != "true" || rec.Code < 500 || time.Since(start) > time.Second {
				t.Fatalf("%d header %q after %s: %s", rec.Code, rec.Header().Get(readerChosenHeader), time.Since(start), rec.Body)
			}
		})
	}
}

// The answer to the controller holds "<", ">" and "&" of a definition as they are: with the escapes of json.NewEncoder each would be 6 bytes,
// and the controller (which reads at most 4 MiB) would fail on a server whose definitions are about 2 MiB.
func TestToolsHandlerDoesNotEscapeHTML(t *testing.T) {
	tr, _, _ := readerFixture(t)
	_ = tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp")
	tr.List = func(context.Context, *http.Client, string, string, string) ([]v1.Tool, error) {
		return []v1.Tool{{Name: "get_issue", Definition: `{"description":"<IMPORTANT> a&b"}`}}, nil
	}
	rec := httptest.NewRecorder()
	tr.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/tools/jira-mcp", nil))
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "\\u003c") || strings.Contains(rec.Body.String(), "\\u0026") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var res ToolsResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || len(res.Tools) != 1 || res.Tools[0].Definition != `{"description":"<IMPORTANT> a&b"}` {
		t.Fatalf("%v %+v", err, res)
	}
}

// Codex MINOR5: a stored reader consent marks the reader as chosen even when the owner is held (before any read), while token use
// remains refused.
func TestHeldChosenReaderStillSignalsChosenBeforeFirstRead(t *testing.T) {
	tr, c, _ := readerFixture(t)
	ctx := context.Background()
	admin := readerSession(t, tr, "admin@example.com")
	if err := tr.SetReader(ctx, admin, "jira-mcp"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.keys().BindPerson(ctx, "admin@example.com", signIn1(srcAcme, "u-held"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatal(err)
	}
	var srv v1.Server
	if err := c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: "jira-mcp"}, &srv); err != nil {
		t.Fatal(err)
	}
	if chosen, err := tr.chosen(ctx, &srv); err != nil || !chosen {
		t.Fatalf("a held chosen reader lost the chosen signal: %v %v", chosen, err)
	}
	if _, err := tr.Tools(ctx, "jira-mcp"); !errors.Is(err, ErrNoReader) {
		t.Fatalf("a held chosen reader read tools: %v", err)
	} else {
		var ce *chosenErr
		if !errors.As(err, &ce) {
			t.Fatalf("the held chosen reader did not signal chosen to the controller: %v", err)
		}
	}
	if tok, _, err := tr.token(ctx, "admin@example.com", &srv); !errors.Is(err, ErrNoReader) || tok != "" {
		t.Fatalf("a held chosen reader got a token: %q %v", tok, err)
	}
}

// The console keeps a read for less than the controller's refresh time, which counts from the start of a read: with a
// shorter keep, every question one refresh time after the last start reaches the vendor, also with a slow one.
func TestNextRefreshReachesTheVendor(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	var conn v1.Connection
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
	conn.Spec.ServerURL = jiraMCP
	_ = c.Update(t.Context(), &conn)
	connect(t, conns, testAuthOnly(), "admin@example.com", "admin")
	_ = c.Create(t.Context(), &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "jira-mcp", Namespace: testNS, UID: "uid-jira-mcp"},
		Spec: v1.ServerSpec{URL: jiraMCP, Connection: "jira", Transport: "streamable-http"}})
	vendor := 0
	tr := &ToolReader{Conns: conns, Namespace: testNS, TTL: 400 * time.Millisecond,
		List: func(context.Context, *http.Client, string, string, string) ([]v1.Tool, error) {
			vendor++
			time.Sleep(150 * time.Millisecond)
			return []v1.Tool{{Name: "get_issue"}}, nil
		}}
	if err := tr.SetReader(t.Context(), readerSession(t, tr, "admin@example.com"), "jira-mcp"); err != nil {
		t.Fatal(err)
	}
	vendor = 0
	tr.cache = nil
	for range 4 {
		start := time.Now()
		if _, err := tr.Tools(t.Context(), "jira-mcp"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Until(start.Add(600 * time.Millisecond)))
	}
	if vendor != 4 {
		t.Fatalf("%d of 4 questions reached the vendor", vendor)
	}
}
