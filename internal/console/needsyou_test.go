package console

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/console/notify"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// webhook is a TLS test receiver; the token in its path stands for the secret in the address.
type webhook struct {
	srv  *httptest.Server
	mu   sync.Mutex
	got  []notify.Message
	path string
}

func newWebhook(t *testing.T) *webhook {
	t.Helper()
	w := &webhook{path: "/hook/tok-5c1e77ab"}
	w.srv = httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var m notify.Message
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil || r.Method != http.MethodPost || r.URL.Path != w.path {
			t.Errorf("bad delivery: %v %s %v", r.Method, r.URL.Path, err)
		}
		w.mu.Lock()
		w.got = append(w.got, m)
		w.mu.Unlock()
	}))
	t.Cleanup(w.srv.Close)
	return w
}

func (w *webhook) messages() []notify.Message {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]notify.Message(nil), w.got...)
}

func (w *webhook) notifier(t *testing.T) *notify.Notifier { return w.notifierRate(t, 1) }

func (w *webhook) notifierRate(t *testing.T, rate int) *notify.Notifier {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(w.srv.Certificate())
	n, err := notify.New(notify.Config{URL: w.srv.URL + w.path, PublicURL: "https://console.example.com", RootCAs: pool, AllowLoopback: true, RatePerHour: rate,
		Wait: func(int) time.Duration { return time.Millisecond }})
	if err != nil {
		t.Fatal(err)
	}
	n.Start()
	t.Cleanup(func() { n.Close(context.Background()) })
	return n
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func watchFixture(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithStatusSubresource(&v1.Server{}, &v1.ServerRequest{}).Build()
}

func request(name, decision string) *v1.ServerRequest {
	q := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNS},
		Spec: v1.ServerRequestSpec{ServerName: name, RequestedBy: "dev@example.com", Server: v1.ServerSpec{Image: timeDigest, Transport: "stdio"}}}
	q.Status.Decision = decision
	return q
}

// The "done when" of P8: a request that waits for approval makes one POST with the right fields.
func TestWaitingServerRequestMakesOnePost(t *testing.T) {
	w := newWebhook(t)
	c := watchFixture(t, request("jira", "approved"))
	nw := &NeedsYouWatcher{Client: c, Namespace: testNS, Notify: w.notifier(t)}
	ctx := t.Context()
	if err := nw.Poll(ctx); err != nil { // the first look only learns what is there
		t.Fatal(err)
	}
	if err := c.Create(ctx, request("linear", "")); err != nil {
		t.Fatal(err)
	}
	if err := nw.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the message", func() bool { return len(w.messages()) == 1 })
	m := w.messages()[0]
	if m.Event != notify.ServerRequestWaiting || m.Count != 1 || m.Link != "https://console.example.com/servers" || m.Text != "An MCP server request waits for approval." || m.Time.IsZero() {
		t.Fatalf("%+v", m)
	}
	if strings.Contains(m.Text+m.Link, "linear") {
		t.Fatal("the message names the server")
	}
	if err := nw.Poll(ctx); err != nil { // the same request is not sent again
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(w.messages()) != 1 {
		t.Fatalf("%+v", w.messages())
	}
}

func changedServer(name string, pinned, now string) *v1.Server {
	s := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNS}, Spec: v1.ServerSpec{Image: timeDigest, Transport: "stdio"}}
	s.Status.ApprovedTools = []v1.ToolPin{{Name: "create_issue", Fingerprint: pinned}}
	s.Status.Tools = []v1.Tool{{Name: "create_issue", Fingerprint: now}}
	return s
}

func TestChangedToolsMakeOneMessageAndOnlyWhenNew(t *testing.T) {
	w := newWebhook(t)
	c := watchFixture(t, changedServer("calm", "f1", "f1"))
	nw := &NeedsYouWatcher{Client: c, Namespace: testNS, Notify: w.notifier(t)}
	ctx := t.Context()
	if err := nw.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	var calm v1.Server
	if err := c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: "calm"}, &calm); err != nil {
		t.Fatal(err)
	}
	calm.Status.Tools[0].Fingerprint = "f2" // the tool changed after the approval
	if err := c.Status().Update(ctx, &calm); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := nw.Poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "the message", func() bool { return len(w.messages()) == 1 })
	time.Sleep(50 * time.Millisecond)
	if got := w.messages(); len(got) != 1 || got[0].Event != notify.ServerToolsChanged || got[0].Count != 1 {
		t.Fatalf("%+v", got)
	}
}

