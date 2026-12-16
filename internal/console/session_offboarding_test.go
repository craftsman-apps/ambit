package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// countingReader counts the ConfigMap GETs the session check makes and can fail them on demand.
type countingReader struct {
	base client.Reader
	mu   sync.Mutex
	gets int
	err  error
}

func (r *countingReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	r.mu.Lock()
	r.gets++
	err := r.err
	r.mu.Unlock()
	if err != nil {
		return err
	}
	return r.base.Get(ctx, key, obj, opts...)
}

func (r *countingReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	return r.base.List(ctx, list, opts...)
}

func (r *countingReader) setErr(err error) {
	r.mu.Lock()
	r.err = err
	r.mu.Unlock()
}

func (r *countingReader) getCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gets
}

func offboardedConfigMap(emails, before string) *corev1.ConfigMap {
	data := map[string]string{}
	if emails != "" {
		data[offboardedEmailsKey] = emails
	}
	if before != "" {
		data[offboardedSessionsBeforeKey] = before
	}
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS}, Data: data}
}

func updateOffboardedConfigMap(t *testing.T, c client.Client, mutate func(*corev1.ConfigMap)) {
	t.Helper()
	var cm corev1.ConfigMap
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: OffboardedConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	if cm.Data == nil {
		cm.Data = map[string]string{}
	}
	mutate(&cm)
	if err := c.Update(t.Context(), &cm); err != nil {
		t.Fatal(err)
	}
}

func newSessionTest(t *testing.T, reader client.Reader, clk *syncClock) (*Auth, *OffboardingCache, http.Handler) {
	t.Helper()
	guard := NewOffboardingCache(reader, testNS)
	guard.Now = clk.Now
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore(), offboarding: guard}
	return auth, guard, NewServer(auth, testSPA, LoginOptions{}, nil)
}

func sessionCookie(t *testing.T, a *Auth, email string, signedIn int64, bootstrap bool) (*http.Cookie, Session) {
	t.Helper()
	s := Session{ID: randomString(), Email: email, Role: RoleAdmin, Bootstrap: bootstrap, Exp: time.Now().Add(time.Hour).Unix(), SignedIn: signedIn}
	a.Sessions.Add(s.ID, s.Email, s.Exp)
	return &http.Cookie{Name: SessionCookie, Value: a.codec.Encode(s)}, s
}

func TestVoidMarkRefusesSameSecondOrEarlierAndAllowsLater(t *testing.T) {
	clk := &syncClock{t: t0}
	mark := t0.Unix()
	base := fake.NewClientBuilder().WithObjects(offboardedConfigMap("", fmt.Sprintf(`{"person@example.com":%d}`, mark))).Build()
	auth, _, h := newSessionTest(t, base, clk)

	for _, tc := range []struct {
		name     string
		signedIn int64
		want     int
	}{
		{"same second", mark, http.StatusUnauthorized},
		{"before the mark", mark - 1, http.StatusUnauthorized},
		{"after the mark", mark + 1, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ck, s := sessionCookie(t, auth, "Person@Example.com", tc.signedIn, false)
			r := do(t, h, "GET", "/api/me", ck, nil)
			if r.Code != tc.want {
				t.Fatalf("signed in %d, mark %d: %d %s", tc.signedIn, mark, r.Code, r.Body)
			}
			if tc.want == http.StatusUnauthorized && auth.Sessions.Valid(s.ID) {
				t.Fatal("a session refused by the void mark is still in the session store")
			}
			if tc.want == http.StatusOK && !auth.Sessions.Valid(s.ID) {
				t.Fatal("a session issued after the mark was ended")
			}
		})
	}
}

func TestPersonOnOffboardingListIsRefusedAndMustSignInAgain(t *testing.T) {
	clk := &syncClock{t: t0}
	base := fake.NewClientBuilder().WithObjects(offboardedConfigMap(`["person@example.com"]`, "")).Build()
	auth, _, h := newSessionTest(t, base, clk)
	ck, s := sessionCookie(t, auth, "Person@Example.com", t0.Unix(), false)
	if r := do(t, h, "GET", "/api/me", ck, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("offboarded person: %d %s", r.Code, r.Body)
	}
	if auth.Sessions.Valid(s.ID) {
		t.Fatal("the refused session is still in the session store")
	}
	other, _ := sessionCookie(t, auth, "other@example.com", t0.Unix(), false)
	if r := do(t, h, "GET", "/api/me", other, nil); r.Code != http.StatusOK {
		t.Fatalf("another person: %d", r.Code)
	}
}

