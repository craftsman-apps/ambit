package console

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The query-cost check of the Sessions API (package P2, design 2.5). Like TestQueryCost (savings_bench_test.go) it is switched on
// by AMBIT_SAVINGS_BENCH=1 and CI does not run it by default; it takes minutes and a few GB of disk:
//
//	AMBIT_SAVINGS_BENCH=1 AMBIT_TEST_CLICKHOUSE_ADDR=... AMBIT_TEST_CLICKHOUSE_USER=... AMBIT_TEST_CLICKHOUSE_PASSWORD=... \
//	AMBIT_TEST_OTEL_LOGS_DDL=<SHOW CREATE TABLE otel_logs> go test ./internal/console -run TestSessionsQueryCost -v -timeout 90m
//
// (test/stepsavings.sh runs it in the ClickHouse pod with SAVINGS_BENCH=1.) It seeds otel_logs through the real insert path, so the
// materialized view fills ambit_steps_v1, for 7 days of AMBIT_STEPS_BENCH_PER_DAY calls each (default 1,000,000: 1 million calls in the
// last 24 hours and 7 million in the last 7 days), then asks the API for the list of each grouping (24 hours and 7 days) and for the
// replay of a session of 2,000 steps. It fails above the limits below, which are the numbers of design 2.5 (the chart's ClickHouse,
// 2,048 MiB of memory since 0.9.0, 1,536 MiB before); the 7-day list for the actor grouping is the one that decides whether a rollup table is needed.
//
// The seed: 1,500 actors (two thirds people, a eighth agents, the rest keys), each working in up to 3 bursts a day of 45 minutes, so
// a session has about 200 steps; 55% model calls, 45% tool calls; 70% of model calls and 30% of tool calls carry a session ID;
// 3% of the calls are refused and 2% failed; 5 servers, 30 tools, 8 models of 4 providers. One more agent, "heavy-agent", makes 2,000
// calls in one session in the last 24 hours (the replay).
const (
	benchList24hActor = 1500 * time.Millisecond // design 2.5: "0.3 to 1.5 s"
	benchList7dActor  = 8 * time.Second         // "2 to 8 s": over this, stop and build the rollup table (ask the coordinator first)
	benchList24hOther = 2 * time.Second         // "0.5 to 2 s", for the groupings that are not in the sort order
	benchList7dOther  = 8 * time.Second         // not in the design's table: the same limit as the actor grouping
	benchReplay       = 300 * time.Millisecond  // "under 0.3 s"
	benchList30d      = 20 * time.Second        // not in the design: the longest period the API allows, for the groupings that are in the sort order or not
	benchMemoryMax    = 600 << 20               // any list: the chart's ClickHouse (2,048 MiB) stops a query at about 1.6 GiB, which includes its caches and code
	benchMemoryOther  = 150 << 20               // "up to about 150 MB of memory" (24 h, not in the sort order); read from system.query_log when the test user may
)

// stepsSeedSQL writes n records of one day-slice (the 24 hours that start at epoch): rows offset..offset+n of perDay.
func stepsSeedSQL(epoch int64, daySeed, offset, n int) string {
	return fmt.Sprintf(`INSERT INTO otel_logs (Timestamp, LogAttributes)
WITH number + %[3]d AS i, cityHash64(i, 11) %% 1500 AS u, cityHash64(i, 12) %% 3 AS k, cityHash64(u, k, %[2]d) AS bh,
     (bh %% 72000) + (cityHash64(i, 13) %% 2700) AS sec, cityHash64(i) AS h, i %% 20 < 11 AS is_llm,
     multiIf(u < 1000, concat('user', toString(u), '@example.com'), concat('user', toString(u %% 1000), '@example.com')) AS email,
     if(u >= 1000 AND u < 1200, concat('agent-', toString(u)), '') AS agent,
     if(u >= 1200, concat('k', leftPad(toString(u), 11, 'a')), '') AS key,
     substring(hex(bh), 1, 16) AS sess
SELECT toDateTime64(%[1]d, 9, 'UTC') + toIntervalSecond(sec) + toIntervalMillisecond(i %% 1000),
  map(
    'jwt.email', email, 'jwt.sub', concat('sub-', toString(u)), 'jwt.groups', '["eng"]', 'ambit.identity', if(key != '', 'key', 'jwt'), 'ambit.accessMode', 'enforce',
    'http.status', multiIf(h %% 100 < 3, '403', h %% 100 < 5, '502', '200'), 'http.response.status_code', multiIf(h %% 100 < 3, '403', h %% 100 < 5, '502', '200'),
    'error', multiIf(h %% 100 < 3, 'unauthorized', h %% 100 < 5, 'upstream failed', ''), 'ambit.refusal', if(h %% 100 < 3, 'no-rule', ''),
    'duration', concat(toString(h %% 3000), 'ms'), 'route', if(is_llm, 'ambit/llm', 'ambit/mcp'), 'protocol', if(is_llm, 'llm', 'mcp'),
    'gen_ai.request.model', if(is_llm, concat(arrayElement(['openai','anthropic','google','mistral'], 1 + (i %% 4)), '/model-', toString(i %% 8)), ''),
    'gen_ai.usage.input_tokens', if(is_llm, toString(500 + h %% 30000), ''), 'gen_ai.usage.output_tokens', if(is_llm, toString(50 + h %% 2000), ''),
    'mcp.method.name', if(is_llm, '', 'tools/call'), 'mcp.target', if(is_llm, '', arrayElement(['github','crm','jira','kubectl','search'], 1 + (i %% 5))),
    'gen_ai.tool.name', if(is_llm, '', concat('tool_', toString(i %% 30))),
    'ambit.agent', agent, 'ambit.key_id', key, 'ambit.ingress', if(i %% 7 = 0, 'public', ''), 'ambit.call_id', if(is_llm, '', concat('c_', hex(h))),
    'ambit.session.client', if(is_llm AND i %% 10 < 7, sess, ''), 'ambit.session.mcp', if(NOT is_llm AND i %% 10 < 3, sess, ''), 'ambit.request_bytes', toString(200 + h %% 5000)
  )
FROM numbers(%[4]d)`, epoch, daySeed, offset, n)
}