// What waits for an admin is one function of the server, built on the same changedTools as the Servers API.
func TestNeedsYouReadsTheSameFactsAsTheAPI(t *testing.T) {
	servers := []v1.Server{*changedServer("a", "f1", "f2"), *changedServer("b", "f1", "f1"), {ObjectMeta: metav1.ObjectMeta{Name: "c"}}}
	reqs := []v1.ServerRequest{*request("r1", ""), *request("r2", "approved"), *request("r3", "denied")}
	got := needsYou(reqs, servers, []string{"z@example.com", "a@example.com"})
	if len(got.Requests) != 1 || got.Requests[0] != "r1" || len(got.ChangedTools) != 1 || !strings.HasPrefix(got.ChangedTools[0], "a:") ||
		len(got.Held) != 2 || got.Held[0] != "a@example.com" || got.Held[1] != "z@example.com" {
		t.Fatalf("%+v", got)
	}
}

// U16: Held is read from key held of ambit-offboarded; one notification per newly held address (no address in the message),
// and none again after a console restart for an address that was already held.
func TestHeldAddressesMakeOneNotificationAndNotAgainAfterRestart(t *testing.T) {
	w := newWebhook(t)
	held := func(emails ...string) *corev1.ConfigMap {
		b, _ := json.Marshal(emails)
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS}, Data: map[string]string{"held": string(b)}}
	}
	c := watchFixture(t, held("old@example.com"))
	nw := &NeedsYouWatcher{Client: c, Namespace: testNS, Notify: w.notifierRate(t, 10)}
	ctx := t.Context()
	if err := nw.Poll(ctx); err != nil { // the first look only learns: old@ was already held before a restart
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(w.messages()) != 0 {
		t.Fatalf("an address held before the restart was announced: %+v", w.messages())
	}
	// two new held addresses: one notification for each, with the exact generic text and no address
	if err := c.Update(ctx, held("old@example.com", "one@example.com", "two@example.com")); err != nil {
		t.Fatal(err)
	}
	if err := nw.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "two messages", func() bool { return len(w.messages()) == 2 })
	for _, m := range w.messages() {
		if m.Event != notify.AddressHeld || m.Count != 1 || m.Text != "An email address is on hold because it arrived with another account. An admin must decide in Ambit." ||
			m.Link != "https://console.example.com/settings/offboarding" || strings.Contains(m.Text+m.Link, "one@") || strings.Contains(m.Text+m.Link, "two@") || strings.Contains(m.Text+m.Link, "old@") {
			t.Fatalf("held message %+v", m)
		}
	}
	if err := nw.Poll(ctx); err != nil { // the same addresses are not sent again
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(w.messages()) != 2 {
		t.Fatalf("same held addresses announced again: %+v", w.messages())
	}
	// A restarted console (a new watcher) does not announce what already waits.
	nw2 := &NeedsYouWatcher{Client: c, Namespace: testNS, Notify: w.notifierRate(t, 10)}
	if err := nw2.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(w.messages()) != 2 {
		t.Fatalf("after a restart the held addresses were announced again: %+v", w.messages())
	}
	// an unreadable held list: Poll answers an error and the last look stays (nothing is announced again)
	var cm corev1.ConfigMap
	if err := c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: OffboardedConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	cm.Data["held"] = `["one@example.com"`
	if err := c.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}
	if err := nw2.Poll(ctx); err == nil {
		t.Fatal("an unreadable held list was accepted")
	}
}

