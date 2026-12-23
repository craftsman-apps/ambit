package console

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	bl "github.com/craftsman-apps/ambit/internal/budget"
	"github.com/craftsman-apps/ambit/internal/console/notify"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// alertStore is a small RESP server that answers AUTH, MGET, INFO persistence, GET and SCAN over real TCP, with hooks
// to be down, to refuse INFO, and counters of connections and commands.
type alertStore struct {
	mu          sync.Mutex
	data        map[string]string
	info        string
	refuseInfo  bool
	down        bool
	password    string
	pingMode    string // "", "error", "loading", "noperm" or "hang"
	mgetMode    string // "", "error" or "noperm"
	unblock     chan struct{}
	connections int
	mgets       int
	infos       int
	keysPerMget []int
	scans       int
	address     string
}

func newAlertStore(t *testing.T) *alertStore {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &alertStore{data: map[string]string{}, address: ln.Addr().String(), unblock: make(chan struct{}),
		info: "# Persistence\r\naof_enabled:1\r\naof_last_write_status:ok\r\naof_last_bgrewrite_status:ok\r\n"}
	t.Cleanup(func() { ln.Close(); close(s.unblock) })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *alertStore) serve(c net.Conn) {
	defer c.Close()
	s.mu.Lock()
	s.connections++
	down := s.down
	s.mu.Unlock()
	if down {
		return
	}
	r := bufio.NewReader(c)
	authed := s.password == ""
	for {
		v, err := respRead(r)
		if err != nil {
			return
		}
		args, ok := v.([]any)
		if !ok || len(args) == 0 {
			return
		}
		cmd := fmt.Sprint(args[0])
		switch cmd {
		case "AUTH":
			if fmt.Sprint(args[len(args)-1]) == s.password {
				authed = true
				c.Write([]byte("+OK\r\n"))
			} else {
				c.Write([]byte("-WRONGPASS invalid username-password pair\r\n"))
			}
		case "GET":
			if !authed {
				c.Write([]byte("-NOAUTH Authentication required.\r\n"))
				continue
			}
			s.mu.Lock()
			val, ok := s.data[fmt.Sprint(args[1])]
			s.mu.Unlock()
			if ok {
				c.Write([]byte("$" + strconv.Itoa(len(val)) + "\r\n" + val + "\r\n"))
			} else {
				c.Write([]byte("$-1\r\n"))
			}
		case "SCAN":
			s.mu.Lock()
			s.scans++
			cnt := fmt.Sprint(len(s.data))
			s.mu.Unlock()
			c.Write([]byte("*2\r\n$1\r\n0\r\n*" + cnt + "\r\n"))
		case "PING":
			if !authed {
				c.Write([]byte("-NOAUTH Authentication required.\r\n"))
				continue
			}
			s.mu.Lock()
			mode := s.pingMode
			unblock := s.unblock
			s.mu.Unlock()
			switch mode {
			case "error":
				// What Valkey answers while appendfsync everysec cannot write to a full disk.
				c.Write([]byte("-MISCONF Errors writing to the AOF file: No space left on device\r\n"))
			case "loading":
				c.Write([]byte("-LOADING Redis is loading the dataset in memory\r\n"))
			case "noperm":
				c.Write([]byte("-NOPERM this user has no permissions to run the 'ping' command\r\n"))
			case "hang":
				<-unblock
				return
			default:
				c.Write([]byte("+PONG\r\n"))
			}
		case "MGET":
			if !authed {
				c.Write([]byte("-NOAUTH Authentication required.\r\n"))
				continue
			}
			s.mu.Lock()
			s.mgets++
			s.keysPerMget = append(s.keysPerMget, len(args)-1)
			mode := s.mgetMode
			if mode == "error" {
				s.mu.Unlock()
				c.Write([]byte("-ERR MGET failed\r\n"))
				continue
			}
			if mode == "noperm" {
				s.mu.Unlock()
				c.Write([]byte("-NOPERM this user has no permissions to run the 'mget' command\r\n"))
				continue
			}
			var sb strings.Builder
			sb.WriteString("*" + strconv.Itoa(len(args)-1) + "\r\n")
			for _, k := range args[1:] {
				if val, ok := s.data[fmt.Sprint(k)]; ok {
					sb.WriteString("$" + strconv.Itoa(len(val)) + "\r\n" + val + "\r\n")
				} else {
					sb.WriteString("$-1\r\n")
				}
			}
			s.mu.Unlock()
			c.Write([]byte(sb.String()))
		case "INFO":
			if !authed {
				c.Write([]byte("-NOAUTH Authentication required.\r\n"))
				continue
			}
			s.mu.Lock()
			s.infos++
			refuse, info := s.refuseInfo, s.info
			s.mu.Unlock()
			if refuse {
				c.Write([]byte("-ERR unknown command 'INFO'\r\n"))
			} else {
				c.Write([]byte("$" + strconv.Itoa(len(info)) + "\r\n" + info + "\r\n"))
			}
		}
	}
}

func (s *alertStore) set(key string, n int64) {
	s.mu.Lock()
	s.data[key] = strconv.FormatInt(n, 10)
	s.mu.Unlock()
}

func (s *alertStore) setPing(mode string) {
	s.mu.Lock()
	s.pingMode = mode
	s.mu.Unlock()
}

func (s *alertStore) setMget(mode string) {
	s.mu.Lock()
	s.mgetMode = mode
	s.mu.Unlock()
}

func (s *alertStore) infoCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.infos
}

func (s *alertStore) clear() {
	s.mu.Lock()
	s.data = map[string]string{}
	s.mu.Unlock()
}

func (s *alertStore) stats() (connections, mgets, scans int, keysPerMget []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connections, s.mgets, s.scans, append([]int(nil), s.keysPerMget...)
}

func newAlertClient(t *testing.T, funcs *interceptor.Funcs, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	b := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithStatusSubresource(&v1.Budget{})
	if funcs != nil {
		b = b.WithInterceptorFuncs(*funcs)
	}
	return b.Build()
}

// alertNotifier starts a TLS receiver and a notifier. With no events, every event is on.
func alertNotifierEvents(t *testing.T, events ...notify.Event) (*webhook, *notify.Notifier) {
	t.Helper()
	w := newWebhook(t)
	pool := x509.NewCertPool()
	pool.AddCert(w.srv.Certificate())
	cfg := notify.Config{URL: w.srv.URL + w.path, PublicURL: "https://console.example.com", RootCAs: pool, AllowLoopback: true,
		RatePerHour: 1, Wait: func(int) time.Duration { return time.Millisecond }}
	if len(events) > 0 {
		cfg.Events = map[notify.Event]bool{}
		for _, e := range events {
			cfg.Events[e] = true
		}
	}
	n, err := notify.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	n.Start()
	t.Cleanup(func() { n.Close(context.Background()) })
	return w, n
}

