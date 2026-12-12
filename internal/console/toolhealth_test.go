package console

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// The pure parts of the two cards (toolhealth_api.go). The numbers on a real ClickHouse are in toolhealth_clickhouse_test.go.

var cardNow = time.Date(2026, 12, 10, 15, 30, 0, 0, time.UTC)

func cardFrom(t *testing.T, query string) (from, to time.Time, err error) {
	t.Helper()
	return cardPeriod(httptest.NewRequest("GET", "/api/sessions/tool-health?"+query, nil), cardNow)
}

// Whole UTC days, as in Usage: 24h is yesterday and today, 7d the last seven days; the default is 7d; 30 days is the longest.
func TestCardPeriodIsWholeUTCDays(t *testing.T) {
	for _, c := range []struct {
		query    string
		from, to string
	}{
		{"period=24h", "2026-12-09", "2026-12-11"},
		{"period=7d", "2026-12-04", "2026-12-11"},
		{"", "2026-12-04", "2026-12-11"},
		{"from=2026-12-01&to=2026-12-03", "2026-12-01", "2026-12-03"},
		{"from=2026-12-01T10:00:00Z&to=2026-12-01T11:00:00Z", "2026-12-01", "2026-12-02"}, // a time inside a day counts the whole day
	} {
		from, to, err := cardFrom(t, c.query)
		if err != nil || csvDate(from) != c.from || csvDate(to) != c.to {
			t.Errorf("%q: %s to %s, %v; want %s to %s", c.query, csvDate(from), csvDate(to), err, c.from, c.to)
		}
	}
	from, to, err := cardFrom(t, "period=30d")
	if err != nil || to.Sub(from) != 30*24*time.Hour {
		t.Errorf("30d: %v %v %v", from, to, err)
	}
	for _, bad := range []string{"period=90d", "from=2026-09-01&to=2026-12-01", "period=7d&from=2026-12-01", "from=nonsense", "from=2026-12-10T00:00:00Z&to=2026-12-11T10:00:00Z"} {
		if _, _, err := cardFrom(t, bad); err == nil {
			t.Errorf("%q is accepted", bad)
		}
	}
	a24, _, _ := cardFrom(t, "period=24h")
	a7, _, _ := cardFrom(t, "period=7d")
	if !a7.Before(a24) {
		t.Error("24h and 7d start on the same day")
	}
}

// A tool with no calls is not a row; a tool with one call is its exact counts (the page writes "1 of 1", not 100 %); shares are
// count / calls; the order is failed, then slow, then calls; healthy tools are in the totals only.
func TestPickToolHealth(t *testing.T) {
	from, to := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	rows := []ToolHealthRow{
		{Server: "github", Tool: "create_pull_request", Calls: 725, Failed: 87, Refused: 0, Over2s: 22, Over10s: 3, PeopleAffected: 9},
		{Server: "jira", Tool: "search_issues", Calls: 2410, Failed: 10, Over2s: 24},
		{Server: "once", Tool: "only", Calls: 1, Failed: 1, PeopleAffected: 1},
		{Server: "slow", Tool: "export", Calls: 100, Over2s: 50, Over10s: 10},
		{Server: "slow", Tool: "export2", Calls: 100, Over2s: 50, Over10s: 10},
		{Server: "fine", Tool: "ping", Calls: 5000},
		{Server: "ghost", Tool: "none", Calls: 0},
		{Server: "refusedonly", Tool: "x", Calls: 40, Refused: 40},
	}
	got, tot := pickToolHealth(rows, 10, from, to)
	if tot.Tools != 7 || tot.Calls != 725+2410+1+100+100+5000+40 || tot.Failed != 98 {
		t.Errorf("totals %+v (a tool with no calls is not counted)", tot)
	}
	var names []string
	for _, r := range got {
		names = append(names, r.Server+"/"+r.Tool)
	}
	if want := "github/create_pull_request jira/search_issues once/only slow/export slow/export2"; strings.Join(names, " ") != want {
		t.Errorf("rows %v, want %s", names, want)
	}
	gh := got[0]
	if gh.FailedShare != 87.0/725 || gh.Over2sShare != 22.0/725 || gh.Over10sShare != 3.0/725 || gh.RefusedShare != 0 {
		t.Errorf("shares %+v", gh)
	}
	if one := got[2]; one.Calls != 1 || one.Failed != 1 || one.FailedShare != 1 {
		t.Errorf("a tool with one call: %+v", one) // the exact counts are there for the page to write "1 of 1"
	}
	// The address: failed calls when there are some, else the sessions that called the tool.
	if gh.Address != "/sessions?from=2026-12-04&outcome=failed&server=github&to=2026-12-11&tool=create_pull_request" {
		t.Errorf("address %s", gh.Address)
	}
	if got[3].Address != "/sessions?from=2026-12-04&server=slow&to=2026-12-11&tool=export" {
		t.Errorf("address of a slow tool %s", got[3].Address)
	}
	if two, _ := pickToolHealth(rows, 2, from, to); len(two) != 2 || two[1].Tool != "search_issues" {
		t.Errorf("top 2: %+v", two)
	}
	if none, tot := pickToolHealth(nil, 10, from, to); len(none) != 0 || none == nil || tot.Tools != 0 {
		t.Errorf("no rows: %v %+v", none, tot)
	}
}

