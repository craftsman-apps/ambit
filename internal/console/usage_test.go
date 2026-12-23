package console

import (
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// The new Usage endpoints are for admins, like GET /api/usage.
func TestUsageEndpointsAdminOnly(t *testing.T) {
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore()}
	h := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: fake.NewClientBuilder().WithScheme(runtime.NewScheme()).Build(), Namespace: testNS, Audit: &Audit{}})
	for _, p := range []string{"/api/usage/summary", "/api/usage/breakdown?by=model"} {
		for _, role := range []string{RoleViewer, RoleApprover} {
			if rec := do(t, h, "GET", p, user(auth, "user1@example.com", role), nil); rec.Code != http.StatusForbidden {
				t.Errorf("%s as %s: %d", p, role, rec.Code)
			}
		}
	}
	if rec := do(t, h, "GET", "/api/usage/summary?period=1y", user(auth, "admin@example.com", RoleAdmin), nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad period: %d", rec.Code)
	}
	if rec := do(t, h, "GET", "/api/usage/breakdown?by=color", user(auth, "admin@example.com", RoleAdmin), nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad dimension: %d", rec.Code)
	}
}

func TestUsagePeriod(t *testing.T) {
	now := time.Date(2026, 12, 4, 15, 30, 0, 0, time.UTC)
	for _, c := range []struct{ q, from, to string }{
		{"", "2026-11-05", "2026-12-05"},                                                  // default: 30 days ending today
		{"period=7d", "2026-11-28", "2026-12-05"},                                         // 7 days
		{"period=24h", "2026-12-03", "2026-12-05"},                                        // yesterday and today: the summary is per day
		{"from=2026-12-01&to=2026-12-02", "2026-12-01", "2026-12-02"},                     // the end is not included
		{"from=2026-12-01T10:00:00Z&to=2026-12-02T10:00:00Z", "2026-12-01", "2026-12-03"}, // inside a day: that whole day
		{"from=2026-12-01&to=2026-12-02T00:00:00Z", "2026-12-01", "2026-12-02"},
	} {
		r := httptest.NewRequest("GET", "/api/usage/summary?"+c.q, nil)
		from, to, err := usagePeriod(r, now)
		if err != nil || from.Format("2006-01-02") != c.from || to.Format("2006-01-02") != c.to {
			t.Errorf("%q: %s %s %v, want %s %s", c.q, from, to, err, c.from, c.to)
		}
	}
	for _, q := range []string{"period=1y", "period=7d&from=2026-12-01", "from=2026-12-02&to=2026-12-01", "from=2020-01-01&to=2026-12-01", "from=bad"} {
		if _, _, err := usagePeriod(httptest.NewRequest("GET", "/api/usage/summary?"+q, nil), now); err == nil {
			t.Errorf("%q was accepted", q)
		}
	}
}

