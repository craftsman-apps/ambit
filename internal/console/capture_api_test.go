package console

import (
	"bytes"
	"compress/gzip"
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	goruntime "runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
	"github.com/craftsman-apps/ambit/internal/console/notify"
	"github.com/craftsman-apps/ambit/internal/refusal"
	"github.com/klauspost/compress/zstd"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clienttesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// freshAdmin is an admin who signed in just now; staleAdmin signed in an hour ago. Both use the real clock (catalogFixture's Auth has none set).
func freshAdmin(a *Auth) *http.Cookie { c, _ := adminAt(a, time.Now(), false); return c }
func staleAdmin(a *Auth) *http.Cookie {
	c, _ := adminAt(a, time.Now().Add(-time.Hour), false)
	return c
}

// adminAt makes an admin session whose last fresh sign-in was at the given time (zero: never).
func adminAt(a *Auth, fresh time.Time, bootstrap bool) (*http.Cookie, Session) {
	email := "admin@example.com"
	if bootstrap {
		email = BootstrapEmail
	}
	s := Session{ID: randomString(), Sub: "sub-" + email, Email: email, Role: RoleAdmin, Bootstrap: bootstrap, Exp: time.Now().Add(time.Hour).Unix()}
	a.Sessions.Add(s.ID, s.Email, s.Exp)
	if !fresh.IsZero() {
		if bootstrap {
			a.Sessions.SetPassword(s.ID, fresh)
		} else {
			a.Sessions.SetFresh(s.ID, fresh)
		}
	}
	return &http.Cookie{Name: SessionCookie, Value: a.codec.Encode(s)}, s
}

type capClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *capClock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *capClock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// memAccess is CaptureAccessStore in memory. down makes every read fail (ClickHouse down); failInsert makes the record write fail.
type memAccess struct {
	mu         sync.Mutex
	clock      *capClock
	rows       []CaptureRow
	window     string
	records    []CaptureAccess
	down       bool
	failInsert bool
	insertErr  error // the record write fails with this error (a ClickHouse error with a code, for example)
	views      []CaptureViewRef
	onInsert   func(CaptureAccess) // called while the record is written (a test ends the session here)
	ats        map[time.Time]bool  // the times that the reads gave for the retention
	onRows     func()              // called at the start of Rows, without the lock (a test holds a build here)
}

func (m *memAccess) InsertAccess(_ context.Context, a CaptureAccess) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.insertErr != nil {
		return fmt.Errorf("write the %s record: %w", a.Action, m.insertErr)
	}
	if m.failInsert {
		return errors.New("clickhouse: connection refused")
	}
	m.records = append(m.records, a)
	if m.onInsert != nil {
		m.onInsert(a)
	}
	return nil
}

func (m *memAccess) records_(action string) []CaptureAccess {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []CaptureAccess
	for _, r := range m.records {
		if r.Action == action {
			out = append(out, r)
		}
	}
	return out
}

func (m *memAccess) pick(window string, steps []string, at time.Time) []CaptureRow {
	if m.ats == nil {
		m.ats = map[time.Time]bool{}
	}
	m.ats[at] = true
	var out []CaptureRow
	for _, r := range m.rows {
		if !r.Expires.After(at) {
			continue
		}
		if steps != nil && !hasStr(steps, r.StepID) {
			continue
		}
		out = append(out, r)
	}
	return out
}

func hasStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (m *memAccess) Count(_ context.Context, window string, steps []string, at time.Time) (CaptureCount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return CaptureCount{}, errors.New("clickhouse is down")
	}
	var c CaptureCount
	seen, items, subj := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, r := range m.pick(window, steps, at) {
		seen[r.StepID], subj[r.SubjectHash] = true, true
		if r.Note == "" || r.Note == capture.NoteReference {
			items[r.StepID] = true
		}
		c.PlainBytes += uint64(r.PlainBytes)
		if r.Expires.After(c.LastExpiry) {
			c.LastExpiry = r.Expires
		}
	}
	c.Steps, c.Items, c.Subjects = len(seen), len(items), len(subj)
	return c, nil
}

func (m *memAccess) Rows(_ context.Context, window string, steps []string, at time.Time) ([]CaptureRow, error) {
	if m.onRows != nil {
		m.onRows()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return nil, errors.New("clickhouse is down")
	}
	return m.pick(window, steps, at), nil
}

func (m *memAccess) StepIDs(_ context.Context, window string, steps []string, at time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return nil, errors.New("clickhouse is down")
	}
	var out []string
	seen := map[string]bool{}
	for _, r := range m.pick(window, steps, at) {
		if !seen[r.StepID] {
			seen[r.StepID] = true
			out = append(out, r.StepID)
		}
	}
	return out, nil
}

func (m *memAccess) References(_ context.Context, window string, want []CaptureRef, at time.Time) ([]CaptureRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []CaptureRow
	for _, r := range m.pick(window, nil, at) {
		for _, w := range want {
			if r.Note == "" && r.SubjectHash == w.SubjectHash && r.MsgHash == w.MsgHash {
				out = append(out, r)
			}
		}
	}
	return out, nil
}

func (m *memAccess) WindowStats(context.Context) (map[string]CaptureWindowStats, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]CaptureWindowStats{}
	for _, r := range m.records {
		s := out[r.Window]
		switch r.Action {
		case "view":
			s.Views++
		case "download":
			s.Downloads++
		}
		out[r.Window] = s
	}
	return out, nil
}

func (m *memAccess) StepViews(context.Context, string, string, int) ([]CaptureViewRef, error) {
	return m.views, nil
}

type fakeSteps struct {
	steps    []SessionStep
	reachArg v1.CaptureScope
	people   int64
	calls    int64
}

func (f *fakeSteps) Session(_ context.Context, address string) ([]SessionStep, bool, error) {
	return f.steps, address != "", nil
}
func (f *fakeSteps) StepsBySpan(_ context.Context, spans []string, _, _ time.Time) (map[string]SessionStep, error) {
	out := map[string]SessionStep{}
	for _, s := range f.steps {
		out[s.SpanID] = s
	}
	return out, nil
}
func (f *fakeSteps) Reach(_ context.Context, scope v1.CaptureScope, _ map[string]string) (int64, int64, error) {
	f.reachArg = scope
	return f.people, f.calls, nil
}

type recNotes struct {
	mu sync.Mutex
	ev []notify.CaptureEvent
}

func (r *recNotes) Capture(e notify.CaptureEvent) { r.mu.Lock(); r.ev = append(r.ev, e); r.mu.Unlock() }
func (r *recNotes) kinds() (out []notify.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.ev {
		out = append(out, e.Event)
	}
	return
}

type capFix struct {
	t     *testing.T
	srv   http.Handler
	auth  *Auth
	cc    *CaptureConsole
	win   *CaptureWindows
	k     client.Client
	store *memAccess
	cat   *Catalog
	notes *recNotes
	steps *fakeSteps
	clock *capClock
	keys  *CaptureKeys
	enc   *zstd.Encoder
}

const capSubject = "dev.042@corp.example"

func newCapFix(t *testing.T) *capFix {
	t.Helper()
	win, k := captureFixture(t, nil)
	clock := &capClock{t: cwNow}
	win.Now = clock.Now
	keys, _ := newKeys()
	win.Keys = keys
	store := &memAccess{clock: clock}
	notes := &recNotes{}
	steps := &fakeSteps{}
	cc := &CaptureConsole{Windows: win, Keys: keys, Store: store, Steps: steps, Notify: notes, Now: clock.Now}
	win.Record = cc.RecordStart
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore(), now: clock.Now}
	cat := &Catalog{Client: k, Namespace: testNS, Capture: cc}
	enc, _ := zstd.NewWriter(nil)
	return &capFix{t: t, srv: NewServer(auth, testSPA, LoginOptions{}, cat), cat: cat, auth: auth, cc: cc, win: win, k: k, store: store, notes: notes, steps: steps, clock: clock, keys: keys, enc: enc}
}

// admin returns an admin session whose last fresh sign-in is at the fixture's clock now.
func (f *capFix) admin() (*http.Cookie, Session) { return f.adminAgo(0, "admin@example.com") }

func (f *capFix) adminAgo(ago time.Duration, email string) (*http.Cookie, Session) {
	s := Session{ID: randomString(), Sub: "sub-" + email, Email: email, Role: RoleAdmin, Bootstrap: email == BootstrapEmail, Exp: time.Now().Add(time.Hour).Unix()}
	f.auth.Sessions.Add(s.ID, s.Email, s.Exp)
	at := f.clock.Now().Add(-ago)
	if s.Bootstrap {
		f.auth.Sessions.SetPassword(s.ID, at)
	} else {
		f.auth.Sessions.SetFresh(s.ID, at)
	}
	return &http.Cookie{Name: SessionCookie, Value: f.auth.codec.Encode(s)}, s
}

func (f *capFix) req(method, path string, ck *http.Cookie, body any, hdr ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	r := httptest.NewRequest(method, path, &buf)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	if ck != nil {
		r.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, r)
	return rec
}

func startBody() map[string]any {
	return map[string]any{"scope": map[string]any{"people": []string{capSubject}}, "end": cwNow.Add(48 * time.Hour).Format(time.RFC3339), "reason": "Case 4411"}
}

// start makes a window through the API with a fresh admin and returns its name.
func (f *capFix) start() string {
	f.t.Helper()
	ck, _ := f.admin()
	r := f.req("POST", "/api/capture/windows", ck, startBody())
	if r.Code != http.StatusCreated {
		f.t.Fatalf("start: %d %s", r.Code, r.Body)
	}
	var w WindowView
	if err := json.Unmarshal(r.Body.Bytes(), &w); err != nil {
		f.t.Fatal(err)
	}
	f.store.window = w.Name
	return w.Name
}

// seal stores one text as ambit-capture would: compressed, sealed to the window's key, in the place that is its associated data.
func (f *capFix) seal(window, step, part string, seq uint16, msg, text string) CaptureRow {
	f.t.Helper()
	priv, err := f.keys.PrivateKey(context.Background(), window)
	if err != nil {
		f.t.Fatal(err)
	}
	hash, err := f.keys.SubjectHash(context.Background(), capSubject)
	if err != nil {
		f.t.Fatal(err)
	}
	sealed, err := capture.Seal(priv.PublicKey(), capture.Where{Window: window, SubjectHash: hash, Step: step, Part: part, Message: msg, Seq: seq}, f.enc.EncodeAll([]byte(text), nil))
	if err != nil {
		f.t.Fatal(err)
	}
	stored := msg
	if stored == "" {
		stored = strings.Repeat("0", 32)
	}
	r := CaptureRow{TS: f.clock.Now(), SubjectHash: hash, StepID: step, CallID: "call-" + step, Part: part, Seq: seq, MsgHash: stored, Sealed: sealed, PlainBytes: uint32(len(text)), Masked: 1,
		Expires: f.clock.Now().Add(7 * 24 * time.Hour)}
	f.store.rows = append(f.store.rows, r)
	return r
}