func TestMissingOffboardingListBlocksNobody(t *testing.T) {
	clk := &syncClock{t: t0}
	base := fake.NewClientBuilder().Build() // no ambit-offboarded ConfigMap
	auth, _, h := newSessionTest(t, base, clk)
	ck, _ := sessionCookie(t, auth, "person@example.com", t0.Unix(), false)
	if r := do(t, h, "GET", "/api/me", ck, nil); r.Code != http.StatusOK {
		t.Fatalf("missing list: %d %s", r.Code, r.Body)
	}
}

func TestUnparsableOffboardingListFailsClosedAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name  string
		key   string
		value string
	}{
		{"emails is not JSON", offboardedEmailsKey, "not json"},
		{"sessionsBefore is not a map of seconds", offboardedSessionsBeforeKey, `{"person@example.com":"not a number"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clk := &syncClock{t: t0}
			base := fake.NewClientBuilder().WithObjects(offboardedConfigMap(`[]`, "")).Build()
			auth, guard, h := newSessionTest(t, base, clk)
			guard.logf = func(string, ...any) {}
			ck, s := sessionCookie(t, auth, "person@example.com", t0.Unix(), false)
			boot, _ := sessionCookie(t, auth, BootstrapEmail, t0.Unix(), true)
			if r := do(t, h, "GET", "/api/me", ck, nil); r.Code != http.StatusOK {
				t.Fatalf("before the break: %d %s", r.Code, r.Body)
			}
			updateOffboardedConfigMap(t, base, func(cm *corev1.ConfigMap) { cm.Data[tc.key] = tc.value })
			clk.Set(t0.Add(1500 * time.Millisecond)) // one refresh after the last good read; far less than 60 s
			if r := do(t, h, "GET", "/api/me", ck, nil); r.Code != http.StatusUnauthorized {
				t.Fatalf("unparsable list: %d %s", r.Code, r.Body)
			}
			if !auth.Sessions.Valid(s.ID) {
				t.Fatal("a fail-closed refusal ended the stored session")
			}
			if r := do(t, h, "GET", "/api/me", boot, nil); r.Code != http.StatusOK {
				t.Fatalf("bootstrap admin with unparsable list: %d %s", r.Code, r.Body)
			}
			// At 60 s it is still closed (the parse failure does not fall back to the grace period).
			clk.Set(t0.Add(61 * time.Second))
			if r := do(t, h, "GET", "/api/me", ck, nil); r.Code != http.StatusUnauthorized {
				t.Fatalf("unparsable list at 61 s: %d", r.Code)
			}
		})
	}
}

func TestTransientReadErrorKeepsLastGoodSnapshotForAtMost60Seconds(t *testing.T) {
	clk := &syncClock{t: t0}
	base := fake.NewClientBuilder().WithObjects(offboardedConfigMap(`["blocked@example.com"]`, "")).Build()
	reader := &countingReader{base: base}
	auth, guard, h := newSessionTest(t, reader, clk)
	logs := 0
	guard.logf = func(string, ...any) { logs++ }
	allowed, _ := sessionCookie(t, auth, "allowed@example.com", t0.Unix(), false)
	blocked, _ := sessionCookie(t, auth, "blocked@example.com", t0.Unix(), false)
	boot, _ := sessionCookie(t, auth, BootstrapEmail, t0.Unix(), true)
	if r := do(t, h, "GET", "/api/me", allowed, nil); r.Code != http.StatusOK {
		t.Fatalf("good snapshot: %d", r.Code)
	}
	if r := do(t, h, "GET", "/api/me", blocked, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("good snapshot blocked person: %d", r.Code)
	}
	reader.setErr(apierrors.NewServiceUnavailable("api server down"))

	clk.Set(t0.Add(time.Second))
	if r := do(t, h, "GET", "/api/me", allowed, nil); r.Code != http.StatusOK {
		t.Fatalf("read error at 1 s: %d %s", r.Code, r.Body)
	}
	if logs != 1 {
		t.Fatalf("first read failure logged %d times, want 1", logs)
	}
	// The same failure continues: no new log line within one minute, and the last good snapshot still allows.
	for _, d := range []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second, 59 * time.Second} {
		clk.Set(t0.Add(d))
		if r := do(t, h, "GET", "/api/me", allowed, nil); r.Code != http.StatusOK {
			t.Fatalf("read error at %s: %d %s", d, r.Code, r.Body)
		}
	}
	if logs != 1 {
		t.Fatalf("read failures logged %d times within one minute, want 1", logs)
	}
	if got := reader.getCount(); got < 5 {
		t.Fatalf("the cache did not retry the read over time: %d GETs", got)
	}
	// At 60 s after the last good read the snapshot is no longer trusted: everyone except the bootstrap admin is refused.
	clk.Set(t0.Add(60 * time.Second))
	if r := do(t, h, "GET", "/api/me", allowed, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("read error at 60 s: %d %s", r.Code, r.Body)
	}
	if r := do(t, h, "GET", "/api/me", boot, nil); r.Code != http.StatusOK {
		t.Fatalf("bootstrap admin at 60 s: %d %s", r.Code, r.Body)
	}
	clk.Set(t0.Add(61 * time.Second))
	if r := do(t, h, "GET", "/api/me", allowed, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("read error at 61 s: %d", r.Code)
	}
	if logs != 2 {
		t.Fatalf("read failures logged %d times after a minute, want 2", logs)
	}
	// Recovery: a readable list works again without a new sign-in, since a fail-closed refusal did not remove the session.
	reader.setErr(nil)
	clk.Set(t0.Add(62 * time.Second))
	if r := do(t, h, "GET", "/api/me", allowed, nil); r.Code != http.StatusOK {
		t.Fatalf("after recovery: %d %s", r.Code, r.Body)
	}
}

func TestReadErrorBeforeAnyGoodSnapshotFailsClosed(t *testing.T) {
	clk := &syncClock{t: t0}
	reader := &countingReader{base: fake.NewClientBuilder().WithObjects(offboardedConfigMap(`[]`, "")).Build(), err: errors.New("API server timeout")}
	auth, guard, h := newSessionTest(t, reader, clk)
	logs := 0
	guard.logf = func(string, ...any) { logs++ }
	ck, _ := sessionCookie(t, auth, "person@example.com", t0.Unix(), false)
	boot, _ := sessionCookie(t, auth, BootstrapEmail, t0.Unix(), true)
	if r := do(t, h, "GET", "/api/me", ck, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("no good snapshot: %d %s", r.Code, r.Body)
	}
	if r := do(t, h, "GET", "/api/me", boot, nil); r.Code != http.StatusOK {
		t.Fatalf("bootstrap admin without a good snapshot: %d %s", r.Code, r.Body)
	}
	if logs != 1 {
		t.Fatalf("logs %d, want 1", logs)
	}
}

func TestSessionCheckCachesOffboardingList(t *testing.T) {
	clk := &syncClock{t: t0}
	base := fake.NewClientBuilder().WithObjects(offboardedConfigMap(`[]`, "")).Build()
	reader := &countingReader{base: base}
	guard := NewOffboardingCache(reader, testNS)
	guard.Now = clk.Now
	for i := 0; i < 30; i++ {
		if v := guard.Check(t.Context(), "person@example.com", t0.Unix(), false); v != sessionAllowed {
			t.Fatalf("check %d: %v", i, v)
		}
	}
	if got := reader.getCount(); got != 1 {
		t.Fatalf("30 checks in one second made %d GETs, want 1", got)
	}
	clk.Set(t0.Add(999 * time.Millisecond))
	guard.Check(t.Context(), "person@example.com", t0.Unix(), false)
	if got := reader.getCount(); got != 1 {
		t.Fatalf("a check 999 ms after the refresh made another GET: %d", got)
	}
	clk.Set(t0.Add(time.Second))
	guard.Check(t.Context(), "person@example.com", t0.Unix(), false)
	if got := reader.getCount(); got != 2 {
		t.Fatalf("a check 1 s after the refresh made %d GETs in total, want 2", got)
	}
	// Parallel checks at the next refresh time make one GET together.
	clk.Set(t0.Add(2 * time.Second))
	var wg sync.WaitGroup
	verdicts := make(chan sessionVerdict, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			verdicts <- guard.Check(t.Context(), "person@example.com", t0.Unix(), false)
		}()
	}
	wg.Wait()
	close(verdicts)
	for v := range verdicts {
		if v != sessionAllowed {
			t.Fatalf("parallel check: %v", v)
		}
	}
	if got := reader.getCount(); got != 3 {
		t.Fatalf("20 parallel checks made %d GETs in total, want 3", got)
	}
}

func TestSCIMOffboardingWritesVoidMarkAndReactivationKeepsIt(t *testing.T) {
	mux, s, _, c := scimFixture(t)
	s.Now = func() time.Time { return t0 }
	id := provision(t, mux, "user02@example.com")
	if r := patchActive(t, mux, id, false); r.Code != http.StatusOK {
		t.Fatalf("deactivate: %d %s", r.Code, r.Body)
	}
	var cm corev1.ConfigMap
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: OffboardedConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	marks := map[string]int64{}
	if err := json.Unmarshal([]byte(cm.Data[offboardedSessionsBeforeKey]), &marks); err != nil {
		t.Fatalf("sessionsBefore %q: %v", cm.Data[offboardedSessionsBeforeKey], err)
	}
	if marks["user02@example.com"] != t0.Unix() {
		t.Fatalf("void marks %v, want user02 at %d", marks, t0.Unix())
	}
	// An open session from before (or in the same second as) the mark is void.
	clk := &syncClock{t: t0}
	guard := NewOffboardingCache(c, testNS)
	guard.Now = clk.Now
	if v := guard.Check(t.Context(), "user02@example.com", t0.Unix(), false); v != sessionBlocked {
		t.Fatalf("session in the same second as the mark: %v", v)
	}
	// Reactivation lifts the gateway block but keeps the void mark: a cookie from before must not work again,
	// while a sign-in after the mark works.
	r := scimDo(t, mux, "PUT", "/scim/v2/Users/"+id, scimToken, map[string]any{"userName": "user02@example.com", "active": true,
		"emails": []any{map[string]any{"value": "user02@example.com", "primary": true}}})
	if r.Code != http.StatusOK {
		t.Fatalf("reactivate: %d %s", r.Code, r.Body)
	}
	if b := blocked(t, c); b != `[]` {
		t.Fatalf("blocked list after reactivation: %s", b)
	}
	clk.Set(t0.Add(time.Second))
	if v := guard.Check(t.Context(), "user02@example.com", t0.Unix(), false); v != sessionBlocked {
		t.Fatalf("cookie from before reactivation: %v", v)
	}
	if v := guard.Check(t.Context(), "user02@example.com", t0.Unix()+1, false); v != sessionAllowed {
		t.Fatalf("sign-in after the mark: %v", v)
	}
	var after corev1.ConfigMap
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: OffboardedConfigMap}, &after); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(after.Data[offboardedSessionsBeforeKey]), &marks); err != nil || marks["user02@example.com"] != t0.Unix() {
		t.Fatalf("mark changed by reactivation: %q %v", after.Data[offboardedSessionsBeforeKey], err)
	}
}

func TestSCIMDeleteWritesVoidMark(t *testing.T) {
	mux, s, _, c := scimFixture(t)
	s.Now = func() time.Time { return t0 }
	id := provision(t, mux, "user01@example.com")
	if r := scimDo(t, mux, "DELETE", "/scim/v2/Users/"+id, scimToken, nil); r.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", r.Code, r.Body)
	}
	var cm corev1.ConfigMap
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: OffboardedConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	marks := map[string]int64{}
	if err := json.Unmarshal([]byte(cm.Data[offboardedSessionsBeforeKey]), &marks); err != nil || marks["user01@example.com"] != t0.Unix() {
		t.Fatalf("void marks %q: %v %v", cm.Data[offboardedSessionsBeforeKey], marks, err)
	}
}

func TestSetBlockedKeepsConcurrentEditOfEmails(t *testing.T) {
	_, s, _, base := scimFixture(t)
	s.Now = func() time.Time { return t0 }
	cm := offboardedConfigMap(`["existing@example.com"]`, `{"existing@example.com":123}`)
	if err := base.Create(t.Context(), cm); err != nil {
		t.Fatal(err)
	}
	conflicts := 1
	s.Client = interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if got, ok := obj.(*corev1.ConfigMap); ok && got.Name == OffboardedConfigMap && conflicts > 0 {
				conflicts--
				var cur corev1.ConfigMap
				if err := cl.Get(ctx, client.ObjectKeyFromObject(got), &cur); err != nil {
					return err
				}
				cur.Data[offboardedEmailsKey] = `["concurrent@example.com","existing@example.com"]`
				if err := cl.Update(ctx, &cur, opts...); err != nil {
					return err
				}
				return apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, got.Name, errors.New("concurrent edit"))
			}
			return cl.Update(ctx, obj, opts...)
		},
	})
	if err := s.setBlocked(t.Context(), "user02@example.com", true); err != nil {
		t.Fatal(err)
	}
	var got corev1.ConfigMap
	if err := base.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: OffboardedConfigMap}, &got); err != nil {
		t.Fatal(err)
	}
	var emails []string
	if err := json.Unmarshal([]byte(got.Data[offboardedEmailsKey]), &emails); err != nil {
		t.Fatalf("emails %q: %v", got.Data[offboardedEmailsKey], err)
	}
	want := []string{"concurrent@example.com", "existing@example.com", "user02@example.com"}
	if fmt.Sprint(emails) != fmt.Sprint(want) {
		t.Fatalf("emails %v, want %v (the concurrent edit must be kept)", emails, want)
	}
	marks := map[string]int64{}
	if err := json.Unmarshal([]byte(got.Data[offboardedSessionsBeforeKey]), &marks); err != nil {
		t.Fatalf("sessionsBefore %q: %v", got.Data[offboardedSessionsBeforeKey], err)
	}
	if marks["user02@example.com"] != t0.Unix() || marks["existing@example.com"] != 123 {
		t.Fatalf("sessionsBefore %v", marks)
	}
}

func TestCLIGrantEndsOnOffboardingListAndVoidMark(t *testing.T) {
	for _, tc := range []struct {
		name string
		data map[string]string
	}{
		{"on the offboarding list", map[string]string{offboardedEmailsKey: `["user09@acme.com"]`}},
		{"void by a sessionsBefore mark", map[string]string{offboardedSessionsBeforeKey: fmt.Sprintf(`{"user09@acme.com":%d}`, t0.Unix())}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCLIFixture(t)
			g, _ := f.grant(t, "user09@acme.com")
			cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS}, Data: tc.data}
			if err := f.k8s.Create(t.Context(), cm); err != nil {
				t.Fatal(err)
			}
			guard := NewOffboardingCache(f.k8s, testNS)
			guard.Now = f.clk.Now
			f.auth.offboarding = guard
			if r := f.createWith(t, g, keyBody); r.Code != http.StatusUnauthorized || !strings.Contains(r.Body.String(), "Sign-in expired") {
				t.Fatalf("grant of an offboarded person: %d %s", r.Code, r.Body.String())
			}
		})
	}
	// A readable list that does not name the person leaves the grant working.
	f := newCLIFixture(t)
	g, _ := f.grant(t, "user09@acme.com")
	if err := f.k8s.Create(t.Context(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS}, Data: map[string]string{offboardedEmailsKey: `["someone-else@acme.com"]`}}); err != nil {
		t.Fatal(err)
	}
	guard := NewOffboardingCache(f.k8s, testNS)
	guard.Now = f.clk.Now
	f.auth.offboarding = guard
	if r := f.createWith(t, g, keyBody); r.Code != http.StatusCreated {
		t.Fatalf("grant of another person: %d %s", r.Code, r.Body.String())
	}
}
