package console

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

type cliFixture struct {
	*keysFixture
	clk *syncClock
}

func newCLIFixture(t *testing.T) *cliFixture {
	f := &cliFixture{keysFixture: newKeysFixture(t), clk: &syncClock{t: t0}}
	f.keys.Now = f.clk.Now
	return f
}

func (f *cliFixture) advance(d time.Duration) { f.clk.Set(f.clk.Now().Add(d)) }

type cliStart struct {
	UserCode, DeviceSecret string
	ExpiresIn, Interval    int
}

var wantKey = map[string]any{"name": "laptop", "scope": "both", "days": 90, "machine": "cli work-mac"}

func (f *cliFixture) start(t *testing.T, body map[string]any) (*httptest.ResponseRecorder, cliStart) {
	t.Helper()
	r := f.call(t, "POST", "/auth/cli/start", nil, body)
	var s cliStart
	json.Unmarshal(r.Body.Bytes(), &s)
	return r, s
}

func (f *cliFixture) poll(t *testing.T, secret string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	r := f.call(t, "POST", "/auth/cli/poll", nil, map[string]any{"deviceSecret": secret})
	var m map[string]any
	json.Unmarshal(r.Body.Bytes(), &m)
	return r, m
}

// approve runs start, lookup and confirm; it returns the secret and the cookie of the person.
func (f *cliFixture) approve(t *testing.T, email string) (secret string, ck *http.Cookie) {
	t.Helper()
	r, s := f.start(t, wantKey)
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	ck = f.cookie(email, RoleViewer)
	l := f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": s.UserCode})
	var v cliView
	json.Unmarshal(l.Body.Bytes(), &v)
	if l.Code != 200 || v.ID == "" {
		t.Fatal(l.Code, l.Body.String())
	}
	if c := f.call(t, "POST", "/api/cli/requests/"+v.ID+"/confirm", ck, map[string]any{}); c.Code != 204 {
		t.Fatal(c.Code, c.Body.String())
	}
	return s.DeviceSecret, ck
}

func (f *cliFixture) grant(t *testing.T, email string) (grant string, ck *http.Cookie) {
	t.Helper()
	secret, ck := f.approve(t, email)
	r, m := f.poll(t, secret)
	g, _ := m["grant"].(string)
	if r.Code != 200 || !strings.HasPrefix(g, "ambitgrant_") {
		t.Fatal(r.Code, r.Body.String())
	}
	return g, ck
}

func (f *cliFixture) createWith(t *testing.T, grant string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/keys", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+grant)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	return w
}

var keyBody = map[string]any{"name": "laptop", "scope": "both", "days": 90}

func TestCLISignInMakesAKeyForThePersonWhoConfirmed(t *testing.T) {
	f := newCLIFixture(t)
	r, s := f.start(t, wantKey)
	if r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(r.Code, r.Header(), r.Body.String())
	}
	if !regexp.MustCompile(`^[BCDFGHJKMNPQRSTVWXZ2-9]{4}-[BCDFGHJKMNPQRSTVWXZ2-9]{4}$`).MatchString(s.UserCode) || len(s.DeviceSecret) < 40 ||
		s.ExpiresIn != 600 || s.Interval != 3 {
		t.Fatalf("start: %+v", s)
	}
	// The answer holds no address built from the Host header: the command does not use one, and it is not public API.
	var keys map[string]any
	json.Unmarshal(r.Body.Bytes(), &keys)
	if len(keys) != 4 || keys["verificationUrl"] != nil {
		t.Fatalf("the start answer has fields beyond userCode, deviceSecret, expiresIn and interval: %v", keys)
	}
	if _, m := f.poll(t, s.DeviceSecret); m["status"] != "pending" {
		t.Fatalf("before the confirm: %v", m)
	}
	// The person types the code: lower case and without the dash are the same code.
	ck := f.cookie("user09@acme.com", RoleViewer)
	l := f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": strings.ToLower(strings.ReplaceAll(s.UserCode, "-", " "))})
	if l.Code != 200 || l.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(l.Code, l.Body.String())
	}
	var v cliView
	json.Unmarshal(l.Body.Bytes(), &v)
	if v.Name != "laptop" || v.Scope != ScopeBoth || v.Days != 90 || v.Machine != "cli work-mac" || !v.Asked.Equal(t0) {
		t.Fatalf("what the page shows: %+v", v)
	}
	if strings.Contains(l.Body.String(), s.UserCode) || strings.Contains(l.Body.String(), s.DeviceSecret) {
		t.Fatal("the lookup answer holds the code or the secret")
	}
	f.advance(2 * time.Second)
	if _, m := f.poll(t, s.DeviceSecret); m["status"] != "pending" {
		t.Fatalf("before the confirm: %v", m)
	}
	if c := f.call(t, "POST", "/api/cli/requests/"+v.ID+"/confirm", ck, map[string]any{}); c.Code != 204 {
		t.Fatal(c.Code, c.Body.String())
	}
	f.advance(2 * time.Second)
	r, m := f.poll(t, s.DeviceSecret)
	grant, _ := m["grant"].(string)
	if r.Code != 200 || m["status"] != "approved" || m["expiresIn"] != float64(300) || grant == "" || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(r.Code, r.Body.String())
	}
	// The grant is delivered once.
	f.advance(2 * time.Second)
	if r, _ := f.poll(t, s.DeviceSecret); r.Code != http.StatusGone {
		t.Fatalf("second poll after the grant: %d", r.Code)
	}
	// The key is made for the person who confirmed, with the same answer as in the console, and no cookie.
	c := f.createWith(t, grant, keyBody)
	if c.Code != http.StatusCreated || c.Header().Get("Cache-Control") != "no-store" || !strings.Contains(c.Body.String(), `"key":"ambit_`) {
		t.Fatal(c.Code, c.Body.String())
	}
	var created createdKey
	json.Unmarshal(c.Body.Bytes(), &created)
	if created.URLs["llm"] != "http://llm.localtest.me:8080" || created.View["scope"] != "both" {
		t.Fatalf("%+v", created)
	}
	list := f.call(t, "GET", "/api/keys", ck, nil).Body.String()
	if !strings.Contains(list, created.View["id"].(string)) || strings.Contains(list, created.Key) {
		t.Fatal(list)
	}
	if other := f.call(t, "GET", "/api/keys", f.cookie("user10@acme.com", RoleViewer), nil).Body.String(); strings.Contains(other, created.View["id"].(string)) {
		t.Fatal("the key shows for another person")
	}
}

func TestCLIGrantWorksOnce(t *testing.T) {
	f := newCLIFixture(t)
	g, _ := f.grant(t, "user09@acme.com")
	if r := f.createWith(t, g, keyBody); r.Code != 201 {
		t.Fatal(r.Code, r.Body.String())
	}
	r := f.createWith(t, g, keyBody)
	if r.Code != 401 || !strings.Contains(r.Body.String(), "Sign-in expired, run the command again.") {
		t.Fatal(r.Code, r.Body.String())
	}
}