func spanID(i int) string { return fmt.Sprintf("%016x", 0xabc000+i) }

// content makes n steps with an answer each.
func (f *capFix) content(window string, n int) {
	for i := 0; i < n; i++ {
		f.seal(window, spanID(i), capture.PartAnswer, 0, "", fmt.Sprintf("answer %d for [email masked]", i))
	}
}

// postCase is a download request for a test that needs the raw request: a JSON body with the shortest case reference.
func postCase(path string, ck *http.Cookie) *http.Request {
	r := httptest.NewRequest("POST", path, strings.NewReader(`{"case":"x"}`))
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(ck)
	return r
}

func contentPath(w, step string) string {
	return "/api/capture/windows/" + w + "/steps/" + step + "/content"
}

// caseBody is the body of a view or a download: the case reference is never in the URL.
var caseBody = map[string]any{"case": "Case 4411"}

// xCase is the shortest case reference.
var xCase = map[string]any{"case": "x"}

// ---- admin only ----

func TestCaptureRoutesAreForAdminsOnly(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 1)
	routes := []struct{ method, path string }{
		{"GET", "/api/capture"}, {"GET", "/api/capture/windows"}, {"GET", "/api/capture/windows/" + w}, {"POST", "/api/capture/windows"},
		{"POST", "/api/capture/windows/" + w + "/stop"}, {"POST", contentPath(w, spanID(0))}, {"POST", "/api/capture/windows/" + w + "/download"},
		{"POST", "/api/capture/reach"}, {"POST", "/api/capture/password"},
	}
	for _, role := range []string{RoleViewer, RoleApprover} {
		for _, rt := range routes {
			ck := as(f.auth, role)
			if role == RoleViewer { // the captured person themselves
				s := Session{ID: randomString(), Email: capSubject, Role: role, Exp: time.Now().Add(time.Hour).Unix()}
				f.auth.Sessions.Add(s.ID, s.Email, s.Exp)
				ck = &http.Cookie{Name: SessionCookie, Value: f.auth.codec.Encode(s)}
			}
			var body any
			if rt.method == "POST" {
				body = startBody()
			}
			if r := f.req(rt.method, rt.path, ck, body); r.Code != http.StatusForbidden {
				t.Errorf("%s %s %s: %d, want 403", role, rt.method, rt.path, r.Code)
			}
		}
	}
	for _, rt := range routes {
		if r := f.req(rt.method, rt.path, nil, nil); r.Code != http.StatusUnauthorized {
			t.Errorf("no session %s %s: %d, want 401", rt.method, rt.path, r.Code)
		}
	}
	if len(f.store.records_("view"))+len(f.store.records_("download"))+len(f.store.records_("stop")) != 0 {
		t.Fatal("a refused call left a record")
	}
	if st := stateOf(t, f.k, w); st.State != v1.CaptureActive {
		t.Fatalf("a refused stop changed the window: %+v", st)
	}
}

// ---- start ----

func TestStartNeedsAFreshSignIn(t *testing.T) {
	f := newCapFix(t)
	stale, _ := f.adminAgo(StepUpWindow+time.Second, "admin@example.com")
	r := f.req("POST", "/api/capture/windows", stale, startBody())
	var e map[string]string
	_ = json.Unmarshal(r.Body.Bytes(), &e)
	if r.Code != http.StatusForbidden || e["code"] != "fresh-sign-in" || !strings.Contains(e["error"], "Sign in again") {
		t.Fatalf("stale: %d %s", r.Code, r.Body)
	}
	never := &http.Cookie{}
	{ // a session that never had a fresh sign-in (a token without auth_time from a provider that is not Dex)
		s := Session{ID: randomString(), Sub: "s", Email: "x@example.com", Role: RoleAdmin, Exp: time.Now().Add(time.Hour).Unix()}
		f.auth.Sessions.Add(s.ID, s.Email, s.Exp)
		never = &http.Cookie{Name: SessionCookie, Value: f.auth.codec.Encode(s)}
	}
	if r := f.req("POST", "/api/capture/windows", never, startBody()); r.Code != http.StatusForbidden {
		t.Fatalf("never fresh: %d", r.Code)
	}
	if all, _ := f.win.Windows(t.Context()); len(all) != 0 || len(f.store.records) != 0 {
		t.Fatalf("a refused start left a window or a record: %v %v", all, f.store.records)
	}
	if got := f.keysLeft(); got != 0 {
		t.Fatalf("a refused start left %d keys", got)
	}
	// 300 seconds exactly still counts; the step-up makes the same session fresh.
	ok, _ := f.adminAgo(StepUpWindow, "admin@example.com")
	if r := f.req("POST", "/api/capture/windows", ok, startBody()); r.Code != http.StatusCreated {
		t.Fatalf("fresh: %d %s", r.Code, r.Body)
	}
	if kinds := f.notes.kinds(); len(kinds) != 1 || kinds[0] != notify.CaptureStarted {
		t.Fatalf("events %v", kinds)
	}
}

func (f *capFix) keysLeft() int {
	ws, _ := f.win.Windows(context.Background())
	n := 0
	for _, w := range ws {
		if _, err := f.keys.PrivateKey(context.Background(), w.Name); err == nil {
			n++
		}
	}
	return n
}

func TestStartWritesTheRecordFirst(t *testing.T) {
	f := newCapFix(t)
	f.store.failInsert = true
	ck, _ := f.admin()
	r := f.req("POST", "/api/capture/windows", ck, startBody())
	if r.Code < 400 || !strings.Contains(r.Body.String(), "record") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if all, _ := f.win.Windows(t.Context()); len(all) != 0 {
		t.Fatalf("the record failed but a window exists: %v", all)
	}
	f.store.failInsert = false
	w := f.start()
	rec := f.store.records_("start")
	if len(rec) != 1 || rec[0].Window != w || rec[0].Actor != "admin@example.com" || rec[0].Case != "Case 4411" || !strings.Contains(rec[0].Detail, `"retention_hours":168`) || rec[0].Address == "" && false {
		t.Fatalf("%+v", rec)
	}
	if st := stateOf(t, f.k, w); st.State != v1.CaptureActive {
		t.Fatalf("not active at once: %+v", st)
	}
}

func TestStartRefusalsOverTheAPI(t *testing.T) {
	people := func(n int) []string {
		var out []string
		for i := 0; i < n; i++ {
			out = append(out, fmt.Sprintf("p%d@corp.example", i))
		}
		return out
	}
	for name, tc := range map[string]struct {
		edit func(map[string]any)
		want string
	}{
		"empty scope": {func(b map[string]any) { b["scope"] = map[string]any{} }, "exactly one kind"},
		"mixed scope": {func(b map[string]any) {
			b["scope"] = map[string]any{"people": []string{"a@b.co"}, "servers": []string{"github"}}
		}, "exactly one kind"},
		"21 values":      {func(b map[string]any) { b["scope"] = map[string]any{"people": people(21)} }, "1 to 20"},
		"end before":     {func(b map[string]any) { b["end"] = cwNow.Add(-time.Hour).Format(time.RFC3339) }, "end must be after"},
		"too long":       {func(b map[string]any) { b["end"] = cwNow.Add(169 * time.Hour).Format(time.RFC3339) }, "capture.maxWindow"},
		"retention":      {func(b map[string]any) { b["retentionHours"] = 721 }, "capture.maxRetention"},
		"reason missing": {func(b map[string]any) { b["reason"] = "" }, "reason"},
		"reason 201":     {func(b map[string]any) { b["reason"] = strings.Repeat("r", 201) }, "200 characters"},
	} {
		f := newCapFix(t)
		b := startBody()
		tc.edit(b)
		ck, _ := f.admin()
		r := f.req("POST", "/api/capture/windows", ck, b)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), tc.want) {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
		}
		if all, _ := f.win.Windows(t.Context()); len(all) != 0 || len(f.store.records) != 0 {
			t.Errorf("%s: a refused start left a window or a record", name)
		}
	}
	// maxActiveWindows
	f := newCapFix(t)
	f.win.Settings.MaxActive = 2
	f.start()
	f.start()
	ck, _ := f.admin()
	if r := f.req("POST", "/api/capture/windows", ck, startBody()); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "maxActiveWindows") {
		t.Errorf("the third window: %d %s", r.Code, r.Body)
	}
	// capture.enabled: false
	f = newCapFix(t)
	f.win.Settings.Enabled = false
	ck, _ = f.admin()
	if r := f.req("POST", "/api/capture/windows", ck, startBody()); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "turned off") {
		t.Errorf("capture off: %d %s", r.Code, r.Body)
	}
}

func TestReachFigureComesFromTheScope(t *testing.T) {
	f := newCapFix(t)
	f.steps.people, f.steps.calls = 1, 412
	ck, _ := f.admin()
	r := f.req("POST", "/api/capture/reach", ck, map[string]any{"people": []string{capSubject}})
	var got struct {
		People, Calls int64
		Available     bool
	}
	_ = json.Unmarshal(r.Body.Bytes(), &got)
	if r.Code != 200 || got.People != 1 || got.Calls != 412 || !got.Available || len(f.steps.reachArg.People) != 1 {
		t.Fatalf("%d %s %+v", r.Code, r.Body, f.steps.reachArg)
	}
	f.steps.people, f.steps.calls = 37, 9120
	r = f.req("POST", "/api/capture/reach", ck, map[string]any{"servers": []string{"github"}})
	_ = json.Unmarshal(r.Body.Bytes(), &got)
	if got.People != 37 || got.Calls != 9120 || len(f.steps.reachArg.Servers) != 1 || len(f.steps.reachArg.People) != 0 {
		t.Fatalf("%s %+v", r.Body, f.steps.reachArg)
	}
	if r := f.req("POST", "/api/capture/reach", ck, map[string]any{"people": []string{"a@b.co"}, "servers": []string{"github"}}); r.Code != http.StatusBadRequest {
		t.Fatalf("mixed: %d", r.Code)
	}
}