// stepsGuardSeedSQL writes the guard's records for the same slice as stepsSeedSQL: one record (masking, compression, withheld or
// injection) for about one tool call in nine, with the call's ID and the caller's email, the way the guard writes them (ServiceName
// "ambit-guard", the kind in ambit.kind). They are not calls: the view does not take them; the card fields read them.
func stepsGuardSeedSQL(epoch int64, daySeed, offset, n int) string {
	return fmt.Sprintf(`INSERT INTO otel_logs (Timestamp, ServiceName, LogAttributes)
WITH number + %[3]d AS i, cityHash64(i, 11) %% 1500 AS u, cityHash64(i, 12) %% 3 AS k, cityHash64(u, k, %[2]d) AS bh,
     (bh %% 72000) + (cityHash64(i, 13) %% 2700) AS sec, cityHash64(i) AS h,
     multiIf(u < 1000, concat('user', toString(u), '@example.com'), concat('user', toString(u %% 1000), '@example.com')) AS email
SELECT toDateTime64(%[1]d, 9, 'UTC') + toIntervalSecond(sec) + toIntervalMillisecond(i %% 1000) + toIntervalSecond(3), 'ambit-guard',
  map('ambit.kind', arrayElement(['masking', 'compression', 'withheld', 'injection'], 1 + cityHash64(i, 14) %% 4), 'jwt.email', email,
      'ambit.call_id', concat('c_', hex(h)), 'mcp.target', 'github')
FROM numbers(%[4]d) WHERE i %% 20 = 11`, epoch, daySeed, offset, n)
}

// waitForMerges returns when no merge of this database has run for 10 seconds, or after 20 minutes (the measurement then goes on).
func waitForMerges(t *testing.T, a *Audit) {
	t.Helper()
	idle := 0
	for deadline := time.Now().Add(20 * time.Minute); idle < 5 && time.Now().Before(deadline); time.Sleep(2 * time.Second) {
		var n uint64
		if err := a.DB.QueryRowContext(context.Background(), "SELECT count() FROM system.merges WHERE database = currentDatabase()").Scan(&n); err != nil {
			t.Logf("system.merges is not readable by this user (%v): the measurement starts at once", err)
			return
		}
		if n == 0 {
			idle++
		} else {
			idle = 0
		}
	}
}

// serverMemory is the MemoryTracking of the whole ClickHouse server (system.metrics): the memory that its limit counts. It is 0 when it cannot be read.
func serverMemory(ctx context.Context, a *Audit) uint64 {
	var v uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT toUInt64(value) FROM system.metrics WHERE metric = 'MemoryTracking'").Scan(&v); err != nil {
		return 0
	}
	return v
}

func medianOf(d []time.Duration) time.Duration {
	s := slices.Clone(d)
	slices.Sort(s)
	return s[len(s)/2]
}

