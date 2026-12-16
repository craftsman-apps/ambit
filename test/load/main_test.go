package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strings"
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

// A stop (SIGTERM from a test script whose event is over) ends sending at once; requests in flight still finish.
func TestDispatchStopsOnSignal(t *testing.T) {
	ticks, stop := make(chan time.Time), make(chan struct{})
	start := time.Now()
	sent := 0
	done := make(chan int)
	go func() { done <- dispatch(ticks, stop, start, time.Hour, func(time.Time) { sent++ }) }()
	for i := 0; i < 3; i++ {
		ticks <- start.Add(time.Duration(i) * time.Second)
	}
	close(stop)
	if n := <-done; n != 3 || sent != 3 {
		t.Fatalf("sent %d (returned %d), want 3", sent, n)
	}
}

// Without a stop, sending ends after the duration.
func TestDispatchEndsAfterDuration(t *testing.T) {
	ticks := make(chan time.Time, 5)
	start := time.Now()
	for _, s := range []int{0, 1, 2, 11, 12} {
		ticks <- start.Add(time.Duration(s) * time.Second)
	}
	if n := dispatch(ticks, make(chan struct{}), start, 10*time.Second, func(time.Time) {}); n != 3 {
		t.Fatalf("sent %d, want 3", n)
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

// The -stats-file document: totals over the cohorts, status counts with the codes as text (0 = no HTTP answer) and
// the merged percentiles.
func TestStatsDocument(t *testing.T) {
	doc := statsOf([]int{3, 2}, []int{2, 1}, []int{1, 1}, [][]float64{{10, 20, 30}, {40, 50}}, map[int]int{200: 3, 502: 1, 0: 1})
	want := statsDoc{Offered: 5, Completed: 3, Errors: 2, P50MS: 30, P95MS: 50, P99MS: 50,
		Statuses: map[string]int{"200": 3, "502": 1, "0": 1}}
	if !reflect.DeepEqual(doc, want) {
		t.Fatalf("got %+v, want %+v", doc, want)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); !strings.Contains(s, `"statuses":{"0":1,"200":3,"502":1}`) {
		t.Fatalf("statuses not written as sorted text keys: %s", s)
	}
	if empty := statsOf([]int{0}, []int{0}, []int{0}, [][]float64{nil}, map[int]int{}); empty.P99MS != 0 || len(empty.Statuses) != 0 {
		t.Fatalf("empty run: %+v", empty)
	}
}