func TestCLIGrantIsOnlyForTheKeyThePersonSaw(t *testing.T) {
	f := newCLIFixture(t)
	g, _ := f.grant(t, "user09@acme.com")
	for _, body := range []map[string]any{
		{"name": "other", "scope": "both", "days": 90},
		{"name": "laptop", "scope": "llm", "days": 90},
		{"name": "laptop", "scope": "both", "days": 365},
	} {
		g, _ := f.grant(t, "user09@acme.com")
		if r := f.createWith(t, g, body); r.Code != 403 {
			t.Fatalf("%v: %d %s", body, r.Code, r.Body.String())
		}
	}
	// A refused try spends the grant.
	g2, _ := f.grant(t, "user09@acme.com")
	f.createWith(t, g2, map[string]any{"name": "other", "scope": "both", "days": 90})
	if r := f.createWith(t, g2, keyBody); r.Code != 401 {
		t.Fatal("a grant survived a refused try:", r.Code)
	}
	// The name is trimmed like the console trims it.
	if r := f.createWith(t, g, map[string]any{"name": "  laptop ", "scope": "both", "days": 90}); r.Code != 201 {
		t.Fatal(r.Code, r.Body.String())
	}
}

func TestCLIGrantExpiresAfterFiveMinutes(t *testing.T) {
	f := newCLIFixture(t)
	g, _ := f.grant(t, "user09@acme.com")
	f.advance(5*time.Minute + time.Second)
	if r := f.createWith(t, g, keyBody); r.Code != 401 {
		t.Fatal(r.Code, r.Body.String())
	}
	g, _ = f.grant(t, "user09@acme.com")
	f.advance(4*time.Minute + 59*time.Second)
	if r := f.createWith(t, g, keyBody); r.Code != 201 {
		t.Fatal(r.Code, r.Body.String())
	}
}

func TestCLIGrantOpensNothingElse(t *testing.T) {
	f := newCLIFixture(t)
	g, ck := f.grant(t, "user09@acme.com")
	made := f.create(t, ck, "llm", 30)
	id := made.View["id"].(string)
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/keys"}, {"GET", "/api/me"}, {"GET", "/api/models"}, {"DELETE", "/api/keys/" + id},
		{"DELETE", "/api/keys/self"}, {"POST", "/api/cli/lookup"}, {"GET", "/api/admin/keys"},
	} {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+g)
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s with a grant: %d", c.method, c.path, w.Code)
		}
	}
	if r := f.createWith(t, g, keyBody); r.Code != 201 { // none of those spent the grant
		t.Fatal(r.Code, r.Body.String())
	}
}

func TestCLIGrantIgnoresTheCookie(t *testing.T) {
	f := newCLIFixture(t)
	g, _ := f.grant(t, "user09@acme.com")
	b, _ := json.Marshal(keyBody)
	req := httptest.NewRequest("POST", "/api/keys", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+g)
	req.AddCookie(f.cookie("admin@acme.com", RoleAdmin))
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	if !strings.Contains(f.call(t, "GET", "/api/keys", f.cookie("user09@acme.com", RoleViewer), nil).Body.String(), `"scope":"both"`) {
		t.Fatal("the key is not the person's who confirmed")
	}
	if strings.Contains(f.call(t, "GET", "/api/keys", f.cookie("admin@acme.com", RoleAdmin), nil).Body.String(), `"scope":"both"`) {
		t.Fatal("the key went to the owner of the cookie")
	}
}

func TestCLIGrantEndsWithTheSession(t *testing.T) {
	f := newCLIFixture(t)
	g, ck := f.grant(t, "user09@acme.com")
	var s Session
	f.auth.codec.Decode(ck.Value, &s)
	f.auth.Sessions.Remove(s.ID) // sign-out, or offboarding
	if r := f.createWith(t, g, keyBody); r.Code != 401 {
		t.Fatal(r.Code, r.Body.String())
	}
}

func TestCLIRequestExpires(t *testing.T) {
	f := newCLIFixture(t)
	_, s := f.start(t, wantKey)
	ck := f.cookie("user09@acme.com", RoleViewer)
	f.advance(10*time.Minute + time.Second)
	if r := f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": s.UserCode}); r.Code != 404 {
		t.Fatal(r.Code, r.Body.String())
	}
	r, _ := f.poll(t, s.DeviceSecret)
	if r.Code != http.StatusGone || !strings.Contains(r.Body.String(), "Sign-in expired, run the command again.") {
		t.Fatal(r.Code, r.Body.String())
	}
}

func TestCLIPollWithAnUnknownSecretIsExpired(t *testing.T) {
	f := newCLIFixture(t)
	f.start(t, wantKey)
	if r, _ := f.poll(t, "not-the-secret"); r.Code != http.StatusGone {
		t.Fatal(r.Code, r.Body.String())
	}
	if r, _ := f.poll(t, ""); r.Code != http.StatusGone {
		t.Fatal(r.Code, r.Body.String())
	}
}

func TestCLIPollTooOftenIsSlowedDown(t *testing.T) {
	f := newCLIFixture(t)
	_, s := f.start(t, wantKey)
	f.advance(2 * time.Second)
	f.poll(t, s.DeviceSecret)
	r, _ := f.poll(t, s.DeviceSecret)
	if r.Code != 429 || r.Header().Get("Retry-After") == "" {
		t.Fatal(r.Code, r.Header())
	}
}

func TestCLIDenyEndsTheRequest(t *testing.T) {
	f := newCLIFixture(t)
	_, s := f.start(t, wantKey)
	ck := f.cookie("user09@acme.com", RoleViewer)
	var v cliView
	json.Unmarshal(f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": s.UserCode}).Body.Bytes(), &v)
	if r := f.call(t, "POST", "/api/cli/requests/"+v.ID+"/deny", ck, map[string]any{}); r.Code != 204 {
		t.Fatal(r.Code, r.Body.String())
	}
	r, _ := f.poll(t, s.DeviceSecret)
	if r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "Sign-in denied.") {
		t.Fatal(r.Code, r.Body.String())
	}
	if r, _ := f.poll(t, s.DeviceSecret); r.Code != http.StatusGone {
		t.Fatal(r.Code)
	}
	// A denied request cannot be confirmed afterwards.
	if r := f.call(t, "POST", "/api/cli/requests/"+v.ID+"/confirm", ck, map[string]any{}); r.Code != 404 {
		t.Fatal(r.Code)
	}
}

