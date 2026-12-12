package console

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// Measures how many bytes one call record takes on disk, for the sizing table in docs/performance.md. Off by default:
//
//	AMBIT_STORAGE_MEASURE=1 AMBIT_TEST_CLICKHOUSE_ADDR=127.0.0.1:<http port> AMBIT_TEST_CLICKHOUSE_USER=... AMBIT_TEST_CLICKHOUSE_PASSWORD=... \
//	AMBIT_TEST_OTEL_LOGS_DDL=<SHOW CREATE TABLE otel.otel_logs FORMAT TSVRaw of the collector's table> \
//	go test ./internal/console -run TestStorageMeasure -v -timeout 60m
//
// It loads AMBIT_STORAGE_CALLS records (default 1,000,000) of one day into otel_logs through the real insert path, so the views fill
// ambit_calls_daily_v3 and ambit_steps_v1; it merges every table to one part and prints the bytes from system.parts. The seed is the
// Sessions bench seed (steps_bench_test.go) with the access-log attributes of the chart's policy that the bench leaves out, so a
// record has about 45 attributes.
func TestStorageMeasure(t *testing.T) {
	if os.Getenv("AMBIT_STORAGE_MEASURE") != "1" {
		t.Skip("AMBIT_STORAGE_MEASURE is not 1")
	}
	a := clickhouseTestDB(t, "storage_measure")
	ctx := context.Background()
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil { // every seeded record goes through the view
		t.Fatal(err)
	}
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	n, block := envInt("AMBIT_STORAGE_CALLS", 1_000_000), 5_000
	epoch := time.Now().UTC().Truncate(24 * time.Hour).Add(-48 * time.Hour).Unix()
	start := time.Now()
	for off := 0; off < n; off += block {
		if _, err := a.DB.ExecContext(ctx, storageSeedSQL(epoch, off, min(block, n-off))); err != nil {
			t.Fatalf("seed +%d: %v", off, err)
		}
	}
	t.Logf("seeded %d records in %v", n, time.Since(start).Round(time.Second))
	var version string
	_ = a.DB.QueryRowContext(ctx, "SELECT version()").Scan(&version)
	t.Logf("ClickHouse %s, %s", version, time.Now().UTC().Format("2006-01-02"))
	rows, err := a.DB.QueryContext(ctx, "SELECT name FROM system.tables WHERE database = currentDatabase() AND engine LIKE '%MergeTree' AND name IN ('otel_logs', 'ambit_steps_v1', 'ambit_calls_daily_v3') ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		tables = append(tables, s)
	}
	rows.Close()
	if len(tables) != 3 {
		t.Fatalf("measured %v, want the three tables", tables)
	}
	for _, tb := range tables {
		if _, err := a.DB.ExecContext(ctx, "OPTIMIZE TABLE "+tb+" FINAL"); err != nil {
			t.Fatal(err)
		}
		var parts, r, comp, raw uint64
		if err := a.DB.QueryRowContext(ctx, "SELECT count(), sum(rows), sum(bytes_on_disk), sum(data_uncompressed_bytes) FROM system.parts WHERE active AND database = currentDatabase() AND table = ?", tb).Scan(&parts, &r, &comp, &raw); err != nil {
			t.Fatal(err)
		}
		if parts != 1 || r == 0 {
			t.Fatalf("%s: %d active parts and %d rows after OPTIMIZE FINAL", tb, parts, r)
		}
		t.Logf("TABLE %-22s parts %d rows %9d compressed %12d B uncompressed %12d B  = %6.1f B/call on disk, %7.1f B/call raw", tb, parts, r, comp, raw, float64(comp)/float64(n), float64(raw)/float64(n))
	}
}

// storageSeedSQL is stepsSeedSQL plus the attributes of the chart's access-log policy and agentgateway's built-in fields that the bench leaves out.
func storageSeedSQL(epoch int64, offset, n int) string {
	extra := `'ambit.request_bytes', toString(200 + h % 5000),
    'ambit.key_prefix', if(key != '', substring(key, 1, 10), ''), 'ambit.console_test', '', 'ambit.agent_mode', if(agent != '', 'observe', ''),
    'ambit.agent_owner_at_issue', if(agent != '', email, ''), 'ambit.platform_declared', if(agent != '', 'claude-code', ''), 'ambit.grant_id', if(agent != '', concat('g_', hex(bh)), ''),
    'ambit.token_issuer', 'https://sso.example.com/realms/company', 'ambit.route', '', 'ambit.routeReason', '', 'ambit.classifier.input_tokens', '', 'ambit.classifier.output_tokens', '',
    'http.method', 'POST', 'http.host', if(is_llm, 'llm.example.com', 'mcp.example.com'), 'http.path', if(is_llm, '/v1/chat/completions', '/mcp'),
    'user_agent', arrayElement(['claude-code/2.1.4', 'opencode/0.9.2', 'python-httpx/0.27.0', 'node'], 1 + h % 4), 'src.addr', concat('10.', toString(h % 250), '.', toString((h / 250) % 250), '.', toString((h / 62500) % 250), ':', toString(32768 + h % 20000)),
    'request.id', lower(hex(cityHash64(i, 5))), 'trace.id', lower(hex(cityHash64(i, 6))), 'span.id', lower(hex(cityHash64(i, 7))),
    'gen_ai.provider.name', if(is_llm, arrayElement(['openai','anthropic','google','mistral'], 1 + (i % 4)), ''), 'gen_ai.response.model', if(is_llm, concat(arrayElement(['openai','anthropic','google','mistral'], 1 + (i % 4)), '/model-', toString(i % 8), '-2026-10'), ''),
    'mcp.protocol.version', if(is_llm, '', '2025-06-18'), 'mcp.error.code', ''`
	return strings.Replace(stepsSeedSQL(epoch, 1, offset, n), `'ambit.request_bytes', toString(200 + h % 5000)`, extra, 1)
}

// The sizing numbers are measured, not guessed: docs/performance.md must hold the measured row of each table and the date and
// ClickHouse version of the run, and docs/install.md must hold the sizing table that uses them.
func TestStorageDocsHaveMeasuredRows(t *testing.T) {
	perf, err := os.ReadFile("../../docs/performance.md")
	if err != nil {
		t.Fatal(err)
	}
	install, err := os.ReadFile("../../docs/install.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"## Storage per call", "measured on 2026-12-10", "26.3.36.6", "1,000,000 call records",
		"| `otel_logs` (the audit records) | 1,000,000 |", "| `ambit_steps_v1` (Sessions) | 1,000,000 |", "| `ambit_calls_daily_v3` (Usage summary) |", "`ambit_capture_v1`", "Measured on 2026-12-11 on ClickHouse 26.3.36.6", "TestCaptureStorageMeasure"} {
		if !strings.Contains(string(perf), w) {
			t.Errorf("docs/performance.md lacks %q", w)
		}
	}
	if strings.Contains(string(perf), "**Estimate**") {
		t.Error("docs/performance.md still has an estimate row: the capture row is measured")
	}
	for _, w := range []string{"## ClickHouse disk size", "| 1,000,000 |", "| 100,000 |", "| 10,000 |", "default 10 Gi fits only the low rows", "performance.md#storage-per-call"} {
		if !strings.Contains(string(install), w) {
			t.Errorf("docs/install.md lacks %q", w)
		}
	}
}