func TestStartRefusesAnErasedPerson(t *testing.T) {
	f := newCapFix(t)
	f.start() // makes the salt
	hash, _ := f.keys.SubjectHash(t.Context(), capSubject)
	f.cc.Erased = func(context.Context) ([]ErasedPerson, error) {
		return []ErasedPerson{{SubjectHash: hash, Actor: "sec.lead@corp.example", At: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}}, nil
	}
	ck, _ := f.admin()
	r := f.req("POST", "/api/capture/windows", ck, startBody())
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "erased from capture on 2026-12-01 by sec.lead@corp.example") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	// the reach answer says it before the start does
	rr := f.req("POST", "/api/capture/reach", ck, map[string]any{"people": []string{capSubject}})
	if !strings.Contains(rr.Body.String(), `"erased":[{"value":"dev.042@corp.example","at":"2026-12-01T09:00:00Z","by":"sec.lead@corp.example"}]`) {
		t.Fatalf("%s", rr.Body)
	}
	// the window page says it too
	ws := f.req("GET", "/api/capture/windows", ck, nil)
	if !strings.Contains(ws.Body.String(), `"erased":[{"value":"dev.042@corp.example","at":"2026-12-01T09:00:00Z","by":"sec.lead@corp.example"}]`) {
		t.Fatalf("%s", ws.Body)
	}
}

// #791: the overview says that an erasure was started and not finished (read-only), and says nothing for a finished one.
func TestOverviewFlagsAnUnfinishedErasure(t *testing.T) {
	f := newCapFix(t)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	f.cc.Erased = func(context.Context) ([]ErasedPerson, error) {
		return []ErasedPerson{{SubjectHash: "aaaa0000aaaa0000aaaa0000aaaa0000", Actor: "sec.lead@corp.example", At: at, Unfinished: true},
			{SubjectHash: "bbbb0000bbbb0000bbbb0000bbbb0000", Actor: "sec.lead@corp.example", At: at}}, nil
	}
	ck, _ := f.admin()
	r := f.req("GET", "/api/capture", ck, nil)
	if !strings.Contains(r.Body.String(), `"erased":[{"at":"2026-12-01T09:00:00Z","by":"sec.lead@corp.example","unfinished":true},{"at":"2026-12-01T09:00:00Z","by":"sec.lead@corp.example"}]`) {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if strings.Contains(r.Body.String(), "aaaa0000") {
		t.Fatal("the overview shows a subject hash")
	}
}

// capture.maxItemBytes (1Ki to 8Mi) is the size at which the gateway cuts a text. The overview says it in KB, and the start form's sentence is
// built from that number.
func TestTheOverviewSaysTheRealItemSize(t *testing.T) {
	for _, tc := range []struct {
		bytes int64
		kb    float64
	}{{0, 256}, {1 << 10, 1}, {256 << 10, 256}, {8 << 20, 8192}, {1536, 1.5}} {
		f := newCapFix(t)
		f.win.Settings.MaxItemBytes = tc.bytes
		ck, _ := f.admin()
		r := f.req("GET", "/api/capture", ck, nil)
		if want := fmt.Sprintf(`"maxItemKB":%v,`, tc.kb); r.Code != 200 || !strings.Contains(r.Body.String(), want) {
			t.Fatalf("maxItemBytes %d: want %s in %d %s", tc.bytes, want, r.Code, r.Body)
		}
	}
}

// ---- stop ----

func TestStopIsRecordedAndSafeToRepeat(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	other, _ := f.adminAgo(time.Hour, "other.admin@example.com") // another admin, no fresh sign-in: stopping needs none
	for i := 0; i < 2; i++ {
		r := f.req("POST", "/api/capture/windows/"+w+"/stop", other, map[string]string{"reason": "enough"})
		if r.Code != 200 || !strings.Contains(r.Body.String(), `"state":"Stopped"`) {
			t.Fatalf("stop %d: %d %s", i, r.Code, r.Body)
		}
	}
	rec := f.store.records_("stop")
	if len(rec) != 1 || rec[0].Actor != "other.admin@example.com" || rec[0].Reason != "enough" {
		t.Fatalf("%+v", rec)
	}
	if got := f.notes.kinds(); len(got) != 2 || got[1] != notify.CaptureStopped {
		t.Fatalf("events %v", got)
	}
	// a record that cannot be written does not keep a window running
	f2 := newCapFix(t)
	w2 := f2.start()
	f2.store.failInsert = true
	ck, _ := f2.admin()
	r := f2.req("POST", "/api/capture/windows/"+w2+"/stop", ck, map[string]string{})
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"recorded":false`) || stateOf(t, f2.k, w2).State != v1.CaptureStopped {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := f.req("POST", "/api/capture/windows/cw-nope/stop", other, map[string]string{}); r.Code != http.StatusNotFound {
		t.Fatalf("unknown window: %d", r.Code)
	}
}

// ---- view ----

func decodeView(t *testing.T, r *httptest.ResponseRecorder) (step AccessStep, left int) {
	t.Helper()
	var got struct {
		Step      AccessStep
		ItemsLeft int
	}
	if err := json.Unmarshal(r.Body.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, r.Body)
	}
	return got.Step, got.ItemsLeft
}

func TestViewNeedsAFreshSignInThenAGrantOf15Minutes(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 1)
	ck, s := f.adminAgo(StepUpWindow+time.Second, "admin@example.com")
	r := f.req("POST", contentPath(w, spanID(0)), ck, caseBody)
	if r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "fresh-sign-in") || strings.Contains(r.Body.String(), "answer 0") {
		t.Fatalf("stale: %d %s", r.Code, r.Body)
	}
	if len(f.store.records_("view")) != 0 {
		t.Fatal("a refused view left a record")
	}
	f.auth.Sessions.SetFresh(s.ID, f.clock.Now()) // the step-up
	r = f.req("POST", contentPath(w, spanID(0)), ck, caseBody)
	step, _ := decodeView(t, r)
	if r.Code != 200 || len(step.Parts) != 1 || step.Parts[0].Text != "answer 0 for [email masked]" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	// the grant: 14 minutes later the sign-in is older than 300 s, and the view still works; after 15 minutes it does not
	f.clock.add(14 * time.Minute)
	if r := f.req("POST", contentPath(w, spanID(0)), ck, caseBody); r.Code != 200 {
		t.Fatalf("inside the grant: %d %s", r.Code, r.Body)
	}
	f.clock.add(2 * time.Minute)
	if r := f.req("POST", contentPath(w, spanID(0)), ck, caseBody); r.Code != http.StatusForbidden {
		t.Fatalf("after the grant: %d %s", r.Code, r.Body)
	}
	rec := f.store.records_("view")
	if len(rec) != 2 || rec[0].Case != "Case 4411" || rec[0].Window != w || len(rec[0].Steps) != 1 || rec[0].Items != 1 || rec[0].Actor != "admin@example.com" {
		t.Fatalf("%+v", rec)
	}
}

func TestViewGrantEndsWithTheSession(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 1)
	ck, _ := f.admin()
	if r := f.req("POST", contentPath(w, spanID(0)), ck, caseBody); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	f.auth.Sessions.RevokeUser("admin@example.com") // offboarded, or signed out
	if r := f.req("POST", contentPath(w, spanID(0)), ck, caseBody); r.Code != http.StatusUnauthorized {
		t.Fatalf("after the revocation: %d", r.Code)
	}
	// the grant belongs to one session: a second sign-in of the same admin starts without it
	ck2, s2 := f.adminAgo(time.Hour, "admin@example.com")
	if p, _ := f.auth.Sessions.Proof(s2.ID); !p.Grant.IsZero() {
		t.Fatal("a new session has a grant")
	}
	if r := f.req("POST", contentPath(w, spanID(0)), ck2, caseBody); r.Code != http.StatusForbidden {
		t.Fatalf("%d", r.Code)
	}
}

func TestViewClickHouseDownAnswersWithoutContent(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 1)
	ck, _ := f.admin()
	f.store.down = true
	r := f.req("POST", contentPath(w, spanID(0)), ck, caseBody)
	if r.Code < 500 || strings.Contains(r.Body.String(), "answer 0") || strings.Contains(r.Body.String(), "masked") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	f.store.down = false
	f.store.failInsert = true
	r = f.req("POST", contentPath(w, spanID(0)), ck, caseBody)
	if r.Code != http.StatusServiceUnavailable || strings.Contains(r.Body.String(), "answer 0") || !strings.Contains(r.Body.String(), "nothing was shown") {
		t.Fatalf("record write failed: %d %s", r.Code, r.Body)
	}
	if len(f.store.records_("view")) != 0 || f.cc.limits.left("admin@example.com", 200, f.clock.Now()) != 200 {
		t.Fatal("a view that sent nothing used up the limit or left a record")
	}
	for _, kind := range f.notes.kinds() {
		if kind == notify.CaptureViewed {
			t.Fatal("an event for a view that did not happen")
		}
	}
}

func TestViewChecksTheCaseAndTheStep(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 1)
	ck, _ := f.admin()
	step := "/api/capture/windows/" + w + "/steps/" + spanID(0) + "/content"
	for name, c := range map[string]struct {
		path string
		body map[string]any
	}{
		"no case":     {step, map[string]any{}},
		"empty case":  {step, map[string]any{"case": "  "}},
		"long":        {step, map[string]any{"case": strings.Repeat("c", 201)}},
		"bad step":    {"/api/capture/windows/" + w + "/steps/not%20hex/content", xCase},
		"unknown key": {step, map[string]any{"case": "x", "sessoin": "a/b/c"}},
		"session key": {step, map[string]any{"case": "x", "session": "a/b/c"}}, // a view is of one step: it has no session
	} {
		if r := f.req("POST", c.path, ck, c.body); r.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
		}
	}
	if r := f.req("POST", step, ck, nil); r.Code != http.StatusUnsupportedMediaType {
		t.Errorf("a body that is not JSON: %d", r.Code)
	}
	if r := f.req("POST", contentPath(w, spanID(9)), ck, caseBody); r.Code != http.StatusNotFound {
		t.Errorf("a step without content: %d", r.Code)
	}
	if r := f.req("POST", contentPath("cw-nope", spanID(0)), ck, caseBody); r.Code != http.StatusNotFound {
		t.Errorf("unknown window: %d", r.Code)
	}
	if r := f.req("POST", contentPath(w, spanID(0)), ck, caseBody, "Sec-Fetch-Site", "cross-site"); r.Code != http.StatusForbidden {
		t.Errorf("a cross-site request: %d", r.Code)
	}
}

func TestViewResolvesReferencesAndExpiry(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	msg := strings.Repeat("ab", 16)
	f.seal(w, spanID(0), capture.PartPrompt, 0, msg, `{"role":"user","content":"hello"}`)
	ref := f.seal(w, spanID(1), capture.PartPrompt, 0, msg, "unused")
	f.store.rows[len(f.store.rows)-1] = CaptureRow{TS: ref.TS, SubjectHash: ref.SubjectHash, StepID: spanID(1), CallID: ref.CallID, Part: ref.Part, MsgHash: msg, Note: capture.NoteReference, PlainBytes: 31, Expires: ref.Expires}
	ck, _ := f.admin()
	r := f.req("POST", contentPath(w, spanID(1)), ck, caseBody)
	step, _ := decodeView(t, r)
	if r.Code != 200 || len(step.Parts) != 1 || step.Parts[0].Text != `{"role":"user","content":"hello"}` {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	// content past its retention is not read, whatever the table still holds
	f.clock.add(8 * 24 * time.Hour)
	ck2, _ := f.admin()
	if r := f.req("POST", contentPath(w, spanID(0)), ck2, caseBody); r.Code != http.StatusNotFound {
		t.Fatalf("expired: %d %s", r.Code, r.Body)
	}
}

func TestViewOfADeletedWindowIsGone(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 1)
	_ = f.keys.Destroy(t.Context(), w)
	ck, _ := f.admin()
	if r := f.req("POST", contentPath(w, spanID(0)), ck, caseBody); r.Code != http.StatusGone {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// ---- download ----

func readDownload(t *testing.T, r *httptest.ResponseRecorder) (header map[string]any, lines []map[string]any) {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(r.Body.Bytes()))
	if err != nil {
		t.Fatalf("not gzip: %v (%d %s)", err, r.Code, r.Body)
	}
	raw, _ := io.ReadAll(zr)
	for i, l := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("line %d is not JSON: %v", i, err)
		}
		if i == 0 {
			header = m
		} else {
			lines = append(lines, m)
		}
	}
	return
}

func TestDownloadEqualsTheStoredMaskedText(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 3)
	f.steps.steps = []SessionStep{{SpanID: spanID(0), Kind: "llm", Email: capSubject, Model: "gpt-mini", Outcome: "ok", CallID: "c0", Time: "2026-12-07T09:00:01Z"},
		{SpanID: spanID(1), Kind: "mcp", Email: capSubject, Server: "github", Tool: "search", Outcome: "ok", CallID: "c1"},
		{SpanID: "deadbeef00000001", Kind: "mcp", Email: capSubject, Server: "github", Tool: "get", Outcome: "refused", CallID: "c9"}} // no stored content
	ck, _ := f.admin()
	for name, body := range map[string]map[string]any{"session": {"case": "Case 4411", "session": "agent-run/x/2026-12-07T09:00:00Z"}, "window": caseBody} {
		path := "/api/capture/windows/" + w + "/download"
		r := f.req("POST", path, ck, body)
		if r.Code != 200 || r.Header().Get("Content-Type") != "application/gzip" || !strings.HasPrefix(r.Header().Get("Content-Disposition"), `attachment; filename="ambit-capture-`+w+`-`) ||
			!strings.HasSuffix(r.Header().Get("Content-Disposition"), `.jsonl.gz"`) || r.Header().Get("Content-Security-Policy") == "" {
			t.Fatalf("%s: %d %v", name, r.Code, r.Header())
		}
		header, lines := readDownload(t, r)
		if header["type"] != "header" || header["window"] != w || header["downloaded_by"] != "admin@example.com" || header["case"] != "Case 4411" || header["file_id"] == "" ||
			!strings.HasPrefix(fmt.Sprint(header["note"]), "masked as stored; you must delete this copy when the retention ends: 2026-12-14") ||
			header["downloaded_at"] != cwNow.Format(time.RFC3339) {
			t.Fatalf("%s: header %v", name, header)
		}
		want := 3
		if name == "session" {
			want = 3 // two with content and one without, in the session's order
		}
		if len(lines) != want {
			t.Fatalf("%s: %d lines", name, len(lines))
		}
		for i := 0; i < 2; i++ {
			parts := lines[i]["parts"].([]any)
			p := parts[0].(map[string]any)
			if lines[i]["step"] != spanID(i) || p["text"] != fmt.Sprintf("answer %d for [email masked]", i) || p["part"] != "answer" || p["plain_bytes"] == nil {
				t.Fatalf("%s: line %d %v", name, i, lines[i])
			}
		}
		if name == "session" {
			last := lines[2]
			if last["step"] != "deadbeef00000001" || len(last["parts"].([]any)) != 0 || last["reason"] == "" || last["outcome"] != "refused" {
				t.Fatalf("a step without content: %v", last)
			}
		}
		// the record has the hash of the file that was received
		rec := f.store.records_("download")
		sum := sha256.Sum256(r.Body.Bytes())
		if got := rec[len(rec)-1]; got.FileSHA256 != hex.EncodeToString(sum[:]) || got.Downloads != 1 || got.Case != "Case 4411" || got.Window != w || got.Items == 0 {
			t.Fatalf("%s: record %+v", name, got)
		}
		f.clock.add(0)
	}
	if got := f.notes.kinds(); got[len(got)-1] != notify.CaptureDownloaded {
		t.Fatalf("events %v", got)
	}
}

