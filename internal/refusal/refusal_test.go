package refusal

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
)

func attrs(r *logspb.LogRecord) map[string]string {
	m := map[string]string{}
	for _, kv := range r.Attributes {
		m[kv.Key] = kv.Value.GetStringValue()
	}
	return m
}

func TestRecordHoldsWhoWhereAndWhy(t *testing.T) {
	r := Record(Event{Area: OAuthSignIn, Reason: "offboarded", Actor: "ana@acme.com", Client: "c-1", Source: "203.0.113.7", Status: 302})
	a := attrs(r)
	for k, want := range map[string]string{"ambit.kind": "refusal", "ambit.refusal.area": "oauth-sign-in", "ambit.refusal": "offboarded",
		"ambit.actor": "ana@acme.com", "ambit.refusal.client": "c-1", "ambit.refusal.source": "203.0.113.7", "ambit.refusal.status": "302"} {
		if a[k] != want {
			t.Errorf("%s = %q, want %q", k, a[k], want)
		}
	}
	if _, ok := a["jwt.email"]; ok {
		t.Error("jwt.email set: the record would count as a call")
	}
	if _, ok := a["ambit.actor.role"]; ok {
		t.Error("empty attributes must be left out")
	}
	if r.SeverityText != "WARN" {
		t.Errorf("severity %q", r.SeverityText)
	}
}

// A loop of the same refusal writes 5 records, then one every 10 seconds, and the records say how many were left out.
func TestARepeatedRefusalIsRateLimitedAndCounted(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	var got []*logspb.LogRecord
	rec := &Recorder{Send: func(r *logspb.LogRecord) { got = append(got, r) }, Now: func() time.Time { return now }}
	ev := Event{Area: ConsoleAPI, Reason: "role not allowed", Actor: "viewer@acme.com", Role: "viewer", Route: "PUT /api/access-rules/{name}", Status: 403}
	for i := 0; i < 100; i++ {
		rec.Refused(ev)
	}
	if len(got) != burst {
		t.Fatalf("%d records for 100 identical refusals, want %d", len(got), burst)
	}
	now = now.Add(interval)
	rec.Refused(ev)
	if len(got) != burst+1 {
		t.Fatalf("%d records after the wait, want %d", len(got), burst+1)
	}
	if s := attrs(got[len(got)-1])["ambit.refusal.suppressed"]; s != fmt.Sprint(100-burst) {
		t.Errorf("suppressed = %q, want %d", s, 100-burst)
	}
	// Another person's refusal is not held back by the first one's loop.
	other := ev
	other.Actor = "other@acme.com"
	n := len(got)
	rec.Refused(other)
	if len(got) != n+1 {
		t.Error("a different person's refusal was suppressed")
	}
}

func TestManyDifferentRefusalsStayBounded(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	sent := 0
	rec := &Recorder{Send: func(*logspb.LogRecord) { sent++ }, Now: func() time.Time { return now }}
	for i := 0; i < 3*maxKeys; i++ {
		rec.Refused(Event{Area: CLISignIn, Reason: "wrong code", Actor: fmt.Sprintf("p%d@acme.com", i)})
	}
	if len(rec.people) > maxKeys+1 {
		t.Errorf("%d tracked refusals, want at most %d", len(rec.people), maxKeys+1)
	}
	if sent < maxKeys {
		t.Errorf("only %d records for %d different people", sent, 3*maxKeys)
	}
}

func TestWithoutSendTheLogLineIsEnough(t *testing.T) {
	(&Recorder{}).Refused(Event{Area: KeyCreate, Reason: "offboarded"}) // must not panic
}

// An address that holds a key (an identity provider could send one) is never written as the person.
func TestAKeyIsNeverTheActor(t *testing.T) {
	var got []*logspb.LogRecord
	rec := &Recorder{Send: func(r *logspb.LogRecord) { got = append(got, r) }}
	rec.Refused(Event{Area: OAuthSignIn, Reason: "email-unverified", Actor: "ambit_abcdefghijklmnopqrstuvwx@acme.com"})
	if len(got) != 1 || attrs(got[0])["ambit.actor"] != "(not shown)" {
		t.Errorf("%v", got)
	}
	if ev, ok := rec.Admit(Event{Area: "console-test", Reason: "x", Actor: "ambit_k@acme.com"}); !ok || ev.Actor != "(not shown)" {
		t.Errorf("%+v %v", ev, ok)
	}
}

// S1: refusals without a person are one budget for each area and reason, whatever the address or the route: a caller who
// changes address on each request cannot make new keys, and cannot take the budget of the people away.
func TestRefusalsWithoutAPersonAreKeyedOnAreaAndReasonOnly(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	var got []*logspb.LogRecord
	rec := &Recorder{Send: func(r *logspb.LogRecord) { got = append(got, r) }, Now: func() time.Time { return now }}
	for i := 0; i < 20000; i++ {
		rec.Refused(Event{Area: OAuthLimit, Reason: "signin", Source: fmt.Sprintf("2001:db8:%x::1", i), Route: fmt.Sprintf("/r%d", i)})
	}
	if len(got) != burst || len(rec.anon) != 1 || len(rec.people) != 0 {
		t.Fatalf("%d records, %d anonymous keys, %d people keys", len(got), len(rec.anon), len(rec.people))
	}
	// the flood did not touch the people: a person's refusal is recorded
	rec.Refused(Event{Area: OAuthToken, Reason: "offboarded", Actor: "ana@acme.com"})
	if len(got) != burst+1 {
		t.Errorf("a person's refusal was held back by an anonymous flood")
	}
	// and a flood of people does not hold back the anonymous budget of another reason
	for i := 0; i < 3*maxKeys; i++ {
		rec.Refused(Event{Area: CLISignIn, Reason: "wrong-code", Actor: fmt.Sprintf("p%d@acme.com", i)})
	}
	n := len(got)
	rec.Refused(Event{Area: ConsoleAPI, Reason: "not-signed-in"})
	if len(got) != n+1 {
		t.Errorf("an anonymous refusal was held back by a flood of people")
	}
}

// S1: a refusal that is not recorded still leaves a pod log line (one for each refusal and interval, with the count).
func TestSuppressedRefusalsLeaveASampledLogLine(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	var buf bytes.Buffer
	rec := &Recorder{Log: slog.New(slog.NewTextHandler(&buf, nil)), Now: func() time.Time { return now }}
	ev := Event{Area: ConsoleAPI, Reason: "not-allowed", Actor: "viewer@acme.com", Route: "GET /api/x"}
	for i := 0; i < 100; i++ {
		rec.Refused(ev)
	}
	if n := strings.Count(buf.String(), "msg=refused "); n != burst {
		t.Errorf("%d record log lines, want %d: %s", n, burst, buf.String())
	}
	if n := strings.Count(buf.String(), "repeats are not recorded"); n != 1 {
		t.Errorf("%d summary lines for 95 left-out refusals in a moment, want 1: %s", n, buf.String())
	}
	if !strings.Contains(buf.String(), "viewer@acme.com") {
		t.Errorf("the summary does not name the person")
	}
}
