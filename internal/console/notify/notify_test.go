package notify

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// receiver is a TLS webhook that keeps what it gets. A unique token in the path stands for the secret in the URL.
type receiver struct {
	srv    *httptest.Server
	token  string
	mu     sync.Mutex
	bodies []Message
	hits   atomic.Int32
	handle func(w http.ResponseWriter, r *http.Request) // nil: answer 200
}

func newReceiver(t *testing.T, handle func(http.ResponseWriter, *http.Request)) *receiver {
	t.Helper()
	r := &receiver{token: "tok-9f3a7c21d4b84e", handle: handle}
	r.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.hits.Add(1)
		if r.handle != nil {
			r.handle(w, req)
			return
		}
		var m Message
		raw, _ := io.ReadAll(req.Body)
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Errorf("body is not a message: %v: %s", err, raw)
		}
		if req.Header.Get("Content-Type") != "application/json" {
			t.Errorf("content type %q", req.Header.Get("Content-Type"))
		}
		r.mu.Lock()
		r.bodies = append(r.bodies, m)
		r.mu.Unlock()
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *receiver) url() string { return r.srv.URL + "/hook/" + r.token }

func (r *receiver) got() []Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Message(nil), r.bodies...)
}

func (r *receiver) pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(r.srv.Certificate())
	return p
}

// fakeClock is the notifier's clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func start(t *testing.T, r *receiver, edit func(*Config)) (*Notifier, *fakeClock) {
	t.Helper()
	clock := &fakeClock{t: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)}
	cfg := Config{URL: r.url(), PublicURL: "https://console.example.com", RatePerHour: 1, Now: clock.now, RootCAs: r.pool(), AllowLoopback: true,
		Wait: func(int) time.Duration { return time.Millisecond }}
	if edit != nil {
		edit(&cfg)
	}
	n, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	n.Start()
	t.Cleanup(func() { n.Close(context.Background()) })
	return n, clock
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestNeedsYouMessageFields(t *testing.T) {
	r := newReceiver(t, nil)
	n, clock := start(t, r, nil)
	n.Trigger(ServerRequestWaiting)
	waitFor(t, "one message", func() bool { return len(r.got()) == 1 })
	m := r.got()[0]
	if m.Event != ServerRequestWaiting || m.Count != 1 || m.Link != "https://console.example.com/servers" || !m.Time.Equal(clock.now()) {
		t.Fatalf("message %+v", m)
	}
	if m.Text != "An MCP server request waits for approval." {
		t.Fatalf("text %q", m.Text)
	}
	if m.Actor != "" || m.Scope != "" || m.Window != "" {
		t.Fatalf("a Needs-you message carries no capture fields: %+v", m)
	}
}

func TestAddressHeldMessage(t *testing.T) {
	r := newReceiver(t, nil)
	n, _ := start(t, r, nil)
	n.Trigger(AddressHeld)
	waitFor(t, "one message", func() bool { return len(r.got()) == 1 })
	m := r.got()[0]
	if m.Event != AddressHeld || m.Text != "An email address is on hold because it arrived with another account. An admin must decide in Ambit." ||
		m.Link != "https://console.example.com/settings/offboarding" || m.Actor != "" || m.Scope != "" || m.Window != "" {
		t.Fatalf("message %+v", m)
	}
}

func TestEveryKindMakesItsMessage(t *testing.T) {
	r := newReceiver(t, nil)
	n, _ := start(t, r, nil)
	n.Trigger(ServerRequestWaiting)
	n.Trigger(ServerToolsChanged)
	n.Capture(CaptureEvent{Event: CaptureEnded, ScopeKind: "people", Window: "cw-4411-a7k2"})
	waitFor(t, "three messages", func() bool { return len(r.got()) == 3 })
	seen := map[Event]Message{}
	for _, m := range r.got() {
		seen[m.Event] = m
	}
	if _, ok := seen[ServerRequestWaiting]; !ok {
		t.Error("no waiting request message")
	}
	if m, ok := seen[ServerToolsChanged]; !ok || !strings.Contains(m.Text, "tools") {
		t.Errorf("changed tools message %+v", m)
	}
	if m, ok := seen[CaptureEnded]; !ok || m.Window != "cw-4411-a7k2" || m.Scope != "people" || m.Link != "https://console.example.com/settings/capture/cw-4411-a7k2" {
		t.Errorf("ended message %+v", m)
	}
}

