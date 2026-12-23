package console

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http/httptest"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// fakeStore is Valkey as far as the console uses it, over real RESP on a TCP port: AUTH, GET, MGET, SCAN (one page),
// SET NX, DEL, CONFIG GET appendonly and BGREWRITEAOF. It records the commands and counts the connections.
type fakeStore struct {
	mu          sync.Mutex
	data        map[string]string
	appendonly  string // "yes" or "no"
	rewriteFail bool   // BGREWRITEAOF answers with an error
	cmds        [][]string
	conns       int
	ttl         map[string]time.Duration // of the keys written with EX
}

// named returns the recorded commands of one name, each joined with spaces.
func (f *fakeStore) named(name string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.cmds {
		if c[0] == name {
			out = append(out, strings.Join(c, " "))
		}
	}
	return out
}

func (f *fakeStore) connections() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conns
}

func (f *fakeStore) value(key string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.data[key]
	return v, ok
}

// pass lets time pass in the store: a key written with EX ends.
func (f *fakeStore) pass(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, left := range f.ttl {
		if left > d {
			f.ttl[k] = left - d
			continue
		}
		delete(f.ttl, k)
		delete(f.data, k)
	}
}

func newFakeStore(t *testing.T, data map[string]string) (*fakeStore, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if data == nil {
		data = map[string]string{}
	}
	f := &fakeStore{data: data, appendonly: "yes"}
	f.serve(t, ln, "")
	return f, ln.Addr().String()
}

func fakeValkey(t *testing.T, data map[string]string) string {
	t.Helper()
	_, addr := newFakeStore(t, data)
	return addr
}

// serveValkey is a fakeStore on a listener of the caller (e.g. with TLS), with a password.
func serveValkey(t *testing.T, ln net.Listener, data map[string]string, password string) {
	(&fakeStore{data: data}).serve(t, ln, password)
}

// serve answers several commands per connection. With a password, every other command before a correct AUTH gets
// NOAUTH, as Valkey does.
func (f *fakeStore) serve(t *testing.T, ln net.Listener, password string) {
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.conns++
			f.mu.Unlock()
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				authed := password == ""
				for {
					v, err := respRead(r)
					if err != nil {
						return
					}
					var args []string
					for _, a := range v.([]any) {
						args = append(args, a.(string))
					}
					switch {
					case args[0] == "AUTH":
						if args[len(args)-1] == password {
							authed = true
							c.Write([]byte("+OK\r\n"))
						} else {
							c.Write([]byte("-WRONGPASS invalid username-password pair\r\n"))
						}
					case !authed:
						c.Write([]byte("-NOAUTH Authentication required.\r\n"))
					default:
						c.Write([]byte(f.answer(args)))
					}
				}
			}()
		}
	}()
}

func bulk(s string) string { return "$" + strconv.Itoa(len(s)) + "\r\n" + s + "\r\n" }

func array(items ...string) string {
	return "*" + strconv.Itoa(len(items)) + "\r\n" + strings.Join(items, "")
}

func (f *fakeStore) answer(args []string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append(f.cmds, args)
	get := func(k string) string {
		if v, ok := f.data[k]; ok {
			return bulk(v)
		}
		return "$-1\r\n"
	}
	switch args[0] {
	case "GET":
		return get(args[1])
	case "MGET":
		var out []string
		for _, k := range args[1:] {
			out = append(out, get(k))
		}
		return array(out...)
	case "SCAN": // two pages, so that a reader has to follow the cursor
		var keys []string
		for k := range f.data {
			if ok, _ := path.Match(args[3], k); ok {
				keys = append(keys, bulk(k))
			}
		}
		slices.Sort(keys)
		if half := len(keys) / 2; args[1] == "0" {
			return array(bulk("1"), array(keys[:half]...))
		} else {
			return array(bulk("0"), array(keys[half:]...))
		}
	case "SET": // SET key value [NX] [EX seconds]
		if _, ok := f.data[args[1]]; ok && slices.Contains(args[3:], "NX") {
			return "$-1\r\n"
		}
		f.data[args[1]] = args[2]
		delete(f.ttl, args[1])
		if i := slices.Index(args, "EX"); i > 2 {
			seconds, err := strconv.Atoi(args[i+1])
			if err != nil {
				return "-ERR value is not an integer\r\n"
			}
			if f.ttl == nil {
				f.ttl = map[string]time.Duration{}
			}
			f.ttl[args[1]] = time.Duration(seconds) * time.Second
		}
		return "+OK\r\n"
	case "DEL":
		delete(f.data, args[1])
		delete(f.ttl, args[1])
		return ":1\r\n"
	case "CONFIG":
		return array(bulk("appendonly"), bulk(f.appendonly))
	case "BGREWRITEAOF":
		if f.rewriteFail {
			return "-ERR not now\r\n"
		}
		return "+Background append only file rewriting started\r\n"
	}
	return "-ERR unknown command\r\n"
}