func alertNotifier(t *testing.T) (*webhook, *notify.Notifier) { return alertNotifierEvents(t) }

func alertKey(t *testing.T, b v1.Budget, label string, now time.Time) string {
	t.Helper()
	for _, l := range bl.Compile([]v1.Budget{b})[b.Spec.Group] {
		if l.Label() == label {
			return l.Key(budgetDomain, b.Spec.Group, "", now)
		}
	}
	t.Fatalf("%s has no limit %s", b.Name, label)
	return ""
}

func alertNumber(t *testing.T, b v1.Budget, label string) uint32 {
	t.Helper()
	for _, l := range bl.Compile([]v1.Budget{b})[b.Spec.Group] {
		if l.Label() == label {
			return l.Number
		}
	}
	t.Fatalf("%s has no limit %s", b.Name, label)
	return 0
}

func alertAtNumber(t *testing.T, b v1.Budget, label string, percent int32, now time.Time) int64 {
	t.Helper()
	return int64(alertNumber(t, b, label))*int64(percent)/100 + 1
}

func alertLook(t *testing.T, a *BudgetAlerts) {
	t.Helper()
	if err := a.Look(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func alertGet(t *testing.T, c client.Client, name string) v1.Budget {
	t.Helper()
	var b v1.Budget
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: name}, &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func alertSetSpec(t *testing.T, c client.Client, name string, spec v1.BudgetSpec) {
	t.Helper()
	b := alertGet(t, c, name)
	b.Spec = spec
	if err := c.Update(t.Context(), &b); err != nil {
		t.Fatal(err)
	}
}

func alertMessagesNow(w *webhook, want int) []notify.Message {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(w.messages()) >= want {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return w.messages()
}

func TestBudgetAlertMessageExampleAndState(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupDollarsPerMonth: "500"}}
	store := newAlertStore(t)
	key := alertKey(t, b, "group:dollars:month", now)
	store.set(key, alertAtNumber(t, b, "group:dollars:month", 80, now))
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return now }}
	alertLook(t, a)
	got := alertMessagesNow(w, 1)
	if len(got) != 1 {
		t.Fatalf("messages %+v", got)
	}
	m := got[0]
	wantText := "Budget eng: 80% of the group's dollar limit for this month is used. The month ends 2027-01-01 00:00 UTC."
	if m.Text != wantText || m.Event != notify.BudgetWarning || m.Count != 1 || m.Link != "https://console.example.com/budgets" ||
		m.Budget != "eng" || m.Percent != 80 || m.Limit != "group:dollars:month" || m.Time.IsZero() {
		t.Fatalf("message %+v", m)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"text", "event", "time", "count", "link", "budget", "percent", "limit"} {
		if _, ok := obj[k]; !ok {
			t.Errorf("message JSON lacks %q: %s", k, raw)
		}
	}
	for _, k := range []string{"window", "actor", "scope"} {
		if _, ok := obj[k]; ok {
			t.Errorf("message JSON has %q: %s", k, raw)
		}
	}
	stored := alertGet(t, c, "eng")
	if len(stored.Status.Alerts) != 1 {
		t.Fatalf("status alerts %+v", stored.Status.Alerts)
	}
	e := stored.Status.Alerts[0]
	if e.Group != "eng" || e.Limit != "group:dollars:month" || e.Percent != 80 || e.Cap != "500" ||
		e.WindowStart != "2026-12-01T00:00:00Z" || e.Time != "2026-12-19T10:02:11Z" {
		t.Fatalf("entry %+v", e)
	}

	// 100 percent: one more message, budget_reached, and both entries remain.
	now = now.Add(time.Hour)
	store.set(key, alertAtNumber(t, b, "group:dollars:month", 100, now))
	alertLook(t, a)
	got = alertMessagesNow(w, 2)
	if len(got) != 2 {
		t.Fatalf("messages %+v", got)
	}
	m = got[1]
	if m.Event != notify.BudgetReached || m.Percent != 100 ||
		m.Text != "Budget eng: 100% of the group's dollar limit for this month is used. The month ends 2027-01-01 00:00 UTC." {
		t.Fatalf("100%% message %+v", m)
	}
	stored = alertGet(t, c, "eng")
	if len(stored.Status.Alerts) != 2 || stored.Status.Alerts[0].Percent != 80 || stored.Status.Alerts[1].Percent != 100 {
		t.Fatalf("status alerts %+v", stored.Status.Alerts)
	}
	connections, mgets, scans, keys := store.stats()
	if connections != 2 || mgets != 2 || scans != 0 || len(keys) != 2 || keys[0] != 1 || keys[1] != 1 {
		t.Fatalf("store use: connections %d mgets %d scans %d keys %v", connections, mgets, scans, keys)
	}
}

// One MGET on one connection, at most 16 keys, no SCAN; only group limits of day, week and month are read.
func TestBudgetAlertLoopOneMGETSkipsPersonAndMinute(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100), UserRequestsPerDay: ptr.To[int64](10),
			GroupDollarsPerDay: "5", UserDollarsPerDay: "1", GroupDollarsPerWeek: "20", UserDollarsPerWeek: "2",
			GroupDollarsPerMonth: "500", UserDollarsPerMonth: "50", GroupRequestsPerMinute: ptr.To[int64](60), UserRequestsPerMinute: ptr.To[int64](6)}}
	store := newAlertStore(t)
	// All person and minute limits are over their caps; none is watched, so nothing is read or sent for them.
	for _, label := range []string{"user:requests:day", "user:dollars:day", "user:dollars:week", "user:dollars:month"} {
		store.set(alertKey(t, b, label, now), 999999999)
	}
	store.set(alertKey(t, b, "group:requests:minute", now), 999999999)
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return now }}
	alertLook(t, a)
	time.Sleep(30 * time.Millisecond)
	if got := w.messages(); len(got) != 0 {
		t.Fatalf("person or minute limit sent %+v", got)
	}
	if stored := alertGet(t, c, "eng"); len(stored.Status.Alerts) != 0 {
		t.Fatalf("alerts written: %+v", stored.Status.Alerts)
	}
	connections, mgets, scans, keysPer := store.stats()
	if connections != 1 || mgets != 1 || scans != 0 || len(keysPer) != 1 {
		t.Fatalf("connections %d mgets %d scans %d keys %v", connections, mgets, scans, keysPer)
	}
	// Watched: group requests day, group dollars day, week and month = 4 keys.
	if keysPer[0] != 4 {
		t.Fatalf("MGET keys %d, want 4 (group day requests, day/week/month dollars)", keysPer[0])
	}
}