func TestDownloadRecordFailureSendsNoFile(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 2)
	ck, _ := f.admin()
	f.store.failInsert = true
	r := f.req("POST", "/api/capture/windows/"+w+"/download", ck, xCase)
	if r.Code != http.StatusServiceUnavailable || r.Header().Get("Content-Type") == "application/gzip" || strings.Contains(r.Body.String(), "answer 0") || r.Header().Get("Content-Disposition") != "" {
		t.Fatalf("%d %v %s", r.Code, r.Header(), r.Body)
	}
}

func TestDownloadLimitsOfAFile(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.cc.HourItems = 1 << 20 // this test is about the size of a file, not about the hour
	// 2,001 steps
	for i := 0; i < 2001; i++ {
		f.store.rows = append(f.store.rows, CaptureRow{StepID: spanID(i), SubjectHash: strings.Repeat("1", 32), Part: capture.PartAnswer, Expires: f.clock.Now().Add(time.Hour), Note: capture.NoteMaskingFailed})
	}
	ck, _ := f.admin()
	r := f.req("POST", "/api/capture/windows/"+w+"/download", ck, xCase)
	if r.Code != http.StatusRequestEntityTooLarge || !strings.Contains(r.Body.String(), "2001 steps") || !strings.Contains(r.Body.String(), "one session at a time") {
		t.Fatalf("2,001 steps: %d %s", r.Code, r.Body)
	}
	// 2,000 steps are not refused for their number (they hold no text here, so they are "no content")
	f.store.rows = f.store.rows[:2000]
	if r := f.req("POST", "/api/capture/windows/"+w+"/download", ck, xCase); r.Code == http.StatusRequestEntityTooLarge {
		t.Fatalf("2,000 steps refused: %s", r.Body)
	}
	// 64 MB of text
	f.store.rows = []CaptureRow{{StepID: spanID(0), SubjectHash: strings.Repeat("1", 32), Part: capture.PartAnswer, PlainBytes: 40 << 20, Expires: f.clock.Now().Add(time.Hour)},
		{StepID: spanID(1), SubjectHash: strings.Repeat("1", 32), Part: capture.PartAnswer, PlainBytes: 25 << 20, Expires: f.clock.Now().Add(time.Hour)}}
	if r := f.req("POST", "/api/capture/windows/"+w+"/download", ck, xCase); r.Code != http.StatusRequestEntityTooLarge || !strings.Contains(r.Body.String(), "64 MB") {
		t.Fatalf("65 MB: %d %s", r.Code, r.Body)
	}
	// a session of 2,001 steps
	f.steps.steps = make([]SessionStep, 2001)
	if r := f.req("POST", "/api/capture/windows/"+w+"/download", ck, map[string]any{"case": "x", "session": "a/b/c"}); r.Code != http.StatusRequestEntityTooLarge || !strings.Contains(r.Body.String(), "2001 steps") {
		t.Fatalf("session: %d %s", r.Code, r.Body)
	}
	if len(f.store.records_("download")) != 0 {
		t.Fatal("a refused download left a record")
	}
}

// ---- the hourly limit ----

func TestBulkLimitIsPerAdminAcrossSessionsAndParallelRequests(t *testing.T) {
	f := newCapFix(t)
	f.cc.ContentBuilds = 1000 // this test is about the hourly limit; the limit of builds at once has its own test
	w := f.start()
	f.content(w, 201)
	a1, _ := f.adminAgo(0, "admin@example.com")
	a2, _ := f.adminAgo(0, "Admin@Example.com") // the same admin in a second session (the email is compared in lower case)
	var wg sync.WaitGroup
	var ok, refused atomic.Int32
	for i := 0; i < 201; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ck := a1
			if i%2 == 1 {
				ck = a2
			}
			switch r := f.req("POST", contentPath(w, spanID(i)), ck, caseBody); r.Code {
			case 200:
				ok.Add(1)
			case http.StatusTooManyRequests:
				refused.Add(1)
			default:
				t.Errorf("step %d: %d %s", i, r.Code, r.Body)
			}
		}(i)
	}
	wg.Wait()
	if ok.Load() != 200 || refused.Load() != 1 {
		t.Fatalf("%d allowed, %d refused", ok.Load(), refused.Load())
	}
	var bulk int
	for _, k := range f.notes.kinds() {
		if k == notify.CaptureBulkLimit {
			bulk++
		}
	}
	if bulk != 1 {
		t.Fatalf("%d bulk-limit events", bulk)
	}
	// still refused for the other admin session, and for a download
	if r := f.req("POST", contentPath(w, spanID(200)), a2, caseBody); r.Code != http.StatusTooManyRequests || !strings.Contains(r.Body.String(), "Sign in again") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if bulk = 0; len(f.notes.kinds()) > 0 {
		for _, k := range f.notes.kinds() {
			if k == notify.CaptureBulkLimit {
				bulk++
			}
		}
		if bulk != 1 {
			t.Fatalf("the event went out %d times for one limit", bulk)
		}
	}
	// a new fresh sign-in lifts it
	f.clock.add(time.Second)
	f.auth.Sessions.SetFresh(sessionID(t, f, a1), f.clock.Now())
	if r := f.req("POST", contentPath(w, spanID(200)), a1, caseBody); r.Code != 200 {
		t.Fatalf("after a fresh sign-in: %d %s", r.Code, r.Body)
	}
	// an hour later the count is gone as well
	f2 := newCapFix(t)
	w2 := f2.start()
	f2.content(w2, 201)
	ck, _ := f2.admin()
	for i := 0; i < 200; i++ {
		f2.req("POST", contentPath(w2, spanID(i)), ck, caseBody)
	}
	if r := f2.req("POST", contentPath(w2, spanID(200)), ck, caseBody); r.Code != http.StatusTooManyRequests {
		t.Fatalf("%d", r.Code)
	}
	f2.clock.add(61 * time.Minute)
	ck, _ = f2.admin()
	if r := f2.req("POST", contentPath(w2, spanID(200)), ck, caseBody); r.Code != 200 {
		t.Fatalf("an hour later: %d %s", r.Code, r.Body)
	}
}