func TestCLIOnlyTheSessionThatTypedTheCodeCanDecide(t *testing.T) {
	f := newCLIFixture(t)
	_, s := f.start(t, wantKey)
	a, b := f.cookie("user09@acme.com", RoleViewer), f.cookie("user10@acme.com", RoleViewer)
	var v cliView
	json.Unmarshal(f.call(t, "POST", "/api/cli/lookup", a, map[string]any{"code": s.UserCode}).Body.Bytes(), &v)
	if r := f.call(t, "POST", "/api/cli/requests/"+v.ID+"/confirm", b, map[string]any{}); r.Code != 404 {
		t.Fatal("another session confirmed:", r.Code)
	}
	if r := f.call(t, "POST", "/api/cli/lookup", b, map[string]any{"code": s.UserCode}); r.Code != 404 {
		t.Fatal("another session looked the code up:", r.Code)
	}
	if r := f.call(t, "POST", "/api/cli/requests/"+v.ID+"/confirm", nil, nil); r.Code != 401 {
		t.Fatal("no session:", r.Code)
	}
	// The same session may look again (a reload), and decide.
	if r := f.call(t, "POST", "/api/cli/lookup", a, map[string]any{"code": s.UserCode}); r.Code != 200 {
		t.Fatal(r.Code)
	}
	if r := f.call(t, "POST", "/api/cli/requests/"+v.ID+"/confirm", a, map[string]any{}); r.Code != 204 {
		t.Fatal(r.Code)
	}
	if r := f.call(t, "POST", "/api/cli/requests/"+v.ID+"/confirm", a, map[string]any{}); r.Code != 404 {
		t.Fatal("confirmed twice:", r.Code)
	}
}

func TestCLIConfirmWithoutTheCodeIsRefused(t *testing.T) {
	f := newCLIFixture(t)
	_, s := f.start(t, wantKey)
	ck := f.cookie("user09@acme.com", RoleViewer)
	for _, id := range []string{"", "x", "AAAAAAAAAAAAAAAA"} {
		if r := f.call(t, "POST", "/api/cli/requests/"+id+"/confirm", ck, map[string]any{}); r.Code == 204 {
			t.Fatalf("confirmed id %q", id)
		}
	}
	// A request cannot be confirmed by its ID by a session that did not type the code.
	other := f.cookie("user10@acme.com", RoleViewer)
	var v cliView
	json.Unmarshal(f.call(t, "POST", "/api/cli/lookup", other, map[string]any{"code": s.UserCode}).Body.Bytes(), &v)
	if r := f.call(t, "POST", "/api/cli/requests/"+v.ID+"/confirm", ck, map[string]any{}); r.Code != 404 {
		t.Fatal("a session that never typed the code confirmed the request:", r.Code)
	}
}

func TestCLIAnotherSessionOfTheSamePersonCannotDecide(t *testing.T) {
	f := newCLIFixture(t)
	_, s := f.start(t, wantKey)
	a, b := f.cookie("user09@acme.com", RoleViewer), f.cookie("user09@acme.com", RoleViewer)
	var v cliView
	json.Unmarshal(f.call(t, "POST", "/api/cli/lookup", a, map[string]any{"code": s.UserCode}).Body.Bytes(), &v)
	if r := f.call(t, "POST", "/api/cli/requests/"+v.ID+"/confirm", b, map[string]any{}); r.Code != 404 {
		t.Fatal("another session of the same email confirmed:", r.Code)
	}
}

func TestCLIWrongCodesAreLimitedPerPersonAndInTotal(t *testing.T) {
	f := newCLIFixture(t)
	_, s := f.start(t, wantKey)
	a := f.cookie("user09@acme.com", RoleViewer)
	for i := 0; i < 5; i++ {
		if r := f.call(t, "POST", "/api/cli/lookup", a, map[string]any{"code": "BBBB-BBBB"}); r.Code != 404 {
			t.Fatalf("try %d: %d", i, r.Code)
		}
	}
	if r := f.call(t, "POST", "/api/cli/lookup", a, map[string]any{"code": s.UserCode}); r.Code != 429 {
		t.Fatalf("the right code after 5 wrong ones: %d", r.Code)
	}
	// Another session is not stopped by it ...
	if r := f.call(t, "POST", "/api/cli/lookup", f.cookie("user10@acme.com", RoleViewer), map[string]any{"code": s.UserCode}); r.Code != 200 {
		t.Fatalf("another session: %d", r.Code)
	}
	// ... but more sessions of the same person give no more tries.
	if r := f.call(t, "POST", "/api/cli/lookup", f.cookie("user09@acme.com", RoleViewer), map[string]any{"code": s.UserCode}); r.Code != 429 {
		t.Fatalf("a second session of the same person: %d", r.Code)
	}
	// Other people are not blocked by it, and the backstop for all people together is high: 40 people use up their 5.
	for i := 0; i < 40; i++ {
		c := f.cookie("many"+string(rune('a'+i%26))+string(rune('a'+i/26))+"@acme.com", RoleViewer)
		for j := 0; j < 5; j++ {
			f.call(t, "POST", "/api/cli/lookup", c, map[string]any{"code": "CCCC-CCCC"})
		}
	}
	_, s2 := f.start(t, wantKey)
	if r := f.call(t, "POST", "/api/cli/lookup", f.cookie("user11@acme.com", RoleViewer), map[string]any{"code": s2.UserCode}); r.Code != 429 {
		t.Fatalf("after 200 wrong codes: %d", r.Code)
	}
	f.advance(10*time.Minute + time.Second) // the window is over
	_, s3 := f.start(t, wantKey)
	if r := f.call(t, "POST", "/api/cli/lookup", a, map[string]any{"code": s3.UserCode}); r.Code != 200 {
		t.Fatalf("after the window: %d", r.Code)
	}
}

func TestCLICodeIsCancelledAfterTooManyLookups(t *testing.T) {
	f := newCLIFixture(t)
	_, s := f.start(t, wantKey)
	ck := f.cookie("user09@acme.com", RoleViewer)
	for i := 0; i < 5; i++ {
		if r := f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": s.UserCode}); r.Code != 200 {
			t.Fatalf("lookup %d: %d", i, r.Code)
		}
	}
	if r := f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": s.UserCode}); r.Code != 404 {
		t.Fatalf("sixth lookup: %d", r.Code)
	}
	if r, _ := f.poll(t, s.DeviceSecret); r.Code != http.StatusGone {
		t.Fatalf("poll of a cancelled request: %d", r.Code)
	}
}

func TestCLIStartRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		body map[string]any
		code int
		want string
	}{
		"unknown scope":                        {map[string]any{"name": "x", "scope": "admin", "days": 30, "machine": "cli m"}, 400, "llm, mcp or both"},
		"days 60":                              {map[string]any{"name": "x", "scope": "llm", "days": 60, "machine": "cli m"}, 400, "30, 90 or 365"},
		"empty name":                           {map[string]any{"name": " ", "scope": "llm", "days": 30, "machine": "cli m"}, 400, "name"},
		"long name":                            {map[string]any{"name": strings.Repeat("a", 101), "scope": "llm", "days": 30, "machine": "cli m"}, 400, "name"},
		"long name, 101 characters of 3 bytes": {map[string]any{"name": strings.Repeat("名", 101), "scope": "llm", "days": 30, "machine": "cli m"}, 400, "name"},
		"control in name":                      {map[string]any{"name": "a\x1b[31mb", "scope": "llm", "days": 30, "machine": "cli m"}, 400, "printable"},
		"bidi in name":                         {map[string]any{"name": "a\u202eb", "scope": "llm", "days": 30, "machine": "cli m"}, 400, "printable"},
		"no machine":                           {map[string]any{"name": "x", "scope": "llm", "days": 30}, 400, "machine"},
		"long machine":                         {map[string]any{"name": "x", "scope": "llm", "days": 30, "machine": "cli " + strings.Repeat("m", 61)}, 400, "machine"},
		"support text":                         {map[string]any{"name": "x", "scope": "llm", "days": 30, "machine": "Ambit IT support (verified device)"}, 400, "machine"},
		"zero width":                           {map[string]any{"name": "x", "scope": "llm", "days": 30, "machine": "cli a\u200bb"}, 400, "machine"},
		"name zero width":                      {map[string]any{"name": "x\u200by", "scope": "llm", "days": 30, "machine": "cli m"}, 400, "printable"},
		"name line sep":                        {map[string]any{"name": "x\u2028y", "scope": "llm", "days": 30, "machine": "cli m"}, 400, "printable"},
		"name arabic mark":                     {map[string]any{"name": "x\u061cy", "scope": "llm", "days": 30, "machine": "cli m"}, 400, "printable"},
		"name is a key":                        {map[string]any{"name": "ambit_" + strings.Repeat("A", 43), "scope": "llm", "days": 30, "machine": "cli m"}, 400, "look like a key"},
		"name is a grant":                      {map[string]any{"name": "ambitgrant_abc", "scope": "llm", "days": 30, "machine": "cli m"}, 400, "look like a key"},
		"name has bearer":                      {map[string]any{"name": "Bearer abcdefgh", "scope": "llm", "days": 30, "machine": "cli m"}, 400, "look like a key"},
		"name is a token":                      {map[string]any{"name": "sk-or-v1-0123456789abcdef", "scope": "llm", "days": 30, "machine": "cli m"}, 400, "look like a key"},
		"control machine":                      {map[string]any{"name": "x", "scope": "llm", "days": 30, "machine": "cli a\nb"}, 400, "machine"},
		"unknown field":                        {map[string]any{"name": "x", "scope": "llm", "days": 30, "machine": "cli m", "role": "admin"}, 400, "JSON"},
		"too long for set":                     {map[string]any{"name": "x", "scope": "llm", "days": 365, "machine": "cli m"}, 400, "at most 90 days"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCLIFixture(t)
			f.keys.Settings.MaxDays = 90
			r, _ := f.start(t, tc.body)
			if r.Code != tc.code || !strings.Contains(r.Body.String(), tc.want) {
				t.Fatal(r.Code, r.Body.String())
			}
		})
	}
}