// More Budgets than the gateway's 16 limits: only the enforced ones are watched, and the MGET has at most 16 keys.
func TestBudgetAlertAtMostSixteenKeys(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	store := newAlertStore(t)
	var objs []client.Object
	var budgets []v1.Budget
	for i := range 20 {
		b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("b%02d", i), Namespace: testNS},
			Spec: v1.BudgetSpec{Group: fmt.Sprintf("g%02d", i), GroupDollarsPerDay: "1"}}
		budgets = append(budgets, b)
		objs = append(objs, &b)
	}
	c := newAlertClient(t, nil, objs...)
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Now: func() time.Time { return now }}
	alertLook(t, a)
	_, mgets, scans, keys := store.stats()
	if mgets != 1 || scans != 0 || len(keys) != 1 || keys[0] != bl.GatewayLimits {
		t.Fatalf("mgets %d scans %d keys %v", mgets, scans, keys)
	}
	_ = budgets
}

// A test that the alert and the refusal use the same number: at 100 percent the message goes out when the counter is
// above the compiled number (a daily request limit of 100 is compiled as 99). The cluster test test/budget-alerts.sh
// sends the request after the 100 % message and expects 429.
func TestBudgetAlert100PercentMatchesRefusal(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	for _, tc := range []struct {
		name, label string
		spec        v1.BudgetSpec
		counter     int64
		want        int
	}{
		{"99 requests: no 100 % message yet", "group:requests:day", v1.BudgetSpec{GroupRequestsPerDay: ptr.To[int64](100)}, 99, 0},
		{"100 requests: 100 % message, the last request the gateway allows", "group:requests:day", v1.BudgetSpec{GroupRequestsPerDay: ptr.To[int64](100)}, 100, 1},
		{"month dollars equal to the compiled number: no 100 % message yet", "group:dollars:month", v1.BudgetSpec{GroupDollarsPerMonth: "500"}, 5_000_000, 0},
		{"month dollars one above the compiled number: 100 % message", "group:dollars:month", v1.BudgetSpec{GroupDollarsPerMonth: "500"}, 5_000_001, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := tc.spec
			spec.Group = "eng"
			spec.AlertAtPercent = []int32{100}
			b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS}, Spec: spec}
			number := alertNumber(t, b, tc.label)
			if tc.label == "group:requests:day" && number != 99 || tc.label == "group:dollars:month" && number != 5_000_000 {
				t.Fatalf("compiled number %d for %s", number, tc.label)
			}
			store := newAlertStore(t)
			store.set(alertKey(t, b, tc.label, now), tc.counter)
			c := newAlertClient(t, nil, &b)
			w, n := alertNotifier(t)
			a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return now }}
			alertLook(t, a)
			alertMessagesNow(w, tc.want)
			time.Sleep(100 * time.Millisecond)
			got := w.messages()
			if stored := alertGet(t, c, "eng"); len(stored.Status.Alerts) != tc.want {
				t.Fatalf("alerts %+v", stored.Status.Alerts)
			}
			if len(got) != tc.want {
				t.Fatalf("messages %d, want %d: %+v", len(got), tc.want, got)
			}
			if tc.want == 1 && (got[0].Event != notify.BudgetReached || got[0].Percent != 100) {
				t.Fatalf("message %+v", got[0])
			}
		})
	}
}

func TestBudgetAlertLimitRaisedOrLowered(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	spec := func(cap string) v1.BudgetSpec { return v1.BudgetSpec{Group: "eng", GroupDollarsPerMonth: cap} }
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS}, Spec: spec("500")}
	store := newAlertStore(t)
	key := alertKey(t, b, "group:dollars:month", now)
	// 80% of 500 and below 100%: 4,000,001 units.
	counter := alertAtNumber(t, b, "group:dollars:month", 80, now)
	store.set(key, counter)
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	nowVar := now
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
	alertLook(t, a)
	if got := alertMessagesNow(w, 1); len(got) != 1 || got[0].Percent != 80 {
		t.Fatalf("first %+v", got)
	}
	// Lowered to 420: the old entry (cap 500) does not count; 80% of 420 is passed, 100% is not: one new warning.
	alertSetSpec(t, c, "eng", spec("420"))
	alertLook(t, a)
	got := alertMessagesNow(w, 2)
	if len(got) != 2 || got[1].Event != notify.BudgetWarning || got[1].Percent != 80 {
		t.Fatalf("lowered %+v", got)
	}
	stored := alertGet(t, c, "eng")
	if len(stored.Status.Alerts) != 1 || stored.Status.Alerts[0].Cap != "420" || stored.Status.Alerts[0].Percent != 80 {
		t.Fatalf("alerts after lowering %+v", stored.Status.Alerts)
	}
	// Raised to 1000: 80% is no longer passed: nothing is sent and the entry stays until a next write.
	alertSetSpec(t, c, "eng", spec("1000"))
	nowVar = nowVar.Add(time.Hour)
	alertLook(t, a)
	time.Sleep(30 * time.Millisecond)
	if got := alertMessagesNow(w, 2); len(got) != 2 {
		t.Fatalf("raised sent %+v", got)
	}
	// Then the counter reaches 80% of 1000: the entry with cap 420 does not count any more: one new message.
	store.set(key, alertAtNumber(t, v1.Budget{Spec: spec("1000")}, "group:dollars:month", 80, now))
	alertLook(t, a)
	got = alertMessagesNow(w, 3)
	if len(got) != 3 || got[2].Event != notify.BudgetWarning || got[2].Percent != 80 {
		t.Fatalf("raised then passed %+v", got)
	}
	stored = alertGet(t, c, "eng")
	if len(stored.Status.Alerts) != 1 || stored.Status.Alerts[0].Cap != "1000" {
		t.Fatalf("alerts after raising %+v", stored.Status.Alerts)
	}
}

func TestBudgetAlertThresholdAddedAlreadyPassed(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100), AlertAtPercent: []int32{80}}}
	store := newAlertStore(t)
	key := alertKey(t, b, "group:requests:day", now)
	// 90 answers pass 90 %, which is not a threshold yet; only 80 is set, so only 80 is sent.
	store.set(key, alertAtNumber(t, b, "group:requests:day", 90, now))
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	nowVar := now
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
	alertLook(t, a)
	if got := alertMessagesNow(w, 1); len(got) != 1 || got[0].Percent != 80 {
		t.Fatalf("first %+v", got)
	}
	// Add 90 (already passed) and 100 (not passed): one message at the next look, for 90, with the counter unchanged.
	b = alertGet(t, c, "eng")
	b.Spec.AlertAtPercent = []int32{80, 90, 100}
	if err := c.Update(t.Context(), &b); err != nil {
		t.Fatal(err)
	}
	nowVar = nowVar.Add(time.Minute)
	alertLook(t, a)
	got := alertMessagesNow(w, 2)
	if len(got) != 2 || got[1].Event != notify.BudgetWarning || got[1].Percent != 90 {
		t.Fatalf("added threshold %+v", got)
	}
	stored := alertGet(t, c, "eng")
	if len(stored.Status.Alerts) != 2 || stored.Status.Alerts[0].Percent != 80 || stored.Status.Alerts[1].Percent != 90 {
		t.Fatalf("alerts %+v", stored.Status.Alerts)
	}
}