func TestPickMostRefused(t *testing.T) {
	from, to := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	m := map[refusedKey]*MostRefusedRow{
		{"linear", "create_issue", "", "no-rule"}: {Target: "tool", Server: "linear", Tool: "create_issue", Reason: "no-rule", Refused: 41, People: 6, Sessions: 11},
		{"", "", "openai/gpt-4.1", "no-rule"}:     {Target: "model", Model: "openai/gpt-4.1", Reason: "no-rule", Refused: 41, People: 9, Sessions: 4},
		{"github", "delete_repo", "", ""}:         {Target: "tool", Server: "github", Tool: "delete_repo", Refused: 2, People: 1, Sessions: 2},
		{"a", "b", "", "denied"}:                  {Target: "tool", Server: "a", Tool: "b", Reason: "denied", Refused: 1, People: 0, Sessions: 1},
	}
	rows, total := pickMostRefused(m, 3, from, to)
	if total != 85 || len(rows) != 3 {
		t.Fatalf("total %d, %d rows", total, len(rows))
	}
	if rows[0].Model != "openai/gpt-4.1" || rows[1].Tool != "create_issue" || rows[2].Tool != "delete_repo" { // same refusals: more people first
		t.Errorf("order %+v", rows)
	}
	if rows[1].Address != "/sessions?from=2026-12-04&outcome=refused&reason=no-rule&server=linear&to=2026-12-11&tool=create_issue" {
		t.Errorf("address %s", rows[1].Address)
	}
	if rows[2].Address != "/sessions?from=2026-12-04&outcome=refused&reason=none&server=github&to=2026-12-11&tool=delete_repo" || rows[2].Reason != "" {
		t.Errorf("a row with no reason: %+v", rows[2])
	}
	if rows[0].Address != "/sessions?from=2026-12-04&model=openai%2Fgpt-4.1&outcome=refused&reason=no-rule&to=2026-12-11" {
		t.Errorf("model address %s", rows[0].Address)
	}
}