func TestUsageFilterChecks(t *testing.T) {
	q := func(s string) error {
		v, err := url.ParseQuery(s)
		if err != nil {
			t.Fatal(err)
		}
		_, err = usageFilter(v)
		return err
	}
	key := "ambit_" + strings.Repeat("Q", 43)
	for _, s := range []string{"key=" + key, "email=" + key, "group=" + key, "key=ABC", "outcome=bad", "ingress=other", "agent=Bad+Name", "key=abcdefghij23&key=" + key, "model=a&model=b", "model=" + strings.Repeat("x", 201), "tool=a%0Ab",
		"identity=admin", "identity=service+account", "identity=key&identity=jwt", "platform_declared=Bad+Name", "platform_declared=" + key, "platform_declared=a&platform_declared=b"} {
		if err := q(s); err == nil || strings.Contains(err.Error(), key) {
			t.Errorf("%q: %v", s, err)
		}
	}
	for _, s := range []string{"", "key=abcdefghij23", "outcome=would-refuse", "outcome=allowed", "ingress=public", "agent=grok-bot", "model=mock/echo", "group=(no+group)",
		"identity=key", "identity=service-account", "identity=jwt", "platform_declared=claude-code"} {
		if err := q(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
}

// The filter's SQL and the Audit's say the same about every name the two share (the equality test on ClickHouse runs it).
func TestUsageSummaryHoldsPersonalData(t *testing.T) {
	stmts := strings.Join(callsDDL(365), "\n")
	for _, a := range []string{"jwt.email", "jwt.sub", "ambit.key_id", "gen_ai.usage.cache_read.input_tokens"} {
		if !strings.Contains(stmts, a) {
			t.Errorf("the usage summary does not read %s", a)
		}
	}
	if strings.Contains(stmts, "ambit.call_id") || strings.Contains(stmts, "gen_ai.prompt") || strings.Contains(stmts, "Body") {
		t.Error("the usage summary reads a call ID or content")
	}
	if !strings.Contains(stmts, "LogAttributes['ambit.kind'] = ''") || strings.Contains(stmts, "{days}") {
		t.Error("the view must skip guard and console records")
	}
}

func TestRetentionDays(t *testing.T) {
	for in, want := range map[string]int{"8760h": 365, "24h": 1, "25h": 2, "12h": 1, "26280h": 1095} {
		if got, err := RetentionDays(in); err != nil || got != want {
			t.Errorf("%s: %d %v, want %d", in, got, err, want)
		}
	}
	if _, err := RetentionDays("one year"); err == nil {
		t.Error("a text that is not a duration was accepted")
	}
}

func TestUsageBreakdownTopAndOther(t *testing.T) {
	rows := []usageDimRow{
		{Name: "a", Model: "mock/echo", Outcome: "ok", Calls: 5, In: 1_000_000, Out: 0},
		{Name: "a", Model: "mock/echo", Outcome: "refused", Calls: 1},
		{Name: "b", Model: "mock/echo", Outcome: "ok", Calls: 3, In: 1_000_000},
		{Name: "c", Model: "x", Outcome: "failed", Calls: 3, In: 100},
		{Name: "d", Calls: 1},
	}
	got, names := aggregateBreakdown(rows, "person", 2, usagePrices)
	if names != 4 || len(got) != 3 || got[0].Name != "a" || got[0].Requests != 6 || got[0].Refused != 1 || got[1].Name != "b" || !got[2].Other || got[2].Requests != 4 || got[2].Failed != 3 {
		t.Fatalf("%d names: %+v", names, got)
	}
	// "c" has tokens of a model without a price: counted in unpricedTokens, never as cost 0; Other keeps that count.
	if got[2].UnpricedTokens != 100 || got[2].Cost != nil || got[0].Cost == nil || *got[0].Cost != 1 {
		t.Errorf("cost: %+v / %+v", got[0], got[2])
	}
}

// A store that does not answer is a 502 that names ClickHouse, for every endpoint: never "the table does not exist".
func TestUsageStoreFailureNamesClickHouse(t *testing.T) {
	a := OpenAudit(ClickHouse{Addr: "127.0.0.1:1", Password: "x"})
	mux := http.NewServeMux()
	a.register(mux, func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h(w, r, Session{Email: "admin@example.com", Role: RoleAdmin})
		}
	})
	for _, u := range []string{"/api/usage/summary", "/api/usage/summary?format=csv", "/api/usage/breakdown?by=model"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", u, nil))
		if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "ClickHouse") || strings.Contains(rec.Body.String(), "does not exist") {
			t.Errorf("%s: %d %s", u, rec.Code, rec.Body.String())
		}
	}
}

// GET /api/usage is deprecated in the same answer that still serves it (docs/usage.md).
func TestOldUsageEndpointIsMarkedDeprecated(t *testing.T) {
	a := OpenAudit(ClickHouse{Addr: "127.0.0.1:1", Password: "x"}) // nothing listens here: the answer is a 502, with the header
	mux := http.NewServeMux()
	a.register(mux, func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h(w, r, Session{Email: "admin@example.com", Role: RoleAdmin})
		}
	})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/usage", nil))
	if rec.Header().Get("Deprecation") != "true" || !strings.Contains(rec.Header().Get("Link"), "/api/usage/summary") {
		t.Errorf("headers %v", rec.Header())
	}
}

