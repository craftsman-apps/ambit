// Command load sends requests at a fixed rate (open loop: a slow answer does not slow the sender) and reports
// latency percentiles after a warm-up. For the model-routing performance rows (spec, Performance) and the AP9
// stress and restart suites.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

func percentiles(d []float64) map[int]float64 {
	out := map[int]float64{}
	if len(d) == 0 {
		return out
	}
	s := append([]float64(nil), d...)
	sort.Float64s(s)
	for _, p := range []int{50, 95, 99} {
		i := (p*len(s)+99)/100 - 1
		out[p] = s[i]
	}
	return out
}

// bodyFor alternates the request bodies (request i uses body i mod n): with two, half the load is each cohort.
func bodyFor(i int, bodies [][]byte) []byte { return bodies[i%len(bodies)] }

// answerLine is one JSON line for -answers-file: the status, and the model and content of a non-streamed answer
// (the mock echoes the routing headers in its content).
func answerLine(status int, body []byte) string {
	var a struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	_ = json.Unmarshal(body, &a)
	content := ""
	if len(a.Choices) > 0 {
		content = a.Choices[0].Message.Content
	}
	b, _ := json.Marshal(map[string]any{"status": status, "model": a.Model, "content": content})
	return string(b)
}

// failure is why one request did not count (#274): a transport error, or the status and the start of the body. A run
// that loses every request must say why.
func failure(err error, status int, body []byte) string {
	if err != nil {
		return "transport: " + err.Error()
	}
	b := strings.Join(strings.Fields(string(body)), " ")
	if len(b) > 200 {
		b = b[:200]
	}
	return fmt.Sprintf("status %d: %s", status, b)
}

// causeSummary is the one line for stderr: the most common causes first, at most max of them.
func causeSummary(causes map[string]int, max int) string {
	if len(causes) == 0 {
		return ""
	}
	keys := make([]string, 0, len(causes))
	for k := range causes {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if causes[keys[i]] != causes[keys[j]] {
			return causes[keys[i]] > causes[keys[j]]
		}
		return keys[i] < keys[j]
	})
	var parts []string
	for _, k := range keys[:min(max, len(keys))] {
		parts = append(parts, fmt.Sprintf("%d x %s", causes[k], k))
	}
	line := "errors by cause: " + strings.Join(parts, "; ")
	if len(keys) > max {
		more := len(keys) - max
		line += fmt.Sprintf("; and %d more cause", more)
		if more > 1 {
			line += "s"
		}
	}
	return line
}

// senderStats is what the schedule says about the rate it could offer: planned ticks in the measured window,
// requests sent for them, the achieved rate over the measured window, and the scheduling lag (actual send time minus
// the scheduled time). sustained is false when requests were lost (a stop ended sending early) or the largest lag
// was over one second (a catch-up burst would exceed the asked rate for that time).
type senderStats struct {
	Planned      int     `json:"planned"`
	Offered      int     `json:"offered"`
	Skipped      int     `json:"skipped"`
	Dispatched   int     `json:"dispatched"`
	AchievedRate float64 `json:"achieved_rate"`
	MaxLagMS     float64 `json:"max_lag_ms"`
	P50LagMS     float64 `json:"p50_lag_ms"`
	P99LagMS     float64 `json:"p99_lag_ms"`
	Sustained    bool    `json:"sustained"`
}

// statsDoc is the JSON document of -stats-file: the totals of all cohorts, the status counts of the measured
// requests (status "0" when nothing was written to a connection, "-1" when the request was written and no HTTP
// answer came) and the merged percentiles.
// statuses holds every answer of a measured request; completed counts HTTP 200 answers read whole and accepted
// (also with -mcp, where a JSON-RPC error or a tool result with isError does not count as completed). A status 200
// whose body was cut short is counted in statuses as 200 and in errors, not in completed.
type statsDoc struct {
	Offered   int            `json:"offered"`
	Skipped   int            `json:"skipped"`
	Completed int            `json:"completed"`
	Errors    int            `json:"errors"`
	P50MS     float64        `json:"p50_ms"`
	P95MS     float64        `json:"p95_ms"`
	P99MS     float64        `json:"p99_ms"`
	Statuses  map[string]int `json:"statuses"`
	Sender    senderStats    `json:"sender"`
}