func seedStepsBench(t *testing.T, a *Audit) {
	t.Helper()
	ctx := context.Background()
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil { // every seeded record goes through the view
		t.Fatal(err)
	}
	perDay, block := envInt("AMBIT_STEPS_BENCH_PER_DAY", 1_000_000), 5_000
	now := time.Now().UTC().Truncate(time.Second)
	start := time.Now()
	for d := 6; d >= 0; d-- { // day slice d covers [now-(d+1)*24h, now-d*24h)
		epoch := now.Add(-time.Duration(d+1) * 24 * time.Hour).Unix()
		for off := 0; off < perDay; off += block {
			if _, err := a.DB.ExecContext(ctx, stepsSeedSQL(epoch, d+1, off, min(block, perDay-off))); err != nil {
				t.Fatalf("seed day %d +%d: %v", d, off, err)
			}
			if _, err := a.DB.ExecContext(ctx, stepsGuardSeedSQL(epoch, d+1, off, min(block, perDay-off))); err != nil {
				t.Fatalf("seed guard records day %d +%d: %v", d, off, err)
			}
		}
	}
	// the replay's session: 2,000 calls, one a second, one client session, in the last 24 hours
	heavy := now.Add(-2 * time.Hour)
	if _, err := a.DB.ExecContext(ctx, fmt.Sprintf(`INSERT INTO otel_logs (Timestamp, LogAttributes)
SELECT toDateTime64(%d, 9, 'UTC') + toIntervalSecond(number), map('jwt.email', 'heavy@example.com', 'ambit.agent', 'heavy-agent', 'ambit.identity', 'key', 'ambit.accessMode', 'enforce',
  'http.status', '200', 'route', 'ambit/mcp', 'protocol', 'mcp', 'mcp.method.name', 'tools/call', 'mcp.target', 'github', 'gen_ai.tool.name', concat('tool_', toString(number %% 30)),
  'ambit.call_id', concat('c_heavy', toString(number)), 'ambit.session.mcp', 'heavyheavy000001')
FROM numbers(2000)`, heavy.Unix())); err != nil {
		t.Fatal(err)
	}
	// a session that lasts 6 days (review of PR 746, F1): one client session ID that a bot sends on every call, one tool call every 3 minutes
	// until an hour ago, one call in nine with a guard record. It is on page 1 of every list (it ended in the last hour), so the time
	// range of the card fields' query is 6 days long, whatever the other sessions of the page are.
	long := now.Add(-time.Hour - 6*24*time.Hour)
	if _, err := a.DB.ExecContext(ctx, fmt.Sprintf(`INSERT INTO otel_logs (Timestamp, LogAttributes)
SELECT toDateTime64(%d, 9, 'UTC') + toIntervalSecond(number * 180), map('jwt.email', 'long@example.com', 'ambit.agent', 'long-agent', 'ambit.identity', 'key', 'ambit.accessMode', 'enforce',
  'http.status', '200', 'route', 'ambit/mcp', 'protocol', 'mcp', 'mcp.method.name', 'tools/call', 'mcp.target', 'github', 'gen_ai.tool.name', concat('tool_', toString(number %% 30)),
  'ambit.call_id', concat('c_long', toString(number)), 'ambit.session.mcp', 'longlong00000001')
FROM numbers(%d)`, long.Unix(), 6*24*20)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, fmt.Sprintf(`INSERT INTO otel_logs (Timestamp, ServiceName, LogAttributes)
SELECT toDateTime64(%d, 9, 'UTC') + toIntervalSecond(number * 180 + 3), 'ambit-guard',
  map('ambit.kind', arrayElement(['masking', 'compression', 'withheld', 'injection'], 1 + number %% 4), 'jwt.email', 'long@example.com', 'ambit.call_id', concat('c_long', toString(number)), 'mcp.target', 'github')
FROM numbers(%d) WHERE number %% 9 = 0`, long.Unix(), 6*24*20)); err != nil {
		t.Fatal(err)
	}
	t.Logf("seeded %d records (and 2,000 of the heavy session, 2,880 of the 6-day session) in %v", 7*perDay, time.Since(start).Round(time.Second))
}

// seedStepsCron adds the actor that is hardest for the list: "cron-agent" runs every hour for 30 days, each run 1,000 calls in 1,000
// seconds, with no session ID, so it has 720 cuts and 720,000 steps. Skipped when the database has it.
func seedStepsCron(t *testing.T, a *Audit) {
	t.Helper()
	ctx := context.Background()
	var n uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM otel_logs WHERE LogAttributes['ambit.agent'] = 'cron-agent'").Scan(&n); err != nil || n > 0 {
		return
	}
	first := time.Now().UTC().Add(-30 * 24 * time.Hour).Truncate(time.Hour).Unix()
	for off := 0; off < 720_000; off += 60_000 {
		if _, err := a.DB.ExecContext(ctx, fmt.Sprintf(`INSERT INTO otel_logs (Timestamp, LogAttributes)
WITH number + %d AS i
SELECT toDateTime64(%d, 9, 'UTC') + toIntervalSecond(intDiv(i, 1000) * 3600 + i %% 1000),
  map('jwt.email', 'cron@example.com', 'ambit.agent', 'cron-agent', 'ambit.identity', 'key', 'ambit.accessMode', 'enforce',
  'http.status', '200', 'route', 'ambit/mcp', 'protocol', 'mcp', 'mcp.method.name', 'tools/call', 'mcp.target', 'github', 'gen_ai.tool.name', concat('tool_', toString(i %% 30)),
  'ambit.call_id', concat('c_cron', toString(i)))
FROM numbers(60000)`, off, first)); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("seeded 720,000 steps of cron-agent (720 runs, no session ID)")
}

