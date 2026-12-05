package console

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// A call with no call ID is named by its time to the nanosecond, and the call panel asks for a period of exactly that
// nanosecond (#555): `from` and `to` with nine fractional digits. Run against a real ClickHouse (AMBIT_TEST_CLICKHOUSE_ADDR=host:port).
func TestAuditPeriodOfOneNanosecondAgainstClickHouse(t *testing.T) {
	addr := os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Skip("set AMBIT_TEST_CLICKHOUSE_ADDR=host:port to run the Audit call lookup against a ClickHouse")
	}
	ctx := context.Background()
	dbName := fmt.Sprintf("ambit_test_%d", time.Now().UnixNano())
	admin := clickhouse.OpenDB(&clickhouse.Options{Protocol: clickhouse.HTTP, Addr: []string{addr}, Auth: clickhouse.Auth{Database: "default", Username: "default"}})
	exec := func(db *sql.DB, q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(admin, "CREATE DATABASE "+dbName)
	defer admin.ExecContext(ctx, "DROP DATABASE "+dbName)
	db := clickhouse.OpenDB(&clickhouse.Options{Protocol: clickhouse.HTTP, Addr: []string{addr}, Auth: clickhouse.Auth{Database: dbName, Username: "default"}})
	exec(db, "CREATE TABLE otel_logs (Timestamp DateTime64(9), LogAttributes Map(String, String)) ENGINE = MergeTree ORDER BY Timestamp")

	// Four LLM calls with no call ID: two in the same millisecond with different nanoseconds, two with exactly the same time.
	t0 := time.Date(2026, 12, 4, 9, 58, 0, 123_456_789, time.UTC)
	for i, at := range []time.Time{t0, t0.Add(1), t0.Add(2_000_000), t0.Add(2_000_000)} {
		insertLog(t, &Audit{DB: db}, at,
			map[string]string{"gen_ai.request.model": "mock/echo", "jwt.email": "ana@example.com", "http.status": "200", "route": "ambit/llm", "error": fmt.Sprint("call ", i)})
	}
	mux := http.NewServeMux()
	(&Audit{DB: db}).register(mux, func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h(w, r, Session{Email: "admin@example.com", Role: RoleAdmin})
		}
	})
	ask := func(from, to string) []string {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/audit?limit=100&from="+url.QueryEscape(from)+"&to="+url.QueryEscape(to), nil))
		if rec.Code != 200 {
			t.Fatalf("%s to %s: %d %s", from, to, rec.Code, rec.Body)
		}
		var out []string
		for _, line := range strings.Split(rec.Body.String(), `"error":"`)[1:] {
			out = append(out, line[:strings.Index(line, `"`)])
		}
		return out
	}
	if got := ask("2026-12-04T09:58:00.123456789Z", "2026-12-04T09:58:00.123456790Z"); strings.Join(got, ",") != "call 0" {
		t.Errorf("the nanosecond of the first call: %v", got)
	}
	if got := ask("2026-12-04T09:58:00.123456790Z", "2026-12-04T09:58:00.123456791Z"); strings.Join(got, ",") != "call 1" {
		t.Errorf("the next nanosecond: %v", got)
	}
	if got := ask("2026-12-04T09:58:00.125456789Z", "2026-12-04T09:58:00.125456790Z"); len(got) != 2 {
		t.Errorf("two calls with the same nanosecond are both found: %v", got)
	}
	if got := ask("2026-12-04T09:58:00.123456791Z", "2026-12-04T09:58:00.125456789Z"); len(got) != 0 {
		t.Errorf("a nanosecond that holds no call: %v", got)
	}
}