func TestBudgetViewReadsTodaysCounters(t *testing.T) {
	now := time.Date(2026, 9, 30, 13, 0, 0, 0, time.UTC)
	day := strconv.FormatInt(time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC).Unix(), 10)
	yesterday := strconv.FormatInt(time.Date(2026, 9, 29, 0, 0, 0, 0, time.UTC).Unix(), 10)
	addr := fakeValkey(t, map[string]string{
		"ambit-llm_group_eng_" + day:                                 "7",
		"ambit-llm_group_eng_user_user01@example.com_" + day:         "5",
		"ambit-llm_group_eng_user_user02_smith@example.com_" + day:   "2",
		"ambit-llm_group_eng_user_user01@example.com_" + yesterday:   "40",
		"ambit-llm_group_ml-research_user_user09@example.com_" + day: "3",
	})
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100), UserRequestsPerDay: ptr.To[int64](10)}}).Build()
	b := &Budgets{Client: c, Namespace: testNS, Valkey: Valkey{Addr: addr}, Now: func() time.Time { return now }}
	got, err := b.views(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].GroupUsed != 7 || len(got[0].Users) != 2 || got[0].Users[0].Email != "user01@example.com" || got[0].Users[0].Used != 5 ||
		got[0].Users[1].Email != "user02_smith@example.com" || !got[0].ResetsAt.Equal(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v", got)
	}
	// Valkey down: the view still answers, marked incomplete.
	b.Valkey = Valkey{Addr: "127.0.0.1:1"}
	got, err = b.views(t.Context())
	if err != nil || !got[0].CountsMissing {
		t.Fatalf("valkey down: %+v %v", got, err)
	}
}

// An external Valkey (e.g. ElastiCache) needs TLS and a password; a wrong password leaves the counts
// marked missing instead of failing the page.
func TestBudgetViewOverTLSWithPassword(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.StartTLS() // only for its self-signed certificate
	defer srv.Close()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: srv.TLS.Certificates})
	if err != nil {
		t.Fatal(err)
	}
	day := strconv.FormatInt(time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC).Unix(), 10)
	serveValkey(t, ln, map[string]string{"ambit-llm_group_eng_user_user01@example.com_" + day: "4"}, "s3cret")
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](10)}}).Build()
	now := func() time.Time { return time.Date(2026, 9, 30, 13, 0, 0, 0, time.UTC) }
	b := &Budgets{Client: c, Namespace: testNS, Now: now, Valkey: Valkey{Addr: ln.Addr().String(), Password: "s3cret", TLS: &tls.Config{RootCAs: roots, ServerName: "example.com"}}}
	got, err := b.views(t.Context())
	if err != nil || got[0].CountsMissing || len(got[0].Users) != 1 || got[0].Users[0].Used != 4 {
		t.Fatalf("%+v %v", got, err)
	}
	b.Valkey.Password = "wrong"
	if got, err := b.views(t.Context()); err != nil || !got[0].CountsMissing {
		t.Fatalf("wrong password: %+v %v", got, err)
	}
	b.Valkey.Password, b.Valkey.TLS = "s3cret", &tls.Config{ServerName: "example.com"} // system roots: the test CA is not trusted
	if got, err := b.views(t.Context()); err != nil || !got[0].CountsMissing {
		t.Fatalf("untrusted certificate: %+v %v", got, err)
	}
}