func TestSessionsQueryCost(t *testing.T) {
	if os.Getenv("AMBIT_SAVINGS_BENCH") != "1" {
		t.Skip("AMBIT_SAVINGS_BENCH is not 1")
	}
	// AMBIT_STEPS_BENCH_SEEDED=1 measures a database that an earlier run seeded (AMBIT_STEPS_BENCH_SEED_ONLY=1): a small ClickHouse needs
	// more memory for the seeding (merges of the parts of 7 million records) than the queries need, so the two can run in two steps.
	var a *Audit
	ctx := context.Background()
	if os.Getenv("AMBIT_STEPS_BENCH_SEEDED") == "1" {
		a = OpenAudit(ClickHouse{Addr: os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR"), User: os.Getenv("AMBIT_TEST_CLICKHOUSE_USER"), Password: os.Getenv("AMBIT_TEST_CLICKHOUSE_PASSWORD"), Database: "steps_bench"})
		t.Cleanup(func() { a.DB.Close() })
		seedStepsCron(t, a)
	} else {
		a = clickhouseTestDB(t, "steps_bench")
		seedStepsBench(t, a)
		waitForMerges(t, a) // the merges of 7 million records, then the insert of the cron agent
		seedStepsCron(t, a)
		if os.Getenv("AMBIT_STEPS_BENCH_SEED_ONLY") == "1" {
			return
		}
	}
	waitForMerges(t, a) // the seed has thousands of small parts: the merges that follow use memory and disk that the queries below would share
	var rows, bytes uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count(), sum(bytes_on_disk) FROM system.parts WHERE database = currentDatabase() AND table = '"+stepsTable+"' AND active").Scan(&rows, &bytes); err == nil {
		t.Logf("%s: %d bytes on disk (system.parts)", stepsTable, bytes)
	}
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&rows); err == nil {
		t.Logf("%s: %d rows", stepsTable, rows)
	}
	benchStart := time.Now().Add(-2 * time.Second)
	t.Logf("MEMORY the server holds %d bytes (MemoryTracking) when the queries start, with the seed merged and no query running", serverMemory(ctx, a))
	mux := stepsMux(a)
	// The queries that a request runs (a list: the list query, for provider, server and tool also the detail query, and the query of the card
	// fields; a replay: one) are found again in system.query_log by the time they ended: it is inside the time of the request. A request that
	// fails runs fewer queries, and the others keep their own.
	// base and peak are the MemoryTracking of the whole server (system.metrics: the caches, the code, the merges and every query that runs) before
	// the request and the highest value seen while it ran (a sample every 50 ms). A query that ClickHouse stops at its total memory limit
	// (issue 816) has little memory of its own: the baseline says what the rest of the server held.
	type window struct {
		name       string
		from, to   time.Time
		base, peak uint64
	}
	var windows []window
	stopped := 0 // requests that did not answer 200
	track := func(name string, f func()) {
		base := serverMemory(ctx, a)
		stop, peak := make(chan struct{}), make(chan uint64)
		go func() {
			hi := base
			for tick := time.NewTicker(50 * time.Millisecond); ; {
				select {
				case <-tick.C:
					hi = max(hi, serverMemory(ctx, a))
				case <-stop:
					tick.Stop()
					peak <- hi
					return
				}
			}
		}()
		t0 := time.Now()
		f()
		end := time.Now()
		close(stop)
		windows = append(windows, window{name, t0, end, base, <-peak})
	}
	timed := track
	get := func(path, comment string) (d time.Duration, n int) {
		track(comment, func() {
			r := httptest.NewRequest("GET", path, nil)
			rec := httptest.NewRecorder()
			t0 := time.Now()
			mux.ServeHTTP(rec, r)
			if rec.Code != http.StatusOK {
				stopped++
				t.Errorf("%s: %d %s (MemoryTracking of the server just after: %d bytes)", path, rec.Code, rec.Body, serverMemory(ctx, a)) // the other cases are measured all the same
				d, n = time.Hour, 0
				return
			}
			if strings.Contains(rec.Body.String(), `"cardFieldsMissing":true`) {
				t.Errorf("RESULT %s: the card fields were not read (the page query failed or ran over %d s)", path, sessionsPageSeconds)
			}
			d, n = time.Since(t0), rec.Body.Len()
		})
		return d, n
	}
	type result struct {
		name  string
		d     []time.Duration
		limit time.Duration
	}
	var results []result
	for _, period := range []string{"24h", "7d", "30d"} {
		for _, by := range []string{"agent-run", "person", "agent", "key", "client-session", "provider", "server", "tool"} {
			if period == "30d" && slices.Contains([]string{"provider", "server", "tool"}, by) {
				continue // at most 7 days
			}
			limit := benchList24hOther
			switch {
			case by == "agent-run" && period == "24h":
				limit = benchList24hActor
			case period == "7d":
				limit = benchList7dActor // = benchList7dOther
			case period == "30d":
				limit = benchList30d
			}
			var ds []time.Duration
			for i := 0; i < 3; i++ { // the first run is cold
				d, n := get("/api/sessions?period="+period+"&by="+by+"&limit=200", fmt.Sprintf("steps-%s-%s-%d", period, by, i))
				ds = append(ds, d)
				if i == 0 {
					t.Logf("list %s by %s: %v (cold), %d bytes", period, by, d.Round(time.Millisecond), n)
				}
			}
			results = append(results, result{"list " + period + " by " + by, ds, limit})
		}
	}
	// provider, server and tool for 7 days again, with what the console offers on them: a search and an outcome, the filters on one step, and the
	// CSV (up to 10,000 sessions: the first query, then the detail queries one after another). Each is a request of its own with the limits of the list.
	for _, by := range []string{"provider", "server", "tool"} {
		for _, c := range []struct{ name, query string }{
			{"search", "&q=user1&outcome=refused&limit=200"},
			{"step filters", "&server=github&reason=no-rule&limit=200"},
			{"csv", "&format=csv"},
		} {
			var ds []time.Duration
			for i := 0; i < 3; i++ {
				d, n := get("/api/sessions?period=7d&by="+by+c.query, fmt.Sprintf("steps-7d-%s-%s-%d", by, strings.ReplaceAll(c.name, " ", "-"), i))
				ds = append(ds, d)
				if i == 0 {
					t.Logf("list 7d by %s, %s: %v (cold), %d bytes", by, c.name, d.Round(time.Millisecond), n)
				}
			}
			results = append(results, result{"list 7d by " + by + ", " + c.name, ds, benchList7dOther})
		}
	}
	// Three administrators export the CSV by tool at the same time, and another person opens a list of 24 hours in the meantime (issue 816, part 2).
	// With 3 slots every export runs its detail queries at once (3 of the 10 connections each, so the three hold 9); with 1 slot (exportSlots, the
	// default) the second and the third wait. The probe is the time of the list of the other person and the highest memory of the server.
	for _, slots := range []int{3, 1} {
		saved := wideExports
		wideExports = make(exportSlots, slots)
		var mu sync.Mutex
		var exportTimes, probeTimes []time.Duration
		failed := 0
		timed(fmt.Sprintf("steps-exports-%d-slots", slots), func() {
			var wg sync.WaitGroup
			done := make(chan struct{})
			for i := 0; i < 3; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					rec, t0 := httptest.NewRecorder(), time.Now()
					mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/sessions?period=7d&by=tool&format=csv", nil))
					mu.Lock()
					defer mu.Unlock()
					exportTimes = append(exportTimes, time.Since(t0))
					if rec.Code != http.StatusOK {
						failed++
					}
				}()
			}
			go func() { wg.Wait(); close(done) }()
			time.Sleep(500 * time.Millisecond)
			for probing := true; probing; {
				select {
				case <-done:
					probing = false
				default:
					rec, t0 := httptest.NewRecorder(), time.Now()
					mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/sessions?period=24h&by=person&limit=50", nil))
					mu.Lock()
					probeTimes = append(probeTimes, time.Since(t0))
					if rec.Code != http.StatusOK {
						failed++
					}
					mu.Unlock()
				}
			}
		})
		w := windows[len(windows)-1]
		slices.Sort(exportTimes)
		slices.Sort(probeTimes)
		if len(probeTimes) == 0 {
			probeTimes = []time.Duration{0}
		}
		t.Logf("EXPORTS %d slots: 3 exports took %v; %d lists of the other person took at most %v (median %v); %d requests did not answer 200; server memory before %d, highest %d",
			slots, exportTimes, len(probeTimes), probeTimes[len(probeTimes)-1].Round(time.Millisecond), medianOf(probeTimes).Round(time.Millisecond), failed, w.base, w.peak)
		stopped += failed
		wideExports = saved
	}
	// the session of 6 days is in the list of 7 days with all its steps and its guard records (one call in nine); a list of 24 hours has
	// the part of it that is in those 24 hours (a session is cut at the period), so the page query of that list reads 24 hours for it
	var long6 SessionsAnswer
	timed("steps-long-list", func() {
		long6 = getJSON[SessionsAnswer](t, mux, "/api/sessions?period=7d&by=agent&q=long-agent&limit=10", 200)
	})
	var longRow *SessionRow
	for i := range long6.Sessions {
		if long6.Sessions[i].Value == "long-agent" {
			longRow = &long6.Sessions[i]
		}
	}
	if longRow == nil || longRow.Steps != 6*24*20 || longRow.Guard == nil || longRow.Guard.Masked+longRow.Guard.Withheld+longRow.Guard.Injection+longRow.Guard.Compressed != 320 {
		t.Fatalf("the session of 6 days: %+v", longRow)
	}
	// the replay of the session of 2,000 steps, by its address from the list
	var list SessionsAnswer
	timed("steps-heavy-list", func() { list = getJSON[SessionsAnswer](t, mux, "/api/sessions?period=24h&q=heavy-agent&limit=5", 200) })
	if len(list.Sessions) != 1 || list.Sessions[0].Steps != 2000 {
		t.Fatalf("the heavy session: %+v", list.Sessions)
	}
	var ds []time.Duration
	for i := 0; i < 3; i++ {
		d, n := get(list.Sessions[0].Address, fmt.Sprintf("steps-replay-%d", i))
		ds = append(ds, d)
		if i == 0 {
			t.Logf("replay of 2,000 steps: %v (cold), %d bytes", d.Round(time.Millisecond), n)
		}
	}
	results = append(results, result{"replay of 2,000 steps", ds, benchReplay})
	// the replay of a session of the cron agent that is 6 days old (its steps and guard records are read between its first and last step)
	t6 := time.Now().UTC().Add(-6 * 24 * time.Hour).Truncate(time.Hour) // the runs start on the hour
	var old6 SessionsAnswer
	timed("steps-old-list", func() {
		old6 = getJSON[SessionsAnswer](t, mux, "/api/sessions?from="+t6.Format(time.RFC3339)+"&to="+t6.Add(2*time.Hour).Format(time.RFC3339)+"&q=cron-agent&limit=5", 200)
	})
	if len(old6.Sessions) == 0 || old6.Sessions[0].Steps < 500 {
		t.Fatalf("the old session: %+v", old6.Sessions)
	}
	ds = nil
	for i := 0; i < 3; i++ {
		d, n := get(old6.Sessions[0].Address, fmt.Sprintf("steps-old-replay-%d", i))
		ds = append(ds, d)
		if i == 0 {
			t.Logf("replay of a session 6 days old (%d steps): %v (cold), %d bytes", old6.Sessions[0].Steps, d.Round(time.Millisecond), n)
		}
	}
	results = append(results, result{"replay of a session 6 days old", ds, benchReplay})
	// provider, server and tool: the two queries of the list give what the query of the release before gave (steps_wide_clickhouse_test.go), on this seed
	// (a limit of 200 sessions, 7 days). The reference query is the one that was over its limits, so when ClickHouse stops it the check is skipped.
	cmpTo := time.Now().UTC()
	for _, by := range []string{"provider", "server", "tool"} {
		g := sessionGroups[by]
		var got []SessionRow
		var gotMore bool
		var err error
		timed("steps-compare-"+by, func() {
			got, gotMore, err = a.sessions(ctx, by, g, cmpTo.Add(-7*24*time.Hour), cmpTo, "", "", sessionFilter{}, 200, 0)
		})
		if err != nil {
			t.Errorf("RESULT list 7 days by %s: %v", by, err)
			continue
		}
		want, wantMore, err := refWideSessions(a, by, g, cmpTo.Add(-7*24*time.Hour), cmpTo, "", "", sessionFilter{}, 200, 0)
		if err != nil {
			t.Logf("RESULT the reference list 7 days by %s did not run (%v): not compared", by, err)
			continue
		}
		if d := sameSessions(got, want); d != "" || gotMore != wantMore {
			t.Errorf("RESULT list 7 days by %s differs from the reference: more %v (want %v); %s", by, gotMore, wantMore, d)
		} else {
			t.Logf("RESULT list 7 days by %s: the same %d sessions as the reference query", by, len(got))
		}
	}
	for _, r := range results {
		m := medianOf(r.d)
		t.Logf("RESULT %-34s median %7v  runs %v  limit %v", r.name, m.Round(time.Millisecond), r.d, r.limit)
		if m > r.limit {
			t.Errorf("RESULT %s: median %v is over the limit %v (design 2.5)", r.name, m.Round(time.Millisecond), r.limit)
		}
	}
	// rows read and memory of each query, when the test user may read the query log
	if _, err := a.DB.ExecContext(ctx, "SYSTEM FLUSH LOGS"); err != nil {
		t.Logf("system.query_log is not readable by this user (%v): the memory limit is not checked; test/stepsavings.sh prints the numbers", err)
		return
	}
	qr, err := a.DB.QueryContext(ctx, `SELECT log_comment, toUnixTimestamp64Micro(event_time_microseconds), read_rows, read_bytes, memory_usage FROM system.query_log
WHERE type = 'QueryFinish' AND log_comment IN ('ambit-sessions-list', 'ambit-sessions-detail', 'ambit-sessions-page', 'ambit-sessions-replay') AND query LIKE '%`+stepsTable+`%' AND event_time >= toDateTime(`+strconv.FormatInt(benchStart.Unix(), 10)+`)
  AND query NOT LIKE '%WHERE ts = %' ORDER BY event_time_microseconds`)
	if err != nil {
		t.Logf("system.query_log: %v", err)
		return
	}
	defer qr.Close()
	suffix := map[string]string{"ambit-sessions-list": "", "ambit-sessions-replay": "", "ambit-sessions-detail": "-detail", "ambit-sessions-page": "-page"}
	unmatched, unmatchedMem, matched := 0, uint64(0), 0
	defer func() {
		t.Logf("QUERYLOG %d lines matched a request; %d lines matched none (the reference queries and the seeding: not checked; the most memory of them %d bytes)", matched, unmatched, unmatchedMem)
	}()
	for qr.Next() {
		var comment string
		var at int64
		var rr, rb, mem uint64
		_ = qr.Scan(&comment, &at, &rr, &rb, &mem)
		i := slices.IndexFunc(windows, func(w window) bool { return !time.UnixMicro(at).Before(w.from) && !time.UnixMicro(at).After(w.to) })
		if i < 0 { // not a request of this test (the reference query of the comparison, a query of the seeding): its memory is not checked
			unmatched++
			unmatchedMem = max(unmatchedMem, mem)
			continue
		}
		matched++
		c := windows[i].name + suffix[comment]
		t.Logf("QUERYLOG %-36s read_rows %9d read_bytes %11d memory %11d  server before %11d, highest %11d", c, rr, rb, mem, windows[i].base, windows[i].peak)
		if mem > benchMemoryMax {
			t.Errorf("QUERYLOG %s: %d bytes of memory, over %d", c, mem, benchMemoryMax)
		}
		if mem > benchMemoryOther && !strings.HasSuffix(c, "-page") && (strings.HasPrefix(c, "steps-24h-server-") || strings.HasPrefix(c, "steps-24h-tool-") || strings.HasPrefix(c, "steps-24h-provider-")) {
			t.Errorf("QUERYLOG %s: %d bytes of memory, over the %d of design 2.5", c, mem, benchMemoryOther)
		}
	}
	if err := qr.Err(); err != nil {
		t.Logf("system.query_log: %v", err)
	}
	// the queries that ClickHouse stopped at its memory limit (code 241), with the memory of the server before the request and at its highest
	er, err := a.DB.QueryContext(ctx, `SELECT log_comment, toUnixTimestamp64Micro(event_time_microseconds), memory_usage, query_duration_ms FROM system.query_log
WHERE type = 'ExceptionWhileProcessing' AND exception_code = 241 AND query LIKE '%`+stepsTable+`%' AND event_time >= toDateTime(`+strconv.FormatInt(benchStart.Unix(), 10)+`) ORDER BY event_time_microseconds`)
	if err != nil {
		t.Logf("system.query_log: %v", err)
		return
	}
	defer er.Close()
	memoryStops := 0
	for er.Next() {
		var comment string
		var at int64
		var mem, ms uint64
		_ = er.Scan(&comment, &at, &mem, &ms)
		memoryStops++
		name := "(not a request of this test)"
		if i := slices.IndexFunc(windows, func(w window) bool { return !time.UnixMicro(at).Before(w.from) && !time.UnixMicro(at).After(w.to) }); i >= 0 {
			name = fmt.Sprintf("%s: server before %d, highest %d", windows[i].name, windows[i].base, windows[i].peak)
		}
		t.Logf("STOPPED %s query %s after %d ms, with %d bytes of its own: %s", comment, time.UnixMicro(at).UTC().Format("15:04:05.000"), ms, mem, name)
	}
	t.Logf("STOPPED %d requests did not answer 200; ClickHouse stopped %d queries at its total memory limit (code 241) in this run", stopped, memoryStops)
}