// statsOf makes the -stats-file document from per-cohort counts, latencies and status counts.
func statsOf(offered, completed, errs []int, lat [][]float64, statuses map[int]int, sender senderStats) statsDoc {
	doc := statsDoc{Statuses: map[string]int{}, Sender: sender, Skipped: sender.Skipped}
	var all []float64
	for c := range offered {
		doc.Offered += offered[c]
		doc.Completed += completed[c]
		doc.Errors += errs[c]
		all = append(all, lat[c]...)
	}
	p := percentiles(all)
	doc.P50MS, doc.P95MS, doc.P99MS = p[50], p[95], p[99]
	for code, n := range statuses {
		doc.Statuses[fmt.Sprintf("%d", code)] = n
	}
	return doc
}

// sessionLine is one line of -sessions-file: the 16 hex character session hash, the dispatch time (RFC 3339 UTC
// with milliseconds), the result: the HTTP status; 0 when nothing of the request was written to a connection
// (dial refused or failed); -1 when something was written (fully or partly) and no HTTP answer came; and 1 when the
// tool counts the request as successful, else 0 (a 200 can carry an MCP error).
func sessionLine(hash string, dispatched time.Time, status int, ok bool) string {
	success := 0
	if ok {
		success = 1
	}
	return fmt.Sprintf("%s\t%s\t%d\t%d", hash, dispatched.UTC().Format("2006-01-02T15:04:05.000Z"), status, success)
}

// headers is a repeated -header "Name: value" flag (an MCP session id, an Accept header).
type headers [][2]string

func (h *headers) String() string { return fmt.Sprint(*h) }
func (h *headers) Set(v string) error {
	k, val, ok := strings.Cut(v, ":")
	if !ok || strings.TrimSpace(k) == "" {
		return fmt.Errorf("want Name: value, got %q", v)
	}
	*h = append(*h, [2]string{strings.TrimSpace(k), strings.TrimSpace(val)})
	return nil
}

// requestSpec is one request of the load.
type requestSpec struct {
	url           string
	body          []byte
	tokenFile     string
	headers       headers
	mcp           bool
	sessionHeader string
	sessionID     string
	// mcpSessionFile, when set, is read at each request for the Mcp-Session-Id header (a caller can replace the
	// session ID during a long run, for example after an upgrade restarted the gateway).
	mcpSessionFile string
	// scheduled is the tick time of the schedule; latency is measured from it to the first byte, so a delayed
	// dispatch (a busy node) shows in the reported percentiles. Zero means now (a direct call in a test).
	scheduled time.Time
}

// mcpFailure checks an MCP response (plain JSON or SSE data lines): a JSON-RPC error or a tool result whose isError
// is true is a failure even when the HTTP status is 200. Returns (failed, cause).
func mcpFailure(body []byte) (bool, string) {
	text := strings.TrimSpace(string(body))
	if text == "" {
		return true, "mcp: empty answer"
	}
	var objs []map[string]json.RawMessage
	var one map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &one); err == nil {
		objs = append(objs, one)
	} else {
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			p := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if p == "" || p == "[DONE]" {
				continue
			}
			var m map[string]json.RawMessage
			if json.Unmarshal([]byte(p), &m) == nil {
				objs = append(objs, m)
			}
		}
	}
	if len(objs) == 0 {
		return true, "mcp: answer is not JSON or SSE data"
	}
	reason := "mcp: no JSON-RPC result"
	for _, m := range objs {
		if raw, ok := m["error"]; ok && string(raw) != "null" && len(raw) > 0 {
			var e struct {
				Message string `json:"message"`
			}
			_ = json.Unmarshal(raw, &e)
			msg := e.Message
			if msg == "" {
				msg = string(raw)
			}
			return true, "mcp: JSON-RPC error: " + msg
		}
		if raw, ok := m["result"]; ok && string(raw) != "null" {
			var r struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			}
			_ = json.Unmarshal(raw, &r)
			if r.IsError {
				txt := ""
				if len(r.Content) > 0 {
					txt = r.Content[0].Text
				}
				return true, "mcp: tool result error: " + txt
			}
			return false, ""
		}
	}
	return true, reason
}