// The step filter of the list: one step must have the outcome and all of the filters; a pasted key is refused and never repeated.
func TestSessionStepFilter(t *testing.T) {
	q := func(s string) url.Values { v, _ := url.ParseQuery(s); return v }
	f, err := sessionStepFilter(q("server=github&tool=create_issue&reason=no-rule"))
	if err != nil || f != (sessionFilter{Server: "github", Tool: "create_issue", Reason: "no-rule"}) {
		t.Fatalf("%+v %v", f, err)
	}
	if got := f.cond("refused"); got != "outcome = 'refused' AND server = {fserver:String} AND tool = {ftool:String} AND reason = {freason:String}" {
		t.Errorf("cond %s", got)
	}
	if got := (sessionFilter{Tool: "x"}).cond("any"); got != "tool = {ftool:String}" {
		t.Errorf("no outcome: %s", got)
	}
	if got := (sessionFilter{Reason: "none"}).cond("refused"); got != "outcome = 'refused' AND reason = ''" {
		t.Errorf("none: %s", got)
	}
	if got := (sessionFilter{Reason: "none"}).cond("any"); got != "outcome = 'refused' AND reason = ''" {
		t.Errorf("none with no outcome is about refusals: %s", got)
	}
	// A server, tool or model that is called "none" is a value like any other; only reason=none is a test.
	p := clickhouse.Parameters{}
	(sessionFilter{Server: "none", Tool: "none", Model: "none", Reason: "none"}).params(p)
	if len(p) != 3 || p["fserver"] == "" || p["ftool"] == "" || p["fmodel"] == "" || p["freason"] != "" {
		t.Errorf("params %v", p)
	}
	if got := sessionsAddress(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), "refused", sessionFilter{Tool: "ambit_abcdefghijklmnop"}); got != "" {
		t.Errorf("a key-shaped name is in an address: %s", got)
	}
	if got := (sessionFilter{}).cond("refused"); got != "" {
		t.Errorf("no filter keeps the plain outcome test: %q", got)
	}
	if cols := f.columns(); len(cols) != 2 || cols[0] != "tool" || !strings.HasSuffix(cols[1], "AS reason") {
		t.Errorf("columns %v", cols)
	}
	for _, bad := range []string{"tool=ambit_abcdefghijklmnop", "server=" + strings.Repeat("x", 201), "model=a%0Ab", "reason=No Rule", "reason=a_b", "reason=1abc"} {
		if _, err := sessionStepFilter(q(bad)); err == nil {
			t.Errorf("%q is accepted", bad)
		}
	}
	if _, err := sessionStepFilter(q("tool=ambit_abcdefghijklmnop")); err == nil || strings.Contains(err.Error(), "abcdefghij") {
		t.Errorf("the key is repeated in the error: %v", err)
	}
	if _, err := sessionStepFilter(q("reason=none")); err != nil {
		t.Error(err)
	}
}

// Both cards are admin only: a viewer and an approver get 403 before any read, and a request with no sign-in gets 401.
func TestCardsAdminOnly(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore()}
	h := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: fake.NewClientBuilder().WithScheme(scheme).Build(), Namespace: testNS, Audit: &Audit{}})
	paths := []string{"/api/sessions/tool-health", "/api/sessions/tool-health?period=24h", "/api/sessions/most-refused", "/api/sessions/most-refused?period=30d&top=5"}
	for _, role := range []string{RoleViewer, RoleApprover} {
		for _, p := range paths {
			if r := do(t, h, "GET", p, user(auth, "u@example.com", role), nil); r.Code != http.StatusForbidden {
				t.Errorf("%s %s: %d, want 403", role, p, r.Code)
			}
		}
	}
	for _, p := range paths {
		if r := do(t, h, "GET", p, nil, nil); r.Code != http.StatusUnauthorized {
			t.Errorf("no sign-in %s: %d, want 401", p, r.Code)
		}
	}
	// An admin who sends a filter the endpoint does not take is told (400), before any query runs.
	admin := user(auth, "admin@example.com", RoleAdmin)
	for _, p := range []string{"/api/sessions/most-refused?email=a@example.com", "/api/sessions/most-refused?key=k_abc", "/api/sessions/most-refused?server=github", "/api/sessions/tool-health?outcome=failed"} {
		if r := do(t, h, "GET", p, admin, nil); r.Code != http.StatusBadRequest {
			t.Errorf("admin %s: %d, want 400", p, r.Code)
		}
	}
}