func TestEventsSelectsWhichAreSent(t *testing.T) {
	r := newReceiver(t, nil)
	n, _ := start(t, r, func(c *Config) { c.Events = map[Event]bool{ServerToolsChanged: true, CaptureViewed: true} })
	n.Trigger(ServerRequestWaiting) // not selected
	n.Capture(CaptureEvent{Event: CaptureStarted, Actor: "admin@corp.example", ScopeKind: "people", Window: "cw-1"})
	n.Trigger(ServerToolsChanged)
	n.Capture(CaptureEvent{Event: CaptureViewed, Actor: "admin@corp.example", ScopeKind: "people", Window: "cw-1", Items: 3})
	waitFor(t, "two messages", func() bool { return len(r.got()) == 2 })
	time.Sleep(50 * time.Millisecond)
	got := r.got()
	if len(got) != 2 || got[0].Event != ServerToolsChanged || got[1].Event != CaptureViewed {
		t.Fatalf("got %+v", got)
	}
}

func TestCaptureEventsNameAdminScopeAndWindowOnly(t *testing.T) {
	r := newReceiver(t, nil)
	n, _ := start(t, r, nil)
	// a fake event source, as P5 (expiry) and P6 (screens) will be
	for _, ev := range []Event{CaptureStarted, CaptureStopped, CaptureViewed, CaptureDownloaded, CaptureBulkLimit} {
		n.Capture(CaptureEvent{Event: ev, Actor: "sec.lead-1@corp.example", ScopeKind: "people", Window: "cw-4411-a7k2", Items: 2})
	}
	waitFor(t, "five messages", func() bool { return len(r.got()) == 5 })
	for _, m := range r.got() {
		if m.Link != "https://console.example.com/settings/capture/cw-4411-a7k2" {
			t.Errorf("%s: link %q", m.Event, m.Link)
		}
		if m.Actor != "sec.lead-1@corp.example" || m.Scope != "people" || m.Window != "cw-4411-a7k2" || m.Count != 1 {
			t.Errorf("%s: %+v", m.Event, m)
		}
		for _, want := range []string{"sec.lead-1@corp.example", "people", "cw-4411-a7k2"} {
			if !strings.Contains(m.Text, want) {
				t.Errorf("%s: text %q lacks %q", m.Event, m.Text, want)
			}
		}
	}
}

func TestCaptureTextIsClean(t *testing.T) {
	r := newReceiver(t, nil)
	n, _ := start(t, r, nil)
	n.Capture(CaptureEvent{Event: CaptureViewed, Actor: "x@corp.example> <!channel> `rm`", ScopeKind: "bogus kind", Window: "cw 1\n<!here>"})
	waitFor(t, "one message", func() bool { return len(r.got()) == 1 })
	m := r.got()[0]
	for _, bad := range []string{"<", ">", "!channel", "!here", "\n", "`", "evil.example"} {
		if strings.Contains(m.Text+m.Actor+m.Window+m.Scope+m.Link, bad) {
			t.Errorf("message keeps %q: %+v", bad, m)
		}
	}
	if !strings.HasPrefix(m.Link, "https://console.example.com"+CaptureWindowPath) || strings.ContainsAny(strings.TrimPrefix(m.Link, "https://console.example.com"+CaptureWindowPath), "/?#") {
		t.Errorf("link %q", m.Link)
	}
}

// The message type is the whole of what leaves the console. It has no field for a captured person, content or a key.
func TestNoFieldCanAddressACapturedPerson(t *testing.T) {
	fields := func(v any) (out []string) {
		ty := reflect.TypeOf(v)
		for i := range ty.NumField() {
			out = append(out, ty.Field(i).Name)
		}
		return
	}
	if got, want := fields(CaptureEvent{}), []string{"Event", "Actor", "ScopeKind", "Window", "Items"}; !reflect.DeepEqual(got, want) {
		t.Errorf("CaptureEvent fields %v; adding one is a public API change and must not name a captured person, content or a key", got)
	}
	if got, want := fields(Message{}), []string{"Text", "Event", "Time", "Count", "Link", "Actor", "Scope", "Window", "Budget", "Percent", "Limit"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Message fields %v", got)
	}
	// and no code of the package names a recipient: the only address is the one URL
	for _, f := range []string{"notify.go", "transport.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"subject", "Subject", "recipient", "Recipient", "mailto", "smtp"} {
			if bytes.Contains(src, []byte(bad)) {
				t.Errorf("%s mentions %q", f, bad)
			}
		}
	}
}