// doRequest sends one request and classifies the answer. ok is true only for HTTP 200 whose body was read whole and
// (with spec.mcp) is a JSON-RPC result with no error and isError not true. status is the HTTP status when one
// arrived (also when the body was incomplete or a JSON-RPC error followed it); ms is the time to the first byte.
func doRequest(client *http.Client, spec requestSpec) (ok bool, status int, ms float64, body []byte, cause string) {
	req, err := http.NewRequest("POST", spec.url, bytes.NewReader(spec.body))
	if err != nil {
		return false, 0, 0, nil, "request: " + err.Error()
	}
	var written atomic.Bool
	trace := &httptrace.ClientTrace{
		GotConn:      func(httptrace.GotConnInfo) { written.Store(true) },
		WroteHeaders: func() { written.Store(true) },
		WroteRequest: func(httptrace.WroteRequestInfo) { written.Store(true) },
	}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	if spec.tokenFile != "" {
		tok, _ := os.ReadFile(spec.tokenFile)
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
	}
	req.Header.Set("Content-Type", "application/json")
	for _, h := range spec.headers {
		req.Header.Set(h[0], h[1])
	}
	if spec.sessionHeader != "" && spec.sessionID != "" {
		req.Header.Set(spec.sessionHeader, spec.sessionID)
	}
	if spec.mcpSessionFile != "" {
		if b, rerr := os.ReadFile(spec.mcpSessionFile); rerr == nil {
			if sid := strings.TrimSpace(string(b)); sid != "" {
				req.Header.Set("Mcp-Session-Id", sid)
			}
		}
	}
	sent := spec.scheduled
	if sent.IsZero() {
		sent = time.Now()
	}
	resp, err := client.Do(req)
	if resp != nil {
		status = resp.StatusCode
		defer resp.Body.Close()
		if status == 200 {
			var first [1]byte
			n, rerr := resp.Body.Read(first[:])
			if n == 1 {
				ms = float64(time.Since(sent).Microseconds()) / 1000
				body = append(body, first[0])
			} else if rerr == io.EOF {
				ms = float64(time.Since(sent).Microseconds()) / 1000
			}
			if rerr != nil && !(rerr == io.EOF && n == 1) {
				err = fmt.Errorf("reading the answer: %w", rerr)
				more, _ := io.ReadAll(resp.Body)
				body = append(body, more...)
			} else {
				more, merr := io.ReadAll(resp.Body)
				body = append(body, more...)
				if merr != nil {
					err = fmt.Errorf("reading the answer: %w", merr)
				}
			}
		} else {
			var first [1]byte
			n, _ := resp.Body.Read(first[:])
			if n == 1 {
				ms = float64(time.Since(sent).Microseconds()) / 1000
				body = append(body, first[0])
			}
			more, _ := io.ReadAll(resp.Body)
			body = append(body, more...)
		}
	}
	if err != nil {
		if status == 0 && written.Load() {
			status = -1
		}
		return false, status, ms, body, failure(err, status, body)
	}
	if status != 200 {
		return false, status, ms, body, failure(nil, status, body)
	}
	if spec.mcp {
		if failed, why := mcpFailure(body); failed {
			return false, status, ms, body, why
		}
	}
	return true, status, ms, body, ""
}

// plannedMeasured is the number of ticks in the measured part [warm, dur] of a schedule with interval, the first tick
// at start+interval (the same ticks runSchedule sends).
func plannedMeasured(interval, warm, dur time.Duration) int {
	if interval <= 0 {
		return 0
	}
	hi := int64(dur / interval)
	lo := int64((warm + interval - 1) / interval)
	if lo < 1 {
		lo = 1
	}
	if hi < lo {
		return 0
	}
	return int(hi - lo + 1)
}

// runSchedule sends one callback for each tick at start+interval, start+2*interval, ... up to dur. When the ticker
// wakes late, it sends every tick that is due (catch-up) so planned requests are not silently lost; the callback
// gets the scheduled time (the start time of the latency measurement, so a pause shows in the latency) and the
// actual send time. It records the scheduling lag and what rate it could offer. stop ends sending at once.
func runSchedule(start time.Time, interval, dur, warm time.Duration, stop <-chan struct{}, tick <-chan time.Time,
	now func() time.Time, send func(scheduled, sent time.Time, measured bool)) senderStats {
	planned := plannedMeasured(interval, warm, dur)
	st := senderStats{Planned: planned}
	var lags []float64
	maxLag := time.Duration(0)
	next := start.Add(interval)
	measuredSeconds := (dur - warm).Seconds()
	if measuredSeconds <= 0 {
		measuredSeconds = dur.Seconds()
	}
	finish := func() senderStats {
		st.Offered = len(lags) // one lag recorded for each measured tick offered by the schedule
		st.Dispatched = st.Offered
		if measuredSeconds > 0 {
			st.AchievedRate = float64(st.Dispatched) / measuredSeconds
		}
		st.MaxLagMS = float64(maxLag.Microseconds()) / 1000
		p := percentiles(lags)
		st.P50LagMS, st.P99LagMS = p[50], p[99]
		st.Sustained = st.Offered == planned && maxLag <= time.Second
		return st
	}
	for {
		select {
		case <-stop:
			return finish()
		default:
		}
		if next.Sub(start) > dur {
			return finish()
		}
		select {
		case <-stop:
			return finish()
		case _, ok := <-tick:
			if !ok {
				return finish()
			}
		}
		current := now()
		for !current.Before(next) {
			if next.Sub(start) > dur {
				return finish()
			}
			scheduled := next
			actual := current
			measured := scheduled.Sub(start) >= warm
			if measured {
				lag := actual.Sub(scheduled)
				if lag < 0 {
					lag = 0
				}
				lags = append(lags, float64(lag.Microseconds())/1000)
				if lag > maxLag {
					maxLag = lag
				}
			}
			send(scheduled, actual, measured)
			next = next.Add(interval)
			if len(lags)%64 == 0 {
				select {
				case <-stop:
					return finish()
				default:
				}
			}
		}
	}
}