func sessionID(t *testing.T, f *capFix, ck *http.Cookie) string {
	t.Helper()
	var s Session
	if err := f.auth.codec.Decode(ck.Value, &s); err != nil {
		t.Fatal(err)
	}
	return s.ID
}

func TestDownloadAboveTheHourlyLimitIsRefusedWithAWayToSplit(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 201)
	ck, _ := f.admin()
	r := f.req("POST", "/api/capture/windows/"+w+"/download", ck, xCase)
	if r.Code != http.StatusRequestEntityTooLarge || !strings.Contains(r.Body.String(), "at most 200") || len(f.store.records_("download")) != 0 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// ---- the bootstrap admin ----

func TestBootstrapAdminTypesThePasswordAgain(t *testing.T) {
	f := newCapFix(t)
	var checks int
	f.cc.Password = &PasswordStep{Check: func(_ context.Context, pw string) (bool, error) { checks++; return pw == "right-password", nil }, Now: f.clock.Now}
	w := f.start()
	f.content(w, 1)
	ck, s := f.adminAgo(time.Hour, BootstrapEmail) // password step an hour ago
	// start, view and download are refused without a password step in the last 300 s
	for name, rt := range map[string][2]string{"start": {"POST", "/api/capture/windows"}, "view": {"POST", contentPath(w, spanID(0))}, "download": {"POST", "/api/capture/windows/" + w + "/download"}} {
		var body any = xCase
		if name == "start" {
			body = startBody()
		}
		r := f.req(rt[0], rt[1], ck, body)
		if r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "password-step") {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
		}
	}
	// a wrong password is refused, counted, and not echoed
	r := f.req("POST", "/api/capture/password", ck, map[string]string{"password": "hunter2-wrong"})
	if r.Code != http.StatusForbidden || strings.Contains(r.Body.String(), "hunter2") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := f.req("POST", contentPath(w, spanID(0)), ck, caseBody); r.Code != http.StatusForbidden {
		t.Fatalf("a wrong password made the session fresh: %d", r.Code)
	}
	r = f.req("POST", "/api/capture/password", ck, map[string]string{"password": "right-password"})
	if r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	for name, rt := range map[string][2]string{"view": {"POST", contentPath(w, spanID(0))}, "download": {"POST", "/api/capture/windows/" + w + "/download"}} {
		if r := f.req(rt[0], rt[1], ck, xCase); r.Code != 200 {
			t.Errorf("%s after the password: %d %s", name, r.Code, r.Body)
		}
	}
	if r := f.req("POST", "/api/capture/windows", ck, startBody()); r.Code != http.StatusCreated {
		t.Errorf("start after the password: %d %s", r.Code, r.Body)
	}
	// the record names the bootstrap admin, and holds no password
	rec := f.store.records_("view")
	if len(rec) != 1 || rec[0].Actor != BootstrapEmail || rec[0].Roles != "admin,bootstrap" {
		t.Fatalf("%+v", rec)
	}
	for _, rc := range f.store.records {
		if b, _ := json.Marshal(rc); strings.Contains(string(b), "password") && !strings.Contains(string(b), "bootstrap") || strings.Contains(string(b), "right-password") || strings.Contains(string(b), "wrong") {
			t.Fatalf("a record holds a password: %s", b)
		}
	}
	// the grant ends with the session
	f.auth.Sessions.Remove(s.ID)
	if r := f.req("POST", contentPath(w, spanID(0)), ck, caseBody); r.Code != http.StatusUnauthorized {
		t.Fatalf("after sign-out: %d", r.Code)
	}
	// another admin does not use this route
	other, _ := f.admin()
	if r := f.req("POST", "/api/capture/password", other, map[string]string{"password": "x"}); r.Code != http.StatusBadRequest {
		t.Fatalf("a non-bootstrap admin: %d", r.Code)
	}
}

func TestPasswordStepLimitsWrongAttempts(t *testing.T) {
	clock := &capClock{t: cwNow}
	p := &PasswordStep{Check: func(_ context.Context, pw string) (bool, error) { return pw == "good", nil }, Now: clock.Now}
	for i := 0; i < 5; i++ {
		if ok, retry, err := p.Verify(t.Context(), "bad"); ok || retry != 0 || err != nil {
			t.Fatalf("%d: %v %v %v", i, ok, retry, err)
		}
	}
	if ok, retry, _ := p.Verify(t.Context(), "good"); ok || retry <= 0 {
		t.Fatalf("the right password after five wrong ones: %v %v", ok, retry)
	}
	clock.add(5*time.Minute + time.Second)
	if ok, _, _ := p.Verify(t.Context(), "good"); !ok {
		t.Fatal("not after 5 minutes")
	}
	if ok, _, _ := p.Verify(t.Context(), strings.Repeat("x", 300)); ok {
		t.Fatal("a 300-character password")
	}
}

// Each wrong password of the capture password step is a refusal record (area console-sign-in, reason wrong-password), like the other
// sign-in refusals; a try inside the lock-out is recorded too. No record holds the password.
func TestEachWrongPasswordOfTheCaptureStepIsARefusalRecord(t *testing.T) {
	f := newCapFix(t)
	f.cc.Password = &PasswordStep{Check: func(_ context.Context, pw string) (bool, error) { return pw == "right-password", nil }, Now: f.clock.Now}
	var mu sync.Mutex
	var got []map[string]string
	f.cat.Refusals = &refusal.Recorder{Send: func(rec *logspb.LogRecord) {
		m := map[string]string{}
		for _, kv := range rec.Attributes {
			m[kv.Key] = kv.Value.GetStringValue()
		}
		mu.Lock()
		got = append(got, m)
		mu.Unlock()
	}}
	ck, _ := f.adminAgo(time.Hour, BootstrapEmail)
	try := func(pw string) int {
		return f.req("POST", "/api/capture/password", ck, map[string]string{"password": pw}).Code
	}
	for i := 0; i < 3; i++ {
		if c := try("canary-pw-" + strconv.Itoa(i)); c != http.StatusForbidden {
			t.Fatalf("wrong try %d: %d", i, c)
		}
	}
	mu.Lock()
	if len(got) != 3 {
		t.Fatalf("%d refusal records for 3 wrong passwords: %v", len(got), got)
	}
	for _, m := range got {
		if m["ambit.refusal.area"] != refusal.ConsoleSignIn || m["ambit.refusal"] != "wrong-password" || m["ambit.refusal.status"] != "403" || m["ambit.actor"] != BootstrapEmail {
			t.Fatalf("record %v", m)
		}
	}
	mu.Unlock()
	try("canary-pw-3")
	try("canary-pw-4")
	if c := try("canary-pw-5"); c != http.StatusTooManyRequests { // the sixth try inside 5 minutes is limited, and recorded
		t.Fatalf("sixth try: %d", c)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 6 || got[5]["ambit.refusal"] != "password-step-limit" || got[5]["ambit.refusal.status"] != "429" {
		t.Fatalf("%d records, last %v", len(got), got[len(got)-1])
	}
	if b, _ := json.Marshal(got); strings.Contains(string(b), "canary-pw-") || strings.Contains(string(b), "right-password") {
		t.Fatalf("a record holds a password: %s", b)
	}
}

func TestPasswordStepAnswersDoNotHoldThePassword(t *testing.T) {
	f := newCapFix(t)
	f.cc.Password = &PasswordStep{Check: func(context.Context, string) (bool, error) {
		return false, errors.New("dex says: bad credentials for hunter2")
	}, Now: f.clock.Now}
	ck, _ := f.adminAgo(0, BootstrapEmail)
	r := f.req("POST", "/api/capture/password", ck, map[string]string{"password": "hunter2"})
	if r.Code != http.StatusBadGateway || strings.Contains(r.Body.String(), "hunter2") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// ---- text only ----

func TestContentIsServedAsPlainJSONWithAStrictPolicy(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	evil := `<script>alert(1)</script><img src=x onerror=alert(2)> =cmd|' /C calc'!A0 [click](javascript:alert(3))`
	f.seal(w, spanID(0), capture.PartResult, 0, "", evil)
	ck, _ := f.admin()
	r := f.req("POST", contentPath(w, spanID(0)), ck, caseBody)
	if r.Code != 200 || !strings.HasPrefix(r.Header().Get("Content-Type"), "application/json") || r.Header().Get("X-Content-Type-Options") != "nosniff" || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", r.Code, r.Header())
	}
	csp := r.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "sandbox") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("csp %q", csp)
	}
	step, _ := decodeView(t, r)
	if step.Parts[0].Text != evil { // exactly what is stored: the page shows it as text
		t.Fatalf("%q", step.Parts[0].Text)
	}
	d := f.req("POST", "/api/capture/windows/"+w+"/download", ck, xCase)
	if !strings.Contains(d.Header().Get("Content-Security-Policy"), "default-src 'none'") || !strings.HasSuffix(d.Header().Get("Content-Disposition"), `.jsonl.gz"`) {
		t.Fatalf("%v", d.Header())
	}
}

// ---- events and the person ----

