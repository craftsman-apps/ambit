package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPercentiles(t *testing.T) {
	var d []float64
	for i := 1; i <= 100; i++ {
		d = append(d, float64(i))
	}
	p := percentiles(d)
	if p[50] != 50 || p[95] != 95 || p[99] != 99 {
		t.Fatalf("%v", p)
	}
	if len(percentiles(nil)) != 0 {
		t.Fatal("empty input")
	}
}

func TestBodiesAlternate(t *testing.T) {
	a, b := []byte("1"), []byte("2")
	var got string
	for i := 0; i < 4; i++ {
		got += string(bodyFor(i, [][]byte{a, b}))
	}
	if got != "1212" || string(bodyFor(3, [][]byte{a})) != "1" {
		t.Fatalf("%q", got)
	}
}

func TestAnswerLine(t *testing.T) {
	line := answerLine(200, []byte(`{"model":"mock/echo","choices":[{"message":{"content":"pong x-ambit-route=coding x-ambit-config=abc"}}]}`))
	if line != `{"content":"pong x-ambit-route=coding x-ambit-config=abc","model":"mock/echo","status":200}` {
		t.Fatal(line)
	}
	if l := answerLine(500, []byte("upstream error")); l != `{"content":"","model":"","status":500}` {
		t.Fatal(l)
	}
}

func TestHeaderFlag(t *testing.T) {
	var h headers
	if err := h.Set("Mcp-Session-Id: abc:1"); err != nil || len(h) != 1 || h[0] != [2]string{"Mcp-Session-Id", "abc:1"} {
		t.Fatalf("%v %v", h, err)
	}
	if h.Set("no colon") == nil || h.Set(": empty name") == nil {
		t.Fatal("a header without a name was accepted")
	}
}