func TestBudgetViewShowsSpend(t *testing.T) {
	now := time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)
	day := strconv.FormatInt(time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC).Unix(), 10)
	addr := fakeValkey(t, map[string]string{
		"ambit-llm_spend_group_ml-research_" + day:                               "3120000",
		"ambit-llm_spend_group_ml-research_spend_user_user09@example.com_" + day: "300000",
		"ambit-llm_spend_group_ml-research_spend_user_user05@example.com_" + day: "3",
		"ambit-llm_group_ml-research_user_user09@example.com_" + day:             "4",
	})
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "ml", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "ml-research", GroupDollarsPerDay: "50", UserDollarsPerDay: "5", UserRequestsPerDay: ptr.To[int64](10)}}).Build()
	b := &Budgets{Client: c, Namespace: testNS, Valkey: Valkey{Addr: addr}, Now: func() time.Time { return now }}
	got, err := b.views(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	v := got[0]
	if v.GroupDollarLimit != "50" || v.UserDollarLimit != "5" || v.GroupSpent != 31.2 {
		t.Fatalf("%+v", v)
	}
	spent := map[string]float64{}
	used := map[string]int64{}
	for _, u := range v.Users {
		spent[u.Email], used[u.Email] = u.Spent, u.Used
	}
	if spent["user09@example.com"] != 3 || spent["user05@example.com"] != 0.00003 || used["user09@example.com"] != 4 {
		t.Fatalf("users %+v", v.Users)
	}
}

// A spend counter that cannot be read must not show as $0 spent.
func TestBudgetViewSpendReadFailure(t *testing.T) {
	now := time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)
	day := strconv.FormatInt(time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC).Unix(), 10)
	for name, data := range map[string]map[string]string{
		"group":  {"ambit-llm_spend_group_ml-research_" + day: "not a number"},
		"person": {"ambit-llm_spend_group_ml-research_spend_user_user09@example.com_" + day: "not a number"},
	} {
		scheme := runtime.NewScheme()
		_ = v1.AddToScheme(scheme)
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "ml", Namespace: testNS},
			Spec: v1.BudgetSpec{Group: "ml-research", GroupDollarsPerDay: "50", UserDollarsPerDay: "5"}}).Build()
		b := &Budgets{Client: c, Namespace: testNS, Valkey: Valkey{Addr: fakeValkey(t, data)}, Now: func() time.Time { return now }}
		got, err := b.views(t.Context())
		if err != nil || !got[0].CountsMissing {
			t.Errorf("%s spend unreadable: %+v %v", name, got, err)
		}
	}
}

// The view carries the reason of the Ready condition, so that the Overview can list a Budget the gateway has no room for.
func TestBudgetViewShowsTheReasonOfAnUnenforcedBudget(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	bu := &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS}, Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)},
		Status: v1.BudgetStatus{Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: "TooManyLimits", Message: "not enforced"}}}}
	b := &Budgets{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(bu).Build(), Namespace: testNS, Valkey: Valkey{Addr: "127.0.0.1:1"}}
	got, err := b.views(t.Context())
	if err != nil || len(got) != 1 || got[0].Ready != "False" || got[0].Reason != "TooManyLimits" {
		t.Fatalf("%+v %v", got, err)
	}
}

func unix(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }

func budgetsOf(t *testing.T, addr string, now time.Time, budgets ...*v1.Budget) *Budgets {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme)
	for _, b := range budgets {
		c = c.WithObjects(b)
	}
	return &Budgets{Client: c.Build(), Namespace: testNS, Valkey: Valkey{Addr: addr}, Now: func() time.Time { return now }}
}

func aBudget(name string, spec v1.BudgetSpec) *v1.Budget {
	return &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNS}, Spec: spec}
}

// limitLines writes one limit as one line, for a short comparison.
func limitLines(ls []BudgetLimit) []string {
	var out []string
	for _, l := range ls {
		line := fmt.Sprintf("%s %s %s of %v, resets %s", l.Window, l.Kind, l.Per, l.Limit, l.ResetsAt.Format("01-02 15:04"))
		if l.Used != nil {
			line += fmt.Sprintf(", used %v (%d%%)", *l.Used, *l.Percent)
		}
		for _, u := range l.Users {
			line += fmt.Sprintf(", %s %v (%d%%)", u.Email, u.Used, u.Percent)
		}
		out = append(out, line)
	}
	return out
}