func TestNeedsYouWatcherWithoutNotifierDoesNothing(t *testing.T) {
	c := watchFixture(t, request("jira", ""))
	nw := &NeedsYouWatcher{Client: c, Namespace: testNS}
	if err := nw.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestNotificationsEndpointIsAdminOnlyAndShowsNoAddress(t *testing.T) {
	w := newWebhook(t)
	n := w.notifier(t)
	n.Capture(notify.CaptureEvent{Event: notify.CaptureStarted, Actor: "a@corp.example", ScopeKind: "people", Window: "cw-1"})
	eventually(t, "a send", func() bool { return n.Summary().LastSend != nil })
	_, c, auth := serversFixture(t)
	h := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS, Dependencies: &Dependencies{Client: c, Namespace: testNS, Notify: n}})
	for _, who := range []*http.Cookie{nil, user(auth, "user01@example.com", RoleViewer), user(auth, "user11@example.com", RoleApprover)} {
		if r := do(t, h, "GET", "/api/notifications", who, nil); r.Code != http.StatusUnauthorized && r.Code != http.StatusForbidden {
			t.Errorf("%v: %d", who, r.Code)
		}
	}
	r := do(t, h, "GET", "/api/notifications", user(auth, "user10@example.com", RoleAdmin), nil)
	body := r.Body.String()
	if r.Code != http.StatusOK || !strings.Contains(body, `"enabled":true`) || !strings.Contains(body, `"lastSend":{`) || strings.Contains(body, "tok-5c1e77ab") || strings.Contains(body, "127.0.0.1") {
		t.Fatalf("%d %s", r.Code, body)
	}
	// off: the page says so
	h = NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS, Dependencies: &Dependencies{Client: c, Namespace: testNS}})
	r = do(t, h, "GET", "/api/notifications", user(auth, "user10@example.com", RoleAdmin), nil)
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"enabled":false`) || !strings.Contains(r.Body.String(), `"log":[]`) {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// A nil notifier is a notifier that is off, so callers never check.
func TestNilNotifierIsOff(t *testing.T) {
	var n *notify.Notifier
	var c CaptureNotifier = n
	c.Capture(notify.CaptureEvent{Event: notify.CaptureStarted})
	n.Trigger(notify.ServerRequestWaiting)
}

// Codex LOW1: with the default rate (one message an hour) each newly held address gets its own generic message, not a merged
// summary; a restarted watcher does not repeat them and still announces a later hold.
func TestTwoHeldAddressesEachNotifyWithDefaultRateAndRestart(t *testing.T) {
	w := newWebhook(t)
	held := func(emails ...string) *corev1.ConfigMap {
		b, _ := json.Marshal(emails)
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS}, Data: map[string]string{"held": string(b)}}
	}
	c := watchFixture(t, held("old@example.com"))
	nw := &NeedsYouWatcher{Client: c, Namespace: testNS, Notify: w.notifier(t)} // RatePerHour 1
	ctx := t.Context()
	if err := nw.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.Update(ctx, held("old@example.com", "one@example.com", "two@example.com")); err != nil {
		t.Fatal(err)
	}
	if err := nw.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "two individual held messages", func() bool { return len(w.messages()) == 2 })
	for _, m := range w.messages() {
		if m.Event != notify.AddressHeld || m.Count != 1 || m.Text != "An email address is on hold because it arrived with another account. An admin must decide in Ambit." {
			t.Fatalf("held message %+v", m)
		}
	}
	// restart the console: the two waiting addresses are not announced again, a new one still gets its own message
	w2 := newWebhook(t)
	nw2 := &NeedsYouWatcher{Client: c, Namespace: testNS, Notify: w2.notifier(t)}
	if err := nw2.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(w2.messages()) != 0 {
		t.Fatalf("a restart announced held addresses again: %+v", w2.messages())
	}
	if err := c.Update(ctx, held("old@example.com", "one@example.com", "two@example.com", "three@example.com")); err != nil {
		t.Fatal(err)
	}
	if err := nw2.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "one new held message after the restart", func() bool { return len(w2.messages()) == 1 })
	if m := w2.messages()[0]; m.Event != notify.AddressHeld || m.Count != 1 {
		t.Fatalf("message after restart %+v", m)
	}
}