func TestFiftyTriggersInAnHourMakeOneMessageAndOneSummary(t *testing.T) {
	r := newReceiver(t, nil)
	n, clock := start(t, r, nil)
	for range 50 {
		n.Trigger(ServerRequestWaiting)
		clock.add(time.Minute) // 50 minutes
	}
	waitFor(t, "the first message", func() bool { return len(r.got()) == 1 })
	time.Sleep(50 * time.Millisecond)
	if got := r.got(); len(got) != 1 || got[0].Count != 1 {
		t.Fatalf("before the hour ends: %+v", got)
	}
	clock.add(10 * time.Minute) // the hour of the first message is over
	n.tick()
	waitFor(t, "the summary", func() bool { return len(r.got()) == 2 })
	if s := r.got()[1]; s.Count != 49 || s.Event != ServerRequestWaiting || !strings.Contains(s.Text, "49") {
		t.Fatalf("summary %+v", s)
	}
	n.tick()
	time.Sleep(50 * time.Millisecond)
	if len(r.got()) != 2 {
		t.Fatalf("a second tick sent again: %+v", r.got())
	}
}

func TestQuietHourSendsNothingExtraAndNextTriggerIsAtOnce(t *testing.T) {
	r := newReceiver(t, nil)
	n, clock := start(t, r, nil)
	n.Trigger(ServerToolsChanged)
	clock.add(2 * time.Hour)
	n.tick()
	n.Trigger(ServerToolsChanged)
	waitFor(t, "two messages", func() bool { return len(r.got()) == 2 })
	for _, m := range r.got() {
		if m.Count != 1 {
			t.Errorf("%+v", m)
		}
	}
}

// A trigger that arrives after the hour but before the timer ran must not be mixed into the summary of the old hour.
func TestTriggerAfterTheHourKeepsTheSummaryApart(t *testing.T) {
	r := newReceiver(t, nil)
	n, clock := start(t, r, nil)
	for range 4 {
		n.Trigger(ServerRequestWaiting)
	}
	waitFor(t, "the first message", func() bool { return len(r.got()) == 1 })
	clock.add(time.Hour)
	n.Trigger(ServerRequestWaiting) // the hour is over; no tick yet
	waitFor(t, "the summary", func() bool { return len(r.got()) == 2 })
	if s := r.got()[1]; s.Count != 3 {
		t.Fatalf("the summary holds the 3 triggers of the old hour only: %+v", s)
	}
	clock.add(time.Hour)
	n.tick()
	waitFor(t, "the summary of the new hour", func() bool { return len(r.got()) == 3 })
	if s := r.got()[2]; s.Count != 1 {
		t.Fatalf("%+v", s)
	}
}

// A slow delivery must not hold back the end of an hour: the timer has its own goroutine.
func TestSlowDeliveryDoesNotDelayTheSummaryTimer(t *testing.T) {
	release := make(chan struct{})
	var first atomic.Bool
	r := newReceiver(t, func(w http.ResponseWriter, _ *http.Request) {
		if first.CompareAndSwap(false, true) {
			<-release
		}
	})
	defer close(release)
	n, clock := start(t, r, nil)
	n.Trigger(ServerRequestWaiting)
	waitFor(t, "the first delivery to be in progress", func() bool { return r.hits.Load() == 1 })
	n.Trigger(ServerRequestWaiting)
	n.Trigger(ServerRequestWaiting)
	clock.add(time.Hour)
	waitFor(t, "the summary to be queued while the worker is busy", func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return len(n.queue) == 1 && n.queue[0].Count == 2
	})
}

