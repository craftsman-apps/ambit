package console

import (
	"bytes"
	"database/sql/driver"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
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

// failingWriter answers every write over failAfter with an error, as a response connection that the client closed.
type failingWriter struct {
	*httptest.ResponseRecorder
	written   int
	failAfter int
}

func (w *failingWriter) Write(p []byte) (int, error) {
	if w.written+len(p) > w.failAfter {
		return 0, errors.New("write: broken pipe")
	}
	w.written += len(p)
	return w.ResponseRecorder.Write(p)
}

// A failure while writing the ZIP (the client went away) ends the history row as failed, with its reason, not started.
func TestAuditExportWriteFailureRecordsFailed(t *testing.T) {
	e := newEvidenceFixture(t, goodCH(100))
	q, _ := url.ParseQuery("from=2026-10-01&to=2026-10-01")
	job, err := e.cat.prepareAuditExport(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	fw := &failingWriter{ResponseRecorder: httptest.NewRecorder(), failAfter: 512}
	func() {
		defer func() {
			if r := recover(); r != http.ErrAbortHandler {
				t.Errorf("streamExport panicked with %v, want http.ErrAbortHandler to close the connection", r)
			}
		}()
		e.cat.streamExport(t.Context(), fw, Session{Email: "admin@example.com"}, job)
	}()
	h := e.history(t)
	if len(h) != 2 || h[0].Result != "started" || h[1].Result != "failed" || !strings.Contains(h[1].Reason, "broken pipe") {
		t.Fatalf("history %+v", h)
	}
}