// One line for each limit with the used part and the reset time, from the counters of the current windows.
func TestBudgetViewLimits(t *testing.T) {
	now := time.Date(2026, 12, 23, 13, 4, 30, 0, time.UTC) // a Wednesday
	day := unix(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC))
	week := unix(time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC))
	month := unix(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	minute := unix(time.Date(2026, 12, 23, 13, 4, 0, 0, time.UTC))
	store, addr := newFakeStore(t, map[string]string{
		"ambit-llm_spend_month_group_eng_" + month:                                         "21000000", // $2100 in units of $0.0001
		"ambit-llm_spend_week_group_eng_spend_week_user_user09@example.com_" + week:        "4100000",  // $41 in units of $0.00001
		"ambit-llm_spend_week_group_eng_spend_week_user_user05@example.com_" + week:        "300000",
		"ambit-llm_spend_week_group_eng_spend_week_user_gone@example.com_" + month:         "900000", // another window: not this week
		"ambit-llm_group_eng_" + day:                                                       "120",
		"ambit-llm_spend_group_eng_" + day:                                                 "150000",
		"ambit-llm_spend_group_eng_spend_user_user09@example.com_" + day:                   "150000",
		"ambit-llm_rpm_group_eng_rpm_user_user09@example.com_" + minute:                    "12",
		"ambit-llm_rpm_group_eng_rpm_user_user09@example.com_" + unix(now.Add(-time.Hour)): "7",
	})
	b := budgetsOf(t, addr, now, aBudget("eng", v1.BudgetSpec{Group: "eng",
		GroupDollarsPerMonth: "5000", UserDollarsPerWeek: "50", GroupDollarsPerDay: "3", GroupRequestsPerDay: ptr.To[int64](500),
		UserRequestsPerMinute: ptr.To[int64](10)}))
	got, err := b.views(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	v := got[0]
	want := []string{
		"month dollars group of 5000, resets 01-01 00:00, used 2100 (42%)",
		"week dollars person of 50, resets 12-28 00:00, user09@example.com 41 (82%), user05@example.com 3 (6%)",
		"day dollars group of 3, resets 12-24 00:00, used 1.5 (50%)",
		"day requests group of 500, resets 12-24 00:00, used 120 (24%)",
		"minute requests person of 10, resets 12-23 13:05, user09@example.com 12 (120%)",
	}
	if lines := limitLines(v.Limits); !slices.Equal(lines, want) {
		t.Fatalf("limits:\n%s", strings.Join(lines, "\n"))
	}
	if v.Places != 5 || v.GroupMonthDollarLimit != "5000" || v.UserWeekDollarLimit != "50" || v.UserMonthDollarLimit != "" || v.CountsMissing {
		t.Fatalf("%+v", v)
	}
	// The old fields keep their meaning: today's numbers.
	if v.GroupUsed != 120 || v.GroupSpent != 1.5 || v.GroupDollarLimit != "3" || len(v.Users) != 1 || v.Users[0].Spent != 1.5 {
		t.Fatalf("old fields: %+v", v)
	}
	if n := len(store.named("MGET")); n != 1 {
		t.Fatalf("%d MGET commands", n)
	}
}

// All Budgets are read on one connection with one pass over the keys.
func TestBudgetViewOneScanOnOneConnection(t *testing.T) {
	store, addr := newFakeStore(t, nil)
	b := budgetsOf(t, addr, time.Date(2026, 12, 23, 13, 0, 0, 0, time.UTC),
		aBudget("eng", v1.BudgetSpec{Group: "eng", UserDollarsPerDay: "5", GroupDollarsPerMonth: "9"}),
		aBudget("ops", v1.BudgetSpec{Group: "ops", UserRequestsPerDay: ptr.To[int64](3)}))
	if _, err := b.views(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The fake store has two pages.
	if scans := store.named("SCAN"); store.connections() != 1 || len(scans) != 2 || !strings.HasPrefix(scans[0], "SCAN 0 MATCH ambit-llm_*") || !strings.HasPrefix(scans[1], "SCAN 1 ") {
		t.Fatalf("%d connections, scans %v", store.connections(), scans)
	}
}

// After a store that was emptied, the page says from when the counts are, for the windows that began before.
func TestBudgetViewSaysCountedSince(t *testing.T) {
	now := time.Date(2026, 12, 23, 9, 14, 0, 0, time.UTC)
	store, addr := newFakeStore(t, nil)
	b := budgetsOf(t, addr, now, aBudget("eng", v1.BudgetSpec{Group: "eng", GroupDollarsPerMonth: "9", GroupDollarsPerDay: "5", GroupRequestsPerMinute: ptr.To[int64](9)}))
	got, err := b.views(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := store.value("ambit:counters-since"); !ok || s != unix(now) {
		t.Fatalf("ambit:counters-since = %q %v", s, ok)
	}
	since := func(v BudgetView) string {
		var out []string
		for _, l := range v.Limits {
			s := l.Window + " -"
			if l.CountedSince != nil {
				s = l.Window + " " + l.CountedSince.Format("01-02 15:04")
			}
			out = append(out, s)
		}
		return strings.Join(out, ", ")
	}
	if s := since(got[0]); s != "month 12-23 09:14, day 12-23 09:14, minute -" {
		t.Fatal(s)
	}
	// The next day: the key is kept, and only the month began before it.
	b.Now = func() time.Time { return now.Add(24 * time.Hour) }
	got, err = b.views(t.Context())
	if err != nil || since(got[0]) != "month 12-23 09:14, day -, minute -" {
		t.Fatal(since(got[0]), err)
	}
}

// Without the store the limits and reset times stay, without a used part.
func TestBudgetViewLimitsWithoutTheStore(t *testing.T) {
	b := budgetsOf(t, "127.0.0.1:1", time.Date(2026, 12, 23, 13, 0, 0, 0, time.UTC),
		aBudget("eng", v1.BudgetSpec{Group: "eng", GroupDollarsPerWeek: "9"}))
	got, err := b.views(t.Context())
	if err != nil || !got[0].CountsMissing || !slices.Equal(limitLines(got[0].Limits), []string{"week dollars group of 9, resets 12-28 00:00"}) {
		t.Fatalf("%+v %v", got, err)
	}
}

// A Budget that another one of the same group covers takes no place in the gateway.
func TestBudgetViewPlacesOfADuplicate(t *testing.T) {
	spec := v1.BudgetSpec{Group: "eng", GroupDollarsPerDay: "5", UserDollarsPerDay: "1"}
	b := budgetsOf(t, fakeValkey(t, nil), time.Date(2026, 12, 23, 13, 0, 0, 0, time.UTC), aBudget("eng", spec), aBudget("eng-2", spec))
	got, err := b.views(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	places := map[string]int{}
	for _, v := range got {
		places[v.Name] = v.Places
	}
	if places["eng"] != 2 || places["eng-2"] != 0 {
		t.Fatal(places)
	}
}

// Once a day the chart's own store rewrites its file, so that an address leaves the volume; two consoles send it once,
// and an external store or one without a file never gets it.
func TestBudgetStoreRewrite(t *testing.T) {
	now := time.Date(2026, 12, 23, 13, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		bundled    bool
		appendonly string
		want       int
	}{
		"own store with a file":    {true, "yes", 1},
		"own store without a file": {true, "no", 0},
		"external store":           {false, "yes", 0},
	} {
		store, addr := newFakeStore(t, nil)
		store.appendonly = tc.appendonly
		one, two := budgetsOf(t, addr, now), budgetsOf(t, addr, now)
		one.Bundled, two.Bundled = tc.bundled, tc.bundled
		for _, b := range []*Budgets{one, two, one} {
			if err := b.maintain(t.Context()); err != nil {
				t.Fatal(name, err)
			}
		}
		if got := len(store.named("BGREWRITEAOF")); got != tc.want {
			t.Errorf("%s: %d rewrites", name, got)
		}
		if _, ok := store.value("ambit:counters-since"); !ok {
			t.Errorf("%s: no ambit:counters-since", name)
		}
		if set := store.named("SET"); tc.want == 1 && !slices.ContainsFunc(set, func(s string) bool { return strings.HasSuffix(s, "NX EX 86400") }) {
			t.Errorf("%s: %v", name, set)
		}
	}
	// The next rewrite comes when a day has passed, not before.
	daily, dailyAddr := newFakeStore(t, nil)
	every := budgetsOf(t, dailyAddr, now)
	every.Bundled = true
	for _, step := range []struct {
		after time.Duration
		want  int
	}{{0, 1}, {24*time.Hour - time.Second, 1}, {time.Second, 2}} {
		daily.pass(step.after)
		if err := every.maintain(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := len(daily.named("BGREWRITEAOF")); got != step.want {
			t.Fatalf("after %s more: %d rewrites, want %d", step.after, got, step.want)
		}
	}
	// A refused rewrite is tried again at the next turn.
	store, addr := newFakeStore(t, nil)
	store.rewriteFail = true
	b := budgetsOf(t, addr, now)
	b.Bundled = true
	if err := b.maintain(t.Context()); err == nil {
		t.Fatal("a refused rewrite gave no error")
	}
	store.rewriteFail = false
	if err := b.maintain(t.Context()); err != nil || len(store.named("BGREWRITEAOF")) != 2 {
		t.Fatal(err, store.named("BGREWRITEAOF"))
	}
}