// -mcp-session-file is read for each request, so a caller can replace the MCP session ID during a long run (for
// example after an upgrade restarted the gateway).
func TestMCPSessionFileReadPerRequest(t *testing.T) {
	got := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get("Mcp-Session-Id")
		w.WriteHeader(200)
		w.Write([]byte(`{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"ok"}]}}`))
	}))
	defer srv.Close()
	f := filepath.Join(t.TempDir(), "sid")
	if err := os.WriteFile(f, []byte("sid-one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := requestSpec{url: srv.URL, body: []byte(`{}`), mcp: true, mcpSessionFile: f}
	if ok, status, _, _, cause := doRequest(srv.Client(), spec); !ok || status != 200 {
		t.Fatalf("first request: ok=%v status=%d cause=%q", ok, status, cause)
	}
	if sid := <-got; sid != "sid-one" {
		t.Fatalf("first Mcp-Session-Id = %q, want sid-one", sid)
	}
	if err := os.WriteFile(f, []byte("sid-two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ok, status, _, _, cause := doRequest(srv.Client(), spec); !ok || status != 200 {
		t.Fatalf("second request: ok=%v status=%d cause=%q", ok, status, cause)
	}
	if sid := <-got; sid != "sid-two" {
		t.Fatalf("second Mcp-Session-Id = %q, want sid-two", sid)
	}
}

func TestFailureCause(t *testing.T) {
	if c := failure(fmt.Errorf("dial tcp: lookup mcp.localtest.me: no such host"), 0, nil); c != "transport: dial tcp: lookup mcp.localtest.me: no such host" {
		t.Fatal(c)
	}
	if c := failure(nil, 400, []byte("{\"error\":\n  \"session required\"}\n")); c != `status 400: {"error": "session required"}` {
		t.Fatal(c)
	}
	long := strings.Repeat("x", 500)
	if c := failure(nil, 502, []byte(long)); c != "status 502: "+strings.Repeat("x", 200) {
		t.Fatalf("a long body is cut to 200 bytes: %q", c)
	}
}

func TestCauseSummaryLists(t *testing.T) {
	got := causeSummary(map[string]int{"status 400: a": 2, "transport: b": 2998, "status 502: c": 2}, 2)
	want := "errors by cause: 2998 x transport: b; 2 x status 400: a; and 1 more cause"
	if got != want {
		t.Fatalf("%q", got)
	}
	if causeSummary(nil, 5) != "" {
		t.Fatal("no errors, no line")
	}
}

// The -stats-file document: totals over the cohorts, status counts with the codes as text (0 = no HTTP answer),
// the merged percentiles and the sender schedule.
func TestStatsDocument(t *testing.T) {
	sender := senderStats{Planned: 5, Offered: 5, AchievedRate: 50, MaxLagMS: 2, P50LagMS: 1, P99LagMS: 5, Sustained: true}
	doc := statsOf([]int{3, 2}, []int{2, 1}, []int{1, 1}, [][]float64{{10, 20, 30}, {40, 50}}, map[int]int{200: 3, 502: 1, 0: 1}, sender)
	want := statsDoc{Offered: 5, Completed: 3, Errors: 2, P50MS: 30, P95MS: 50, P99MS: 50,
		Statuses: map[string]int{"200": 3, "502": 1, "0": 1}, Sender: sender}
	if !reflect.DeepEqual(doc, want) {
		t.Fatalf("got %+v, want %+v", doc, want)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); !strings.Contains(s, `"statuses":{"0":1,"200":3,"502":1}`) || !strings.Contains(s, `"sender":{"planned":5,"offered":5`) {
		t.Fatalf("stats JSON: %s", s)
	}
	if empty := statsOf([]int{0}, []int{0}, []int{0}, [][]float64{nil}, map[int]int{}, senderStats{}); empty.P99MS != 0 || len(empty.Statuses) != 0 {
		t.Fatalf("empty run: %+v", empty)
	}
}

// MCP fixtures: a tool refusal (result.isError true) and a JSON-RPC error must not count as a successful call, also
// with HTTP 200 and no "error" string in the answer; an SSE answer is parsed too.
func TestMCPFailureFixtures(t *testing.T) {
	cases := []struct {
		file   string
		failed bool
		want   string
	}{
		{"testdata/mcp-ok.json", false, ""},
		{"testdata/mcp-refusal.json", true, "tool result error: tool refused by the guard"},
		{"testdata/mcp-rpc-error.json", true, "JSON-RPC error: unknown tool"},
	}
	for _, c := range cases {
		b, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatal(err)
		}
		failed, why := mcpFailure(b)
		if failed != c.failed || !strings.Contains(why, c.want) {
			t.Errorf("%s: failed=%v why=%q, want %v %q", c.file, failed, why, c.failed, c.want)
		}
	}
	if failed, why := mcpFailure([]byte("event: message\ndata: " + string(mustRead(t, "testdata/mcp-ok.json")) + "\n\n")); failed {
		t.Errorf("SSE answer with a result failed: %s", why)
	}
	// A 200 with an MCP tool refusal is an error of doRequest, with status 200 kept.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.Write(mustRead(t, "testdata/mcp-refusal.json"))
	}))
	defer srv.Close()
	ok, status, _, _, cause := doRequest(srv.Client(), requestSpec{url: srv.URL, body: []byte(`{}`), mcp: true})
	if ok || status != 200 || !strings.Contains(cause, "tool result error") {
		t.Fatalf("MCP refusal over HTTP 200: ok=%v status=%d cause=%q", ok, status, cause)
	}
}

func mustRead(t *testing.T, path string) []byte {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A 200 whose body stalls or ends early is an error, and the HTTP status 200 is kept in the status count.
func TestIncompleteBodyIsError(t *testing.T) {
	// One answer ends after 5 of its 100 announced bytes; the other stalls after the first byte.
	early := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(200)
		w.Write([]byte("part"))
	}))
	defer early.Close()
	ok, status, _, _, cause := doRequest(early.Client(), requestSpec{url: early.URL, body: []byte(`{}`)})
	if ok || status != 200 || !strings.Contains(cause, "reading the answer") {
		t.Fatalf("cut-off 200: ok=%v status=%d cause=%q", ok, status, cause)
	}
	stall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(200)
		w.Write([]byte("{"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(400 * time.Millisecond)
	}))
	defer stall.Close()
	client := stall.Client()
	client.Timeout = 100 * time.Millisecond
	ok, status, _, _, cause = doRequest(client, requestSpec{url: stall.URL, body: []byte(`{}`)})
	if ok || status != 200 || cause == "" {
		t.Fatalf("stalled 200: ok=%v status=%d cause=%q", ok, status, cause)
	}
}