// The two filters of #523 reach the SQL as Audit spells them: identity as the gateway records it, the platform as given.
func TestUsageFilterIdentityAndPlatformParams(t *testing.T) {
	v, _ := url.ParseQuery("identity=service-account&platform_declared=opencode")
	f, err := usageFilter(v)
	if err != nil {
		t.Fatal(err)
	}
	p := f.params(nil, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	if p["identity"] != "service account" || p["platform"] != "opencode" {
		t.Errorf("params: identity %q, platform %q", p["identity"], p["platform"])
	}
	if got := f.text(); got != "identity=service-account; platform_declared=opencode" {
		t.Errorf("text: %q", got)
	}
	if !strings.Contains(usageWhere, "platform_declared = {platform:String}") || !strings.Contains(usageWhere, "identity = {identity:String}") {
		t.Error("usageWhere does not filter by identity and platform_declared")
	}
}

// #523: cached input tokens are priced at the cached-input price; with none, as before; never a negative amount.
func TestTokenCostWithCachedInput(t *testing.T) {
	p := v1.ModelPrice{InputPerMillionTokens: "3", OutputPerMillionTokens: "15", CachedInputPerMillionTokens: "0.3"}
	plain := v1.ModelPrice{InputPerMillionTokens: "3", OutputPerMillionTokens: "15"}
	for _, c := range []struct {
		name            string
		p               v1.ModelPrice
		in, out, cached int64
		want            float64
	}{
		{"no cached tokens", p, 1_000_000, 1_000_000, 0, 3 + 15},
		{"400k of 1M input cached", p, 1_000_000, 1_000_000, 400_000, 0.6*3 + 0.4*0.3 + 15},
		{"all input cached", p, 1_000_000, 0, 1_000_000, 0.3},
		{"cached more than input: all input at the cached price", p, 1_000_000, 0, 5_000_000, 0.3},
		{"negative cached count counts as none", p, 1_000_000, 0, -50, 3},
		{"model without a cached price: every input token at the input price", plain, 1_000_000, 1_000_000, 400_000, 3 + 15},
		{"zero input with cached tokens", p, 0, 1_000_000, 100, 15},
	} {
		got := tokenCost(c.p, c.in, c.out, c.cached, 0)
		if got < 0 || math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// The totals use it: 2 rows of one model.
	rows := []callRow{{Day: "2026-12-01", Kind: "llm", Model: "m", Outcome: "ok", Calls: 1, In: 1_000_000, Cached: 1_000_000}}
	res := aggregateUsageRows(rows, "2026-12-01", "2026-12-01", map[string]v1.ModelPrice{"m": p})
	if res.Totals.Cost == nil || math.Abs(*res.Totals.Cost-0.3) > 1e-9 {
		t.Errorf("total cost %v, want 0.3", res.Totals.Cost)
	}
}

// Issue 1193: cache writes are a part of the input tokens with their own price, as in the Budget's formula.
func TestTokenCostWithCacheWrites(t *testing.T) {
	both := v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "10", CachedInputPerMillionTokens: "0.1", CacheWriteInputPerMillionTokens: "2.5"}
	write := v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "10", CacheWriteInputPerMillionTokens: "2.5"}
	plain := v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "10"}
	const m = 1_000_000
	for _, c := range []struct {
		name                     string
		p                        v1.ModelPrice
		in, out, cached, written int64
		want                     float64
	}{
		{"reads and writes", both, m, 0, 600_000, 300_000, 0.1*2 + 0.6*0.1 + 0.3*2.5},
		{"no cached-input price: reads at the input price", write, m, 0, 600_000, 300_000, 0.7*2 + 0.3*2.5},
		{"model without cache prices: as before", plain, m, m, 600_000, 300_000, 2 + 10},
		{"writes are cut to what the reads leave", both, m, 0, 600_000, 5 * m, 0.6*0.1 + 0.4*2.5},
		{"negative write count counts as none", both, m, 0, 0, -50, 2},
	} {
		if got := tokenCost(c.p, c.in, c.out, c.cached, c.written); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	rows := []callRow{{Day: "2026-12-01", Kind: "llm", Model: "m", Outcome: "ok", Calls: 1, In: m, CacheWrite: m}}
	res := aggregateUsageRows(rows, "2026-12-01", "2026-12-01", map[string]v1.ModelPrice{"m": both})
	if res.Totals.Cost == nil || math.Abs(*res.Totals.Cost-2.5) > 1e-9 {
		t.Errorf("total cost %v, want 2.5", res.Totals.Cost)
	}
}