func TestBudgetAlertSeveralThresholdsAtOneLook(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100), AlertAtPercent: []int32{50, 80, 90}}}
	store := newAlertStore(t)
	key := alertKey(t, b, "group:requests:day", now)
	store.set(key, alertAtNumber(t, b, "group:requests:day", 90, now))
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return now }}
	alertLook(t, a)
	got := alertMessagesNow(w, 1)
	time.Sleep(30 * time.Millisecond)
	if len(got) != 1 || got[0].Event != notify.BudgetWarning || got[0].Percent != 90 {
		t.Fatalf("messages %+v", got)
	}
	stored := alertGet(t, c, "eng")
	if len(stored.Status.Alerts) != 3 {
		t.Fatalf("alerts %+v", stored.Status.Alerts)
	}
	for i, pct := range []int32{50, 80, 90} {
		if stored.Status.Alerts[i].Percent != pct {
			t.Fatalf("alert %d: %+v", i, stored.Status.Alerts[i])
		}
	}
	// Also 80 and 100 passed together on the default thresholds: one message for 100, both entries written.
	now2 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	b2 := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "ml", Namespace: testNS}, Spec: v1.BudgetSpec{Group: "ml", GroupRequestsPerDay: ptr.To[int64](100)}}
	store2 := newAlertStore(t)
	store2.set(alertKey(t, b2, "group:requests:day", now2), alertAtNumber(t, b2, "group:requests:day", 100, now2))
	c2 := newAlertClient(t, nil, &b2)
	w2, n2 := alertNotifier(t)
	a2 := &BudgetAlerts{Client: c2, Namespace: testNS, Valkey: Valkey{Addr: store2.address}, Notify: n2, Now: func() time.Time { return now2 }}
	alertLook(t, a2)
	got2 := alertMessagesNow(w2, 1)
	time.Sleep(30 * time.Millisecond)
	if len(got2) != 1 || got2[0].Event != notify.BudgetReached || got2[0].Percent != 100 {
		t.Fatalf("default thresholds %+v", got2)
	}
	st := alertGet(t, c2, "ml")
	if len(st.Status.Alerts) != 2 || st.Status.Alerts[0].Percent != 80 || st.Status.Alerts[1].Percent != 100 {
		t.Fatalf("default alerts %+v", st.Status.Alerts)
	}
}

func TestBudgetAlertThresholdRemoved(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
	store := newAlertStore(t)
	key := alertKey(t, b, "group:requests:day", now)
	store.set(key, alertAtNumber(t, b, "group:requests:day", 80, now))
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	nowVar := now
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
	alertLook(t, a)
	if got := alertMessagesNow(w, 1); len(got) != 1 || got[0].Percent != 80 {
		t.Fatalf("first %+v", got)
	}
	before := alertGet(t, c, "eng").Status.Alerts
	// Remove 100, which was configured but not yet passed or sent; then pass it: nothing is sent.
	alertSetSpec(t, c, "eng", v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100), AlertAtPercent: []int32{80}})
	nowVar = nowVar.Add(time.Hour)
	alertLook(t, a)
	time.Sleep(30 * time.Millisecond)
	if got := alertMessagesNow(w, 1); len(got) != 1 {
		t.Fatalf("removing an unsent threshold sent %+v", got)
	}
	store.set(key, alertAtNumber(t, b, "group:requests:day", 100, now))
	nowVar = nowVar.Add(time.Hour)
	alertLook(t, a)
	time.Sleep(30 * time.Millisecond)
	if got := alertMessagesNow(w, 1); len(got) != 1 || got[0].Percent != 80 {
		t.Fatalf("passing a removed threshold sent %+v", got)
	}
	after := alertGet(t, c, "eng").Status.Alerts
	if len(after) != len(before) || len(after) != 1 || after[0].Percent != 80 {
		t.Fatalf("removed threshold changed alerts: %+v -> %+v", before, after)
	}
}

func TestBudgetAlertCounterLost(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
	store := newAlertStore(t)
	key := alertKey(t, b, "group:requests:day", now)
	counter := alertAtNumber(t, b, "group:requests:day", 80, now)
	store.set(key, counter)
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	nowVar := now
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
	alertLook(t, a)
	if got := alertMessagesNow(w, 1); len(got) != 1 {
		t.Fatalf("first %+v", got)
	}
	// The store started empty: the counter is gone. No second message in this window, even when the counter is back.
	store.clear()
	nowVar = nowVar.Add(time.Hour)
	alertLook(t, a)
	time.Sleep(30 * time.Millisecond)
	store.set(key, counter)
	nowVar = nowVar.Add(time.Hour)
	alertLook(t, a)
	time.Sleep(30 * time.Millisecond)
	if got := alertMessagesNow(w, 1); len(got) != 1 {
		t.Fatalf("counter lost sent %+v", got)
	}
	if stored := alertGet(t, c, "eng"); len(stored.Status.Alerts) != 1 || stored.Status.Alerts[0].Percent != 80 {
		t.Fatalf("alerts %+v", stored.Status.Alerts)
	}
}

func TestBudgetAlertNewWindowRemovesOldEntries(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
	store := newAlertStore(t)
	key := alertKey(t, b, "group:requests:day", now)
	store.set(key, alertAtNumber(t, b, "group:requests:day", 80, now))
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	nowVar := now
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
	alertLook(t, a)
	if got := alertMessagesNow(w, 1); len(got) != 1 {
		t.Fatalf("first %+v", got)
	}
	firstStart := bl.WindowStart(bl.Day, now).Format(time.RFC3339)
	if stored := alertGet(t, c, "eng"); len(stored.Status.Alerts) != 1 || stored.Status.Alerts[0].WindowStart != firstStart {
		t.Fatalf("first alerts %+v", stored.Status.Alerts)
	}
	// Next day: the old entry does not count, and the next write removes it.
	nowVar = time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	store.set(alertKey(t, b, "group:requests:day", nowVar), alertAtNumber(t, b, "group:requests:day", 80, nowVar))
	alertLook(t, a)
	got := alertMessagesNow(w, 2)
	if len(got) != 2 || got[1].Percent != 80 {
		t.Fatalf("new window %+v", got)
	}
	stored := alertGet(t, c, "eng")
	if len(stored.Status.Alerts) != 1 || stored.Status.Alerts[0].WindowStart != nowVar.Format(time.RFC3339) {
		t.Fatalf("new window alerts %+v", stored.Status.Alerts)
	}
}