func TestPlannedMeasuredAndSchedule(t *testing.T) {
	start := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	// rate 10/s, 1 s total, 0 warm-up: ticks at 100,200,...,1000 ms.
	interval := 100 * time.Millisecond
	if got := plannedMeasured(interval, 0, time.Second); got != 10 {
		t.Fatalf("planned=%d", got)
	}
	if got := plannedMeasured(interval, 500*time.Millisecond, time.Second); got != 6 {
		t.Fatalf("planned measured=%d", got)
	}
	// End after duration: fake now jumps past dur; one tick wakes the scheduler, which sends every due tick.
	now := start.Add(time.Second)
	ticks := make(chan time.Time, 1)
	ticks <- now
	var scheduled []time.Time
	var measured []bool
	st := runSchedule(start, interval, time.Second, 0, make(chan struct{}), ticks, func() time.Time { return now },
		func(sched, sent time.Time, m bool) {
			scheduled = append(scheduled, sched)
			measured = append(measured, m)
		})
	if len(scheduled) != 10 || st.Offered != 10 || st.Planned != 10 || !st.Sustained {
		t.Fatalf("sent=%d stats=%+v", len(scheduled), st)
	}
	// The ticker woke 1 s late: the ten ticks were sent 900, 800, ... 0 ms after their scheduled time (nearest rank).
	if st.P50LagMS != 400 || st.P99LagMS != 900 || st.MaxLagMS != 900 {
		t.Fatalf("lag p50=%v p99=%v max=%v", st.P50LagMS, st.P99LagMS, st.MaxLagMS)
	}
	for i, s := range scheduled {
		if !s.Equal(start.Add(time.Duration(i+1) * interval)) {
			t.Fatalf("tick %d at %v", i, s)
		}
	}
	// Warm-up ticks are sent but not measured.
	scheduled = nil
	measured = nil
	ticks = make(chan time.Time, 1)
	ticks <- now
	st = runSchedule(start, interval, time.Second, 500*time.Millisecond, make(chan struct{}), ticks, func() time.Time { return now },
		func(sched, sent time.Time, m bool) {
			scheduled = append(scheduled, sched)
			measured = append(measured, m)
		})
	if len(scheduled) != 10 || st.Offered != 6 || st.Planned != 6 {
		t.Fatalf("warm-up: sent=%d stats=%+v", len(scheduled), st)
	}
	for i := 0; i < 4; i++ {
		if measured[i] {
			t.Fatalf("tick %d of warm-up counted as measured", i)
		}
	}
	if !measured[4] {
		t.Fatal("the tick at the end of the warm-up must be measured")
	}
	// Stop ends sending at once.
	stop := make(chan struct{})
	close(stop)
	ticks = make(chan time.Time, 1)
	ticks <- now
	st = runSchedule(start, interval, time.Second, 0, stop, ticks, func() time.Time { return now }, func(scheduled, sent time.Time, m bool) {})
	if st.Offered != 0 || st.Sustained {
		t.Fatalf("stop: %+v", st)
	}
	// A late wakeup catches up with lag recorded (and the callback receives scheduled and actual times).
	now = start.Add(500 * time.Millisecond)
	ticks = make(chan time.Time, 2)
	ticks <- now
	now = start.Add(2100 * time.Millisecond)
	ticks <- now
	var lags []float64
	st = runSchedule(start, interval, time.Second, 0, make(chan struct{}), ticks, func() time.Time { return now },
		func(sched, sent time.Time, m bool) {
			lags = append(lags, float64(sent.Sub(sched).Milliseconds()))
		})
	if st.Offered != 10 || st.Planned != 10 || len(lags) != 10 || st.MaxLagMS < 1400 {
		t.Fatalf("catch-up stats=%+v lags=%v", st, lags)
	}
	if st.Sustained {
		t.Fatal("a wakeup more than 1 s late should not be sustained")
	}
}