func TestEventsGoOutOnceEachThroughTheRealSender(t *testing.T) {
	var mu sync.Mutex
	var got []notify.Message
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m notify.Message
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &m)
		mu.Lock()
		got = append(got, m)
		mu.Unlock()
	}))
	defer srv.Close()
	pool := x509PoolOf(srv)
	n, err := notify.New(notify.Config{URL: srv.URL + "/hook/x", PublicURL: "https://console.example.com", RatePerHour: 1, RootCAs: pool, AllowLoopback: true, Wait: func(int) time.Duration { return time.Millisecond }})
	if err != nil {
		t.Fatal(err)
	}
	n.Start()
	f := newCapFix(t)
	f.cc.Notify = n
	w := f.start()
	f.content(w, 1)
	ck, _ := f.admin()
	f.req("POST", contentPath(w, spanID(0)), ck, caseBody)
	f.req("POST", "/api/capture/windows/"+w+"/download", ck, xCase)
	f.req("POST", "/api/capture/windows/"+w+"/stop", ck, map[string]string{})
	f.req("POST", "/api/capture/windows/"+w+"/stop", ck, map[string]string{}) // the second stop sends nothing
	n.Close(t.Context())
	mu.Lock()
	defer mu.Unlock()
	seen := map[notify.Event]int{}
	for _, m := range got {
		seen[m.Event]++
		raw, _ := json.Marshal(m)
		if strings.Contains(string(raw), capSubject) || strings.Contains(string(raw), "Case 4411") || strings.Contains(string(raw), "answer 0") || !strings.Contains(m.Link, notify.CaptureWindowPath+w) {
			t.Errorf("a message holds the captured person, the case or text, or a wrong link: %s", raw)
		}
	}
	for _, ev := range []notify.Event{notify.CaptureStarted, notify.CaptureViewed, notify.CaptureDownloaded, notify.CaptureStopped} {
		if seen[ev] != 1 {
			t.Errorf("%s: %d messages, want 1 (%v)", ev, seen[ev], seen)
		}
	}
}

func TestWindowNamesAreGeneratedAndNameNoOne(t *testing.T) {
	f := newCapFix(t)
	b := startBody()
	b["reason"] = "Case 4411"
	ck, _ := f.admin()
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		r := f.req("POST", "/api/capture/windows", ck, b)
		var w WindowView
		_ = json.Unmarshal(r.Body.Bytes(), &w)
		if !windowName.MatchString(w.Name) || seen[w.Name] {
			t.Fatalf("%q", w.Name)
		}
		seen[w.Name] = true
	}
	// The name comes from the random source only: nothing of the request (the person, the case or a name in the body) is used.
	// A fixed random source makes the check exact. These are the six bytes of the random name cw-k7gokdevo4 that a CI run made:
	// the letters "dev" in it are random, not a fragment of the test address.
	orig := cryptorand.Reader
	cryptorand.Reader = bytes.NewReader(append([]byte{0x57, 0xcc, 0xe5, 0x0c, 0x95, 0x77}, make([]byte, 4096)...))
	defer func() { cryptorand.Reader = orig }()
	b["name"] = "cw-" + capSubject
	r := f.req("POST", "/api/capture/windows", ck, b)
	var w WindowView
	_ = json.Unmarshal(r.Body.Bytes(), &w)
	if r.Code != http.StatusCreated || w.Name != "cw-k7gokdevo4" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// The captured person is never told: no path of the console sends them anything. The notifier takes a CaptureEvent, which has no field for a
// person, and the code of capture sends mail or messages only through it.
func TestNoCodePathMessagesTheCapturedPerson(t *testing.T) {
	for _, f := range []string{"capture_api.go", "capture_access.go", "capture_stepup.go", "capture_window.go", "capture_keys.go", "capture_expiry.go", "capture_erase.go"} {
		src := readSource(t, f)
		for _, bad := range []string{"smtp.", "net/smtp", "SendMail", "http.Post(", "http.NewRequest(", "sendMessage", "Mail("} {
			if strings.Contains(src, bad) {
				t.Errorf("%s uses %q: capture must not send anything to a person", f, bad)
			}
		}
	}
	var _ notify.CaptureEvent // the type that every capture message uses
}

var windowName = regexp.MustCompile(`^cw-[a-z2-7]{10}$`)

func readSource(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func x509PoolOf(srv *httptest.Server) *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(srv.Certificate())
	return p
}

// ---- the second look of the Codex review ----

// A request that was refused opens no grant: the grant comes from the first read that was answered.
func TestARefusedRequestOpensNoGrant(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 1)
	ck, _ := f.adminAgo(250*time.Second, "admin@example.com") // fresh for 50 seconds more
	noCase := "/api/capture/windows/" + w + "/steps/" + spanID(0) + "/content"
	if r := f.req("POST", noCase, ck, map[string]any{}); r.Code != http.StatusBadRequest {
		t.Fatalf("no case: %d", r.Code)
	}
	f.clock.add(2 * time.Minute) // the sign-in is now 370 seconds old
	if r := f.req("POST", contentPath(w, spanID(0)), ck, caseBody); r.Code != http.StatusForbidden {
		t.Fatalf("a refused request gave a grant: %d %s", r.Code, r.Body)
	}
	if len(f.store.records_("view")) != 0 {
		t.Fatal("a view left a record")
	}
}

// A session that ends while the record is written gets nothing: not the text of a view, not the file of a download.
func TestSessionEndsWhileTheRecordIsWritten(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 2)
	ck, _ := f.admin()
	f.store.onInsert = func(CaptureAccess) { f.auth.Sessions.RevokeUser("admin@example.com") }
	for name, path := range map[string]string{"view": contentPath(w, spanID(0)), "download": "/api/capture/windows/" + w + "/download"} {
		ck, _ := f.adminAgo(0, "admin@example.com")
		r := f.req("POST", path, ck, xCase)
		if r.Code != http.StatusUnauthorized || strings.Contains(r.Body.String(), "answer") || r.Body.Len() > 300 {
			t.Fatalf("%s: %d %s", name, r.Code, r.Body)
		}
	}
	_ = ck
}

// The count and the rows are two reads: a step that arrives between them is not sent under a reservation that did not count it.
type racyStore struct {
	*memAccess
	between func()
}

func (r racyStore) Count(ctx context.Context, window string, steps []string, at time.Time) (CaptureCount, error) {
	c, err := r.memAccess.Count(ctx, window, steps, at)
	if r.between != nil {
		r.between()
	}
	return c, err
}

func TestAStepThatArrivesBetweenTheCountAndTheRowsIsNotSent(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 1)
	ck, _ := f.admin()
	f.cc.Store = racyStore{memAccess: f.store, between: func() {
		f.store.mu.Lock()
		f.store.mu.Unlock()
		f.seal(w, spanID(5), capture.PartAnswer, 0, "", "answer 5 arrived late")
	}}
	r := f.req("POST", "/api/capture/windows/"+w+"/download", ck, xCase)
	if r.Code != http.StatusConflict || strings.Contains(r.Body.String(), "arrived late") || len(f.store.records_("download")) != 0 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if f.cc.limits.left("admin@example.com", 200, f.clock.Now()) != 200 {
		t.Fatal("a download that sent nothing used up the limit")
	}
}

// The receiver may store an item of up to 8 MiB (capture.maxItemBytes): the console opens it.
func TestAnItemOfFiveMiBOpens(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.seal(w, spanID(0), capture.PartResult, 0, "", strings.Repeat("a", 5<<20))
	ck, _ := f.admin()
	r := f.req("POST", contentPath(w, spanID(0)), ck, caseBody)
	if r.Code != 200 || r.Body.Len() < 5<<20 {
		t.Fatalf("%d, %d bytes", r.Code, r.Body.Len())
	}
}

// The copy in otel_logs holds no free text of the admin: a stop reason may name the person.
func TestTheLogCopyOfAStopHoldsNoReason(t *testing.T) {
	f := newCapFix(t)
	var got []*logspb.LogRecord
	f.cc.Emit = func(r *logspb.LogRecord) { got = append(got, r) }
	w := f.start()
	ck, _ := f.admin()
	f.req("POST", "/api/capture/windows/"+w+"/stop", ck, map[string]string{"reason": "Case 4411 about " + capSubject})
	if len(got) < 2 {
		t.Fatalf("%d records", len(got))
	}
	for _, r := range got {
		if strings.Contains(r.String(), capSubject) || strings.Contains(r.String(), "Case 4411") {
			t.Fatalf("free text in the log copy: %s", r)
		}
	}
	if rec := f.store.records_("stop"); len(rec) != 1 || !strings.Contains(rec[0].Reason, "Case 4411") {
		t.Fatalf("the audit table keeps the reason: %+v", rec)
	}
}

// A start that was recorded and then failed (no key) leaves a second record that names the same window.
func TestAStartThatFailsAfterItsRecordIsRecordedAsNotStarted(t *testing.T) {
	f := newCapFix(t)
	keys, kube := newKeys()
	kube.PrependReactor("create", "secrets", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("the API server is down")
	})
	f.win.Keys = keys
	ck, _ := f.admin()
	if r := f.req("POST", "/api/capture/windows", ck, startBody()); r.Code < 400 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	starts, stops := f.store.records_("start"), f.store.records_("stop")
	if len(starts) != 1 || len(stops) != 1 || starts[0].Window == "" || stops[0].Window != starts[0].Window {
		t.Fatalf("start %+v, stop %+v", starts, stops)
	}
	if all, _ := f.win.Windows(t.Context()); len(all) != 0 {
		t.Fatalf("a window is left: %v", all)
	}
}

// discardWriter is a response that keeps nothing: the memory of the test is then the memory of the download.
type discardWriter struct {
	h    http.Header
	code int
	n    int64
}

func (d *discardWriter) Header() http.Header         { return d.h }
func (d *discardWriter) WriteHeader(code int)        { d.code = code }
func (d *discardWriter) Write(p []byte) (int, error) { d.n += int64(len(p)); return len(p), nil }

// A download holds one step in memory, not the file: the heap grows by less than 32 MB whatever the size of the file
// (AMBIT_TEST_CAPTURE_MB, default 20, is the megabytes of text; 64 is the largest file).
func TestADownloadHoldsOneStepInMemory(t *testing.T) {
	mb := 20
	if v, err := strconv.Atoi(os.Getenv("AMBIT_TEST_CAPTURE_MB")); err == nil && v > 0 {
		mb = v
	}
	f := newCapFix(t)
	f.cc.HourItems = 1000
	w := f.start()
	words := strings.Fields("the model answered with a short summary of the quarterly numbers and listed three open questions for the team about budget hiring and the release plan")
	rng := rand.New(rand.NewSource(1))
	steps := mb * 3 // 330 KB each
	for i := 0; i < steps; i++ {
		var b strings.Builder
		for b.Len() < 330<<10 {
			b.WriteString(words[rng.Intn(len(words))])
			if rng.Intn(7) == 0 {
				b.WriteString(strings.Repeat(string(rune('a'+rng.Intn(26))), 1+rng.Intn(6)))
			}
			b.WriteByte(' ')
		}
		f.seal(w, spanID(i), "result", 0, "", b.String())
	}
	ck, _ := f.admin()
	r := postCase("/api/capture/windows/"+w+"/download", ck)
	dw := &discardWriter{h: http.Header{}}
	old := debug.SetGCPercent(5) // little garbage between two collections: the peak is then what the download needs
	defer debug.SetGCPercent(old)
	goruntime.GC()
	var base goruntime.MemStats
	goruntime.ReadMemStats(&base)
	var peak atomic.Uint64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var m goruntime.MemStats
		for {
			select {
			case <-stop:
				return
			default:
			}
			goruntime.ReadMemStats(&m)
			if m.HeapInuse > peak.Load() {
				peak.Store(m.HeapInuse)
			}
			time.Sleep(time.Millisecond)
		}
	}()
	f.srv.ServeHTTP(dw, r)
	close(stop)
	<-done
	grown := int64(peak.Load()) - int64(base.HeapInuse)
	t.Logf("%d MB of text, %d steps: status %d, file %d MB, heap grew %d MB", mb, steps, dw.code, dw.n>>20, grown>>20)
	if dw.code != 200 || dw.n == 0 {
		t.Fatalf("status %d, %d bytes", dw.code, dw.n)
	}
	if grown > 32<<20 {
		t.Fatalf("the heap grew by %d MB for a file of %d MB of text", grown>>20, mb)
	}
}