// A summary whose hour is over is sent when the console stops, not lost.
func TestCloseSendsASummaryThatIsDue(t *testing.T) {
	r := newReceiver(t, nil)
	n, clock := start(t, r, nil)
	for range 3 {
		n.Trigger(ServerRequestWaiting)
	}
	waitFor(t, "the first message", func() bool { return len(r.got()) == 1 })
	clock.add(time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	n.Close(ctx)
	if got := r.got(); len(got) != 2 || got[1].Count != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestConnectionsAreNotKeptOpen(t *testing.T) {
	if tr := newClient(time.Second, nil, nil, false).Transport.(*http.Transport); !tr.DisableKeepAlives {
		t.Fatal("an idle connection would let Go log bytes that an answer sends later")
	}
}

func TestKindsAreCountedApart(t *testing.T) {
	r := newReceiver(t, nil)
	n, _ := start(t, r, nil)
	n.Trigger(ServerRequestWaiting)
	n.Trigger(ServerToolsChanged)
	waitFor(t, "one message of each kind", func() bool { return len(r.got()) == 2 })
}

func TestRateLimitPerHourAllowsThatManyAtOnce(t *testing.T) {
	r := newReceiver(t, nil)
	n, clock := start(t, r, func(c *Config) { c.RatePerHour = 3 })
	for range 10 {
		n.Trigger(ServerRequestWaiting)
	}
	waitFor(t, "three messages", func() bool { return len(r.got()) == 3 })
	clock.add(time.Hour)
	n.tick()
	waitFor(t, "the summary", func() bool { return len(r.got()) == 4 })
	if s := r.got()[3]; s.Count != 7 {
		t.Fatalf("%+v", s)
	}
}

func TestCaptureEventsAreNeverMergedOrLimited(t *testing.T) {
	r := newReceiver(t, nil)
	n, _ := start(t, r, nil)
	for range 2 {
		n.Capture(CaptureEvent{Event: CaptureViewed, Actor: "a@corp.example", ScopeKind: "servers", Window: "cw-9"})
	}
	for range 20 {
		n.Capture(CaptureEvent{Event: CaptureDownloaded, Actor: "a@corp.example", ScopeKind: "servers", Window: "cw-9"})
	}
	waitFor(t, "22 messages", func() bool { return len(r.got()) == 22 })
	for _, m := range r.got() {
		if m.Count != 1 {
			t.Fatalf("%+v", m)
		}
	}
}

func TestServerErrorIsTriedThreeTimesThenDropped(t *testing.T) {
	r := newReceiver(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	n, _ := start(t, r, nil)
	sent0, failed0 := metric("sent"), metric("failed")
	t0 := time.Now()
	n.Trigger(ServerRequestWaiting)
	if d := time.Since(t0); d > 100*time.Millisecond {
		t.Fatalf("the trigger took %v", d)
	}
	waitFor(t, "three tries", func() bool { return r.hits.Load() == 3 })
	time.Sleep(100 * time.Millisecond)
	if r.hits.Load() != 3 {
		t.Fatalf("%d tries", r.hits.Load())
	}
	waitFor(t, "the log", func() bool { return len(n.Summary().Log) == 3 })
	if metric("failed")-failed0 != 3 || metric("sent")-sent0 != 0 {
		t.Fatalf("failed %v sent %v", metric("failed")-failed0, metric("sent")-sent0)
	}
	for _, a := range n.Summary().Log {
		if a.Result != "failed" || a.Status != 500 || a.Event != ServerRequestWaiting {
			t.Errorf("%+v", a)
		}
	}
}

func TestBadRequestIsNotRetried(t *testing.T) {
	r := newReceiver(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) })
	n, _ := start(t, r, nil)
	n.Trigger(ServerRequestWaiting)
	waitFor(t, "one try", func() bool { return r.hits.Load() >= 1 })
	time.Sleep(100 * time.Millisecond)
	if r.hits.Load() != 1 {
		t.Fatalf("%d tries", r.hits.Load())
	}
}

func TestDefaultsAreTheSpec(t *testing.T) {
	if DefaultTimeout != 5*time.Second || MaxTries != 3 {
		t.Fatalf("timeout %v tries %d", DefaultTimeout, MaxTries)
	}
}

func TestHangingReceiverTimesOutAndDoesNotSlowTheCaller(t *testing.T) {
	release := make(chan struct{})
	r := newReceiver(t, func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
	})
	defer close(release)
	n, _ := start(t, r, func(c *Config) { c.Timeout = 150 * time.Millisecond })
	t0 := time.Now()
	n.Trigger(ServerRequestWaiting)
	n.Capture(CaptureEvent{Event: CaptureStarted, Actor: "a@corp.example", ScopeKind: "people", Window: "cw-1"})
	if d := time.Since(t0); d > 100*time.Millisecond {
		t.Fatalf("the callers waited %v", d)
	}
	waitFor(t, "a timeout in the log", func() bool {
		l := n.Summary().Log
		return len(l) > 0 && l[0].Reason == "timeout"
	})
}

func TestRedirectIsNotFollowed(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	r := newReceiver(t, func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, other.URL+"/x", http.StatusFound)
	})
	n, _ := start(t, r, nil)
	n.Trigger(ServerRequestWaiting)
	waitFor(t, "a failed attempt", func() bool { return len(n.Summary().Log) == 1 })
	time.Sleep(100 * time.Millisecond)
	if elsewhere.Load() != 0 || r.hits.Load() != 1 {
		t.Fatalf("redirect followed: %d elsewhere, %d here", elsewhere.Load(), r.hits.Load())
	}
	if a := n.Summary().Log[0]; a.Status != 302 || a.Result != "failed" {
		t.Fatalf("%+v", a)
	}
}