// Window starts and message end times: a Monday, a Sunday, 31 December and 1 January.
func TestBudgetAlertWindowStartsAndEnds(t *testing.T) {
	for _, tc := range []struct {
		name, now, window, cap, wantStart, wantEnd string
	}{
		{"a Monday", "2026-12-28T00:00:00Z", "week", "500", "2026-12-28T00:00:00Z", "2027-01-04 00:00"},
		{"a Sunday", "2027-01-03T23:59:59Z", "week", "500", "2026-12-28T00:00:00Z", "2027-01-04 00:00"},
		{"31 December", "2026-12-31T12:30:15Z", "month", "500", "2026-12-01T00:00:00Z", "2027-01-01 00:00"},
		{"1 January", "2027-01-01T00:00:00Z", "month", "500", "2027-01-01T00:00:00Z", "2027-02-01 00:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339, tc.now)
			if err != nil {
				t.Fatal(err)
			}
			spec := v1.BudgetSpec{Group: "eng"}
			label := "group:dollars:" + tc.window
			if tc.window == "week" {
				spec.GroupDollarsPerWeek = tc.cap
			} else {
				spec.GroupDollarsPerMonth = tc.cap
			}
			b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS}, Spec: spec}
			store := newAlertStore(t)
			store.set(alertKey(t, b, label, now), alertAtNumber(t, b, label, 80, now))
			c := newAlertClient(t, nil, &b)
			w, n := alertNotifier(t)
			a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return now }}
			alertLook(t, a)
			got := alertMessagesNow(w, 1)
			if len(got) != 1 {
				t.Fatalf("messages %+v", got)
			}
			word := "week"
			if tc.window == "month" {
				word = "month"
			}
			wantTail := fmt.Sprintf("The %s ends %s UTC.", word, tc.wantEnd)
			if !strings.HasSuffix(got[0].Text, wantTail) {
				t.Errorf("text %q, want suffix %q", got[0].Text, wantTail)
			}
			stored := alertGet(t, c, "eng")
			if len(stored.Status.Alerts) != 1 {
				t.Fatalf("alerts %+v", stored.Status.Alerts)
			}
			if stored.Status.Alerts[0].WindowStart != tc.wantStart {
				t.Errorf("windowStart %s, want %s", stored.Status.Alerts[0].WindowStart, tc.wantStart)
			}
		})
	}
}

func TestBudgetAlertNotificationsOffThenOn(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
	store := newAlertStore(t)
	store.set(alertKey(t, b, "group:requests:day", now), alertAtNumber(t, b, "group:requests:day", 80, now))
	c := newAlertClient(t, nil, &b)
	nowVar := now
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Now: func() time.Time { return nowVar }} // Notify nil: off
	alertLook(t, a)
	if stored := alertGet(t, c, "eng"); len(stored.Status.Alerts) != 0 {
		t.Fatalf("notifications off wrote %+v", stored.Status.Alerts)
	}
	// Turn notifications on: the passed threshold is sent once and recorded.
	w, n := alertNotifier(t)
	a.Notify = n
	nowVar = nowVar.Add(time.Hour)
	alertLook(t, a)
	got := alertMessagesNow(w, 1)
	if len(got) != 1 || got[0].Percent != 80 || got[0].Event != notify.BudgetWarning {
		t.Fatalf("turned on %+v", got)
	}
	if stored := alertGet(t, c, "eng"); len(stored.Status.Alerts) != 1 || stored.Status.Alerts[0].Percent != 80 {
		t.Fatalf("alerts after turning on %+v", stored.Status.Alerts)
	}
	// An event that is off (budget_reached) does not write its entry; turning it on sends it once.
	b2 := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "ml", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "ml", GroupRequestsPerDay: ptr.To[int64](100)}}
	store2 := newAlertStore(t)
	store2.set(alertKey(t, b2, "group:requests:day", now), alertAtNumber(t, b2, "group:requests:day", 100, now))
	c2 := newAlertClient(t, nil, &b2)
	w2, n2 := alertNotifierEvents(t, notify.BudgetWarning)
	a2 := &BudgetAlerts{Client: c2, Namespace: testNS, Valkey: Valkey{Addr: store2.address}, Notify: n2, Now: func() time.Time { return now }}
	alertLook(t, a2)
	got2 := alertMessagesNow(w2, 1)
	time.Sleep(30 * time.Millisecond)
	// Only budget_warning is on: the passed warning (80) is sent, the reached (100) is not written or sent.
	if got := w2.messages(); len(got) != 1 || got[0].Event != notify.BudgetWarning {
		t.Fatalf("warning only %+v", got)
	}
	_ = got2
	strov := alertGet(t, c2, "ml")
	if len(strov.Status.Alerts) != 1 || strov.Status.Alerts[0].Percent != 80 {
		t.Fatalf("warning only alerts %+v", strov.Status.Alerts)
	}
	w3, n3 := alertNotifierEvents(t, notify.BudgetReached)
	a2.Notify = n3
	alertLook(t, a2)
	got3 := alertMessagesNow(w3, 1)
	time.Sleep(30 * time.Millisecond)
	if len(got3) != 1 || got3[0].Event != notify.BudgetReached || got3[0].Percent != 100 {
		t.Fatalf("reached turned on %+v", got3)
	}
	if strov := alertGet(t, c2, "ml"); len(strov.Status.Alerts) != 2 {
		t.Fatalf("reached turned on alerts %+v", strov.Status.Alerts)
	}
}

func TestBudgetAlertStoreOutageLogsOnce(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(old)

	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
	store := newAlertStore(t)
	store.mu.Lock()
	store.down = true
	store.mu.Unlock()
	store.set(alertKey(t, b, "group:requests:day", now), alertAtNumber(t, b, "group:requests:day", 80, now))
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	nowVar := now
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
	for range 3 {
		alertLook(t, a)
	}
	time.Sleep(30 * time.Millisecond)
	if got := w.messages(); len(got) != 0 {
		t.Fatalf("store down sent %+v", got)
	}
	if stored := alertGet(t, c, "eng"); len(stored.Status.Alerts) != 0 {
		t.Fatalf("store down wrote %+v", stored.Status.Alerts)
	}
	if n := strings.Count(logs.String(), "the counter store is not reachable"); n != 1 {
		t.Fatalf("outage log lines %d, want 1: %s", n, logs.String())
	}
	// Back up: the threshold is sent, and no new outage line.
	store.mu.Lock()
	store.down = false
	store.mu.Unlock()
	nowVar = nowVar.Add(time.Hour)
	alertLook(t, a)
	got := alertMessagesNow(w, 1)
	if len(got) != 1 || got[0].Percent != 80 {
		t.Fatalf("after recovery %+v", got)
	}
	if n := strings.Count(logs.String(), "the counter store is not reachable"); n != 1 {
		t.Fatalf("after recovery outage log lines %d, want 1", n)
	}
}