// The file is built twice: for the record, then for the client. Rows that changed in between make the second file different; here a step
// is gone, so the file is shorter than the length that was announced (the one of the record) and the connection ends early.
func TestAFileThatChangesAfterItsRecordIsNotWhole(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 3)
	f.store.onInsert = func(a CaptureAccess) {
		if a.Action == "download" {
			f.store.rows = f.store.rows[:len(f.store.rows)-1] // a row passed its retention (the store is locked by the insert)
		}
	}
	ck, _ := f.admin()
	r := f.req("POST", "/api/capture/windows/"+w+"/download", ck, xCase)
	rec := f.store.records_("download")
	if len(rec) != 1 {
		t.Fatalf("%d records", len(rec))
	}
	if n, _ := strconv.Atoi(r.Header().Get("Content-Length")); n == 0 || r.Body.Len() >= n {
		t.Fatalf("announced %s, sent %d: the client holds a whole file that the record does not describe", r.Header().Get("Content-Length"), r.Body.Len())
	}
}

// The text of a step changes after the record, and the new text has the same length: a file of the same size and another hash would be whole
// but would not be the file of the record. The second pass compares each line with the first pass, so the line is not sent and the
// connection ends.
func TestAFileOfTheSameLengthWithAChangedLineIsNotSent(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 3)
	f.store.onInsert = func(a CaptureAccess) {
		if a.Action == "download" {
			n := len(f.store.rows)
			f.seal(w, spanID(1), capture.PartAnswer, 0, "", "answer 7 for [email masked]") // "answer 1 for ..." has the same length
			f.store.rows[1] = f.store.rows[n]
			f.store.rows = f.store.rows[:n]
		}
	}
	ck, _ := f.admin()
	r := f.req("POST", "/api/capture/windows/"+w+"/download", ck, xCase)
	rec := f.store.records_("download")
	if len(rec) != 1 {
		t.Fatalf("%d records", len(rec))
	}
	n, _ := strconv.Atoi(r.Header().Get("Content-Length"))
	if n == 0 || r.Body.Len() >= n {
		t.Fatalf("announced %s, sent %d: the client holds a whole file that the record does not describe", r.Header().Get("Content-Length"), r.Body.Len())
	}
	if sum := sha256.Sum256(r.Body.Bytes()); hex.EncodeToString(sum[:]) == rec[0].FileSHA256 {
		t.Fatal("a file with the hash of the record was sent although a line changed")
	}
}

// Both passes of a download measure the retention at one time. A row that passes its retention between the two passes does not change the
// file: it is whole and has the hash of the record. (With the clock of the database in each pass, the second pass would miss the row.)
func TestBothPassesOfADownloadUseOneTimeForTheRetention(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 3)
	f.store.onInsert = func(a CaptureAccess) {
		if a.Action == "download" {
			f.clock.add(8 * 24 * time.Hour) // every row is past its retention (7 days) from now on
		}
	}
	ck, _ := f.admin()
	r := f.req("POST", "/api/capture/windows/"+w+"/download", ck, xCase)
	rec := f.store.records_("download")
	if r.Code != 200 || len(rec) != 1 {
		t.Fatalf("%d, %d records", r.Code, len(rec))
	}
	if n, _ := strconv.Atoi(r.Header().Get("Content-Length")); n == 0 || r.Body.Len() != n {
		t.Fatalf("announced %s, sent %d", r.Header().Get("Content-Length"), r.Body.Len())
	}
	if sum := sha256.Sum256(r.Body.Bytes()); hex.EncodeToString(sum[:]) != rec[0].FileSHA256 {
		t.Fatal("the file is not the one of the record")
	}
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	if len(f.store.ats) != 1 {
		t.Fatalf("the reads used %d different times for the retention: %v", len(f.store.ats), f.store.ats)
	}
}

// At most ContentBuilds builds run at once. A request that finds every place taken is answered 503 with Retry-After, before anything is
// read or recorded; when a build ends, the next request works.
func TestOnlyTwoContentBuildsRunAtOnce(t *testing.T) {
	f := newCapFix(t)
	f.cc.ContentBuilds = 2
	w := f.start()
	f.seal(w, spanID(0), capture.PartResult, 0, "", strings.Repeat("a", 1<<20))
	ck, _ := f.admin()
	entered, release := make(chan struct{}, 3), make(chan struct{})
	f.store.onRows = func() {
		entered <- struct{}{}
		<-release
	}
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() { codes <- f.req("POST", contentPath(w, spanID(0)), ck, xCase).Code }()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatal("two builds did not start")
		}
	}
	r := f.req("POST", contentPath(w, spanID(0)), ck, xCase)
	if r.Code != http.StatusServiceUnavailable || r.Header().Get("Retry-After") == "" || !strings.Contains(r.Body.String(), `"code":"busy"`) {
		t.Fatalf("third request: %d %v %s", r.Code, r.Header(), r.Body)
	}
	if len(f.store.records_("view")) != 0 {
		t.Fatal("a request that was refused as busy wrote a record, or a build recorded before it read")
	}
	if got := f.cc.limits.left("admin@example.com", 200, f.clock.Now()); got != 198 { // the two builds that run hold one item each; the refused request holds none
		t.Fatalf("the refused request used items: %d left, want 198", got)
	}
	f.store.onRows = nil
	close(release)
	for i := 0; i < 2; i++ {
		if c := <-codes; c != 200 {
			t.Fatalf("a build that held its place answered %d", c)
		}
	}
	if r := f.req("POST", contentPath(w, spanID(0)), ck, xCase); r.Code != 200 {
		t.Fatalf("after the builds ended: %d %s", r.Code, r.Body)
	}
}

// A download keeps its place until its file is sent, and gives it back when it is done (also when the client leaves).
func TestADownloadKeepsItsPlaceUntilItIsSent(t *testing.T) {
	f := newCapFix(t)
	f.cc.ContentBuilds = 1
	w := f.start()
	f.content(w, 2)
	ck, _ := f.admin()
	gone := &goneWriter{h: http.Header{}}
	f.srv.ServeHTTP(gone, postCase("/api/capture/windows/"+w+"/download", ck))
	if f.cc.building != 0 {
		t.Fatalf("%d builds still hold a place after the download", f.cc.building)
	}
	if r := f.req("POST", "/api/capture/windows/"+w+"/download", ck, xCase); r.Code != 200 {
		t.Fatalf("the next download: %d %s", r.Code, r.Body)
	}
	if f.cc.building != 0 {
		t.Fatalf("%d builds still hold a place", f.cc.building)
	}
}

// blockWriter holds the first write of the body until release is closed, like a client that reads slowly.
type blockWriter struct {
	h       http.Header
	code    int
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockWriter) Header() http.Header  { return b.h }
func (b *blockWriter) WriteHeader(code int) { b.code = code }
func (b *blockWriter) Write(p []byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	<-b.release
	return len(p), nil
}

// While a download is being written to a slow client it keeps its place: another request is answered 503 and writes no record. When the
// write ends, the next request works.
func TestADownloadThatIsBeingWrittenKeepsItsPlace(t *testing.T) {
	f := newCapFix(t)
	f.cc.ContentBuilds = 1
	w := f.start()
	f.content(w, 2)
	ck, _ := f.admin()
	bw := &blockWriter{h: http.Header{}, started: make(chan struct{}), release: make(chan struct{})}
	done := make(chan struct{})
	go func() { f.srv.ServeHTTP(bw, postCase("/api/capture/windows/"+w+"/download", ck)); close(done) }()
	select {
	case <-bw.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the download did not start to write")
	}
	records := len(f.store.records_("download"))
	r := f.req("POST", contentPath(w, spanID(0)), ck, xCase)
	if r.Code != http.StatusServiceUnavailable || r.Header().Get("Retry-After") == "" || len(f.store.records_("view")) != 0 || len(f.store.records_("download")) != records {
		t.Fatalf("a request while a download is written: %d %v, %d views", r.Code, r.Header(), len(f.store.records_("view")))
	}
	close(bw.release)
	<-done
	if r := f.req("POST", contentPath(w, spanID(0)), ck, xCase); r.Code != 200 {
		t.Fatalf("after the download: %d %s", r.Code, r.Body)
	}
}

// deadlineWriter records the write deadlines that an answer sets (http.ResponseController finds SetWriteDeadline).
type deadlineWriter struct {
	http.ResponseWriter
	deadlines []time.Time
}

func (d *deadlineWriter) SetWriteDeadline(t time.Time) error {
	d.deadlines = append(d.deadlines, t)
	return nil
}

// One answer has one deadline from its start: a write late in the answer never gets a deadline after the end, so a client that reads a
// little at a time cannot keep its build place for longer than the total.
func TestAnAnswerOfContentHasOneTotalDeadline(t *testing.T) {
	start := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	now := start
	dw := &deadlineWriter{ResponseWriter: httptest.NewRecorder()}
	end := start.Add(downloadAnswerTimeout)
	sw := &slowClientWriter{ResponseWriter: dw, rc: http.NewResponseController(dw), end: end, now: func() time.Time { return now }}
	for _, at := range []time.Duration{0, 4 * time.Minute, 20 * time.Minute, 29*time.Minute + 59*time.Second, 40 * time.Minute} {
		now = start.Add(at)
		if _, err := sw.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		if got := dw.deadlines[len(dw.deadlines)-1]; got.After(end) {
			t.Fatalf("a write at +%v has the deadline %v, after the end %v", at, got, end)
		}
	}
	if first, last := dw.deadlines[0], dw.deadlines[len(dw.deadlines)-1]; !first.Equal(start.Add(contentWriteTimeout)) || !last.Equal(end) {
		t.Fatalf("the first deadline is %v and the last %v", first, last)
	}
	if viewAnswerTimeout >= downloadAnswerTimeout {
		t.Fatal("a view may not take as long as a download")
	}
}