func TestPlainHTTPAndOtherURLsAreRefusedAtStart(t *testing.T) {
	for _, raw := range []string{"http://hooks.example.com/x", "ftp://hooks.example.com/x", "hooks.example.com/x", "https://", "", "https://user:pw@hooks.example.com/x", "https://169.254.169.254/latest", "https://[fe80::1]/x"} {
		_, err := New(Config{URL: raw})
		if err == nil {
			t.Errorf("%q was accepted", raw)
			continue
		}
		if raw != "" && strings.Contains(err.Error(), "hooks.example.com") {
			t.Errorf("the error repeats the URL: %v", err)
		}
	}
	if _, err := New(Config{URL: "  https://hooks.example.com/services/T0/B0/xyz\n"}); err != nil {
		t.Errorf("a Secret value with a newline: %v", err)
	}
}

func TestLinkLocalAddressesAreRefusedAtDialTime(t *testing.T) {
	for _, bad := range []string{"169.254.169.254", "169.254.0.1", "fe80::1", "::ffff:169.254.169.254", "fd00:ec2::254", "0.0.0.0", "127.0.0.1", "127.1.2.3", "::1", "::ffff:127.0.0.1", "100.100.100.200"} {
		if !blockedAddress(netip.MustParseAddr(bad)) {
			t.Errorf("%s is allowed", bad)
		}
	}
	for _, ok := range []string{"10.1.2.3", "100.64.0.1", "93.184.216.34", "2606:4700::1111"} {
		if blockedAddress(netip.MustParseAddr(ok)) {
			t.Errorf("%s is refused", ok)
		}
	}
}

func TestNameThatChangesItsAnswerIsCaughtWhenDialling(t *testing.T) {
	r := newReceiver(t, nil)
	var answer atomic.Value
	answer.Store("169.254.169.254") // the first answer points at the metadata service
	n, _ := start(t, r, func(c *Config) {
		c.URL = strings.Replace(r.url(), "127.0.0.1", "example.com", 1)
		c.Lookup = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr(answer.Load().(string))}, nil
		}
		c.RootCAs = r.pool()
	})
	n.Trigger(ServerRequestWaiting)
	waitFor(t, "refused attempts", func() bool { return len(n.Summary().Log) == 3 })
	if r.hits.Load() != 0 {
		t.Fatal("the receiver was reached")
	}
	if a := n.Summary().Log[0]; a.Reason != "address not allowed" || a.Result != "failed" {
		t.Fatalf("%+v", a)
	}
	answer.Store("127.0.0.1") // the name now answers with an allowed address: the next message goes through
	n.Capture(CaptureEvent{Event: CaptureStarted, Actor: "a@corp.example", ScopeKind: "people", Window: "cw-1"})
	waitFor(t, "a delivery", func() bool { return len(r.got()) == 1 })
}

func TestNameThatTurnsToAMetadataAddressIsRefusedOnTheNextConnection(t *testing.T) {
	r := newReceiver(t, nil)
	var answer atomic.Value
	answer.Store("127.0.0.1")
	n, _ := start(t, r, func(c *Config) {
		c.URL = strings.Replace(r.url(), "127.0.0.1", "example.com", 1)
		c.Lookup = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr(answer.Load().(string))}, nil
		}
	})
	n.Capture(CaptureEvent{Event: CaptureStarted, Actor: "a@corp.example", ScopeKind: "people", Window: "cw-1"})
	waitFor(t, "a delivery", func() bool { return len(r.got()) == 1 })
	answer.Store("fe80::1") // the same name now answers with a link-local address
	n.Capture(CaptureEvent{Event: CaptureStopped, Actor: "a@corp.example", ScopeKind: "people", Window: "cw-1"})
	waitFor(t, "three refused tries", func() bool { return n.Summary().LastFailure != nil && len(n.Summary().Log) == 4 })
	if r.hits.Load() != 1 || n.Summary().LastFailure.Reason != "address not allowed" {
		t.Fatalf("hits %d, %+v", r.hits.Load(), n.Summary().LastFailure)
	}
}

