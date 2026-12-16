package console

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/craftsman-apps/ambit/internal/refusal"
	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/grpc"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// sinkFor gives the catalog a collector that keeps what the console sends.
func sinkFor(t *testing.T, cat *Catalog) *otlpSink {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sink := &otlpSink{}
	gs := grpc.NewServer()
	collogs.RegisterLogsServiceServer(gs, sink)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	rec, err := NewAppRecorder(lis.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rec.Close)
	sink.rec = rec
	cat.AppAudit = rec
	return sink
}

// refusals are the records of kind "refusal" that arrived, oldest first.
func (f *otlpSink) refusals() []map[string]string {
	f.rec.Flush()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]string
	for _, m := range f.got {
		if m["ambit.kind"] == refusal.Kind {
			out = append(out, m)
		}
	}
	return out
}

func wantRefusal(t *testing.T, sink *otlpSink, want map[string]string) map[string]string {
	t.Helper()
	got := sink.refusals()
	if len(got) == 0 {
		t.Fatalf("no refusal record, want %v", want)
	}
	last := got[len(got)-1]
	for k, v := range want {
		if last[k] != v {
			t.Errorf("%s = %q, want %q (record %v)", k, last[k], v, last)
		}
	}
	return last
}

// G7: a request without a session is refused with 401: the record has the route and the caller's address, no person.
// The login page's own "who am I" question is not a refusal.
func TestNotSignedInIsRecorded(t *testing.T) {
	f := newKeysFixture(t)
	sink := sinkFor(t, f.cat)
	if r := f.call(t, "GET", "/api/me", nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatal(r.Code)
	}
	if len(sink.refusals()) != 0 {
		t.Fatalf("GET /api/me recorded: %v", sink.refusals())
	}
	if r := f.call(t, "GET", "/api/keys", nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatal(r.Code)
	}
	rec := wantRefusal(t, sink, map[string]string{"ambit.kind": "refusal", "ambit.refusal.area": "console-api", "ambit.refusal": "not-signed-in",
		"ambit.refusal.route": "GET /api/keys", "ambit.refusal.status": "401", "ambit.actor": ""})
	if rec["ambit.refusal.source"] != "" { // behind the gateway the console does not know the caller's address: it must not write the gateway's
		t.Errorf("a source address that is the gateway's: %v", rec)
	}
}

// G7: a viewer who calls an admin route is refused with 403: the record has the person, the role, the route pattern.
func TestRoleRefusalIsRecorded(t *testing.T) {
	f := newTestFixture(t)
	sink := f.withAuditSink(t)
	ck := f.cookie("viewer01@acme.com", RoleViewer)
	body := map[string]any{"name": "x"}
	for _, c := range []struct{ method, path, route string }{
		{"PUT", "/api/access-rules/payroll", "PUT /api/access-rules/{name}"},
		{"POST", "/api/access-rules", "POST /api/access-rules"},
		{"GET", "/api/admin/keys", "GET /api/admin/keys"},
		{"GET", "/api/groups", "GET /api/groups"},
	} {
		if r := f.call(t, c.method, c.path, ck, body); r.Code != http.StatusForbidden {
			t.Fatalf("%s %s: %d %s", c.method, c.path, r.Code, r.Body.String())
		}
		wantRefusal(t, sink, map[string]string{"ambit.refusal.area": "console-api", "ambit.refusal": "not-allowed", "ambit.actor": "viewer01@acme.com",
			"ambit.actor.role": "viewer", "ambit.refusal.route": c.route, "ambit.refusal.status": "403"})
	}
	// An allowed request writes no refusal.
	n := len(sink.refusals())
	if r := f.call(t, "GET", "/api/keys", ck, nil); r.Code != http.StatusOK {
		t.Fatal(r.Code)
	}
	if len(sink.refusals()) != n {
		t.Error("an allowed request was recorded as a refusal")
	}
}

// G7: a loop of refused requests cannot flood the records: 5, then the rest is counted.
func TestARefusalLoopIsRateLimited(t *testing.T) {
	f := newTestFixture(t)
	sink := f.withAuditSink(t)
	ck := f.cookie("viewer01@acme.com", RoleViewer)
	for i := 0; i < 200; i++ {
		f.call(t, "GET", "/api/admin/keys", ck, nil)
	}
	if n := len(sink.refusals()); n != 5 {
		t.Errorf("%d records for 200 refused requests, want 5", n)
	}
}