func main() {
	url := flag.String("url", "", "endpoint (required: there is no default, so a run never reaches a cluster that its caller did not name)")
	rate := flag.Float64("rate", 20, "requests per second")
	dur := flag.Duration("duration", 10*time.Minute, "total run time")
	warm := flag.Duration("warmup", 2*time.Minute, "excluded from results")
	tokenFile := flag.String("token-file", "", "file with a bearer token; read again for every request, so a script can refresh it during a long run")
	bodyFile := flag.String("body-file", "", "file with the JSON request body")
	bodyFile2 := flag.String("body-file2", "", "optional second body: requests alternate, and each cohort gets its own percentiles")
	answersFile := flag.String("answers-file", "", "optional: one JSON line per measured request (status, model, content)")
	statsFile := flag.String("stats-file", "", "optional: write a JSON document of the totals, status counts, percentiles and sender schedule")
	timeout := flag.Duration("timeout", 0, "per-request timeout; 0 waits without a limit (as before)")
	shortClose := flag.Bool("short-close", false, "close TCP connections with RST (SO_LINGER 0) so TIME_WAIT sockets do not use up the ephemeral ports when the server closes after each response (the mock model server is HTTP/1.0)")
	mcp := flag.Bool("mcp", false, "the requests are MCP calls: an HTTP 200 whose answer is a JSON-RPC error or a tool result with isError is an error")
	sessionHeader := flag.String("session-header", "", "if set, send a unique value <session-prefix>-<n> in this header for each measured request (the warm-up sends none)")
	sessionPrefix := flag.String("session-prefix", "", "prefix for -session-header")
	mcpSessionFile := flag.String("mcp-session-file", "", "optional: read the Mcp-Session-Id header from this file for each request")
	maxInFlight := flag.Int("max-in-flight", 0, "maximum requests in flight; a measured request that arrives while the limit is reached is skipped and counted in sender.skipped (0 = no limit)")
	sessionsFile := flag.String("sessions-file", "", "optional: write the 16 hex character session hash (SHA-256 prefix), the dispatch time (RFC 3339 UTC with milliseconds) and the HTTP result (0 for no HTTP answer), tab-separated, of each measured request actually dispatched, one per line")
	var extra headers
	flag.Var(&extra, "header", "extra request header, Name: value (repeatable)")
	flag.Parse()
	if *url == "" {
		fmt.Fprintln(os.Stderr, "load: -url is required (the endpoint of the cluster under test, for example http://<host>:<port>/v1/chat/completions)")
		os.Exit(2)
	}
	if *sessionHeader != "" && *sessionPrefix == "" {
		fmt.Fprintln(os.Stderr, "load: -session-header needs -session-prefix")
		os.Exit(2)
	}
	var bodies [][]byte
	for _, f := range []string{*bodyFile, *bodyFile2} {
		if f == "" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		bodies = append(bodies, b)
	}
	var answers *os.File
	if *answersFile != "" {
		f, err := os.Create(*answersFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		defer f.Close()
		answers = f
	}
	// A pooled transport with many idle connections per host: the default of 2 closes connections at high rates,
	// and the closed connections use up the ephemeral ports of the sender pod. The pool lets a request reuse an
	// idle connection when the server keeps it open.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 4096
	transport.MaxIdleConnsPerHost = 1024
	transport.IdleConnTimeout = 90 * time.Second
	if *shortClose {
		dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := dialer.DialContext(ctx, network, addr)
			if err == nil {
				if tc, ok := c.(*net.TCPConn); ok {
					_ = tc.SetLinger(0)
				}
			}
			return c, err
		}
	}
	var sessions *os.File
	var sessionsW *bufio.Writer
	if *sessionsFile != "" {
		f, err := os.Create(*sessionsFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		sessions = f
		sessionsW = bufio.NewWriter(f)
	}
	client := &http.Client{Transport: transport}
	if *timeout > 0 {
		client.Timeout = *timeout
	}
	var mu sync.Mutex
	var sem chan struct{}
	if *maxInFlight > 0 {
		sem = make(chan struct{}, *maxInFlight)
	}
	var skipped atomic.Int64
	lat := make([][]float64, len(bodies))
	offered, completed, errs := make([]int, len(bodies)), make([]int, len(bodies)), make([]int, len(bodies))
	statuses := map[int]int{}
	causes := map[string]int{}
	var wg sync.WaitGroup
	start := time.Now()
	interval := time.Duration(float64(time.Second) / *rate)
	tick := time.NewTicker(interval)
	defer tick.Stop()
	// SIGTERM or SIGINT ends sending early (a test script whose event is over); requests in flight finish and the
	// results are written as after the full duration.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	stop := make(chan struct{})
	go func() { <-sig; close(stop) }()
	i := 0
	sessionSeq := 0
	sender := runSchedule(start, interval, *dur, *warm, stop, tick.C, time.Now, func(scheduled, sent time.Time, measured bool) {
		cohort := i % len(bodies)
		body := bodyFor(i, bodies)
		i++
		if sem != nil {
			select {
			case sem <- struct{}{}:
			default:
				if measured {
					skipped.Add(1)
				}
				return
			}
		}
		sessionID := ""
		sessionHash := ""
		var sessionTime time.Time
		if measured {
			offered[cohort]++
			if *sessionHeader != "" {
				sessionID = fmt.Sprintf("%s-%d", *sessionPrefix, sessionSeq)
				sessionSeq++
				if sessionsW != nil {
					h := sha256.Sum256([]byte(sessionID))
					sessionHash = fmt.Sprintf("%x", h[:8])
					// The dispatch time is the tick time the sender used for this request; the result (HTTP status or
					// 0 for no answer) is written with it after the request returns.
					sessionTime = sent
				}
			}
		}
		spec := requestSpec{url: *url, body: body, tokenFile: *tokenFile, headers: extra, mcp: *mcp,
			sessionHeader: *sessionHeader, sessionID: sessionID, mcpSessionFile: *mcpSessionFile, scheduled: scheduled}
		wg.Add(1)
		go func(sent time.Time, cohort int, measured bool, sessionHash string, sessionTime time.Time, spec requestSpec) {
			defer wg.Done()
			if sem != nil {
				defer func() { <-sem }()
			}
			ok, status, ms, rest, cause := doRequest(client, spec)
			mu.Lock()
			defer mu.Unlock()
			if !measured {
				return
			}
			if sessionsW != nil && sessionHash != "" {
				fmt.Fprintln(sessionsW, sessionLine(sessionHash, sessionTime, status, ok))
			}
			statuses[status]++
			if answers != nil {
				fmt.Fprintln(answers, answerLine(status, rest))
			}
			if ok {
				completed[cohort]++
				lat[cohort] = append(lat[cohort], ms)
			} else {
				errs[cohort]++
				causes[cause]++
			}
		}(scheduled, cohort, measured, sessionHash, sessionTime, spec)
	})
	wg.Wait()
	if n := skipped.Load(); n > 0 {
		sender.Skipped = int(n)
		sender.Sustained = false
	}
	sender.Dispatched = sender.Offered - sender.Skipped
	measuredSeconds := (*dur - *warm).Seconds()
	if measuredSeconds <= 0 {
		measuredSeconds = dur.Seconds()
	}
	if measuredSeconds > 0 {
		sender.AchievedRate = float64(sender.Dispatched) / measuredSeconds
	}
	if sessionsW != nil {
		if err := sessionsW.Flush(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if err := sessions.Close(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	// stderr, so the one result line per cohort on stdout keeps its format for test/bench.sh
	if l := causeSummary(causes, 5); l != "" {
		fmt.Fprintln(os.Stderr, l)
	}
	for c := range bodies {
		p := percentiles(lat[c])
		prefix := ""
		if len(bodies) > 1 {
			prefix = fmt.Sprintf("cohort%d ", c+1)
		}
		fmt.Printf("%sp50=%.1fms p95=%.1fms p99=%.1fms offered=%d completed=%d errors=%d\n", prefix, p[50], p[95], p[99], offered[c], completed[c], errs[c])
	}
	if *statsFile != "" {
		doc := statsOf(offered, completed, errs, lat, statuses, sender)
		b, err := json.Marshal(doc)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if err := os.WriteFile(*statsFile, append(b, '\n'), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
}