// Loopback is the console's own pod: no receiver lives there, so a name that points to it is refused when dialling, and an
// address that is loopback is refused at start. (The other tests run their receiver on 127.0.0.1 with AllowLoopback.)
func TestLoopbackIsRefusedAtStartAndWhenDialling(t *testing.T) {
	for _, u := range []string{"https://127.0.0.1/hook", "https://[::1]:8443/hook", "https://100.100.100.200/hook"} {
		if _, err := New(Config{URL: u}); err == nil {
			t.Errorf("%s was accepted", u)
		}
	}
	r := newReceiver(t, nil)
	n, _ := start(t, r, func(c *Config) {
		c.AllowLoopback = false
		c.URL = strings.Replace(r.url(), "127.0.0.1", "example.com", 1)
		c.Lookup = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
	})
	n.Capture(CaptureEvent{Event: CaptureStarted, Actor: "a@corp.example", ScopeKind: "people", Window: "cw-1"})
	waitFor(t, "refused tries", func() bool { return len(n.Summary().Log) == 3 })
	if r.hits.Load() != 0 || n.Summary().Log[0].Reason != "address not allowed" {
		t.Fatalf("hits %d, %+v", r.hits.Load(), n.Summary().Log[0])
	}
}

// An "@" at the start of a name, or after a sign, would start a mention of the whole channel in Mattermost or Rocket.Chat.
func TestCleanKeepsAnEmailAddressButNotAMention(t *testing.T) {
	for in, want := range map[string]string{
		"sec.lead-1@corp.example": "sec.lead-1@corp.example",
		"x+@channel@corp.example": "x+?channel@corp.example",
		"@all":                    "?all",
		"@here@corp.example":      "?here@corp.example",
		"a@":                      "a?",
		"a@@b":                    "a??b",
	} {
		if got := clean(in, 254, ""); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChangedToolsTextCountsChangesNotServers(t *testing.T) {
	n, _ := New(Config{URL: "https://hooks.example.com/x", PublicURL: "https://console.example.com"})
	if m := n.build(ServerToolsChanged, 3, time.Now(), CaptureEvent{}); !strings.Contains(m.Text, "changed 3 times") || strings.Contains(m.Text, "3 MCP servers") {
		t.Fatalf("%q", m.Text)
	}
}

// Close is called once today; two calls at the same time must still be safe.
func TestCloseIsSafeWhenCalledTwiceAtOnce(t *testing.T) {
	for range 200 {
		r := newReceiver(t, nil)
		n, _ := start(t, r, nil)
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() { defer wg.Done(); n.Close(context.Background()) }()
		}
		wg.Wait()
		r.srv.Close()
	}
}

// The URL carries the secret. It must not reach a log line, the delivery log, the summary or a metric.
func TestTheURLNeverAppearsInLogsMetricsOrTheSummary(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)
	r := newReceiver(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	n, _ := start(t, r, nil)
	n.Trigger(ServerRequestWaiting)
	waitFor(t, "three failed attempts", func() bool { return len(n.Summary().Log) == 3 })
	dead := New2(t, "https://127.0.0.1:1/hook/"+r.token) // nothing listens: a dial error that names the URL in Go's own text
	dead.Trigger(ServerRequestWaiting)
	waitFor(t, "failed attempts", func() bool { return len(dead.Summary().Log) == 3 })
	summary, _ := json.Marshal([]Summary{n.Summary(), dead.Summary()})
	var metrics strings.Builder
	families, _ := prometheus.DefaultGatherer.Gather()
	for _, f := range families {
		b, _ := json.Marshal(f)
		metrics.Write(b)
	}
	for what, text := range map[string]string{"log": logs.String(), "summary": string(summary), "metrics": metrics.String()} {
		if strings.Contains(text, r.token) || strings.Contains(text, "/hook/") || strings.Contains(text, "127.0.0.1") {
			t.Errorf("the %s shows the URL: %s", what, text)
		}
	}
	if logs.Len() == 0 {
		t.Error("nothing was logged for a failed delivery")
	}
}

// New2 starts a notifier on a URL that has no receiver.
func New2(t *testing.T, url string) *Notifier {
	t.Helper()
	n, err := New(Config{URL: url, PublicURL: "https://c.example.com", RatePerHour: 1, AllowLoopback: true, Wait: func(int) time.Duration { return time.Millisecond }})
	if err != nil {
		t.Fatal(err)
	}
	n.Start()
	t.Cleanup(func() { n.Close(context.Background()) })
	return n
}

func TestFullQueueDropsTheOldestAndCountsIt(t *testing.T) {
	release := make(chan struct{})
	r := newReceiver(t, func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
	})
	defer close(release)
	n, _ := start(t, r, func(c *Config) { c.QueueSize = 3; c.Timeout = time.Minute })
	dropped0 := metric("dropped")
	n.Capture(CaptureEvent{Event: CaptureStarted, Actor: "a@corp.example", ScopeKind: "people", Window: "cw-0"})
	waitFor(t, "the first message is in flight", func() bool { return r.hits.Load() == 1 })
	for i := range 5 { // 3 fit; the 2 oldest of these 5 are dropped
		n.Capture(CaptureEvent{Event: CaptureViewed, Actor: "a@corp.example", ScopeKind: "people", Window: "cw-" + string(rune('1'+i))})
	}
	if d := metric("dropped") - dropped0; d != 2 {
		t.Fatalf("dropped %v", d)
	}
	n.mu.Lock()
	var windows []string
	for _, m := range n.queue {
		windows = append(windows, m.Window)
	}
	n.mu.Unlock()
	if !reflect.DeepEqual(windows, []string{"cw-3", "cw-4", "cw-5"}) {
		t.Fatalf("queue %v", windows)
	}
	if got := n.Summary().Dropped; got != 2 {
		t.Fatalf("summary dropped %d", got)
	}
}

