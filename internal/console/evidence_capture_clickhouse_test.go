package console

import (
	"strings"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
)

// The capture files of the audit export on a real ClickHouse (skipped unless AMBIT_TEST_CLICKHOUSE_ADDR is set; test/stepevidence.sh runs it):
// a window, the proof of its deletion, an erasure and a call that a window covered. The four files hold the right rows, the period filter and
// the one-person filter (by subject hash) work in SQL, and no file holds a text that is in the capture table (a secret is planted there).
func TestCaptureEvidenceOnClickHouse(t *testing.T) {
	a := clickhouseTestDB(t, "evidence_test")
	ctx := t.Context()
	for _, ddl := range []string{capture.CaptureDDL(), capture.AuditDDL(365)} {
		if _, err := a.DB.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	keys, _ := newKeys()
	if err := keys.Provision(ctx, "cw-ana"); err != nil { // makes the install salt
		t.Fatal(err)
	}
	hashOf := func(email string) string {
		h, err := keys.SubjectHash(ctx, email)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	day := time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)
	store := ClickHouseCaptureStore{DB: a.DB}
	proof := func(at time.Time, p CaptureProof) {
		t.Helper()
		p.Time = at
		if err := store.InsertProof(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	proof(day.Add(3*time.Hour), CaptureProof{Action: ProofKeysDestroyed, Window: "cw-ana", Actor: "ambit-console"})
	proof(day.Add(4*time.Hour), CaptureProof{Action: ProofRowsDeleted, Window: "cw-ana", Actor: "ambit-console", RowsBefore: 9, RowsAfter: 0, Downloads: 2})
	proof(day.Add(5*time.Hour), CaptureProof{Action: ProofEraseStarted, Actor: "admin@example.com", SubjectHash: hashOf("ana@example.com"), Reason: "=CASE-7"})
	proof(day.Add(6*time.Hour), CaptureProof{Action: ProofErased, Actor: "admin@example.com", SubjectHash: hashOf("ana@example.com"), Reason: "=CASE-7", RowsBefore: 4, RowsAfter: 0})
	proof(day.Add(7*time.Hour), CaptureProof{Action: ProofErased, Actor: "admin@example.com", SubjectHash: hashOf("bob@example.com"), Reason: "case-8", RowsBefore: 1, RowsAfter: 0})
	proof(day.AddDate(0, 0, -30), CaptureProof{Action: ProofErased, Actor: "admin@example.com", SubjectHash: hashOf("ana@example.com"), Reason: "case-1", RowsBefore: 2}) // before the period
	// A view is a record of another action: never in capture-erasures.csv.
	if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.AuditTable+" (time, actor, action, `window`, subject_hash, case_ref) VALUES (?, 'admin@example.com', 'view', 'cw-ana', unhex(?), 'c')",
		day.Add(8*time.Hour), hashOf("ana@example.com")); err != nil {
		t.Fatal(err)
	}
	// Sealed content that the export must never read.
	if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.CaptureTable+" (ts, `window`, subject_hash, step_id, call_id, part, seq, msg_hash, note, sealed, plain_bytes, cut, masked_places, expires_at) "+
		"VALUES (?, 'cw-ana', unhex(?), 's1', 'c-1', 'answer', 0, unhex('00000000000000000000000000000000'), '', 'PLANTED-CAPTURED-SECRET', 30, 0, 0, ?)",
		day, hashOf("ana@example.com"), day.AddDate(0, 0, 7)); err != nil {
		t.Fatal(err)
	}
	insertLog(t, a, day, map[string]string{"protocol": "llm", "jwt.email": "ana@example.com", "jwt.sub": "sub-ana", "route": "ambit-system/ambit-llm", "gen_ai.request.model": "gpt-5",
		"http.status": "200", "ambit.identity": "jwt", "url.path": "/v1/chat/completions", "ambit.call_id": "c-1", "ambit.capture": "cw-ana", "ambit.session.client": "ab12cd34ef56ab12"})
	insertLog(t, a, day.Add(time.Minute), map[string]string{"protocol": "llm", "jwt.email": "bob@example.com", "jwt.sub": "sub-bob", "route": "ambit-system/ambit-llm", "gen_ai.request.model": "gpt-5",
		"http.status": "200", "ambit.identity": "jwt", "url.path": "/v1/chat/completions", "ambit.call_id": "c-2", "ambit.capture": ""})

	e := newEvidenceFixture(t, nil)
	e.cat.Audit = a
	e.cat.Erase = &CaptureErase{Keys: keys}
	for _, w := range []*v1alpha1.CaptureWindow{
		captureWindow("cw-ana", v1alpha1.CaptureScope{People: []string{"ana@example.com"}}, day, `=HYPERLINK("http://evil")`, "admin@example.com", v1alpha1.CaptureDeleted, 1),
		captureWindow("cw-bob", v1alpha1.CaptureScope{People: []string{"bob@example.com"}}, day.Add(30*24*time.Hour), "case 2", "admin@example.com", v1alpha1.CaptureActive, 0), // after the period
	} {
		if err := e.kube.Create(ctx, w); err != nil {
			t.Fatal(err)
		}
	}

	files, raw, _ := auditZip(t, e, "from=2026-10-01&to=2026-10-04")
	w := files["capture-windows.csv"]
	if len(w) != 2 || w[1][0] != "cw-ana" || w[1][16] != "2026-10-02T12:00:00Z" || w[1][17] != "2026-10-02T13:00:00Z" || w[1][18] != "9" || w[1][19] != "0" || !strings.HasPrefix(w[1][6], "'=") {
		t.Errorf("capture-windows.csv %v", w)
	}
	if er := files["capture-erasures.csv"]; len(er) != 4 || er[1][1] != "erase-started" || er[2][1] != "erased" || er[2][3] != hashOf("ana@example.com") || er[2][5] != "4" || er[3][3] != hashOf("bob@example.com") {
		t.Errorf("capture-erasures.csv (two erasures in the period; the one 30 days before and the view are not in it): %v", files["capture-erasures.csv"])
	}
	for name, b := range raw {
		if strings.Contains(string(b), "PLANTED-CAPTURED-SECRET") {
			t.Errorf("%s holds text from the capture table", name)
		}
	}
	calls := files["calls.csv"]
	col := map[string]int{}
	for i, h := range calls[0] {
		col[h] = i
	}
	if len(calls) != 3 || calls[1][col["session"]] != "ab12cd34ef56ab12" || calls[1][col["capture_window"]] != "cw-ana" || calls[2][col["session"]] != "" || calls[2][col["capture_window"]] != "" {
		t.Errorf("session and capture_window of calls.csv: %v", calls)
	}
	// maxRows: 2 calls + 1 window + 3 erasure records = 6.
	e.cat.Evidence.MaxRows = 5
	if resp, body, err := e.get(t, ctx, "/api/evidence/audit.zip?from=2026-10-01&to=2026-10-04", e.admin); err != nil || resp.StatusCode != 413 || !strings.Contains(string(body), "has 6 records") {
		t.Errorf("maxRows 5: %v %v %s", resp.StatusCode, err, body)
	}
	e.cat.Evidence.MaxRows = 1000

	// One person: ana's window, and her two erasure records in the period.
	files, _, _ = auditZip(t, e, "from=2026-10-01&to=2026-10-04&email=ana%40example.com")
	if w := files["capture-windows.csv"]; len(w) != 2 || w[1][0] != "cw-ana" {
		t.Errorf("ana's windows %v", w)
	}
	if er := files["capture-erasures.csv"]; len(er) != 3 || er[1][3] != hashOf("ana@example.com") || er[2][3] != hashOf("ana@example.com") {
		t.Errorf("ana's erasures: %v", er)
	}
	files, _, _ = auditZip(t, e, "from=2026-10-01&to=2026-10-04&email=bob%40example.com")
	if w := files["capture-windows.csv"]; len(w) != 1 { // cw-bob starts after the period
		t.Errorf("bob's windows %v", w)
	}
	if er := files["capture-erasures.csv"]; len(er) != 2 || er[1][3] != hashOf("bob@example.com") {
		t.Errorf("bob's erasures: %v", er)
	}
}
