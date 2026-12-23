package console

import (
	"bytes"
	"database/sql/driver"
	"net/http"
	"os"
	"testing"
	"time"
)

func goldenCH() *fakeCH {
	ch := goodCH(3)
	ch.compress = [][]driver.Value{{evT0.Add(time.Hour), "call-0", "ana@example.com", "k1", "github", "list_issues", "json", "shorten", int64(0),
		int64(48000), int64(9000), int64(14), `["eng"]`}}
	ch.guard = [][]driver.Value{
		{evT0.Add(2 * time.Hour), "call-1", "masking", "ana@example.com", "k1", "crm", "get_customer", "tools/call", "3", "", `["eng"]`},
		{evT0.Add(3 * time.Hour), "call-2", "withheld", "ana@example.com", "k1", "crm", "get_customer", "tools/call", "", "masking-failed", `["eng"]`}}
	ch.injection = [][]driver.Value{
		{evT0.Add(4 * time.Hour), "call-1", "ana@example.com", "k1", "crm", "get_customer", "block", "rejected", "ignore-previous"},
		{evT0.Add(5 * time.Hour), "", "", "", "crm", "=cmd", "audit", "found", "=my-rule"}}
	ch.app = [][]driver.Value{{evT0.Add(time.Hour), "approved", "=cmd@example.com", "admin", "github", "req-1", "ana@example.com", "ghcr.io/x/y@sha256:1", "", "ok", "", `["a","b"]`, ""}}
	ch.refusals = [][]driver.Value{{evT0.Add(6 * time.Hour), "console-api", "not-signed-in", "ana@example.com", "admin", "GET /api/keys", "401", "", "", "10.0.0.9", "", "4"}}
	ch.gaps = [][]driver.Value{{evT0.Add(7 * time.Hour), evT0.Add(7*time.Hour + 2*time.Second), "gateway", "unclean-stop"}}
	return ch
}

// The golden ZIP was made on main before the small-block change for #1123. The export now asks ClickHouse for small
// blocks, but its CSV files, file names, manifest and hashes must stay byte for byte the same. The fixed clock keeps
// the manifest's generatedAt and the ZIP entries' times the same in every run. To regenerate the golden after an
// intended export change: UPDATE_AUDIT_EXPORT_GOLDEN=1 go test ./internal/console -run TestAuditExportZipIsUnchanged
func TestAuditExportZipIsUnchanged(t *testing.T) {
	e := newEvidenceFixture(t, goldenCH())
	e.cat.Evidence.Now = func() time.Time { return time.Date(2026, 10, 2, 3, 4, 5, 0, time.UTC) }
	resp, body, err := e.get(t, t.Context(), "/api/evidence/audit.zip?from=2026-10-01&to=2026-10-01", e.admin)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("export: %v %v %s", resp.StatusCode, err, body)
	}
	const goldenPath = "testdata/audit-export-golden.zip"
	if os.Getenv("UPDATE_AUDIT_EXPORT_GOLDEN") == "1" {
		if err := os.WriteFile(goldenPath, body, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	golden, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, golden) {
		t.Fatalf("the audit export ZIP changed: %d bytes now, %d in %s; its files, names, manifest and hashes must not change", len(body), len(golden), goldenPath)
	}
}