func TestCLIStartWhenKeysAreOffAndOtherContentTypes(t *testing.T) {
	f := newCLIFixture(t)
	f.keys.Settings.Enabled = false
	if r, _ := f.start(t, wantKey); r.Code != 409 || !strings.Contains(r.Body.String(), "keys are switched off") {
		t.Fatal(r.Code, r.Body.String())
	}
	req := httptest.NewRequest("POST", "/auth/cli/start", strings.NewReader("name=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	if w.Code != 415 {
		t.Fatal(w.Code)
	}
	req = httptest.NewRequest("POST", "/auth/cli/poll", strings.NewReader(strings.Repeat("a", 5000)))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
}

func TestCLIStartIsLimited(t *testing.T) {
	f := newCLIFixture(t)
	for i := 0; i < cliStartBurst; i++ {
		if r, _ := f.start(t, wantKey); r.Code != 200 {
			t.Fatalf("start %d: %d", i, r.Code)
		}
	}
	if r, _ := f.start(t, wantKey); r.Code != 429 {
		t.Fatal("one start more than the burst, at once:", r.Code)
	}
	f.advance(time.Second) // the clock of the key service counts whole seconds
	if r, _ := f.start(t, wantKey); r.Code != 200 {
		t.Fatal("after one interval:", r.Code)
	}
}

// The number of open requests is capped: more are refused until some end, and a refused start does not cost the limit.
func TestCLIStartIsCappedByTheOpenRequests(t *testing.T) {
	f := newCLIFixture(t)
	s := f.cat.cliSignIn()
	for i := 0; i < cliMaxOpen; i++ {
		s.requests = append(s.requests, &cliRequest{id: "x", code: "X", state: "pending", expires: f.clk.Now().Add(cliRequestTTL)})
	}
	for i := 0; i < 3*cliStartBurst; i++ { // refused starts do not use the limit up
		if r, _ := f.start(t, wantKey); r.Code != 429 {
			t.Fatal("start with every slot taken:", r.Code)
		}
	}
	// The refused starts left the limit as it was: with the slots free again, a whole burst starts at once, before the clock moves.
	s.requests = nil
	for i := 0; i < cliStartBurst; i++ {
		if r, _ := f.start(t, wantKey); r.Code != 200 {
			t.Fatalf("start %d of the burst after the slots were free: %d (refused starts used the limit up)", i, r.Code)
		}
	}
}

// startFrom starts a request as a caller whose address the gateway wrote.
func (f *cliFixture) startFrom(t *testing.T, addr string) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(wantKey)
	req := httptest.NewRequest("POST", "/auth/cli/start", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "10.244.0.9:41234" // the gateway pod
	req.Header.Set("X-Ambit-Client-Address", addr)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	return w
}

// #617 item 1: one caller address has its own start limit and cap; it cannot use up the limits of everyone else.
func TestCLIStartLimitIsPerCallerAddress(t *testing.T) {
	f := newCLIFixture(t)
	for i := 0; i < cliAddrBurst; i++ {
		if r := f.startFrom(t, "203.0.113.7"); r.Code != 200 {
			t.Fatalf("start %d: %d %s", i, r.Code, r.Body)
		}
	}
	if r := f.startFrom(t, "203.0.113.7"); r.Code != 429 {
		t.Fatal("one start more than the burst of one address:", r.Code)
	}
	if r := f.startFrom(t, "203.0.113.8"); r.Code != 200 {
		t.Fatal("another address is not held back:", r.Code, r.Body)
	}
	if r, _ := f.start(t, wantKey); r.Code != 200 {
		t.Fatal("a start with no address is not held back by an address:", r.Code)
	}
	f.advance(cliAddrEvery + time.Second)
	if r := f.startFrom(t, "203.0.113.7"); r.Code != 200 {
		t.Fatal("after one interval:", r.Code)
	}
}

func TestCLIStartCapIsPerCallerAddress(t *testing.T) {
	f := newCLIFixture(t)
	for i := 0; i < cliAddrOpen; i++ {
		f.advance(cliAddrEvery + time.Second)
		if r := f.startFrom(t, "203.0.113.7"); r.Code != 200 {
			t.Fatalf("start %d: %d %s", i, r.Code, r.Body)
		}
	}
	f.advance(time.Minute) // the limit is no reason now: the cap is
	if r := f.startFrom(t, "203.0.113.7"); r.Code != 429 {
		t.Fatal("start beyond the cap of one address:", r.Code)
	}
	if r := f.startFrom(t, "203.0.113.8"); r.Code != 200 {
		t.Fatal("another address is not held back by the cap:", r.Code, r.Body)
	}
}

// An IPv6 caller has a whole /48 (a free tunnel gives one): its addresses share one limit. An IPv4-mapped IPv6 address is the IPv4 address.
func TestCLIStartLimitCountsAnIPv6Prefix(t *testing.T) {
	if addrKey("2001:db8:1:2::1") != addrKey("2001:db8:1:2:ffff::9") || addrKey("2001:db8:1:2::1") != addrKey("2001:db8:1:3::1") || addrKey("2001:db8:1:2::1") == addrKey("2001:db8:2:2::1") {
		t.Fatal("a /48 is one caller")
	}
	if addrKey("::ffff:203.0.113.7") != addrKey("203.0.113.7") || addrKey("") != "" || addrKey("not an address") != "" {
		t.Fatal("mapped, empty and invalid addresses")
	}
	f := newCLIFixture(t)
	for i := 0; i < cliAddrBurst; i++ {
		if r := f.startFrom(t, "2001:db8:1:2::"+itoa(i+1)); r.Code != 200 {
			t.Fatalf("start %d: %d", i, r.Code)
		}
	}
	if r := f.startFrom(t, "2001:db8:1:3::99"); r.Code != 429 {
		t.Fatal("another address of the same /48:", r.Code)
	}
}

// #617 item 2: with the switch off, a poll and a grant are refused too; a grant is not used up by the refusal.
func TestCLIPollAndGrantAreRefusedWhenDeviceSignInIsOff(t *testing.T) {
	f := newCLIFixture(t)
	secret, _ := f.approve(t, "user09@acme.com")
	f.advance(2 * time.Second)
	_, m := f.poll(t, secret)
	grant, _ := m["grant"].(string)
	if grant == "" {
		t.Fatalf("poll: %v", m)
	}
	f.keys.Settings.DeviceSignInOff = true
	if r, m := f.poll(t, secret); r.Code != 409 || m["reason"] != "device-sign-in-off" {
		t.Fatal("poll with the switch off:", r.Code, r.Body.String())
	}
	if r := f.createWith(t, grant, keyBody); r.Code != 409 || !strings.Contains(r.Body.String(), `"reason":"device-sign-in-off"`) {
		t.Fatal("grant with the switch off:", r.Code, r.Body.String())
	}
	f.keys.Settings.DeviceSignInOff = false
	if r := f.createWith(t, grant, keyBody); r.Code != 201 {
		t.Fatal("the grant was used up by the refusal:", r.Code, r.Body.String())
	}
}

// #617 item 3: a 409 of the start names its reason, so the CLI can say what to do.
func TestCLIStartRefusalNamesItsReason(t *testing.T) {
	f := newCLIFixture(t)
	f.keys.Settings.DeviceSignInOff = true
	if r, _ := f.start(t, wantKey); r.Code != 409 || !strings.Contains(r.Body.String(), `"reason":"device-sign-in-off"`) {
		t.Fatal(r.Code, r.Body.String())
	}
	f.keys.Settings.DeviceSignInOff = false
	f.keys.Settings.Enabled = false
	if r, _ := f.start(t, wantKey); r.Code != 409 || !strings.Contains(r.Body.String(), `"reason":"keys-off"`) {
		t.Fatal(r.Code, r.Body.String())
	}
}

func TestCLICodeAlphabet(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 3000; i++ {
		c := newCLICode()
		if len(c) != cliCodeLength || strings.ContainsAny(c, "AEIOULY01") {
			t.Fatalf("code %q", c)
		}
		seen[c] = true
	}
	if len(seen) < 2990 {
		t.Fatalf("%d different codes in 3000", len(seen))
	}
	if normaliseCode(" bcdf-2345 ") != "BCDF2345" || showCode("BCDF2345") != "BCDF-2345" {
		t.Fatal("code format")
	}
}

func TestCLIStepsAreInTheKeyHistory(t *testing.T) {
	f := newCLIFixture(t)
	secret, _ := f.approve(t, "user09@acme.com")
	_, s := f.start(t, wantKey)
	ck := f.cookie("user09@acme.com", RoleViewer)
	var v cliView
	json.Unmarshal(f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": s.UserCode}).Body.Bytes(), &v)
	f.call(t, "POST", "/api/cli/requests/"+v.ID+"/deny", ck, map[string]any{})
	_, m := f.poll(t, secret)
	f.createWith(t, m["grant"].(string), keyBody)
	body := f.call(t, "GET", "/api/admin/key-events", f.cookie("admin@acme.com", RoleAdmin), nil).Body.String()
	for _, want := range []string{"cli-signin-open", "cli-signin-confirm", "cli-signin-deny", `cli work-mac`, "laptop"} {
		if !strings.Contains(body, want) {
			t.Errorf("the key history lacks %q:\n%s", want, body)
		}
	}
	for _, secret := range []string{s.UserCode, s.DeviceSecret, secret, strings.ReplaceAll(s.UserCode, "-", "")} {
		if strings.Contains(body, secret) {
			t.Errorf("the key history holds a code or a secret")
		}
	}
}

func TestCLISignInLogsHoldNoCodeSecretGrantOrKey(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)
	f := newCLIFixture(t)
	r, s := f.start(t, wantKey)
	secret, ck := f.approve(t, "user09@acme.com")
	_, m := f.poll(t, secret)
	grant := m["grant"].(string)
	c := f.createWith(t, grant, keyBody)
	f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": "BBBB-BBBB"})
	var created createdKey
	json.Unmarshal(c.Body.Bytes(), &created)
	if logs.Len() == 0 || !strings.Contains(logs.String(), "cli sign-in started") {
		t.Fatalf("no log line for the start:\n%s", logs.String())
	}
	for _, secret := range []string{s.UserCode, strings.ReplaceAll(s.UserCode, "-", ""), s.DeviceSecret, secret, grant, created.Key, "BBBBBBBB", "BBBB-BBBB", r.Body.String()} {
		if secret != "" && strings.Contains(logs.String(), secret) {
			t.Fatalf("the log holds %q:\n%s", secret, logs.String())
		}
	}
}

func TestCLISessionFromBeforeTheUpgradeCannotConfirm(t *testing.T) {
	f := newCLIFixture(t)
	_, s := f.start(t, wantKey)
	old := Session{ID: randomString(), Email: "user09@acme.com", Role: RoleViewer, Exp: time.Now().Add(time.Hour).Unix()}
	f.auth.Sessions.Add(old.ID, old.Email, old.Exp)
	ck := &http.Cookie{Name: SessionCookie, Value: f.auth.codec.Encode(old)}
	var v cliView
	json.Unmarshal(f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": s.UserCode}).Body.Bytes(), &v)
	r := f.call(t, "POST", "/api/cli/requests/"+v.ID+"/confirm", ck, map[string]any{})
	if r.Code != 401 || !strings.Contains(r.Body.String(), "Sign in again to create keys") {
		t.Fatal(r.Code, r.Body.String())
	}
}

func TestCLIRoutesNeedAJSONBodyAndASessionWhereTheySay(t *testing.T) {
	f := newCLIFixture(t)
	if r := f.call(t, "POST", "/api/cli/lookup", nil, map[string]any{"code": "X"}); r.Code != 401 {
		t.Fatal("lookup without a session:", r.Code)
	}
	req := httptest.NewRequest("POST", "/api/cli/lookup", strings.NewReader("code=X"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(f.cookie("user09@acme.com", RoleViewer))
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	if w.Code != 415 {
		t.Fatal("a form post:", w.Code)
	}
	if r := f.call(t, "GET", "/auth/cli/start", nil, nil); r.Code == 200 {
		t.Fatal("GET start")
	}
}

func eventsOf(t *testing.T, f *cliFixture) []KeyEvent {
	t.Helper()
	var out struct{ Events []KeyEvent }
	json.Unmarshal(f.call(t, "GET", "/api/admin/key-events", f.cookie("admin@acme.com", RoleAdmin), nil).Body.Bytes(), &out)
	return out.Events
}

func countAction(evs []KeyEvent, action string) int {
	n := 0
	for _, e := range evs {
		if e.Action == action {
			n++
		}
	}
	return n
}

func TestCLIFirstLookupIsTheOnlyOpenRecord(t *testing.T) {
	f := newCLIFixture(t)
	_, s := f.start(t, wantKey)
	ck := f.cookie("user09@acme.com", RoleViewer)
	for i := 0; i < 5; i++ {
		if r := f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": s.UserCode}); r.Code != 200 {
			t.Fatal(r.Code)
		}
	}
	if n := countAction(eventsOf(t, f), "cli-signin-open"); n != 1 {
		t.Fatalf("%d open records for 5 lookups of one code", n)
	}
}

func TestCLIAPersonHasABudgetOfLookupsAnHour(t *testing.T) {
	f := newCLIFixture(t)
	a := f.cookie("user09@acme.com", RoleViewer)
	codes := []string{}
	for i := 0; i < 12; i++ {
		f.advance(10 * time.Second) // the start limit
		_, s := f.start(t, wantKey)
		codes = append(codes, s.UserCode)
	}
	for i := 0; i < 10; i++ {
		if r := f.call(t, "POST", "/api/cli/lookup", a, map[string]any{"code": codes[i]}); r.Code != 200 {
			t.Fatalf("lookup %d: %d", i, r.Code)
		}
	}
	if r := f.call(t, "POST", "/api/cli/lookup", a, map[string]any{"code": codes[10]}); r.Code != 429 {
		t.Fatalf("the 11th lookup: %d", r.Code)
	}
	// A second session of the same person shares the budget; another person has their own.
	if r := f.call(t, "POST", "/api/cli/lookup", f.cookie("user09@acme.com", RoleViewer), map[string]any{"code": codes[10]}); r.Code != 429 {
		t.Fatalf("another session: %d", r.Code)
	}
	if r := f.call(t, "POST", "/api/cli/lookup", f.cookie("user10@acme.com", RoleViewer), map[string]any{"code": codes[10]}); r.Code != 200 {
		t.Fatalf("another person: %d", r.Code)
	}
	if n := countAction(eventsOf(t, f), "cli-signin-open"); n > 11 {
		t.Fatalf("%d open records", n)
	}
	f.advance(time.Hour + time.Second)
	_, s := f.start(t, wantKey)
	if r := f.call(t, "POST", "/api/cli/lookup", a, map[string]any{"code": s.UserCode}); r.Code != 200 {
		t.Fatalf("after an hour: %d", r.Code)
	}
}

func TestCLIPollTellsWhoConfirmed(t *testing.T) {
	f := newCLIFixture(t)
	secret, _ := f.approve(t, "mallory@acme.com")
	_, m := f.poll(t, secret)
	if m["email"] != "mallory@acme.com" {
		t.Fatalf("poll: %v", m)
	}
}

// An administrator can link a confirm to the key it made, and to the address that started the request.
func TestCLIHistoryLinksTheConfirmToTheKeyAndTheAddress(t *testing.T) {
	f := newCLIFixture(t)
	b, _ := json.Marshal(wantKey)
	req := httptest.NewRequest("POST", "/auth/cli/start", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", "198.51.100.9")
	req.Header.Set("X-Ambit-Client-Address", "203.0.113.7") // written by the gateway
	req.RemoteAddr = "10.244.0.9:5555"                      // the gateway pod: not recorded
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	var s cliStart
	json.Unmarshal(w.Body.Bytes(), &s)
	ck := f.cookie("user09@acme.com", RoleViewer)
	var v cliView
	json.Unmarshal(f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": s.UserCode}).Body.Bytes(), &v)
	f.call(t, "POST", "/api/cli/requests/"+v.ID+"/confirm", ck, map[string]any{})
	f.advance(2 * time.Second)
	_, m := f.poll(t, s.DeviceSecret)
	if r := f.createWith(t, m["grant"].(string), keyBody); r.Code != 201 {
		t.Fatal(r.Code, r.Body.String())
	}
	evs := eventsOf(t, f)
	for _, action := range []string{"cli-signin-open", "cli-signin-confirm", "create"} {
		found := false
		for _, e := range evs {
			if e.Action == action && strings.Contains(e.Detail, v.ID) && strings.Contains(e.Detail, `"from":"203.0.113.7"`) && strings.Contains(e.Detail, `"forwardedFor":"198.51.100.9"`) && strings.Contains(e.Detail, `"via":"cli"`) {
				found = true
			}
		}
		if !found {
			t.Errorf("no %q record with the request ID and the addresses:\n%+v", action, evs)
		}
	}
	// A key made in the console has no such detail.
	f.create(t, ck, "llm", 30)
	for _, e := range eventsOf(t, f)[:1] {
		if e.Action == "create" && e.Detail != "" {
			t.Fatalf("a console key carries a detail: %+v", e)
		}
	}
}

func TestCLIStartAcceptsAHostName(t *testing.T) {
	f := newCLIFixture(t)
	body := map[string]any{"name": "ambit CLI on Alices-MacBook-Pro.local", "scope": "llm", "days": 30, "machine": "cli Alices-MacBook-Pro.local"}
	if r, _ := f.start(t, body); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
}

// Typing a code again does not use the budget of new codes: re-entering a code cannot lock a person out.
func TestCLIRepeatLookupsDoNotSpendTheBudget(t *testing.T) {
	f := newCLIFixture(t)
	a := f.cookie("user09@acme.com", RoleViewer)
	codes := []string{}
	for i := 0; i < 11; i++ {
		f.advance(10 * time.Second)
		_, s := f.start(t, wantKey)
		codes = append(codes, s.UserCode)
	}
	for i := 0; i < cliMaxLookups; i++ { // one code, as often as a code may be looked up: only the first spends
		if r := f.call(t, "POST", "/api/cli/lookup", a, map[string]any{"code": codes[0]}); r.Code != 200 {
			t.Fatalf("code 0, try %d: %d", i, r.Code)
		}
	}
	for i := 1; i < 10; i++ { // 10 codes in all: the budget
		if r := f.call(t, "POST", "/api/cli/lookup", a, map[string]any{"code": codes[i]}); r.Code != 200 {
			t.Fatalf("code %d: %d", i, r.Code)
		}
	}
	if r := f.call(t, "POST", "/api/cli/lookup", a, map[string]any{"code": codes[10]}); r.Code != 429 {
		t.Fatalf("the 11th code: %d", r.Code)
	}
	// With the budget spent, the person can still open a code they looked up before, and decide it.
	if r := f.call(t, "POST", "/api/cli/lookup", a, map[string]any{"code": codes[1]}); r.Code != 200 {
		t.Fatalf("a code looked up before: %d", r.Code)
	}
}

// Names may contain any characters (#474); only characters that hide or fake text are refused.
func TestCLINamesAllowAnyPrintableText(t *testing.T) {
	ok := []string{"Büro-Laptop", "내 노트북", "仕事用　ノート", "work\u00a0laptop", "Zoë's Mac (2)", "laptop 💻", "family 👨\u200d👩\u200d👧", "heart \u2764\ufe0f\u200d\U0001f525", "é", "a/b:c#d"}
	bad := []string{"a\u200bb", "a\u2060b", "a\ufeffb", "a\u202eb", "a\u2066b", "a\u200eb", "a\u061cb", "a\u2028b", "a\u2029b", "a\tb", "a\nb", "\u200dx", "a\u200db", "a \u200d b", "x\u200d"}
	for _, n := range ok {
		if !plainText(n) {
			t.Errorf("%q is refused", n)
		}
	}
	for _, n := range bad {
		if plainText(n) {
			t.Errorf("%q is accepted", n)
		}
	}
	f := newCLIFixture(t)
	body := map[string]any{"name": "仕事用\u3000ノート 👨\u200d👩\u200d👧", "scope": "llm", "days": 30, "machine": "cli m"}
	if r, _ := f.start(t, body); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
}

// #605: the confirmation page shows the address that started the request, as the gateway wrote it; with no valid address in
// the header it shows none (the peer address is the gateway's), and X-Forwarded-For is never shown as the address.
func TestCLILookupShowsTheAddressTheGatewayWrote(t *testing.T) {
	for _, c := range []struct {
		header, xff, want string
		shared            bool
	}{
		{"203.0.113.7", "198.51.100.9", "203.0.113.7", false},
		{"2001:db8::1", "", "2001:db8::1", false},
		{"", "198.51.100.9", "", false},
		{"not an address", "", "", false},
		{"10.0.12.34", "", "10.0.12.34", true}, // a node of the cluster
	} {
		f := newCLIFixture(t)
		b, _ := json.Marshal(wantKey)
		req := httptest.NewRequest("POST", "/auth/cli/start", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "10.244.0.9:41234" // the gateway pod
		if c.header != "" {
			req.Header.Set("X-Ambit-Client-Address", c.header)
		}
		if c.xff != "" {
			req.Header.Set("X-Forwarded-For", c.xff)
		}
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, req)
		var s cliStart
		_ = json.Unmarshal(w.Body.Bytes(), &s)
		if w.Code != 200 || s.UserCode == "" {
			t.Fatalf("start: %d %s", w.Code, w.Body)
		}
		r := f.call(t, "POST", "/api/cli/lookup", f.cookie("user30@acme.com", RoleViewer), map[string]any{"code": s.UserCode})
		var v cliView
		_ = json.Unmarshal(r.Body.Bytes(), &v)
		if r.Code != 200 || v.From != c.want || v.FromShared != c.shared || strings.Contains(r.Body.String(), "10.244.0.9") {
			t.Errorf("header %q: from %q (want %q), %d %s", c.header, v.From, c.want, r.Code, r.Body)
		}
	}
}

// The name limit counts characters, as the message says and as the key service does: 100 characters of 3 bytes start.
func TestCLIStartCountsTheNameInCharacters(t *testing.T) {
	f := newCLIFixture(t)
	r, _ := f.start(t, map[string]any{"name": strings.Repeat("名", 100), "scope": "llm", "days": 30, "machine": "cli m"})
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
}

// apiKeys.deviceSignIn=false: the start, the lookup and the decision are refused with one clear message and a record, and
// keys made in the console still work.
func TestCLISignInCanBeSwitchedOff(t *testing.T) {
	f := newCLIFixture(t)
	f.keys.Settings.DeviceSignInOff = true
	r, _ := f.start(t, wantKey)
	if r.Code != 409 || !strings.Contains(r.Body.String(), "sign-in of commands is switched off") {
		t.Fatal(r.Code, r.Body.String())
	}
	ck := f.cookie("user09@acme.com", RoleViewer)
	if l := f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": "BCDF-GHJK"}); l.Code != 409 {
		t.Fatal("lookup:", l.Code, l.Body.String())
	}
	for _, p := range []string{"confirm", "deny"} {
		if d := f.call(t, "POST", "/api/cli/requests/anything/"+p, ck, map[string]any{}); d.Code != 409 {
			t.Fatal(p, d.Code, d.Body.String())
		}
	}
	if c := f.call(t, "POST", "/api/keys", ck, keyBody); c.Code != 201 {
		t.Fatal("a key made in the console must still work:", c.Code, c.Body.String())
	}
	f.keys.Settings.DeviceSignInOff = false
	if r, _ := f.start(t, wantKey); r.Code != 200 {
		t.Fatal("switched on again:", r.Code, r.Body.String())
	}
}

// #617 review: the switch is checked before the poll takes the grant: an approved request keeps its grant while the switch is off.
func TestCLIApprovedRequestKeepsItsGrantWhileTheSwitchIsOff(t *testing.T) {
	f := newCLIFixture(t)
	secret, _ := f.approve(t, "user09@acme.com")
	f.advance(2 * time.Second)
	f.keys.Settings.DeviceSignInOff = true
	if r, m := f.poll(t, secret); r.Code != 409 || m["reason"] != "device-sign-in-off" {
		t.Fatal("poll with the switch off:", r.Code, r.Body.String())
	}
	f.keys.Settings.DeviceSignInOff = false
	f.advance(2 * time.Second)
	if _, m := f.poll(t, secret); m["grant"] == nil || m["grant"] == "" {
		t.Fatalf("the refused poll used up the grant: %v", m)
	}
}

// #617 review: a start that the global limit refuses uses up nothing of its address, so an office behind one address is not
// held back by the limit of everyone after the global limit is free again.
func TestCLIStartRefusedByTheGlobalLimitKeepsTheAddressLimit(t *testing.T) {
	f := newCLIFixture(t)
	for i := 0; i < cliStartBurst; i++ { // empty the global limit with starts that carry no address
		if r, _ := f.start(t, wantKey); r.Code != 200 {
			t.Fatalf("start %d: %d", i, r.Code)
		}
	}
	for i := 0; i < cliAddrBurst; i++ {
		if r := f.startFrom(t, "203.0.113.7"); r.Code != 429 {
			t.Fatalf("while the global limit is empty: %d", r.Code)
		}
	}
	f.advance(cliStartEvery * time.Duration(cliAddrBurst) * 2) // global tokens are back for the whole burst of the address
	for i := 0; i < cliAddrBurst; i++ {
		if r := f.startFrom(t, "203.0.113.7"); r.Code != 200 {
			t.Fatalf("the refused starts used up the address limit: start %d: %d %s", i, r.Code, r.Body)
		}
	}
}

// #617 review: a request that was denied does not count against the open cap of its address, whether or not its command polled.
func TestCLIDeniedRequestFreesItsAddressCap(t *testing.T) {
	f := newCLIFixture(t)
	for i := 0; i < cliAddrOpen; i++ {
		f.advance(cliAddrEvery + time.Second)
		ck := f.cookie(fmt.Sprintf("user%02d@acme.com", i), RoleViewer) // one person for each request: a person has a limit of lookups too
		req := httptest.NewRequest("POST", "/auth/cli/start", strings.NewReader(`{"name":"laptop","scope":"both","days":90,"machine":"cli work-mac"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Ambit-Client-Address", "203.0.113.7")
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, req)
		var s cliStart
		json.Unmarshal(w.Body.Bytes(), &s)
		if w.Code != 200 {
			t.Fatalf("start %d: %d %s", i, w.Code, w.Body)
		}
		l := f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": s.UserCode})
		var v cliView
		json.Unmarshal(l.Body.Bytes(), &v)
		if c := f.call(t, "POST", "/api/cli/requests/"+v.ID+"/deny", ck, map[string]any{}); c.Code != 204 {
			t.Fatalf("deny %d: %d %s", i, c.Code, c.Body)
		}
	}
	f.advance(time.Minute)
	if r := f.startFrom(t, "203.0.113.7"); r.Code != 200 {
		t.Fatal("denied requests still hold the cap:", r.Code, r.Body)
	}
}

// The page tells a person that a private or shared address does not show who started the command: these are the addresses
// that a node or a load balancer puts in place of the caller's.
func TestSharedAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"10.0.12.34": true, "172.16.5.1": true, "172.31.255.254": true, "192.168.1.20": true, "100.64.0.1": true, "100.127.255.255": true,
		"127.0.0.1": true, "169.254.1.1": true, "::1": true, "fe80::1": true, "fd12:3456::1": true, "::ffff:10.0.0.1": true, "0.0.0.0": true,
		"203.0.113.7": false, "100.128.0.1": false, "172.32.0.1": false, "2001:db8::1": false, "::ffff:203.0.113.7": false, "": false, "not an address": false,
	} {
		if got := sharedAddr(addr); got != want {
			t.Errorf("sharedAddr(%q) = %v, want %v", addr, got, want)
		}
	}
}

// Security review of #617: behind a load balancer or a node that replaces the caller's address, every caller has the same private
// address. A limit by it would hold back everyone together, and one caller could refuse all the others: such starts have the
// global limit only, as before.
func TestCLIStartFromAPrivateAddressHasTheGlobalLimitOnly(t *testing.T) {
	for _, addr := range []string{"10.0.12.34", "172.16.4.9", "192.168.1.5", "100.64.0.7", "127.0.0.1", "169.254.3.3", "fd12:3456::9", "fe80::1"} {
		f := newCLIFixture(t)
		for i := 0; i < cliStartBurst; i++ {
			if r := f.startFrom(t, addr); r.Code != 200 {
				t.Fatalf("%s: start %d is limited by its address: %d %s", addr, i, r.Code, r.Body)
			}
		}
		if r := f.startFrom(t, addr); r.Code != 429 {
			t.Fatalf("%s: the global limit applies: %d", addr, r.Code)
		}
	}
	f := newCLIFixture(t)
	for i := 0; i < cliAddrOpen+5; i++ { // more waiting requests than the cap of one address
		f.advance(cliAddrEvery)
		if r := f.startFrom(t, "10.0.12.34"); r.Code != 200 {
			t.Fatalf("start %d: the address cap applies to a private address: %d", i, r.Code)
		}
	}
}

// Security review of #617: a start that its own address limit refuses spends nothing of the global limit, so that one address
// cannot empty the global limit alone.
func TestCLIStartRefusedByItsAddressLimitLeavesTheGlobalLimitAlone(t *testing.T) {
	f := newCLIFixture(t)
	for i := 0; i < cliStartBurst+10; i++ { // no clock movement: the first cliAddrBurst pass, the rest are refused by the address
		want := 429
		if i < cliAddrBurst {
			want = 200
		}
		if r := f.startFrom(t, "203.0.113.7"); r.Code != want {
			t.Fatalf("start %d of one address: %d, want %d", i, r.Code, want)
		}
	}
	for i := 0; i < cliStartBurst-cliAddrBurst; i++ { // the global tokens that are left are there for other callers
		if r := f.startFrom(t, "198.51.100."+itoa(i+1)); r.Code != 200 {
			t.Fatalf("another address, start %d: %d (refused starts spent the global limit)", i, r.Code)
		}
	}
}
