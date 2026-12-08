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

func (w *webhook) notifier(t *testing.T) *notify.Notifier {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(w.srv.Certificate())
	n, err := notify.New(notify.Config{URL: w.srv.URL + w.path, PublicURL: "https://console.example.com", RootCAs: pool, AllowLoopback: true, RatePerHour: 1,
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
	got := needsYou(reqs, servers)
	if len(got.Requests) != 1 || got.Requests[0] != "r1" || len(got.ChangedTools) != 1 || !strings.HasPrefix(got.ChangedTools[0], "a:") {
		t.Fatalf("%+v", got)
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