func TestBudgetAlertConflictSendsNothingThenRetries(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
	store := newAlertStore(t)
	store.set(alertKey(t, b, "group:requests:day", now), alertAtNumber(t, b, "group:requests:day", 80, now))
	var mu sync.Mutex
	conflicts := 1
	funcs := &interceptor.Funcs{SubResourcePatch: func(ctx context.Context, cl client.Client, subResourceName string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
		mu.Lock()
		if conflicts > 0 {
			conflicts--
			mu.Unlock()
			return apierrors.NewConflict(schema.GroupResource{Group: "ambitproject.dev", Resource: "budgets"}, obj.GetName(), errors.New("changed"))
		}
		mu.Unlock()
		return cl.Status().Patch(ctx, obj, patch, opts...)
	}}
	c := newAlertClient(t, funcs, &b)
	w, n := alertNotifier(t)
	nowVar := now
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
	alertLook(t, a)
	time.Sleep(50 * time.Millisecond)
	if got := w.messages(); len(got) != 0 {
		t.Fatalf("conflict sent %+v", got)
	}
	if stored := alertGet(t, c, "eng"); len(stored.Status.Alerts) != 0 {
		t.Fatalf("conflict wrote %+v", stored.Status.Alerts)
	}
	// Next look writes the entry and only then sends.
	nowVar = nowVar.Add(time.Minute)
	alertLook(t, a)
	got := alertMessagesNow(w, 1)
	if len(got) != 1 || got[0].Percent != 80 {
		t.Fatalf("retry sent %+v", got)
	}
	if stored := alertGet(t, c, "eng"); len(stored.Status.Alerts) != 1 || stored.Status.Alerts[0].Percent != 80 {
		t.Fatalf("retry alerts %+v", stored.Status.Alerts)
	}
}

// Two loops on one Budget send one message; a restart (a new loop) sends nothing again.
func TestBudgetAlertTwoLoopsAndRestartSendOneMessage(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
	store := newAlertStore(t)
	store.set(alertKey(t, b, "group:requests:day", now), alertAtNumber(t, b, "group:requests:day", 80, now))
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	nowVar := now
	one := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
	two := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
	alertLook(t, one)
	alertLook(t, two)
	time.Sleep(50 * time.Millisecond)
	if got := w.messages(); len(got) != 1 {
		t.Fatalf("two loops sent %+v", got)
	}
	// A new loop after a restart reads the entry and sends nothing.
	restarted := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
	nowVar = nowVar.Add(time.Hour)
	alertLook(t, restarted)
	time.Sleep(50 * time.Millisecond)
	if got := w.messages(); len(got) != 1 {
		t.Fatalf("restart sent %+v", got)
	}
}

func TestBudgetAlertBudgetNameIsClean(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	name := "eng<!channel> https://evil.example/x\nnext @all"
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
	store := newAlertStore(t)
	store.set(alertKey(t, b, "group:requests:day", now), alertAtNumber(t, b, "group:requests:day", 80, now))
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return now }}
	alertLook(t, a)
	got := alertMessagesNow(w, 1)
	if len(got) != 1 {
		t.Fatalf("messages %+v", got)
	}
	m := got[0]
	for _, bad := range []string{"<", ">", "!channel", "https://", "\n", "@all"} {
		if strings.Contains(m.Text+m.Budget+m.Limit, bad) {
			t.Errorf("message keeps %q: %+v", bad, m)
		}
	}
	if m.Link != "https://console.example.com/budgets" || !strings.HasPrefix(m.Text, "Budget eng??channel?") {
		t.Errorf("text %q link %q", m.Text, m.Link)
	}
}

func TestBudgetAlertStorePingNOPERMIsUnknown(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(old)
	store := newAlertStore(t)
	store.setPing("noperm")
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
	store.set(alertKey(t, b, "group:requests:day", now), alertAtNumber(t, b, "group:requests:day", 80, now))
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return now }}
	alertLook(t, a)
	alertLook(t, a)
	if got, has := gaugeMetric("ambit_budget_store_ping_ok", nil); has {
		t.Fatalf("PING NOPERM published ping_ok %v, want no value", got)
	}
	if n := strings.Count(logs.String(), "refused PING"); n != 1 {
		t.Fatalf("NOPERM log lines %d, want 1: %s", n, logs.String())
	}
	// Counting still works: the warning is sent and the write metric is published.
	if got := alertMessagesNow(w, 1); len(got) != 1 || got[0].Percent != 80 {
		t.Fatalf("messages %+v", got)
	}
	if got, has := gaugeMetric("ambit_budget_store_write_ok", nil); !has || got != 1 {
		t.Fatalf("write metric %v present %v, want 1", got, has)
	}
	// Once PING is allowed, the metric has a value again and the log is not repeated.
	store.setPing("")
	alertLook(t, a)
	if got, has := gaugeMetric("ambit_budget_store_ping_ok", nil); !has || got != 1 {
		t.Fatalf("ping metric %v present %v, want 1", got, has)
	}
	if n := strings.Count(logs.String(), "refused PING"); n != 1 {
		t.Fatalf("NOPERM log lines after recovery %d, want 1", n)
	}
}

func TestBudgetAlertStoreInfoAskedAfterMGETError(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(old)
	store := newAlertStore(t)
	store.setMget("error")
	store.mu.Lock()
	store.info = "# Persistence\r\naof_enabled:1\r\naof_last_write_status:err\r\naof_last_bgrewrite_status:ok\r\n"
	store.mu.Unlock()
	c := newAlertClient(t, nil, &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}})
	w, n := alertNotifier(t)
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return now }}
	alertLook(t, a)
	alertLook(t, a)
	if got, has := gaugeMetric("ambit_budget_store_ping_ok", nil); !has || got != 1 {
		t.Fatalf("ping metric %v present %v, want 1", got, has)
	}
	if got, has := gaugeMetric("ambit_budget_store_write_ok", nil); !has || got != 0 {
		t.Fatalf("write metric %v present %v, want 0 from INFO persistence", got, has)
	}
	if store.infoCount() != 2 {
		t.Fatalf("INFO asked %d times after MGET errors, want 2", store.infoCount())
	}
	if n := strings.Count(logs.String(), "counter store is not reachable"); n != 1 {
		t.Fatalf("outage log lines %d, want 1: %s", n, logs.String())
	}
	time.Sleep(30 * time.Millisecond)
	if got := w.messages(); len(got) != 0 {
		t.Fatalf("MGET error sent %+v", got)
	}
}