// The decision on a server request has its own record (app-approval): the refusal record does not repeat it.
func TestAppRequestRefusalIsNotRecordedTwice(t *testing.T) {
	h, _, auth, sink := appAuditFixture(t, nil)
	s := Session{ID: randomString(), Email: "viewer01@acme.com", Role: RoleViewer, Exp: t0.Add(24 * 365 * 3600 * 1e9).Unix(), SignedIn: t0.Unix()}
	auth.Sessions.Add(s.ID, s.Email, s.Exp)
	ck := &http.Cookie{Name: SessionCookie, Value: auth.codec.Encode(s)}
	if r := do(t, h, "POST", "/api/server-requests/anything/approve", ck, map[string]any{}); r.Code != http.StatusForbidden {
		t.Fatal(r.Code, r.Body.String())
	}
	if got := sink.actions(); len(got) != 1 || got[0] != "approve-refused" {
		t.Fatalf("app records %v", got)
	}
	if n := len(sink.refusals()); n != 0 {
		t.Errorf("%d refusal records next to the app record", n)
	}
}

// G12: key creation refused by policy is recorded with the person and the reason; a mistake in the input is not.
func TestRefusedKeyCreationIsRecorded(t *testing.T) {
	f := newKeysFixture(t)
	sink := sinkFor(t, f.cat)
	if err := f.k8s.Create(context.Background(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: f.keys.Namespace},
		Data: map[string]string{"emails": `["gone01@acme.com"]`}}); err != nil {
		t.Fatal(err)
	}
	good := map[string]any{"name": "laptop", "scope": "both", "days": 90}
	if r := f.call(t, "POST", "/api/keys", f.cookie("gone01@acme.com", RoleViewer), good); r.Code != http.StatusForbidden {
		t.Fatal(r.Code, r.Body.String())
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal.area": "key-create", "ambit.refusal": "offboarded", "ambit.actor": "gone01@acme.com", "ambit.refusal.status": "403"})
	f.keys.PerHour = 1
	ck := f.cookie("user01@acme.com", RoleViewer)
	f.create(t, ck, "both", 90)
	if r := f.call(t, "POST", "/api/keys", ck, good); r.Code != http.StatusTooManyRequests {
		t.Fatal(r.Code, r.Body.String())
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal.area": "key-create", "ambit.refusal": "key-limit", "ambit.actor": "user01@acme.com", "ambit.refusal.status": "429"})
	f.keys.Settings.Enabled = false
	if r := f.call(t, "POST", "/api/keys", ck, good); r.Code != http.StatusConflict {
		t.Fatal(r.Code, r.Body.String())
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal.area": "key-create", "ambit.refusal": "keys-off", "ambit.actor": "user01@acme.com", "ambit.refusal.status": "409"})
	f.keys.Settings.Enabled = true
	n := len(sink.refusals())
	if r := f.call(t, "POST", "/api/keys", ck, map[string]any{"name": "", "scope": "both", "days": 90}); r.Code != http.StatusBadRequest {
		t.Fatal(r.Code)
	}
	if len(sink.refusals()) != n {
		t.Error("a mistake in the input was recorded as a refusal")
	}
	for _, m := range sink.refusals() { // reasons and names only
		for k, v := range m {
			if strings.Contains(v, "ambit_") {
				t.Errorf("%s holds a key: %q", k, v)
			}
		}
	}
}

// G12: agent creation refused (agents off) is recorded.
func TestRefusedAgentCreationIsRecorded(t *testing.T) {
	f := newKeysFixture(t)
	sink := sinkFor(t, f.cat)
	f.keys.Agents.Enabled = false
	r := f.call(t, "POST", "/api/agents", f.cookie("user01@acme.com", RoleViewer), map[string]any{"displayName": "Helper", "platform": "chatgpt", "scope": []string{}})
	if r.Code != http.StatusConflict {
		t.Fatal(r.Code, r.Body.String())
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal.area": "agent-create", "ambit.refusal": "agents-off", "ambit.actor": "user01@acme.com", "ambit.refusal.status": "409"})
}

// G12: a test press for a tool that is not read-only, or for a server with no such tool, is recorded as a console-test refusal.
func TestConsoleTestRefusalsForToolsThatAreNotReadOnlyAreRecorded(t *testing.T) {
	f := newTestFixture(t)
	sink := f.withAuditSink(t)
	ck := f.cookie("user01@acme.com", RoleViewer)
	if r := f.call(t, "POST", "/api/test/server/crm/call", ck, map[string]any{"tool": "wipe"}); r.Code != http.StatusBadRequest {
		t.Fatal(r.Code, r.Body.String())
	}
	rec := sink.last()
	for k, want := range map[string]string{"ambit.kind": "console-test", "ambit.actor": "user01@acme.com", "mcp.target": "crm", "ambit.test.action": "call",
		"ambit.test.outcome": "console-refused", "ambit.test.reason": "tool not read-only", "ambit.test.tool": ""} {
		if rec[k] != want {
			t.Errorf("%s = %q, want %q", k, rec[k], want)
		}
	}
	if r := f.call(t, "POST", "/api/test/server/bare/tools", ck, map[string]any{}); r.Code != http.StatusConflict {
		t.Fatal(r.Code, r.Body.String())
	}
	rec = sink.last()
	if rec["ambit.test.reason"] != "no read-only tool" || rec["mcp.target"] != "bare" || rec["ambit.test.outcome"] != "console-refused" {
		t.Errorf("%v", rec)
	}
}

// A loop of such presses is limited like the other refusals: 5 records, the rest counted into the next one.
func TestConsoleTestRefusalsAreRateLimited(t *testing.T) {
	f := newTestFixture(t)
	sink := f.withAuditSink(t)
	ck := f.cookie("user01@acme.com", RoleViewer)
	for i := 0; i < 50; i++ {
		f.call(t, "POST", "/api/test/server/crm/call", ck, map[string]any{"tool": "wipe"})
	}
	sink.rec.Flush()
	sink.mu.Lock()
	defer sink.mu.Unlock()
	n := 0
	for _, r := range sink.got {
		if r["ambit.kind"] == "console-test" {
			n++
		}
	}
	if n != 5 {
		t.Errorf("%d console-test records for 50 presses, want 5", n)
	}
}

// G8: the refusals of the device sign-in are recorded: wrong codes (and the lockout after them), a cancelled code, a poll
// after Deny, a poll of an expired request, and a key that is not the one the person approved. No record holds a code or a secret.
func TestCLISignInRefusalsAreRecorded(t *testing.T) {
	f := newCLIFixture(t)
	sink := sinkFor(t, f.cat)
	ck := f.cookie("user09@acme.com", RoleViewer)
	_, s := f.start(t, wantKey)

	// wrong codes, then the lockout
	for i := 0; i < 5; i++ {
		f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": "BBBB-BBBB"})
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal.area": "cli-sign-in", "ambit.refusal": "wrong-code", "ambit.actor": "user09@acme.com",
		"ambit.actor.role": "viewer", "ambit.refusal.status": "404", "ambit.refusal.route": "POST /api/cli/lookup"})
	if r := f.call(t, "POST", "/api/cli/lookup", ck, map[string]any{"code": s.UserCode}); r.Code != 429 {
		t.Fatal(r.Code)
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal": "locked-out", "ambit.actor": "user09@acme.com", "ambit.refusal.status": "429"})

	// a code that is looked up too often is cancelled
	f.advance(11 * 60e9)
	_, s2 := f.start(t, wantKey)
	ck2 := f.cookie("user10@acme.com", RoleViewer)
	for i := 0; i < 6; i++ {
		f.call(t, "POST", "/api/cli/lookup", ck2, map[string]any{"code": s2.UserCode})
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal": "code-cancelled", "ambit.actor": "user10@acme.com", "ambit.refusal.status": "404"})

	// poll after Deny, poll of an unknown or expired request
	_, s3 := f.start(t, wantKey)
	ck3 := f.cookie("user11@acme.com", RoleViewer)
	l := f.call(t, "POST", "/api/cli/lookup", ck3, map[string]any{"code": s3.UserCode})
	var v cliView
	_ = json.Unmarshal(l.Body.Bytes(), &v)
	f.call(t, "POST", "/api/cli/requests/"+v.ID+"/deny", ck3, map[string]any{})
	if r, _ := f.poll(t, s3.DeviceSecret); r.Code != http.StatusForbidden {
		t.Fatal(r.Code)
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal.area": "cli-sign-in", "ambit.refusal": "poll-after-deny", "ambit.refusal.status": "403",
		"ambit.refusal.route": "POST /auth/cli/poll", "ambit.actor": ""})
	if r, _ := f.poll(t, "not-a-secret"); r.Code != http.StatusGone {
		t.Fatal(r.Code)
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal": "poll-expired", "ambit.refusal.status": "410"})

	// a key that is not the one the person approved: the record names the person who approved
	grant, _ := f.grant(t, "user12@acme.com")
	if r := f.createWith(t, grant, map[string]any{"name": "other", "scope": "both", "days": 90}); r.Code != http.StatusForbidden {
		t.Fatal(r.Code, r.Body.String())
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal": "different-key", "ambit.actor": "user12@acme.com", "ambit.refusal.status": "403", "ambit.refusal.route": "POST /api/keys"})

	// an unknown or used grant: no person
	if r := f.createWith(t, grant, keyBody); r.Code != http.StatusUnauthorized {
		t.Fatal(r.Code)
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal": "grant-expired", "ambit.refusal.status": "401", "ambit.actor": ""})

	for _, m := range sink.refusals() {
		for k, val := range m {
			for _, secret := range []string{s.UserCode, s.DeviceSecret, s2.UserCode, s3.DeviceSecret, grant, "BBBB"} {
				if strings.Contains(val, secret) {
					t.Errorf("%s holds a code, a secret or a grant: %q", k, val)
				}
			}
		}
	}
}

// G8: a start that the console refuses (keys off) is recorded with the caller's address.
func TestCLIStartRefusedIsRecorded(t *testing.T) {
	f := newCLIFixture(t)
	sink := sinkFor(t, f.cat)
	f.keys.Settings.Enabled = false
	if r, _ := f.start(t, wantKey); r.Code != http.StatusConflict {
		t.Fatal(r.Code)
	}
	rec := wantRefusal(t, sink, map[string]string{"ambit.refusal.area": "cli-sign-in", "ambit.refusal": "keys-off", "ambit.refusal.status": "409"})
	if rec["ambit.refusal.source"] != "" {
		t.Errorf("a source address that is the gateway's: %v", rec)
	}
}

func TestCLISignInSwitchedOffIsRecorded(t *testing.T) {
	f := newCLIFixture(t)
	sink := sinkFor(t, f.cat)
	f.keys.Settings.DeviceSignInOff = true
	if r, _ := f.start(t, wantKey); r.Code != http.StatusConflict {
		t.Fatal(r.Code)
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal.area": "cli-sign-in", "ambit.refusal": "device-sign-in-off", "ambit.refusal.status": "409"})
}

func TestRefusalsSQL(t *testing.T) {
	for _, s := range []string{"LogAttributes['ambit.kind'] = 'refusal'", "lower(LogAttributes['ambit.actor']) = lower({email:String})", "{email:String} = ''", "ORDER BY Timestamp DESC"} {
		if !strings.Contains(refusalsSQL, s) {
			t.Errorf("refusalsSQL lacks %q", s)
		}
	}
	if strings.Contains(refusalsSQL, "jwt.email") {
		t.Error("refusalsSQL reads jwt.email: a refusal is not a call")
	}
	if len(refusalsHeader) != 12 {
		t.Errorf("the export has %d columns", len(refusalsHeader))
	}
}

func TestAuditRefusalsMode(t *testing.T) {
	a := OpenAudit(ClickHouse{Addr: "127.0.0.1:1", Password: "x"}) // nothing listens here
	mux := http.NewServeMux()
	a.register(mux, func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h(w, r, Session{Email: "user10@example.com", Role: RoleAdmin})
		}
	})
	for u, code := range map[string]int{
		"/api/audit?refusals=yes":                             http.StatusBadRequest,
		"/api/audit?refusals=true&approvals=true":             http.StatusBadRequest,
		"/api/audit?refusals=true&invalidKey=true":            http.StatusBadRequest,
		"/api/audit?refusals=true&model=x":                    http.StatusBadRequest,
		"/api/audit?refusals=true&from=nope":                  http.StatusBadRequest,
		"/api/audit?refusals=true":                            http.StatusBadGateway, // reaches the store
		"/api/audit?refusals=true&email=user01%40example.com": http.StatusBadGateway,
		"/api/audit?tests=true&limit=1":                       http.StatusBadRequest,
		"/api/audit?tests=true&offset=100":                    http.StatusBadRequest,
		"/api/audit?refusals=true&limit=1":                    http.StatusBadRequest,
		"/api/audit?approvals=true&offset=100":                http.StatusBadRequest,
		"/api/audit?invalidKey=true&limit=1":                  http.StatusBadRequest,
		"/api/audit?tests=yes":                                http.StatusBadRequest,
		"/api/audit?tests=true&refusals=true":                 http.StatusBadRequest,
		"/api/audit?tests=true&approvals=true":                http.StatusBadRequest,
		"/api/audit?tests=true&invalidKey=true":               http.StatusBadRequest,
		"/api/audit?tests=true&model=x":                       http.StatusBadRequest,
		"/api/audit?tests=true&from=nope":                     http.StatusBadRequest,
		"/api/audit?tests=true":                               http.StatusBadGateway,
		"/api/audit?tests=true&email=user01%40example.com":    http.StatusBadGateway,
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", u, nil))
		if rec.Code != code {
			t.Errorf("%s: %d %s, want %d", u, rec.Code, rec.Body.String(), code)
		}
	}
}

// S3: the console's own sign-in refusals (/auth/callback) are recorded too: the reason is a fixed word, and no person is
// named (the address is only a claim of the identity provider).
func TestConsoleSignInRefusalsAreRecorded(t *testing.T) {
	ts, c := newTestServer(t, newFakeIssuer(t))
	var got []map[string]string
	cat := &Catalog{Refusals: &refusal.Recorder{Send: func(r *logspb.LogRecord) {
		m := map[string]string{}
		for _, kv := range r.Attributes {
			m[kv.Key] = kv.Value.GetStringValue()
		}
		got = append(got, m)
	}}}
	ts.Config.Handler = NewServer(testAuth, testSPA, LoginOptions{Bootstrap: true}, cat)
	if r := get(t, c, ts.URL+"/auth/callback?code=abc&state=x"); r.StatusCode != http.StatusBadRequest {
		t.Fatal(r.StatusCode)
	}
	if len(got) != 1 || got[0]["ambit.refusal.area"] != "console-sign-in" || got[0]["ambit.refusal"] != "no-sign-in" || got[0]["ambit.actor"] != "" || got[0]["ambit.refusal.source"] != "" {
		t.Fatalf("%v", got)
	}
	// #578: the same refusal through the gateway holds the address that it wrote
	req, _ := http.NewRequest("GET", ts.URL+"/auth/callback?code=abc&state=x", nil)
	req.Header.Set("X-Ambit-Client-Address", "203.0.113.7")
	if r, err := c.Do(req); err != nil || r.StatusCode != http.StatusBadRequest {
		t.Fatal(err, r)
	}
	if len(got) != 2 || got[1]["ambit.refusal.source"] != "203.0.113.7" {
		t.Fatalf("%v", got)
	}
}

func TestConsoleSignInRefusesMalformedVoidMark(t *testing.T) {
	f := newFakeIssuer(t)
	f.connector, f.email = "okta", "stays@acme.com"
	hooks := 0
	ts, cl := newTestServerWith(t, f, func(context.Context, Session) { hooks++ })
	keys, _ := newKeySvc(t)
	if err := keys.Client.Create(t.Context(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: keys.Namespace},
		Data: map[string]string{"emails": `["gone@acme.com"]`, "sessionsBefore": "not json"}}); err != nil {
		t.Fatal(err)
	}
	var got []map[string]string
	cat := &Catalog{Keys: keys, Refusals: &refusal.Recorder{Send: func(r *logspb.LogRecord) {
		m := map[string]string{}
		for _, kv := range r.Attributes {
			m[kv.Key] = kv.Value.GetStringValue()
		}
		got = append(got, m)
	}}}
	ts.Config.Handler = NewServer(testAuth, testSPA, LoginOptions{Bootstrap: true}, cat)
	r := signIn(t, ts, cl, f, false)
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("sign-in with a malformed mark: %d, want 403", r.StatusCode)
	}
	for _, ck := range r.Cookies() {
		if ck.Name == SessionCookie && ck.Value != "" {
			t.Fatal("a session cookie was set when the mark is malformed")
		}
	}
	if hooks != 0 {
		t.Fatalf("the sign-in hook ran %d times for a refused sign-in", hooks)
	}
	if len(got) != 1 || got[0]["ambit.refusal.area"] != "console-sign-in" || got[0]["ambit.refusal"] != "deny-unreadable" {
		t.Fatalf("refusal records %v", got)
	}
}

// #569: the console sign-in refuses a person on the offboarding list, and records the refusal with the person. Other people
// sign in as before, an unreadable list lets nobody in (and is recorded), and the bootstrap admin is not on any list.
func TestConsoleSignInRefusesOffboardedPeople(t *testing.T) {
	for _, c := range []struct {
		name, email, connector, list string
		wantCode                     int
		wantReason, wantActor        string
	}{
		{"offboarded person", "gone@acme.com", "okta", `["gone@acme.com"]`, http.StatusForbidden, "offboarded", "gone@acme.com"},
		{"the list is case-insensitive", "Gone@Acme.com", "okta", `["gone@acme.com"]`, http.StatusForbidden, "offboarded", "Gone@Acme.com"},
		{"another person is not affected", "stays@acme.com", "okta", `["gone@acme.com"]`, http.StatusFound, "", ""},
		{"no list", "stays@acme.com", "okta", "", http.StatusFound, "", ""},
		{"list unreadable: nobody is let in", "stays@acme.com", "okta", `not json`, http.StatusForbidden, "deny-unreadable", ""},
		{"the bootstrap admin is not a person of the identity provider", BootstrapEmail, "local", `not json`, http.StatusFound, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeIssuer(t)
			f.connector, f.email = c.connector, c.email
			ts, cl := newTestServer(t, f)
			var got []map[string]string
			keys, _ := newKeySvc(t)
			if c.list != "" {
				if err := keys.Client.Create(t.Context(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: keys.Namespace},
					Data: map[string]string{"emails": c.list}}); err != nil {
					t.Fatal(err)
				}
			}
			cat := &Catalog{Keys: keys, Refusals: &refusal.Recorder{Send: func(r *logspb.LogRecord) {
				m := map[string]string{}
				for _, kv := range r.Attributes {
					m[kv.Key] = kv.Value.GetStringValue()
				}
				got = append(got, m)
			}}}
			ts.Config.Handler = NewServer(testAuth, testSPA, LoginOptions{Bootstrap: true}, cat)
			r := signIn(t, ts, cl, f, false)
			if r.StatusCode != c.wantCode {
				t.Fatalf("sign-in answered %d, want %d", r.StatusCode, c.wantCode)
			}
			if c.wantReason == "" {
				if len(got) != 0 {
					t.Fatalf("a record for a sign-in that is allowed: %v", got)
				}
				return
			}
			for _, ck := range r.Cookies() {
				if ck.Name == SessionCookie && ck.Value != "" {
					t.Fatal("a session cookie was set for a refused sign-in")
				}
			}
			if len(got) != 1 || got[0]["ambit.refusal.area"] != "console-sign-in" || got[0]["ambit.refusal"] != c.wantReason || got[0]["ambit.actor"] != c.wantActor || got[0]["ambit.refusal.status"] != "403" {
				t.Fatalf("%v", got)
			}
		})
	}
}

func TestConsoleSignInRefusesUnverifiedEmail(t *testing.T) {
	no := map[string]any{"email_verified": nil}
	for _, c := range []struct {
		name             string
		claims           map[string]any
		connector, email string
		wantCode         int
	}{
		{"verified email signs in", nil, "okta", "dana@acme.com", http.StatusFound},
		{"email_verified false is refused", map[string]any{"email_verified": false}, "okta", "dana@acme.com", http.StatusForbidden},
		{"a missing email_verified claim is refused", no, "okta", "dana@acme.com", http.StatusForbidden},
		{"a string \"true\" is refused", map[string]any{"email_verified": "true"}, "okta", "dana@acme.com", http.StatusForbidden},
		{"the bootstrap admin with a verified email signs in", nil, "local", BootstrapEmail, http.StatusFound},
		{"the bootstrap admin is not exempt from the check", map[string]any{"email_verified": false}, "local", BootstrapEmail, http.StatusForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeIssuer(t)
			f.connector, f.email, f.claims = c.connector, c.email, c.claims
			ts, cl := newTestServer(t, f)
			var got []map[string]string
			cat := &Catalog{Refusals: &refusal.Recorder{Send: func(r *logspb.LogRecord) {
				m := map[string]string{}
				for _, kv := range r.Attributes {
					m[kv.Key] = kv.Value.GetStringValue()
				}
				got = append(got, m)
			}}}
			ts.Config.Handler = NewServer(testAuth, testSPA, LoginOptions{Bootstrap: true}, cat)
			r := signIn(t, ts, cl, f, false)
			if r.StatusCode != c.wantCode {
				t.Fatalf("sign-in answered %d, want %d", r.StatusCode, c.wantCode)
			}
			if c.wantCode == http.StatusFound {
				if len(got) != 0 {
					t.Fatalf("a record for a sign-in that is allowed: %v", got)
				}
				return
			}
			for _, ck := range r.Cookies() {
				if ck.Name == SessionCookie && ck.Value != "" {
					t.Fatal("a session cookie was set for a refused sign-in")
				}
			}
			// The address is only a claim of the identity provider: the record names no person.
			if len(got) != 1 || got[0]["ambit.refusal.area"] != "console-sign-in" || got[0]["ambit.refusal"] != "email-unverified" ||
				got[0]["ambit.actor"] != "" || got[0]["ambit.refusal.status"] != "403" {
				t.Fatalf("%v", got)
			}
		})
	}
}