// TestMissingURL runs main without -url (this test binary, started again as the tool): it must exit with code 2 and
// a message that names -url, and it must not send any request.
func TestMissingURL(t *testing.T) {
	if os.Getenv("LOAD_TEST_RUN_MAIN") == "1" {
		os.Args = []string{"load", "-duration", "1s"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMissingURL$")
	cmd.Env = append(os.Environ(), "LOAD_TEST_RUN_MAIN=1")
	out, err := cmd.CombinedOutput()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 2 || !strings.Contains(string(out), "-url is required") {
		t.Fatalf("want exit code 2 and a message about -url, got %v: %s", err, out)
	}
}

// A delayed dispatch: latency is measured from the scheduled tick (spec.scheduled), not from the moment the
// request goroutine reaches client.Do, and the reported p99 includes that delay.
func TestLatencyIncludesSchedulingDelay(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(200)
		w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()
	spec := requestSpec{url: srv.URL, body: []byte(`{}`), scheduled: time.Now().Add(-800 * time.Millisecond)}
	ok, status, ms, _, cause := doRequest(srv.Client(), spec)
	if !ok || status != 200 {
		t.Fatalf("request failed: ok=%v status=%d cause=%q", ok, status, cause)
	}
	if ms < 1000 {
		t.Fatalf("latency %.1f ms does not include the 800 ms dispatch delay and the 300 ms response", ms)
	}
	doc := statsOf([]int{1}, []int{1}, []int{0}, [][]float64{{ms}}, map[int]int{200: 1},
		senderStats{Planned: 1, Offered: 1, Dispatched: 1, Sustained: true})
	if doc.P99MS < 1000 {
		t.Fatalf("reported p99 %.1f ms hides the dispatch delay", doc.P99MS)
	}
}

// TestChildMain runs main in a child process with the arguments of the test that set LOAD_CHILD_MODE.
func TestChildMain(t *testing.T) {
	switch os.Getenv("LOAD_CHILD_MODE") {
	case "inflight":
		os.Args = []string{"load", "-url", os.Getenv("LOAD_URL"), "-body-file", os.Getenv("LOAD_BODY"), "-rate", "50",
			"-duration", "600ms", "-warmup", "0s", "-max-in-flight", "1", "-stats-file", os.Getenv("LOAD_STATS"),
			"-sessions-file", os.Getenv("LOAD_SESSIONS"), "-session-header", "x-claude-code-session-id", "-session-prefix", "test"}
		main()
	default:
		t.Skip("child helper")
	}
}

// With -max-in-flight 1 and a slow response, skipped ticks are reported separately: they are not sent, not counted in
// offered, not a status 0 or an error, and only dispatched requests appear in the sessions file. A sender that skipped
// requests is not sustained.
func TestMaxInFlightSlowResponse(t *testing.T) {
	var hits int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&hits, 1)
		time.Sleep(100 * time.Millisecond)
		w.WriteHeader(200)
		w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	stats := dir + "/stats.json"
	sessions := dir + "/sessions.txt"
	body := dir + "/body.json"
	if err := os.WriteFile(body, []byte(`{"model":"mock/echo"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestChildMain$")
	cmd.Env = append(os.Environ(), "LOAD_CHILD_MODE=inflight", "LOAD_URL="+srv.URL, "LOAD_BODY="+body, "LOAD_STATS="+stats, "LOAD_SESSIONS="+sessions)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child main failed: %v\n%s", err, out)
	}
	b, err := os.ReadFile(stats)
	if err != nil {
		t.Fatal(err)
	}
	var doc statsDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Sender.Skipped == 0 || doc.Skipped != doc.Sender.Skipped {
		t.Fatalf("skipped ticks must be reported: doc=%+v sender=%+v", doc, doc.Sender)
	}
	if doc.Offered != int(hits) || doc.Offered != doc.Sender.Dispatched || doc.Sender.Dispatched != doc.Sender.Offered-doc.Sender.Skipped {
		t.Fatalf("offered must be the dispatched requests: offered=%d hits=%d sender=%+v", doc.Offered, hits, doc.Sender)
	}
	if doc.Errors != 0 || doc.Completed != doc.Offered {
		t.Fatalf("skipped ticks must not be errors: %+v", doc)
	}
	if _, ok := doc.Statuses["0"]; ok {
		t.Fatalf("a skipped tick got status 0: %+v", doc.Statuses)
	}
	if doc.Sender.Sustained {
		t.Fatalf("a sender that skipped requests is not sustained: %+v", doc.Sender)
	}
	lines := strings.Split(strings.TrimSpace(string(mustRead(t, sessions))), "\n")
	if len(lines) != doc.Offered {
		t.Fatalf("sessions file has %d lines, want %d dispatched", len(lines), doc.Offered)
	}
	seen := map[string]bool{}
	for _, line := range lines {
		parts := strings.Split(line, "\t")
		if len(parts) != 4 || len(parts[0]) != 16 || seen[parts[0]] {
			t.Fatalf("session line %q is not a unique 16 hex hash, a dispatch time, an HTTP status and a success mark", line)
		}
		if _, err := time.Parse(time.RFC3339Nano, parts[1]); err != nil {
			t.Fatalf("session line %q has no RFC 3339 dispatch time: %v", line, err)
		}
		if parts[2] != "200" {
			t.Fatalf("session line %q has result %q, want 200", line, parts[2])
		}
		seen[parts[0]] = true
	}
}

// A sessions line carries the hash, the dispatch time and the result: the HTTP status, 0 when nothing was written
// to a connection, or -1 when the request was written and no HTTP answer came. The restart suite excludes only
// result 0 requests from lost records; a -1 request without a record counts as lost.
func TestSessionLineResult(t *testing.T) {
	ts := time.Date(2026, 12, 23, 10, 0, 8, 100*int(time.Millisecond), time.UTC)
	if got := sessionLine("aaaaaaaaaaaaaaaa", ts, 0, false); got != "aaaaaaaaaaaaaaaa\t2026-12-23T10:00:08.100Z\t0\t0" {
		t.Fatalf("not-written session line = %q", got)
	}
	if got := sessionLine("cccccccccccccccc", ts, -1, false); got != "cccccccccccccccc\t2026-12-23T10:00:08.100Z\t-1\t0" {
		t.Fatalf("written-no-answer session line = %q", got)
	}
	if got := sessionLine("bbbbbbbbbbbbbbbb", ts, 502, false); got != "bbbbbbbbbbbbbbbb\t2026-12-23T10:00:08.100Z\t502\t0" {
		t.Fatalf("HTTP status session line = %q", got)
	}
	// The last column is the tool's own success: a 200 with an MCP error is 200 and 0.
	if got := sessionLine("dddddddddddddddd", ts, 200, true); got != "dddddddddddddddd\t2026-12-23T10:00:08.100Z\t200\t1" {
		t.Fatalf("successful session line = %q", got)
	}
}

// A connection that refuses the request gives result 0 (nothing written); a server that reads the request and
// closes the connection before the response headers gives -1 (written, no answer).
func TestDoRequestWrittenResult(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	probe.Close()
	client := &http.Client{Timeout: 2 * time.Second}
	ok, status, _, _, cause := doRequest(client, requestSpec{url: "http://" + addr + "/", body: []byte(`{}`)})
	if ok || status != 0 || cause == "" {
		t.Fatalf("refused connection: ok=%v status=%d cause=%q, want status 0", ok, status, cause)
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := lis.Accept()
		if err != nil {
			return
		}
		buf := make([]byte, 4096)
		_, _ = conn.Read(buf)
		_ = conn.Close()
		_ = lis.Close()
	}()
	ok, status, _, _, cause = doRequest(client, requestSpec{url: "http://" + lis.Addr().String() + "/", body: []byte(`{}`)})
	<-done
	if ok || status != -1 || cause == "" {
		t.Fatalf("request read then connection closed: ok=%v status=%d cause=%q, want status -1", ok, status, cause)
	}
}