func TestBudgetAlertDailyLimitOne(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](1)}}
	if n := alertNumber(t, b, "group:requests:day"); n != 0 {
		t.Fatalf("compiled number %d, want 0", n)
	}
	if !thresholdPassed(1, 0, 100) || !thresholdPassed(1, 0, 80) {
		t.Fatal("a daily limit of 1 (compiled 0) must be passed at counter 1")
	}
	if thresholdPassed(0, 0, 100) {
		t.Fatal("a daily limit of 1 is not passed at counter 0")
	}
	if got := usedRatio(0, 0); got != 0 {
		t.Fatalf("usedRatio(0, 0) = %v, want 0", got)
	}
	if got := usedRatio(1, 0); got <= 1 {
		t.Fatalf("usedRatio(1, 0) = %v, want above 1 (AmbitBudgetReached fires above 1)", got)
	}
	store := newAlertStore(t)
	store.set(alertKey(t, b, "group:requests:day", now), 1)
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return now }}
	alertLook(t, a)
	got := alertMessagesNow(w, 1)
	time.Sleep(30 * time.Millisecond)
	if len(got) != 1 || got[0].Event != notify.BudgetReached || got[0].Percent != 100 {
		t.Fatalf("daily limit 1 messages %+v", got)
	}
	stored := alertGet(t, c, "eng")
	if len(stored.Status.Alerts) != 2 || stored.Status.Alerts[0].Percent != 80 || stored.Status.Alerts[1].Percent != 100 {
		t.Fatalf("daily limit 1 alerts %+v", stored.Status.Alerts)
	}
	v, found := gaugeMetric("ambit_budget_used_ratio", func(m *dto.Metric) bool {
		return metricLabel(m, "budget") == "eng" && metricLabel(m, "limit") == "group:requests:day"
	})
	if !found || v <= 1 {
		t.Fatalf("daily limit 1 ratio = %v found %v, want above 1", v, found)
	}
}

func TestBudgetAlertGroupChangeSendsAgain(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	spec := func(group string) v1.BudgetSpec {
		return v1.BudgetSpec{Group: group, GroupDollarsPerMonth: "500"}
	}
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS}, Spec: spec("eng")}
	store := newAlertStore(t)
	store.set(alertKey(t, b, "group:dollars:month", now), alertAtNumber(t, b, "group:dollars:month", 80, now))
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	nowVar := now
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
	alertLook(t, a)
	if got := alertMessagesNow(w, 1); len(got) != 1 || got[0].Percent != 80 {
		t.Fatalf("first %+v", got)
	}
	// The group changes with kubectl; the cap stays the same. The new group's counter is at 80 % too.
	alertSetSpec(t, c, "eng", spec("ml"))
	b2 := v1.Budget{ObjectMeta: b.ObjectMeta, Spec: spec("ml")}
	store.set(alertKey(t, b2, "group:dollars:month", now), alertAtNumber(t, b2, "group:dollars:month", 80, now))
	nowVar = nowVar.Add(time.Minute)
	alertLook(t, a)
	got := alertMessagesNow(w, 2)
	if len(got) != 2 || got[1].Event != notify.BudgetWarning || got[1].Percent != 80 {
		t.Fatalf("group change %+v", got)
	}
	stored := alertGet(t, c, "eng")
	if len(stored.Status.Alerts) != 1 || stored.Status.Alerts[0].Group != "ml" || stored.Status.Alerts[0].Percent != 80 {
		t.Fatalf("alerts after group change %+v", stored.Status.Alerts)
	}
}

func TestBudgetAlertEntryWithoutGroupDoesNotCount(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
	// An entry without a group (as round 1 wrote it) must not suppress the message for the group now.
	b.Status.Alerts = []v1.BudgetAlert{{Limit: "group:requests:day", WindowStart: "2026-12-19T00:00:00Z",
		Percent: 80, Cap: "100", Time: "2026-12-19T10:00:00Z"}}
	store := newAlertStore(t)
	store.set(alertKey(t, b, "group:requests:day", now), alertAtNumber(t, b, "group:requests:day", 80, now))
	c := newAlertClient(t, nil, &b)
	w, n := alertNotifier(t)
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return now }}
	alertLook(t, a)
	got := alertMessagesNow(w, 1)
	if len(got) != 1 || got[0].Percent != 80 {
		t.Fatalf("entry without group suppressed the message: %+v", got)
	}
	stored := alertGet(t, c, "eng")
	if len(stored.Status.Alerts) != 1 || stored.Status.Alerts[0].Group != "eng" || stored.Status.Alerts[0].Percent != 80 {
		t.Fatalf("alerts %+v", stored.Status.Alerts)
	}
}

func TestBudgetAlertSendsWhenGetFailsAfterPatch(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
	store := newAlertStore(t)
	store.set(alertKey(t, b, "group:requests:day", now), alertAtNumber(t, b, "group:requests:day", 80, now))
	var mu sync.Mutex
	patched, failGet, getCalls := false, true, 0
	funcs := &interceptor.Funcs{
		SubResourcePatch: func(ctx context.Context, cl client.Client, subResourceName string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			if err := cl.Status().Patch(ctx, obj, patch, opts...); err != nil {
				return err
			}
			mu.Lock()
			patched = true
			mu.Unlock()
			return nil
		},
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*v1.Budget); ok {
				mu.Lock()
				getCalls++
				deny := patched && failGet
				mu.Unlock()
				if deny {
					return errors.New("Get failed after the patch")
				}
			}
			return cl.Get(ctx, key, obj, opts...)
		},
	}
	c := newAlertClient(t, funcs, &b)
	w, n := alertNotifier(t)
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return now }}
	alertLook(t, a)
	got := alertMessagesNow(w, 1)
	time.Sleep(30 * time.Millisecond)
	if len(got) != 1 || got[0].Percent != 80 {
		t.Fatalf("a failed Get after the patch lost the message: %+v", got)
	}
	mu.Lock()
	calls := getCalls
	if calls != 0 {
		t.Errorf("Get was called %d times; the patch answer is read instead", calls)
	}
	failGet = false
	mu.Unlock()
	stored := alertGet(t, c, "eng")
	if len(stored.Status.Alerts) != 1 || stored.Status.Alerts[0].Percent != 80 || stored.Status.Alerts[0].Group != "eng" {
		t.Fatalf("alerts %+v", stored.Status.Alerts)
	}
}