// #582: a refusal of the device sign-in grant names the person of the grant, never the person of a browser session that comes
// with the request, and a refused key creation through the grant names the person the key is for.
func TestGrantRefusalNamesThePersonOfTheGrant(t *testing.T) {
	f := newCLIFixture(t)
	sink := sinkFor(t, f.cat)
	other := f.cookie("user21@acme.com", RoleAdmin)
	withCookie := func(grant string, body any) int {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", "/api/keys", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+grant)
		req.AddCookie(other)
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, req)
		return w.Code
	}

	// a different key than the one approved, with the cookie of another person
	grant, _ := f.grant(t, "user20@acme.com")
	if c := withCookie(grant, map[string]any{"name": "other", "scope": "both", "days": 90}); c != http.StatusForbidden {
		t.Fatal(c)
	}
	rec := wantRefusal(t, sink, map[string]string{"ambit.refusal": "different-key", "ambit.actor": "user20@acme.com", "ambit.refusal.status": "403"})
	if rec["ambit.actor.role"] == "admin" {
		t.Errorf("the role of the other person: %v", rec)
	}

	// the same grant used again, with the cookie of another person: the grant is spent and its person is known no more
	if c := withCookie(grant, keyBody); c != http.StatusUnauthorized {
		t.Fatal(c)
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal": "grant-expired", "ambit.actor": "", "ambit.actor.role": "", "ambit.refusal.status": "401"})

	// a key that the key service refuses: the record names the person the key is for
	grant, _ = f.grant(t, "user22@acme.com")
	f.keys.Settings.Enabled = false
	if c := withCookie(grant, keyBody); c != http.StatusConflict {
		t.Fatal(c)
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal.area": "key-create", "ambit.refusal": "keys-off", "ambit.actor": "user22@acme.com", "ambit.refusal.status": "409"})
}

// #578: the caller's address is the one the gateway wrote in the header, as an address; the peer address (the gateway's) is
// never recorded, and a header that is not an address is not either.
func TestRefusalRecordHoldsTheAddressTheGatewayWrote(t *testing.T) {
	f := newKeysFixture(t)
	sink := sinkFor(t, f.cat)
	for _, c := range []struct{ header, want string }{
		{"203.0.113.7", "203.0.113.7"},
		{" 2001:db8::1 ", "2001:db8::1"},
		{"198.51.100.2, 203.0.113.7", ""},
		{"not an address\nx", ""},
		{"", ""},
	} {
		req := httptest.NewRequest("GET", "/api/keys", nil)
		req.RemoteAddr = "10.244.0.9:41234" // the gateway pod
		if c.header != "" {
			req.Header.Set("X-Ambit-Client-Address", c.header)
		}
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatal(w.Code)
		}
		rec := wantRefusal(t, sink, map[string]string{"ambit.refusal": "not-signed-in"})
		if rec["ambit.refusal.source"] != c.want {
			t.Errorf("header %q: source %q, want %q", c.header, rec["ambit.refusal.source"], c.want)
		}
	}
}
