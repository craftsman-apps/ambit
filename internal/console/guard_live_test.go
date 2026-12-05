package console

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// What the real gateway and the real ambit-guard wrote for the calls of test/stepguardrec.sh (#565), read the way the Audit page
// and the Usage page read them. Skipped unless AMBIT_TEST_GUARD_LIVE is set (RFC 3339: the start of the checks);
// AMBIT_TEST_GUARD_EMAIL is the person who made the calls. The script runs this in the ClickHouse pod, which has the password.
func TestGuardRecordsLive(t *testing.T) {
	since := os.Getenv("AMBIT_TEST_GUARD_LIVE")
	if since == "" {
		t.Skip("set AMBIT_TEST_GUARD_LIVE to run this against the cluster of test/stepguardrec.sh")
	}
	from, err := time.Parse(time.RFC3339, since)
	if err != nil {
		t.Fatal(err)
	}
	email := os.Getenv("AMBIT_TEST_GUARD_EMAIL")
	ctx := context.Background()
	a := OpenAudit(ClickHouse{Addr: "127.0.0.1:8123", User: "ambit", Password: os.Getenv("AMBIT_TEST_CLICKHOUSE_PASSWORD"), Database: "otel"})
	to := time.Now().Add(time.Minute)
	calls := func(f CallFilter) []Call {
		t.Helper()
		got, err := a.Calls(ctx, email, from, to, 100, f)
		if err != nil {
			t.Fatalf("%+v: %v", f, err)
		}
		return got
	}

	// 1 · an argument limit: refused by policy, with the guard's reason and the person; never "failed".
	refused := calls(CallFilter{Server: "everything", Tool: "echo", Outcome: "refused"})
	if len(refused) < 1 {
		t.Fatalf("no refused echo call")
	}
	for _, c := range refused {
		if c.Email != email || !strings.HasPrefix(c.Error, "mcp: mcpGuardrails rejected: rule guardrec-echo: argument message must not contain secret") {
			t.Errorf("refused call %+v", c)
		}
	}
	if n := len(calls(CallFilter{Server: "everything", Tool: "echo", Outcome: "failed"})); n != 0 {
		t.Errorf("%d guard refusals count as failed", n)
	}

	// 2 · masked personal data: the call has the masking record with the count and the call ID.
	var masked *Call
	for _, c := range calls(CallFilter{Server: "crm", Tool: "get_customer", Outcome: "allowed"}) {
		if c.Masking != nil {
			masked = &c
			break
		}
	}
	if masked == nil || masked.Masking.Count < 4 || masked.CallID == "" || masked.Email != email {
		t.Fatalf("no masking record on a get_customer call: %+v", masked)
	}

	// 3 · a result that the injection check refused: a refused call (the code -32001, permission denied, as the error), the reason
	// from the guard's record; no failed call.
	withheld := calls(CallFilter{Server: "crm", Tool: "get_injected", Outcome: "refused"})
	if len(withheld) != 1 {
		t.Fatalf("%d refused get_injected calls, want 1", len(withheld))
	}
	if n := len(calls(CallFilter{Server: "crm", Tool: "get_injected", Outcome: "failed"})); n != 0 {
		t.Errorf("%d injection refusals count as failed", n)
	}
	if w := withheld[0]; w.Error != "MCP error -32001" || w.Withheld == nil || w.Withheld.Reason != "injection-rejected" || w.Injection == nil || w.Injection.Action != "rejected" {
		t.Errorf("withheld call %+v withheld %+v injection %+v", w, w.Withheld, w.Injection)
	}

	// 4 · Usage counts the same refused and failed calls as Audit for the person today.
	day, lastDay := from.UTC().Format("2006-01-02"), to.UTC().Format("2006-01-02")
	rows, err := a.UsageRows(ctx, from.UTC().Truncate(24*time.Hour), to.UTC().Truncate(24*time.Hour), UsageFilter{Email: email})
	if err != nil {
		t.Fatal(err)
	}
	u := aggregateUsageRows(rows, day, lastDay, nil).Totals
	dayStart := from.UTC().Truncate(24 * time.Hour)
	for outcome, got := range map[string]uint64{"refused": u.Refused, "failed": u.Failed, "": u.Requests} {
		n, err := a.CountCalls(ctx, email, dayStart, to, CallFilter{Outcome: outcome, CallsOnly: true})
		if err != nil || n != got {
			t.Errorf("outcome %q: Audit %d (%v), Usage %d", outcome, n, err, got)
		}
	}
}