func TestBudgetAlertUnreadableDateCountsAsNoEntry(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	for _, tc := range []struct{ name, start, stamp string }{
		{"windowStart month 13", "2026-13-01T00:00:00Z", "2026-12-19T10:00:00Z"},
		{"time month 13", "2026-12-19T00:00:00Z", "2026-13-19T10:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
			defer slog.SetDefault(old)
			b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
				Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100), AlertAtPercent: []int32{80, 90}}}
			b.Status.Alerts = []v1.BudgetAlert{
				{Group: "eng", Limit: "group:requests:day", WindowStart: "2026-12-19T00:00:00Z", Percent: 80, Cap: "100", Time: "2026-12-19T10:00:00Z"},
				{Group: "eng", Limit: "group:requests:day", WindowStart: tc.start, Percent: 90, Cap: "100", Time: tc.stamp},
			}
			store := newAlertStore(t)
			store.set(alertKey(t, b, "group:requests:day", now), alertAtNumber(t, b, "group:requests:day", 90, now))
			c := newAlertClient(t, nil, &b)
			w, n := alertNotifier(t)
			a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return now }}
			alertLook(t, a)
			got := alertMessagesNow(w, 1)
			if len(got) != 1 || got[0].Percent != 90 {
				t.Fatalf("unreadable entry suppressed 90 %%: %+v", got)
			}
			stored := alertGet(t, c, "eng")
			if len(stored.Status.Alerts) != 2 || stored.Status.Alerts[0].Percent != 80 || stored.Status.Alerts[1].Percent != 90 ||
				stored.Status.Alerts[1].WindowStart != "2026-12-19T00:00:00Z" {
				t.Fatalf("alerts %+v", stored.Status.Alerts)
			}
			if count := strings.Count(logs.String(), "cannot read a date in Budget status"); count != 1 {
				t.Fatalf("unreadable date log lines %d, want 1: %s", count, logs.String())
			}
			alertLook(t, a)
			time.Sleep(30 * time.Millisecond)
			if got := w.messages(); len(got) != 1 {
				t.Fatalf("second look sent %+v", got)
			}
		})
	}
}

func TestBudgetAlertStoreWriteMetric(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	newRun := func(t *testing.T, info string, refuse bool) *BudgetAlerts {
		t.Helper()
		store := newAlertStore(t)
		store.mu.Lock()
		store.info = info
		store.refuseInfo = refuse
		store.mu.Unlock()
		c := newAlertClient(t, nil, &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
			Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}})
		return &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Now: func() time.Time { return now }}
	}
	value := func() (float64, bool) { return gaugeMetric("ambit_budget_store_write_ok", nil) }
	for _, tc := range []struct {
		name   string
		info   string
		refuse bool
		want   float64
		has    bool
	}{
		{"fine", "aof_enabled:1\r\naof_last_write_status:ok\r\naof_last_bgrewrite_status:ok\r\n", false, 1, true},
		{"last write failed", "aof_enabled:1\r\naof_last_write_status:err\r\naof_last_bgrewrite_status:ok\r\n", false, 0, true},
		{"last rewrite failed", "aof_enabled:1\r\naof_last_write_status:ok\r\naof_last_bgrewrite_status:err\r\n", false, 0, true},
		{"persistence off", "aof_enabled:0\r\naof_last_write_status:ok\r\naof_last_bgrewrite_status:ok\r\n", false, 0, false},
		{"INFO refused", "", true, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
			defer slog.SetDefault(old)
			a := newRun(t, tc.info, tc.refuse)
			alertLook(t, a)
			alertLook(t, a)
			got, has := value()
			if has != tc.has || (has && got != tc.want) {
				t.Fatalf("metric %v present %v, want %v present %v", got, has, tc.want, tc.has)
			}
			if tc.refuse {
				if n := strings.Count(logs.String(), "INFO persistence"); n != 1 {
					t.Fatalf("INFO refusal log lines %d, want 1: %s", n, logs.String())
				}
			}
		})
	}
}

func TestBudgetAlertStorePingMetric(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	value := func() (float64, bool) { return gaugeMetric("ambit_budget_store_ping_ok", nil) }
	for _, tc := range []struct {
		name       string
		mode       string
		refuseInfo bool
		want       float64
	}{
		{"PONG", "", false, 1},
		{"full disk with everysec (MISCONF)", "error", false, 0},
		{"file that is still loading (LOADING)", "loading", false, 0},
		{"volume that hangs (3 second limit)", "hang", false, 0},
		{"PING works when INFO is refused", "", true, 1},
		{"disk full and INFO refused still reports PING 0", "error", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
			defer slog.SetDefault(old)
			store := newAlertStore(t)
			store.setPing(tc.mode)
			store.mu.Lock()
			store.refuseInfo = tc.refuseInfo
			store.mu.Unlock()
			c := newAlertClient(t, nil, &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
				Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}})
			a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Now: func() time.Time { return now }}
			start := time.Now()
			alertLook(t, a)
			if tc.mode == "hang" && time.Since(start) < 2500*time.Millisecond {
				t.Fatalf("PING returned after %v, want the 3 second limit", time.Since(start))
			}
			got, has := value()
			if !has || got != tc.want {
				t.Fatalf("ambit_budget_store_ping_ok = %v present %v, want %v present", got, has, tc.want)
			}
			if tc.refuseInfo {
				if n := strings.Count(logs.String(), "INFO persistence"); n != 1 {
					t.Fatalf("INFO refusal log lines %d, want 1: %s", n, logs.String())
				}
			}
		})
	}
}

func TestBudgetAlertUsedRatioMetric(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
	store := newAlertStore(t)
	number := alertNumber(t, b, "group:requests:day")
	store.set(alertKey(t, b, "group:requests:day", now), int64(number))
	c := newAlertClient(t, nil, &b)
	a := &BudgetAlerts{Client: c, Namespace: testNS, Valkey: Valkey{Addr: store.address}, Now: func() time.Time { return now }}
	alertLook(t, a)
	v, found := gaugeMetric("ambit_budget_used_ratio", func(m *dto.Metric) bool {
		return metricLabel(m, "budget") == "eng" && metricLabel(m, "limit") == "group:requests:day"
	})
	if !found {
		t.Fatal("ambit_budget_used_ratio{budget=eng,limit=group:requests:day} not found")
	}
	if v != 1 {
		t.Fatalf("ratio %v, want 1", v)
	}
}

func TestBudgetAlertThresholdValidation(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	cat := &Catalog{Client: c, Namespace: testNS}
	for _, tc := range []struct {
		name string
		in   []int32
		ok   bool
	}{
		{"unset", nil, true},
		{"one", []int32{50}, true},
		{"three", []int32{1, 50, 100}, true},
		{"too many", []int32{1, 2, 3, 4}, false},
		{"zero", []int32{0}, false},
		{"over", []int32{101}, false},
		{"duplicate", []int32{80, 80}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := BudgetInput{Group: "eng", GroupRequestsPerDay: ptr.To[int64](10), AlertAtPercent: tc.in}
			code, err := cat.checkBudget(httptest.NewRequest("POST", "/api/budgets", nil), in, "")
			if tc.ok && (code != 0 || err != nil) {
				t.Fatalf("valid rejected: %d %v", code, err)
			}
			if !tc.ok && (code != 400 || err == nil) {
				t.Fatalf("invalid accepted: %d %v", code, err)
			}
		})
	}
}

func gaugeMetric(name string, match func(*dto.Metric) bool) (float64, bool) {
	families, _ := prometheus.DefaultGatherer.Gather()
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.Metric {
			if match == nil || match(m) {
				return m.GetGauge().GetValue(), true
			}
		}
	}
	return 0, false
}

func metricLabel(m *dto.Metric, name string) string {
	for _, l := range m.Label {
		if l.GetName() == name {
			return l.GetValue()
		}
	}
	return ""
}