func TestCloseReturnsWithinItsLimitWithMessagesQueued(t *testing.T) {
	release := make(chan struct{})
	r := newReceiver(t, func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
	})
	defer close(release)
	n, _ := start(t, r, func(c *Config) { c.Timeout = time.Minute })
	for range 20 {
		n.Capture(CaptureEvent{Event: CaptureViewed, Actor: "a@corp.example", ScopeKind: "people", Window: "cw-1"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	n.Close(ctx)
	if d := time.Since(t0); d > 2*time.Second {
		t.Fatalf("Close took %v", d)
	}
}

func TestCloseSendsWhatIsQueuedWhenTheReceiverIsFine(t *testing.T) {
	r := newReceiver(t, nil)
	n, _ := start(t, r, nil)
	for range 5 {
		n.Capture(CaptureEvent{Event: CaptureViewed, Actor: "a@corp.example", ScopeKind: "people", Window: "cw-1"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	n.Close(ctx)
	if len(r.got()) != 5 {
		t.Fatalf("%d of 5 sent", len(r.got()))
	}
	n.Trigger(ServerRequestWaiting) // after Close: no panic, nothing sent
}

func TestDeliveryLogKeepsTheLast200AttemptsWithoutURLOrBody(t *testing.T) {
	r := newReceiver(t, nil)
	n, _ := start(t, r, func(c *Config) { c.QueueSize = 300 })
	for range 230 {
		n.Capture(CaptureEvent{Event: CaptureViewed, Actor: "a@corp.example", ScopeKind: "people", Window: "cw-1"})
	}
	waitFor(t, "230 deliveries", func() bool { return len(r.got()) == 230 })
	s := n.Summary()
	if len(s.Log) != 200 || !s.Enabled || s.LastSend == nil || s.LastFailure != nil {
		t.Fatalf("log %d, summary %+v", len(s.Log), s)
	}
	raw, _ := json.Marshal(s)
	for _, bad := range []string{r.token, "hook", "cw-1", "a@corp.example", "text"} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("the summary shows %q: %s", bad, raw)
		}
	}
	if s.Log[0].Time.Before(s.Log[199].Time) {
		t.Error("the newest attempt is not first")
	}
}

func TestSummaryShowsLastFailureAndLastSend(t *testing.T) {
	var fail atomic.Bool
	r := newReceiver(t, func(w http.ResponseWriter, _ *http.Request) {
		if fail.Load() {
			w.WriteHeader(503)
		}
	})
	n, clock := start(t, r, nil)
	n.Capture(CaptureEvent{Event: CaptureStarted, Actor: "a@corp.example", ScopeKind: "people", Window: "cw-1"})
	waitFor(t, "a send", func() bool { return n.Summary().LastSend != nil })
	fail.Store(true)
	clock.add(time.Minute)
	n.Capture(CaptureEvent{Event: CaptureStopped, Actor: "a@corp.example", ScopeKind: "people", Window: "cw-1"})
	waitFor(t, "a failure", func() bool { return n.Summary().LastFailure != nil })
	s := n.Summary()
	if s.LastFailure.Status != 503 || !s.LastSend.Time.Before(s.LastFailure.Time) {
		t.Fatalf("%+v %+v", s.LastSend, s.LastFailure)
	}
}

func TestOffByDefaultStartsNothing(t *testing.T) {
	before := runtime.NumGoroutine()
	n, err := FromEnv(func(string) string { return "" }, "https://console.example.com")
	if n != nil || err != nil {
		t.Fatalf("%v %v", n, err)
	}
	n, err = FromEnv(func(k string) string { return map[string]string{"AMBIT_NOTIFY_ENABLED": "false"}[k] }, "https://console.example.com")
	if n != nil || err != nil {
		t.Fatalf("%v %v", n, err)
	}
	// every method of a missing notifier does nothing
	n.Trigger(ServerRequestWaiting)
	n.Capture(CaptureEvent{Event: CaptureStarted})
	n.Close(context.Background())
	if s := n.Summary(); s.Enabled || len(s.Log) != 0 {
		t.Fatalf("%+v", s)
	}
	time.Sleep(20 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before {
		t.Fatalf("goroutines %d -> %d", before, after)
	}
}

func TestFromEnvReadsTheSettingsAndRefusesBadOnes(t *testing.T) {
	file := t.TempDir() + "/url"
	if err := os.WriteFile(file, []byte("https://hooks.example.com/services/abc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	base := map[string]string{"AMBIT_NOTIFY_ENABLED": "true", "AMBIT_NOTIFY_URL_FILE": file}
	n, err := FromEnv(env(base), "https://console.example.com")
	if err != nil || n == nil || n.cfg.RatePerHour != 1 || len(n.cfg.Events) != len(AllEvents()) {
		t.Fatalf("%+v %v", n, err)
	}
	for name, edit := range map[string]func(map[string]string){
		"no file":          func(m map[string]string) { m["AMBIT_NOTIFY_URL_FILE"] = "" },
		"missing file":     func(m map[string]string) { m["AMBIT_NOTIFY_URL_FILE"] = file + ".none" },
		"unknown event":    func(m map[string]string) { m["AMBIT_NOTIFY_EVENTS"] = "capture_started,nope" },
		"zero rate":        func(m map[string]string) { m["AMBIT_NOTIFY_RATE_PER_HOUR"] = "0" },
		"rate not number":  func(m map[string]string) { m["AMBIT_NOTIFY_RATE_PER_HOUR"] = "many" },
		"http URL in file": func(m map[string]string) { os.WriteFile(file, []byte("http://hooks.example.com/x"), 0o600) },
	} {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		os.WriteFile(file, []byte("https://hooks.example.com/services/abc"), 0o600)
		edit(m)
		if n, err := FromEnv(env(m), "https://console.example.com"); err == nil || n != nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "hooks.example.com") {
			t.Errorf("%s: the error repeats the URL: %v", name, err)
		}
	}
	m := map[string]string{"AMBIT_NOTIFY_ENABLED": "true", "AMBIT_NOTIFY_URL_FILE": file, "AMBIT_NOTIFY_EVENTS": "capture_started, server_request_waiting"}
	os.WriteFile(file, []byte("https://hooks.example.com/services/abc"), 0o600)
	n, err = FromEnv(env(m), "https://console.example.com")
	if err != nil || len(n.cfg.Events) != 2 || !n.cfg.Events[CaptureStarted] {
		t.Fatalf("%+v %v", n, err)
	}
	m["AMBIT_NOTIFY_EVENTS"] = "-" // the chart's way to say: no event
	if n, err = FromEnv(env(m), "https://console.example.com"); err != nil || len(n.cfg.Events) != 0 {
		t.Fatalf("%+v %v", n, err)
	}
}

func TestEventNames(t *testing.T) {
	want := []string{"server_request_waiting", "server_tools_changed", "address_held", "capture_started", "capture_stopped", "capture_ended", "capture_viewed", "capture_downloaded", "capture_bulk_limit_reached", "budget_warning", "budget_reached"}
	var got []string
	for _, e := range AllEvents() {
		got = append(got, string(e))
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("event names are public API: %v", got)
	}
}

// metric reads ambit_console_notify_total{result}.
func metric(result string) float64 {
	families, _ := prometheus.DefaultGatherer.Gather()
	for _, f := range families {
		if f.GetName() != "ambit_console_notify_total" {
			continue
		}
		for _, m := range f.Metric {
			if labelOf(m, "result") == result {
				return m.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func labelOf(m *dto.Metric, name string) string {
	for _, l := range m.Label {
		if l.GetName() == name {
			return l.GetValue()
		}
	}
	return ""
}

// Codex LOW1: address_held is one message per trigger, never merged or limited, even at RatePerHour 1.
func TestAddressHeldIsNotMergedUnderTheDefaultRate(t *testing.T) {
	r := newReceiver(t, nil)
	n, _ := start(t, r, nil)
	n.Trigger(AddressHeld)
	n.Trigger(AddressHeld)
	waitFor(t, "two held messages", func() bool { return len(r.got()) == 2 })
	got := r.got()
	for _, m := range got {
		if m.Event != AddressHeld || m.Count != 1 {
			t.Fatalf("held message %+v", m)
		}
	}
}