// TestStepsBackfillCost measures the one-time copy on the database that TestSessionsQueryCost seeded (AMBIT_STEPS_BENCH_SEEDED=1): it
// empties ambit_steps_v1 and copies every UTC day of the seed with backfillDay, the step BackfillSteps repeats for each day. The time
// for 30 days is the time for the days of the seed, scaled by the number of records (the copy is linear in them). It fails above
// benchBackfill30d, the longest start-up copy the console accepts in the background; over it, lower stepsBackfillDays.
const benchBackfill30d = 30 * time.Minute

func TestStepsBackfillCost(t *testing.T) {
	if os.Getenv("AMBIT_SAVINGS_BENCH") != "1" || os.Getenv("AMBIT_STEPS_BENCH_SEEDED") != "1" {
		t.Skip("AMBIT_SAVINGS_BENCH and AMBIT_STEPS_BENCH_SEEDED are not 1")
	}
	ctx := context.Background()
	a := OpenAudit(ClickHouse{Addr: os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR"), User: os.Getenv("AMBIT_TEST_CLICKHOUSE_USER"), Password: os.Getenv("AMBIT_TEST_CLICKHOUSE_PASSWORD"), Database: "steps_bench"})
	t.Cleanup(func() { a.DB.Close() })
	var first, last time.Time
	var total uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT min(Timestamp), max(Timestamp), count() FROM otel_logs WHERE LogAttributes['ambit.kind'] = ''").Scan(&first, &last, &total); err != nil {
		t.Fatal(err)
	}
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil { // the table (and the view, which takes no record twice: the copy writes through the table)
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsTable); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	var copied int64
	for day := first.UTC().Truncate(24 * time.Hour); !day.After(last); day = day.AddDate(0, 0, 1) {
		d0 := time.Now()
		n, err := a.backfillDay(ctx, day, day.AddDate(0, 0, 1), false)
		if err != nil {
			t.Fatal(err)
		}
		copied += n
		t.Logf("day %s: %d rows in %v", day.Format("2006-01-02"), n, time.Since(d0).Round(time.Millisecond))
	}
	took := time.Since(start)
	perMillion := time.Duration(float64(took) / float64(copied) * 1e6)
	t.Logf("RESULT backfill: %d rows in %v: %v for 1 million rows; 30 days of 1 million calls: %v", copied, took.Round(time.Second), perMillion.Round(time.Second), (30 * perMillion).Round(time.Second))
	if 30*perMillion > benchBackfill30d {
		t.Errorf("30 days of 1 million calls take %v, over %v: lower stepsBackfillDays (for example to 7)", (30 * perMillion).Round(time.Second), benchBackfill30d)
	}
}

// TestStepsSubjectFillCost measures the person-row subject fill (BackfillStepSubjects) on the database that
// TestSessionsQueryCost seeded (AMBIT_STEPS_BENCH_SEEDED=1): it clears the subject column of every row (the shape of a table
// from before 0.9.0) and times the fill over the whole table. It fills only person rows with no email (subject = actor),
// and deletes tombstoned rows; there is no otel_logs lookup.
func TestStepsSubjectFillCost(t *testing.T) {
	if os.Getenv("AMBIT_SAVINGS_BENCH") != "1" || os.Getenv("AMBIT_STEPS_BENCH_SEEDED") != "1" {
		t.Skip("AMBIT_SAVINGS_BENCH and AMBIT_STEPS_BENCH_SEEDED are not 1")
	}
	ctx := context.Background()
	a := OpenAudit(ClickHouse{Addr: os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR"), User: os.Getenv("AMBIT_TEST_CLICKHOUSE_USER"), Password: os.Getenv("AMBIT_TEST_CLICKHOUSE_PASSWORD"), Database: "steps_bench"})
	t.Cleanup(func() { a.DB.Close() })
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" UPDATE subject = '', issuer = '' WHERE 1 SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	var total uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&total); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := a.BackfillStepSubjects(ctx); err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	var filled, withIssuer uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT countIf(subject != ''), countIf(issuer != '') FROM "+stepsTable).Scan(&filled, &withIssuer); err != nil {
		t.Fatal(err)
	}
	perMillion := time.Duration(float64(took) / float64(max(total, 1)) * 1e6)
	t.Logf("RESULT person subject fill: %d rows (%d with a subject, %d with an issuer) in %v: %v for 1 million rows; 30 days of 1 million calls: %v", total, filled, withIssuer, took.Round(time.Second), perMillion.Round(time.Second), (30 * perMillion).Round(time.Second))
}

// TestStepsEraseCost measures FindErasedIdentity and EraseSteps for one person on the database that
// TestSessionsQueryCost seeded (AMBIT_STEPS_BENCH_SEEDED=1). It takes the person with the most calls in the seed.
func TestStepsEraseCost(t *testing.T) {
	if os.Getenv("AMBIT_SAVINGS_BENCH") != "1" || os.Getenv("AMBIT_STEPS_BENCH_SEEDED") != "1" {
		t.Skip("AMBIT_SAVINGS_BENCH and AMBIT_STEPS_BENCH_SEEDED are not 1")
	}
	ctx := context.Background()
	a := OpenAudit(ClickHouse{Addr: os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR"), User: os.Getenv("AMBIT_TEST_CLICKHOUSE_USER"), Password: os.Getenv("AMBIT_TEST_CLICKHOUSE_PASSWORD"), Database: "steps_bench"})
	t.Cleanup(func() { a.DB.Close() })
	// One no-credentials refusal row on the first and on the last day of the seed: these are legacy rows (no email, no
	// subject, actor_kind agent) so the erasure takes the legacy path.
	var refusalRows uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE tool = 'no-creds-refusal'").Scan(&refusalRows); err != nil {
		t.Fatal(err)
	}
	if refusalRows == 0 {
		now := time.Now().UTC()
		attrs := with(gwMCP("crm", "no-creds-refusal", "tools/call", "", "403", nil), rec{"ambit.agent": "ghost-agent", "ambit.refusal": "no-rule"})
		insertLog(t, a, now.Add(-7*24*time.Hour).Add(time.Hour), attrs)
		insertLog(t, a, now.Add(-time.Hour), attrs)
	}
	var rows, total, legacy uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE email = '' AND subject = '' AND actor_kind = 'agent'").Scan(&legacy); err != nil {
		t.Fatal(err)
	}
	if legacy < 2 {
		t.Fatalf("legacy rows: %d, want at least 2 (the refusal rows on the first and last day)", legacy)
	}
	var email string
	if err := a.DB.QueryRowContext(ctx, "SELECT email FROM "+stepsTable+" WHERE email != '' GROUP BY email ORDER BY count() DESC LIMIT 1").Scan(&email); err != nil {
		t.Fatal(err)
	}
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE email = ?", email).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	store := ClickHouseCaptureStore{DB: a.DB}
	start := time.Now()
	id, err := store.FindErasedIdentity(ctx, email)
	found := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	deleted, err := store.EraseSteps(ctx, email, id)
	erased := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != rows {
		t.Fatalf("EraseSteps deleted %d rows, want %d", deleted, rows)
	}
	totalTime := found + erased
	perMillion := time.Duration(float64(totalTime) / float64(max(total, 1)) * 1e6)
	t.Logf("RESULT erase: %d rows of %q out of %d (with %d legacy rows on the first and last day) in %v (lookup %v, delete %v): %v for 1 million calls; 365 days of 1 million calls: %v", deleted, email, total, legacy, totalTime.Round(time.Millisecond), found.Round(time.Millisecond), erased.Round(time.Millisecond), perMillion.Round(time.Millisecond), (365 * perMillion).Round(time.Second))
}

// TestMostRefusedQueryCost measures the Most refused card (package P4) on the database that TestSessionsQueryCost seeded
// (AMBIT_STEPS_BENCH_SEEDED=1): its two queries for 7 and 30 days, three runs each (the first is cold), with the memory and the rows
// read of each query from system.query_log. The card runs on every load of the Sessions page, next to the list. It cuts all the
// sessions of its period like the list by agent run does, so it is compared with that list's limits. The seed has 7 days of calls, and
// 30 days of cron-agent, so the 30-day figures are not for a 30-day volume.
func TestMostRefusedQueryCost(t *testing.T) {
	if os.Getenv("AMBIT_SAVINGS_BENCH") != "1" || os.Getenv("AMBIT_STEPS_BENCH_SEEDED") != "1" {
		t.Skip("AMBIT_SAVINGS_BENCH and AMBIT_STEPS_BENCH_SEEDED are not 1")
	}
	ctx := context.Background()
	a := OpenAudit(ClickHouse{Addr: os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR"), User: os.Getenv("AMBIT_TEST_CLICKHOUSE_USER"), Password: os.Getenv("AMBIT_TEST_CLICKHOUSE_PASSWORD"), Database: "steps_bench"})
	t.Cleanup(func() { a.DB.Close() })
	seedStepsCron(t, a)
	mux := stepsMux(a)
	start := time.Now().Add(-2 * time.Second)
	for _, period := range []string{"7d", "30d"} {
		var ds []time.Duration
		for i := 0; i < 3; i++ {
			r := httptest.NewRequest("GET", "/api/sessions/most-refused?period="+period, nil)
			rec := httptest.NewRecorder()
			t0 := time.Now()
			mux.ServeHTTP(rec, r)
			d := time.Since(t0)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", period, rec.Code, rec.Body)
			}
			ds = append(ds, d)
		}
		t.Logf("RESULT most refused %s: median %v, runs %v", period, medianOf(ds).Round(time.Millisecond), ds)
	}
	if _, err := a.DB.ExecContext(ctx, "SYSTEM FLUSH LOGS"); err != nil {
		t.Logf("system.query_log is not readable by this user: %v", err)
		return
	}
	qr, err := a.DB.QueryContext(ctx, `SELECT read_rows, read_bytes, memory_usage, query_duration_ms FROM system.query_log
WHERE type = 'QueryFinish' AND log_comment = 'ambit-most-refused' AND event_time >= toDateTime(`+strconv.FormatInt(start.Unix(), 10)+`) ORDER BY event_time_microseconds`)
	if err != nil {
		t.Fatal(err)
	}
	defer qr.Close()
	for qr.Next() {
		var rr, rb, mem uint64
		var ms uint32
		_ = qr.Scan(&rr, &rb, &mem, &ms)
		t.Logf("QUERYLOG read_rows %9d read_bytes %11d memory %11d %5d ms", rr, rb, mem, ms)
	}
}