// One build at a time from capture.maxItemBytes of 2Mi (two builds of 2Mi parts need as much memory as one of 4Mi), two below it; a set
// number wins.
func TestTheNumberOfContentBuildsFollowsTheItemSize(t *testing.T) {
	f := newCapFix(t)
	for _, tc := range []struct {
		item int64
		set  int
		want int
	}{{0, 0, 2}, {256 << 10, 0, 2}, {2<<20 - 1, 0, 2}, {2 << 20, 0, 1}, {8 << 20, 0, 1}, {8 << 20, 3, 3}} {
		f.win.Settings.MaxItemBytes, f.cc.ContentBuilds = tc.item, tc.set
		if got := f.cc.builds(); got != tc.want {
			t.Errorf("maxItemBytes %d, set %d: %d builds, want %d", tc.item, tc.set, got, tc.want)
		}
	}
}

// The largest step (five parts, each as large as capture.maxItemBytes allows, 8 MiB) is the figure of docs/performance.md. The heap that a
// view of it needs (the texts opened, then the answer encoded) stays under largestStepMB; two such builds at once would not fit the 128Mi of
// the console, which is why a console with maxItemBytes of 4Mi or more allows one build at a time.
const largestStepMB = 130

func TestTheLargestStepStaysUnderItsFigure(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	rng := rand.New(rand.NewSource(3))
	for _, part := range []string{capture.PartPrompt, capture.PartAnswer, capture.PartToolCalls, capture.PartArguments, capture.PartResult} {
		b := make([]byte, 8<<20)
		for i := range b {
			b[i] = byte('a' + rng.Intn(26))
		}
		f.seal(w, spanID(0), part, 0, "", string(b))
	}
	ck, _ := f.admin()
	r := postCase(contentPath(w, spanID(0)), ck)
	dw := &discardWriter{h: http.Header{}}
	old := debug.SetGCPercent(5)
	defer debug.SetGCPercent(old)
	goruntime.GC()
	var base goruntime.MemStats
	goruntime.ReadMemStats(&base)
	var peak atomic.Uint64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var m goruntime.MemStats
		for {
			select {
			case <-stop:
				return
			default:
			}
			goruntime.ReadMemStats(&m)
			if m.HeapInuse > peak.Load() {
				peak.Store(m.HeapInuse)
			}
			time.Sleep(time.Millisecond)
		}
	}()
	f.srv.ServeHTTP(dw, r)
	close(stop)
	<-done
	grown := int64(peak.Load()) - int64(base.HeapInuse)
	t.Logf("the largest step: status %d, answer %d MB, heap grew %d MB", dw.code, dw.n>>20, grown>>20)
	if dw.code != 200 || dw.n < 40<<20 {
		t.Fatalf("status %d, %d bytes", dw.code, dw.n)
	}
	if grown > largestStepMB<<20 {
		t.Fatalf("the heap grew by %d MB for the largest step; docs/performance.md says %d MB", grown>>20, largestStepMB)
	}
}

// A client that goes away ends the build: the request returns, and nothing waits for a reader that is gone.
func TestAClientThatLeavesEndsTheBuild(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	rng := rand.New(rand.NewSource(2))
	for i := 0; i < 4; i++ {
		b := make([]byte, 300<<10) // letters that do not compress well: the file is larger than the pipe's first write
		for j := range b {
			b[j] = byte('a' + rng.Intn(26))
		}
		f.seal(w, spanID(i), "result", 0, "", string(b))
	}
	ck, _ := f.admin()
	r := postCase("/api/capture/windows/"+w+"/download", ck)
	gone := &goneWriter{h: http.Header{}}
	done := make(chan struct{})
	go func() { f.srv.ServeHTTP(gone, r); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the request did not return after the client left")
	}
	if gone.writes < 2 {
		t.Fatalf("%d writes: the test did not reach the broken connection", gone.writes)
	}
}

// goneWriter takes one write and then fails, like a closed connection.
type goneWriter struct {
	h      http.Header
	writes int
}

func (g *goneWriter) Header() http.Header { return g.h }
func (g *goneWriter) WriteHeader(int)     {}
func (g *goneWriter) Write(p []byte) (int, error) {
	g.writes++
	if g.writes > 1 {
		return 0, errors.New("broken pipe")
	}
	return len(p), nil
}

// HEAD, GET and conditional requests would write a record and send nothing: they are refused before anything is read or recorded, and the
// download does not offer ranges. The case reference is read from the body only: a case reference in the query does not count.
func TestOnlyAPostWithTheCaseInTheBodyReadsContent(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 2)
	ck, _ := f.admin()
	for _, path := range []string{"/api/capture/windows/" + w + "/download", contentPath(w, spanID(0))} {
		// The old GET form, with the case reference and the session address in the query, is refused and its query is not read.
		for _, method := range []string{"GET", "HEAD"} {
			r := f.req(method, path+"?case=x&session=agent-run/x/2026-12-07T09:00:00Z", ck, nil)
			if r.Code != http.StatusMethodNotAllowed || r.Header().Get("Allow") != "POST" || strings.Contains(r.Body.String(), "answer") || r.Body.Len() > 300 {
				t.Fatalf("%s %s: %d %s", method, path, r.Code, r.Body)
			}
		}
		// A case reference in the query of a POST is not read: the body has none.
		if r := f.req("POST", path+"?case=x", ck, map[string]any{}); r.Code != http.StatusBadRequest {
			t.Fatalf("POST %s with the case in the query: %d %s", path, r.Code, r.Body)
		}
		for _, h := range []string{"If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since", "If-Range"} {
			if r := f.req("POST", path, ck, xCase, h, `"x"`); r.Code != http.StatusBadRequest {
				t.Fatalf("%s %s: %d", h, path, r.Code)
			}
		}
	}
	// The refusal of a GET does not depend on the step: it says nothing about whether a step has content.
	if r := f.req("GET", contentPath(w, spanID(9))+"?case=x", ck, nil); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET of a step without content: %d", r.Code)
	}
	if n := len(f.store.records_("download")) + len(f.store.records_("view")); n != 0 {
		t.Fatalf("%d records for requests that sent nothing", n)
	}
	r := f.req("POST", "/api/capture/windows/"+w+"/download", ck, xCase)
	if r.Code != 200 || r.Header().Get("Accept-Ranges") != "none" {
		t.Fatalf("%d, Accept-Ranges %q", r.Code, r.Header().Get("Accept-Ranges"))
	}
}

// A body of more than 16 KiB, or with a key that is not known, is refused with 400 bad-request before anything is read: no record is written.
func TestAnOversizedOrUnknownBodyIsRefusedWithoutARecord(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 2)
	ck, _ := f.admin()
	before := len(f.store.records)
	for _, path := range []string{"/api/capture/windows/" + w + "/download", contentPath(w, spanID(0))} {
		for name, body := range map[string]map[string]any{
			"a body over 16 KiB": {"case": strings.Repeat("x", 17<<10)},
			"an unknown key":     {"case": "x", "sesion": "agent-run/x/2026-12-07T09:00:00Z"},
		} {
			r := f.req("POST", path, ck, body)
			if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), `"code":"bad-request"`) || strings.Contains(r.Body.String(), "answer") {
				t.Fatalf("%s, %s: %d %s", name, path, r.Code, r.Body)
			}
		}
		// One valid value followed by spaces up to more than 16 KiB, and one valid value followed by a second value, are refused too.
		for name, raw := range map[string]string{"a valid body and 17 KiB of spaces": `{"case":"x"}` + strings.Repeat(" ", 17<<10), "two values": `{"case":"x"}{"case":"y"}`} {
			rq := httptest.NewRequest("POST", path, strings.NewReader(raw))
			rq.Header.Set("Content-Type", "application/json")
			rq.AddCookie(ck)
			rec := httptest.NewRecorder()
			f.srv.ServeHTTP(rec, rq)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"bad-request"`) {
				t.Fatalf("%s, %s: %d %s", name, path, rec.Code, rec.Body)
			}
		}
	}
	if n := len(f.store.records); n != before {
		t.Fatalf("%d records were written by refused requests", n-before)
	}
	if n := len(f.store.records_("download")) + len(f.store.records_("view")); n != 0 {
		t.Fatalf("%d view or download records", n)
	}
}

// The 405 answer to a GET or HEAD of the content and download paths is not cached, and writes no record.
func TestTheAnswerToAGetOfContentIsNotCached(t *testing.T) {
	f := newCapFix(t)
	w := f.start()
	f.content(w, 1)
	ck, _ := f.admin()
	before := len(f.store.records)
	for _, path := range []string{"/api/capture/windows/" + w + "/download", contentPath(w, spanID(0))} {
		for _, method := range []string{"GET", "HEAD"} {
			r := f.req(method, path, ck, nil)
			if r.Code != http.StatusMethodNotAllowed || r.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s %s: %d, Cache-Control %q", method, path, r.Code, r.Header().Get("Cache-Control"))
			}
		}
	}
	if n := len(f.store.records); n != before {
		t.Fatalf("%d records were written by refused requests", n-before)
	}
}

// A window that the controller has not put into the gateway's filter is not "on": the headline of the overview counts only the windows that
// capture, and says so when none does.
func TestTheOverviewStatusDoesNotCountAWindowThatDoesNotCapture(t *testing.T) {
	f := newCapFix(t)
	name := f.start()
	ck, _ := f.admin()
	status := func(st capture.State) string {
		f.cc.State = func(context.Context) (capture.State, error) { return st, nil }
		var o struct {
			Status string `json:"status"`
			Active int    `json:"active"`
		}
		if err := json.Unmarshal(f.req("GET", "/api/capture", ck, nil).Body.Bytes(), &o); err != nil || o.Active != 1 {
			t.Fatalf("%v active=%d", err, o.Active)
		}
		return o.Status
	}
	if got := status(capture.State{NotCapturing: map[string]string{name: "The window is not in the gateway's filter: 12 windows are active."}}); !strings.HasPrefix(got, "Off.") || !strings.Contains(got, "no active window is in the gateway's filter") {
		t.Fatalf("not applied: %q", got)
	}
	if got := status(capture.State{Capturing: []string{name}}); !strings.HasPrefix(got, "1 window on") {
		t.Fatalf("applied: %q", got)
	}
}
