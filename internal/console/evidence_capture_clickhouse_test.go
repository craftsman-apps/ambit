package console

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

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
	// The records of P6: a start, two views (one person; two people), a download, and a stop by the console itself. A view is never in
	// capture-erasures.csv.
	access := func(at time.Time, r CaptureAccess) {
		t.Helper()
		r.Time = at
		if err := store.InsertAccess(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	signedIn := day.Add(8*time.Hour - 3*time.Minute)
	access(day.Add(time.Hour), CaptureAccess{Actor: "admin@example.com", Roles: "admin", Action: "start", Window: "cw-ana", Case: "case 1", Address: "10.0.0.5", AuthTime: signedIn, Detail: `{"scope":{"people":["ana@example.com"]}}`})
	access(day.Add(8*time.Hour), CaptureAccess{Actor: "admin@example.com", Roles: "admin", Action: "view", Window: "cw-ana", Case: "=CASE-9", Address: "10.0.0.5", AuthTime: signedIn,
		Steps: []string{"s1", "s2"}, Items: 2, Bytes: 30, Subjects: 1, SubjectHash: hashOf("ana@example.com"), Subject: "ana@example.com"})
	access(day.Add(8*time.Hour+time.Minute), CaptureAccess{Actor: "root@example.com", Roles: "admin,bootstrap", Action: "view", Window: "cw-ana", Case: "case 10", Address: "10.0.0.6",
		Steps: []string{"s3"}, Items: 1, Bytes: 5, Subjects: 2}) // two people: no hash and no email; the bootstrap admin has no sign-in time
	access(day.Add(9*time.Hour), CaptureAccess{Actor: "admin@example.com", Roles: "admin", Action: "download", Window: "cw-ana", Case: "case 11", Address: "10.0.0.5", AuthTime: signedIn,
		Session: "people/ana@example.com/2026-10-02T09:00:00Z", Steps: []string{"s1", "s2", "s3"}, Items: 3, Bytes: 35, Subjects: 1, SubjectHash: hashOf("ana@example.com"), Subject: "ana@example.com",
		Downloads: 1, FileSHA256: strings.Repeat("cd", 32), Detail: `{"file":"ambit-capture-cw-ana-x.jsonl.gz","file_id":"0123456789abcdef","bytes_sent":99}`})
	access(day.Add(10*time.Hour), CaptureAccess{Actor: "ambit-console", Roles: "system", Action: "stop", Window: "cw-ana", Reason: "the start did not finish"})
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
	wc := map[string]int{}
	for i, h := range w[0] {
		wc[h] = i
	}
	if len(w) != 2 || w[1][0] != "cw-ana" || w[1][wc["scope"]] != hashOf("ana@example.com") || w[1][wc["keys_destroyed_at"]] != "2026-10-02T12:00:00Z" || w[1][wc["rows_deleted_at"]] != "2026-10-02T13:00:00Z" ||
		w[1][wc["rows_before_deletion"]] != "9" || w[1][wc["rows_after_deletion"]] != "0" || w[1][wc["views"]] != "2" || w[1][wc["downloads"]] != "1" || !strings.HasPrefix(w[1][wc["reason"]], "'=") {
		t.Errorf("capture-windows.csv %v", w)
	}
	// The views and downloads, as the real driver returns them.
	vw, dl := files["capture-views.csv"], files["capture-downloads.csv"]
	vc, dc := map[string]int{}, map[string]int{}
	for i, h := range vw[0] {
		vc[h] = i
	}
	for i, h := range dl[0] {
		dc[h] = i
	}
	if len(vw) != 3 || vw[1][vc["time"]] != "2026-10-02T17:00:00Z" || vw[1][vc["admin"]] != "admin@example.com" || vw[1][vc["steps"]] != "2" || vw[1][vc["items"]] != "2" || vw[1][vc["bytes"]] != "30" ||
		vw[1][vc["people"]] != "1" || vw[1][vc["subject_hash"]] != hashOf("ana@example.com") || vw[1][vc["client_address"]] != "10.0.0.5" ||
		vw[1][vc["signed_in_at"]] != "2026-10-02T16:57:00Z" || !strings.HasPrefix(vw[1][vc["case"]], "'=") {
		t.Errorf("capture-views.csv %v", vw)
	}
	if len(vw) == 3 && (vw[2][vc["admin_roles"]] != "admin,bootstrap" || vw[2][vc["people"]] != "2" || vw[2][vc["subject_hash"]] != "" || vw[2][vc["signed_in_at"]] != "") {
		t.Errorf("a view of two people by the bootstrap admin: %v", vw[2])
	}
	if len(dl) != 2 || dl[1][dc["session"]] != "people/person:"+hashOf("ana@example.com")+"/2026-10-02T09:00:00Z" || dl[1][dc["file"]] != "ambit-capture-cw-ana-x.jsonl.gz" || dl[1][dc["file_id"]] != "0123456789abcdef" ||
		dl[1][dc["file_sha256"]] != strings.Repeat("cd", 32) || dl[1][dc["steps"]] != "3" || dl[1][dc["items"]] != "3" {
		t.Errorf("capture-downloads.csv %v", dl)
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
	// maxRows: 2 calls + 1 window + 3 erasure records + 2 views + 1 download = 9.
	e.cat.Evidence.MaxRows = 8
	if resp, body, err := e.get(t, ctx, "/api/evidence/audit.zip?from=2026-10-01&to=2026-10-04", e.admin); err != nil || resp.StatusCode != 413 || !strings.Contains(string(body), "has 9 records") {
		t.Errorf("maxRows 8: %v %v %s", resp.StatusCode, err, body)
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
	// The views and downloads of ana: the admin's email matches the admin who read, the hash matches the person who was read.
	if vw, dl := files["capture-views.csv"], files["capture-downloads.csv"]; len(vw) != 2 || vw[1][vc["subject_hash"]] != hashOf("ana@example.com") || len(dl) != 2 {
		t.Errorf("ana's views and downloads: %v %v", vw, dl)
	}
	files, _, _ = auditZip(t, e, "from=2026-10-01&to=2026-10-04&email=root%40example.com") // the bootstrap admin read two people's content
	if vw, dl := files["capture-views.csv"], files["capture-downloads.csv"]; len(vw) != 2 || vw[1][vc["admin"]] != "root@example.com" || len(dl) != 1 {
		t.Errorf("root's views and downloads: %v %v", vw, dl)
	}
	files, _, _ = auditZip(t, e, "from=2026-10-01&to=2026-10-04&email=bob%40example.com")
	if w := files["capture-windows.csv"]; len(w) != 1 { // cw-bob starts after the period
		t.Errorf("bob's windows %v", w)
	}
	if er := files["capture-erasures.csv"]; len(er) != 2 || er[1][3] != hashOf("bob@example.com") {
		t.Errorf("bob's erasures: %v", er)
	}
	if len(files["capture-views.csv"]) != 1 || len(files["capture-downloads.csv"]) != 1 {
		t.Errorf("bob was never read: %v %v", files["capture-views.csv"], files["capture-downloads.csv"])
	}

	// admin-capture-activity.csv (the Access review): the console's own record is left out, each admin has one row.
	rows, err := a.DB.QueryContext(exportContext(ctx, clickhouse.Parameters{"start": chTime(day.AddDate(0, 0, -90)), "end": chTime(day.AddDate(0, 0, 3))}), captureAdminActivitySQL)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var admin, roles string
		var started, stopped, views, downloads, erasures uint64
		var first, last time.Time
		if err := rows.Scan(&admin, &roles, &started, &stopped, &views, &downloads, &erasures, &first, &last); err != nil {
			t.Fatal(err)
		}
		got = append(got, strings.Join([]string{admin, roles, fmt.Sprint(started, stopped, views, downloads, erasures)}, "|"))
	}
	if strings.Join(got, "\n") != "admin@example.com|admin|1 0 1 1 1\nroot@example.com|admin,bootstrap|0 0 1 0 0" {
		t.Errorf("admin activity: %q", got)
	}
}
