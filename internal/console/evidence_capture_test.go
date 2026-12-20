package console

import (
	"bytes"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// The capture files of the audit export, on the fake store: which windows are in the period, the proof of their deletion, the erasures,
// the formula guard, the manifest, the row limit, and the default install (no capture file, calls.csv with the two new columns empty).

func captureWindow(name string, scope v1.CaptureScope, start time.Time, reason, by string, state string, calls int64) *v1.CaptureWindow {
	return &v1.CaptureWindow{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNS, CreationTimestamp: metav1.NewTime(start.Add(-time.Minute))},
		Spec: v1.CaptureWindowSpec{Scope: scope, Start: metav1.NewTime(start), End: metav1.NewTime(start.Add(time.Hour)),
			Retention: metav1.Duration{Duration: 168 * time.Hour}, Reason: reason, StartedBy: by},
		Status: v1.CaptureWindowStatus{State: state, Captured: v1.CaptureCounts{Calls: calls, Bytes: calls * 100, People: 1}},
	}
}

func auditZip(t *testing.T, e *evidenceFixture, query string) (map[string][][]string, map[string][]byte, manifest) {
	t.Helper()
	resp, body, err := e.get(t, t.Context(), "/api/evidence/audit.zip?"+query, e.admin)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("%s: %v %s", query, resp.StatusCode, body)
	}
	raw := readZip(t, body)
	var m manifest
	if err := json.Unmarshal(raw["manifest.json"], &m); err != nil {
		t.Fatal(err)
	}
	out := map[string][][]string{}
	for name, b := range raw {
		if name != "manifest.json" {
			out[name], _ = csv.NewReader(bytes.NewReader(b)).ReadAll()
		}
	}
	return out, raw, m
}

// #793: the proofs (keys-destroyed, rows-deleted, erased) come from the capture audit table only. This fixture has no record in otel_logs at
// all, so a copy that was lost in a crash between the two writes changes nothing in the files.
func TestAuditExportCaptureFiles(t *testing.T) {
	day := time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)
	ch := goodCH(3)
	e := newEvidenceFixture(t, ch)
	for _, w := range []*v1.CaptureWindow{
		captureWindow("cw-ana", v1.CaptureScope{People: []string{"Ana@Example.com"}}, day, `=HYPERLINK("http://evil")`, "admin@example.com", v1.CaptureDeleted, 7),
		captureWindow("cw-crm", v1.CaptureScope{Servers: []string{"crm", "github"}}, day.Add(24*time.Hour), "case 12", "other@example.com", v1.CaptureEnded, 2),
		captureWindow("cw-old", v1.CaptureScope{Groups: []string{"eng"}}, day.AddDate(0, -2, 0), "case 3", "admin@example.com", v1.CaptureDeleted, 5),    // deleted in the period
		captureWindow("cw-gone", v1.CaptureScope{Groups: []string{"eng"}}, day.AddDate(0, -3, 0), "case 1", "admin@example.com", v1.CaptureDeleted, 5),   // deleted before it
		stoppedEarly("cw-stopped", day.AddDate(0, 0, -12), day.AddDate(0, 0, -10)),                                                                       // scheduled to end after the period start, stopped before it
		captureWindow("cw-later", v1.CaptureScope{Agents: []string{"grok-y"}}, day.AddDate(0, 1, 0), "case 9", "admin@example.com", v1.CaptureActive, 0), // starts after it
	} {
		if err := e.kube.Create(t.Context(), w); err != nil {
			t.Fatal(err)
		}
	}
	ch.captureTables = 1
	ch.proofs = [][]driver.Value{
		{"cw-gone", "keys-destroyed", day.AddDate(0, -2, 0), uint64(2), uint64(0)},
		{"cw-gone", "rows-deleted", day.AddDate(0, -2, 0).Add(time.Minute), uint64(5), uint64(0)},
		{"cw-old", "keys-destroyed", day.Add(time.Hour), uint64(0), uint64(0)},
		{"cw-old", "rows-deleted", day.Add(2 * time.Hour), uint64(5), uint64(0)},
		{"cw-ana", "keys-destroyed", day.Add(3 * time.Hour), uint64(0), uint64(0)},
	}
	ch.erasures = [][]driver.Value{
		{day.Add(4 * time.Hour), "erase-started", "admin@example.com", "00112233445566778899aabbccddeeff", "=CASE-7", uint64(0), uint64(0), "", "e1f2"},
		{day.Add(5 * time.Hour), "erased", "admin@example.com", "00112233445566778899aabbccddeeff", "=CASE-7", uint64(7), uint64(0), ResumedDetail, "e1f2"},
		{day.Add(6 * time.Hour), "erased", "admin@example.com", "00000000000000000000000000000000", "case-8", uint64(0), uint64(0), "", ""}, // before any capture: no hash, and a record of an older console: no erase ID
	}

	ch.windowStats = [][]driver.Value{{"cw-ana", uint64(3), uint64(1)}, {"cw-old", uint64(0), uint64(0)}}
	signedIn := day.Add(6*time.Hour + 55*time.Minute)
	ch.views = [][]driver.Value{
		{day.Add(7 * time.Hour), "cw-ana", "admin@example.com", "admin", "=CASE-9", uint64(2), uint32(2), uint64(1200), uint32(1), "00112233445566778899aabbccddeeff", "10.0.0.5", signedIn},
		{day.Add(8 * time.Hour), "cw-crm", "other@example.com", "admin,bootstrap", "case 12", uint64(5), uint32(4), uint64(900), uint32(3), noSubjectHash, "10.0.0.6", time.Unix(0, 0).UTC()},
	}
	ch.downloads = [][]driver.Value{
		{day.Add(9 * time.Hour), "cw-ana", "admin@example.com", "admin", "case 4", "people/ana@example.com/2026-10-02T09:00:00Z", uint64(3), uint32(3), uint64(2048), uint32(1),
			"00112233445566778899aabbccddeeff", "ambit-capture-cw-ana-x.jsonl.gz", "0123456789abcdef", strings.Repeat("ab", 32), "10.0.0.5", signedIn},
	}

	files, raw, m := auditZip(t, e, "from=2026-10-01&to=2026-10-04")
	w := files["capture-windows.csv"]
	if strings.Join(w[0], ",") != strings.Join(captureWindowsHeader, ",") {
		t.Fatalf("header %v", w[0])
	}
	col := map[string]int{}
	for i, h := range w[0] {
		col[h] = i
	}
	var names []string
	for _, r := range w[1:] {
		names = append(names, r[col["window"]])
	}
	// The windows in force in the period, and cw-old (its keys and rows were destroyed in it); not the one deleted before it or the one after it.
	if strings.Join(names, " ") != "cw-old cw-ana cw-crm" {
		t.Fatalf("windows %v: %v", names, w)
	}
	ana, crm, old := w[2], w[3], w[1]
	if ana[col["scope_type"]] != "people" || ana[col["scope"]] != noPersonHash || ana[col["start"]] != "2026-10-02T09:00:00Z" || ana[col["end"]] != "2026-10-02T10:00:00Z" ||
		ana[col["retention_hours"]] != "168" || ana[col["started_by"]] != "admin@example.com" || ana[col["started_at"]] != "2026-10-02T08:59:00Z" ||
		ana[col["state"]] != "Deleted" || ana[col["calls"]] != "7" || ana[col["bytes"]] != "700" || ana[col["people"]] != "1" ||
		ana[col["views"]] != "3" || ana[col["downloads"]] != "1" || crm[col["views"]] != "0" || crm[col["downloads"]] != "0" ||
		ana[col["keys_destroyed_at"]] != "2026-10-02T12:00:00Z" || ana[col["rows_deleted_at"]] != "" || ana[col["rows_before_deletion"]] != "" {
		t.Errorf("cw-ana %v", ana)
	}
	if !strings.HasPrefix(ana[col["reason"]], "'=") { // the formula guard
		t.Errorf("a reason that starts with = is not inert: %q", ana[col["reason"]])
	}
	if crm[col["scope_type"]] != "servers" || crm[col["scope"]] != "crm, github" || crm[col["keys_destroyed_at"]] != "" || crm[col["state"]] != "Ended" {
		t.Errorf("cw-crm %v", crm)
	}
	if old[col["keys_destroyed_at"]] != "2026-10-02T10:00:00Z" || old[col["rows_deleted_at"]] != "2026-10-02T11:00:00Z" || old[col["rows_before_deletion"]] != "5" || old[col["rows_after_deletion"]] != "0" {
		t.Errorf("cw-old %v", old)
	}
	vw, dl := files["capture-views.csv"], files["capture-downloads.csv"]
	if strings.Join(vw[0], ",") != strings.Join(captureViewsHeader, ",") || strings.Join(dl[0], ",") != strings.Join(captureDownloadsHeader, ",") || len(vw) != 3 || len(dl) != 2 {
		t.Fatalf("views %v downloads %v", vw, dl)
	}
	vc := map[string]int{}
	for i, h := range vw[0] {
		vc[h] = i
	}
	if v := vw[1]; v[vc["time"]] != "2026-10-02T16:00:00Z" || v[vc["window"]] != "cw-ana" || v[vc["admin"]] != "admin@example.com" || v[vc["admin_roles"]] != "admin" || !strings.HasPrefix(v[vc["case"]], "'=") ||
		v[vc["steps"]] != "2" || v[vc["items"]] != "2" || v[vc["bytes"]] != "1200" || v[vc["people"]] != "1" || v[vc["subject_hash"]] != "00112233445566778899aabbccddeeff" ||
		v[vc["client_address"]] != "10.0.0.5" || v[vc["signed_in_at"]] != "2026-10-02T15:55:00Z" {
		t.Errorf("view %v", v)
	}
	if v := vw[2]; v[vc["subject_hash"]] != "" || v[vc["people"]] != "3" || v[vc["signed_in_at"]] != "" || v[vc["admin_roles"]] != "admin,bootstrap" {
		t.Errorf("a view of several people, with no sign-in time: %v", v) // no hash and no email, and the epoch is not a time
	}
	dc := map[string]int{}
	for i, h := range dl[0] {
		dc[h] = i
	}
	if d := dl[1]; d[dc["session"]] != "people/person:00112233445566778899aabbccddeeff/2026-10-02T09:00:00Z" || d[dc["file"]] != "ambit-capture-cw-ana-x.jsonl.gz" || d[dc["file_id"]] != "0123456789abcdef" ||
		d[dc["file_sha256"]] != strings.Repeat("ab", 32) || d[dc["items"]] != "3" || d[dc["bytes"]] != "2048" || d[dc["steps"]] != "3" || d[dc["case"]] != "case 4" {
		t.Errorf("download %v", d)
	}
	// The email of the captured person is in neither file: only the hash (the admin's own email stays).
	for _, f := range []string{"capture-views.csv", "capture-downloads.csv"} {
		if strings.Contains(strings.ToLower(string(raw[f])), "ana@example.com") {
			t.Errorf("%s has the email of the captured person: %s", f, raw[f])
		}
		if !strings.Contains(string(raw[f]), "admin@example.com") || !strings.Contains(string(raw[f]), "00112233445566778899aabbccddeeff") {
			t.Errorf("%s lacks the admin's email or the subject hash: %s", f, raw[f])
		}
	}
	er := files["capture-erasures.csv"]
	if len(er) != 4 || er[1][1] != "erase-started" || er[2][1] != "erased" || er[2][3] != "00112233445566778899aabbccddeeff" || er[2][5] != "7" || er[2][7] != ResumedDetail || er[1][7] != "" || !strings.HasPrefix(er[2][4], "'=") || er[3][3] != "" {
		t.Errorf("erasures %v", er)
	}
	// The erase ID is the new last column (the older columns keep their place): the erased record names the erase-started record it ends.
	if len(er[0]) != 9 || er[0][8] != "erase_id" || er[1][8] != "e1f2" || er[2][8] != "e1f2" || er[3][8] != "" {
		t.Errorf("erase_id column %v", er)
	}
	// Never content: no file has a text that a window could have kept, and the erasure has no email (only the hash).
	if emails := regexp.MustCompile(`[\w.+-]+@[\w.-]+`).FindAllString(string(raw["capture-erasures.csv"]), -1); len(emails) != 3 || slices.ContainsFunc(emails, func(e string) bool { return e != "admin@example.com" }) {
		t.Errorf("capture-erasures.csv holds an address that is not the admin's: %v", emails) // the person is a hash, never an email
	}
	// The manifest lists the files with their query, a note, a SHA-256 that matches, and the rows.
	for _, f := range m.Files {
		sum := sha256.Sum256(raw[f.Name])
		if hex.EncodeToString(sum[:]) != f.SHA256 {
			t.Errorf("%s: sha256 differs from the manifest", f.Name)
		}
		if strings.HasPrefix(f.Name, "capture-") && (m.Queries[f.Name] == "" || f.Rows == 0) {
			t.Errorf("%s: query %q rows %d", f.Name, m.Queries[f.Name], f.Rows)
		}
	}
	notes := strings.Join(m.Notes, "\n")
	for _, want := range []string{"capture-windows.csv has one row per capture window", "capture-erasures.csv has the erasure records", "calls.csv has two columns at the end",
		"capture-views.csv has one row for each time an admin opened captured content", "capture-downloads.csv has one row for each download"} {
		if !strings.Contains(notes, want) {
			t.Errorf("no note %q", want)
		}
	}
	if !strings.Contains(m.Queries["capture-windows.csv"], "keys-destroyed") || !strings.Contains(m.Queries["capture-erasures.csv"], "erase-started") ||
		!strings.Contains(m.Queries["capture-views.csv"], "action = 'view'") || !strings.Contains(m.Queries["capture-downloads.csv"], "action = 'download'") {
		t.Errorf("queries %v", m.Queries)
	}

	// One person: the windows that name the email in their scope (any case) or that the person started; the erasures need the person's hash,
	// which this console has no key for, so none are listed (and the note says how the filter works).
	files, _, m = auditZip(t, e, "from=2026-10-01&to=2026-10-04&email=ana@example.com")
	var one []string
	for _, r := range files["capture-windows.csv"][1:] {
		one = append(one, r[0])
	}
	if strings.Join(one, " ") != "cw-ana" || len(files["capture-erasures.csv"]) != 1 {
		t.Errorf("one person: windows %v, erasures %v", one, files["capture-erasures.csv"])
	}
	files, _, _ = auditZip(t, e, "from=2026-10-01&to=2026-10-04&email=other@example.com") // started by
	if len(files["capture-windows.csv"]) != 2 || files["capture-windows.csv"][1][0] != "cw-crm" {
		t.Errorf("a person who started a window: %v", files["capture-windows.csv"])
	}
	if !strings.Contains(strings.Join(m.Notes, "\n"), "a window of a group, agent, server or model scope is not selected by an email") {
		t.Errorf("the filter note is missing: %v", m.Notes)
	}
}

// A person scope is shown as the people's subject hashes (the same hash as capture-views.csv and capture-downloads.csv), never as emails: the
// email of a captured person is not in capture-windows.csv. The admin who started the window stays an email. Without an install salt (nothing
// was ever captured) there is no hash to show: the cell says so.
func TestAuditExportCaptureWindowsShowPeopleAsHashes(t *testing.T) {
	day := time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)
	ch := goodCH(0)
	e := newEvidenceFixture(t, ch)
	keys, _ := newKeys()
	e.cat.Erase = &CaptureErase{Keys: keys}
	for _, w := range []*v1.CaptureWindow{
		captureWindow("cw-two", v1.CaptureScope{People: []string{"Ana@Example.com", "bob@example.com"}}, day, "case 1", "admin@example.com", v1.CaptureActive, 0),
		captureWindow("cw-grp", v1.CaptureScope{Groups: []string{"eng"}}, day.Add(time.Hour), "case 2", "admin@example.com", v1.CaptureActive, 0),
	} {
		if err := e.kube.Create(t.Context(), w); err != nil {
			t.Fatal(err)
		}
	}
	ch.captureTables = 1
	query := "from=2026-10-01&to=2026-10-04"

	files, _, _ := auditZip(t, e, query) // no salt yet
	w := files["capture-windows.csv"]
	if len(w) != 3 || w[1][2] != noPersonHash+", "+noPersonHash || w[2][2] != "eng" {
		t.Fatalf("without a salt: %v", w)
	}

	if err := keys.Provision(t.Context(), "cw-two"); err != nil { // makes the install salt
		t.Fatal(err)
	}
	ana, _ := keys.SubjectHash(t.Context(), "ana@example.com") // the hash is of the lower-case email
	bob, _ := keys.SubjectHash(t.Context(), "bob@example.com")
	files, raw, _ := auditZip(t, e, query)
	w = files["capture-windows.csv"]
	if len(w) != 3 || w[1][1] != "people" || w[1][2] != ana+", "+bob || w[2][1] != "groups" || w[2][2] != "eng" {
		t.Fatalf("with a salt: %v", w)
	}
	if w[1][7] != "admin@example.com" {
		t.Errorf("the admin who started the window stays an email: %v", w[1])
	}
	for _, f := range []string{"ana@example.com", "bob@example.com"} {
		if strings.Contains(strings.ToLower(string(raw["capture-windows.csv"])), f) {
			t.Errorf("capture-windows.csv holds the email of a captured person %s", f)
		}
	}
	// The email filter still selects the window by the email in its scope, and writes the hash.
	files, _, _ = auditZip(t, e, query+"&email=ana@example.com")
	if w := files["capture-windows.csv"]; len(w) != 2 || w[1][0] != "cw-two" || w[1][2] != ana+", "+bob {
		t.Errorf("one person: %v", w)
	}
}

// The windows and erasures count toward evidence.exports.maxRows.
func TestAuditExportCaptureRowsCountTowardTheLimit(t *testing.T) {
	ch := goodCH(0)
	ch.count = 998 // calls.csv and the other files
	e := newEvidenceFixture(t, ch)
	ch.captureTables = 1
	ch.erasures = [][]driver.Value{{time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC), "erased", "admin@example.com", "00112233445566778899aabbccddeeff", "c-1", uint64(1), uint64(0), "", ""}}
	day := time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)
	if err := e.kube.Create(t.Context(), captureWindow("cw-a", v1.CaptureScope{People: []string{"a@b.co"}}, day, "case", "admin@example.com", v1.CaptureEnded, 1)); err != nil {
		t.Fatal(err)
	}
	resp, body, err := e.get(t, t.Context(), "/api/evidence/audit.zip?from=2026-10-01&to=2026-10-04", e.admin) // 998 + 1 window + 1 erasure = 1000
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("at the limit: %v %v %s", resp.StatusCode, err, body)
	}
	if err := e.kube.Create(t.Context(), captureWindow("cw-b", v1.CaptureScope{People: []string{"a@b.co"}}, day, "case", "admin@example.com", v1.CaptureEnded, 1)); err != nil {
		t.Fatal(err)
	}
	resp, body, err = e.get(t, t.Context(), "/api/evidence/audit.zip?from=2026-10-01&to=2026-10-04", e.admin) // 1001
	if err != nil || resp.StatusCode != 413 {
		t.Fatalf("over the limit: %v %v %s", resp.StatusCode, err, body)
	}
}

// An install where capture was never used (no window object, no audit table): no capture file, a note that says so, and calls.csv with
// the session and capture_window columns (capture_window empty for every call).
func TestAuditExportWithoutCapture(t *testing.T) {
	e := newEvidenceFixture(t, goodCH(8))
	files, _, m := auditZip(t, e, "from=2026-10-01&to=2026-10-07")
	for name := range files {
		if strings.HasPrefix(name, "capture-") {
			t.Errorf("%s is in an export of an install without capture", name)
		}
	}
	if !strings.Contains(strings.Join(m.Notes, "\n"), "No capture files: content capture (capture.enabled) was never turned on") {
		t.Errorf("notes %v", m.Notes)
	}
	for _, f := range m.Files {
		if strings.HasPrefix(f.Name, "capture-") {
			t.Errorf("manifest lists %s", f.Name)
		}
	}
	if len(files["calls.csv"]) != 9 || strings.Join(files["calls.csv"][0][len(files["calls.csv"][0])-3:], ",") != "session,capture_window,person" {
		t.Fatalf("calls.csv %v", files["calls.csv"][0])
	}
}

// session and capture_window of calls.csv: the hashed session as the gateway wrote it, and the name of the window that covered the call.
func TestAuditExportSessionAndCaptureWindowColumns(t *testing.T) {
	e := newEvidenceFixture(t, goodCH(12))
	files, _, _ := auditZip(t, e, "from=2026-10-01&to=2026-10-31")
	calls := files["calls.csv"]
	col := map[string]int{}
	for i, h := range calls[0] {
		col[h] = i
	}
	var sessions, inWindow int
	for i, r := range calls[1:] {
		if (r[col["session"]] != "") != (i%4 == 0) || r[col["session"]] != map[bool]string{true: "ab12cd34ef56ab12", false: ""}[i%4 == 0] {
			t.Errorf("row %d session %q", i, r[col["session"]])
		}
		if (r[col["capture_window"]] == "win-a") != (i%6 == 1) || (r[col["capture_window"]] != "" && r[col["capture_window"]] != "win-a") {
			t.Errorf("row %d capture_window %q", i, r[col["capture_window"]])
		}
		if r[col["session"]] != "" {
			sessions++
		}
		if r[col["capture_window"]] != "" {
			inWindow++
		}
	}
	if sessions != 3 || inWindow != 2 {
		t.Errorf("%d sessions and %d calls in a window of 12 calls", sessions, inWindow)
	}
}

// stoppedEarly is a window that was scheduled for weeks and stopped after two days: it is not "in force" after the stop.
func stoppedEarly(name string, start, stop time.Time) *v1.CaptureWindow {
	w := captureWindow(name, v1.CaptureScope{Groups: []string{"eng"}}, start, "case 5", "admin@example.com", v1.CaptureStopped, 3)
	w.Spec.End = metav1.NewTime(start.AddDate(0, 0, 30))
	at := metav1.NewTime(stop)
	w.Status.Stopped = v1.CaptureStop{By: "admin@example.com", At: &at, Why: "case closed"}
	return w
}

// The views and downloads count toward evidence.exports.maxRows too.
func TestAuditExportCaptureAccessRowsCountTowardTheLimit(t *testing.T) {
	ch := goodCH(0)
	ch.count = 998
	e := newEvidenceFixture(t, ch)
	ch.captureTables = 1
	at := time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)
	ch.views = [][]driver.Value{{at, "cw-a", "admin@example.com", "admin", "case", uint64(1), uint32(1), uint64(10), uint32(1), noSubjectHash, "10.0.0.1", at}}
	ch.downloads = [][]driver.Value{{at, "cw-a", "admin@example.com", "admin", "case", "", uint64(1), uint32(1), uint64(10), uint32(1), noSubjectHash, "f", "id", "sum", "10.0.0.1", at}}
	resp, body, err := e.get(t, t.Context(), "/api/evidence/audit.zip?from=2026-10-01&to=2026-10-04", e.admin) // 998 + 1 view + 1 download = 1000
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("at the limit: %v %v %s", resp, err, body)
	}
	ch.downloads = append(ch.downloads, ch.downloads[0])
	resp, body, err = e.get(t, t.Context(), "/api/evidence/audit.zip?from=2026-10-01&to=2026-10-04", e.admin) // 1001
	if err != nil || resp.StatusCode != 413 {
		t.Fatalf("over the limit: %v %v %s", resp, err, body)
	}
}

// #793: a crash between the audit row and the copy in otel_logs. Both proofs of an expiry and both records of an erasure are written to the
// audit table and their copies are lost (Emit does nothing, as after a crash). The Audit log export still shows every proof, and no query of
// the export or of the Audit page reads a capture proof from otel_logs.
func TestCaptureProofsSurviveALostOtelLogsCopy(t *testing.T) {
	lost := func(*logspb.LogRecord) {}
	end := cwNow.Add(-8 * 24 * time.Hour)
	ex, st, _, _ := expiryFixture(t, endedWindow("cw-a", end, 168*time.Hour))
	ex.Emit = lost
	st.rows["cw-a"] = 7
	if err := ex.Once(t.Context()); err != nil {
		t.Fatal(err)
	}
	er, es, keys, _ := eraseFixture(t)
	er.Emit, er.Now = lost, steppingClock()
	hash, _ := keys.SubjectHash(t.Context(), "dev.042@corp.example")
	es.bySubject[hash] = 4
	if _, err := er.Erase(t.Context(), "admin@example.com", "dev.042@corp.example", "", "case 7"); err != nil {
		t.Fatal(err)
	}

	ch := goodCH(1)
	e := newEvidenceFixture(t, ch)
	if err := e.kube.Create(t.Context(), captureWindow("cw-a", v1.CaptureScope{People: []string{"dev.042@corp.example"}}, end.Add(-time.Hour), "case 7", "admin@example.com", v1.CaptureDeleted, 7)); err != nil {
		t.Fatal(err)
	}
	ch.captureTables = 1
	for _, p := range st.proofs {
		ch.proofs = append(ch.proofs, []driver.Value{p.Window, p.Action, p.Time, p.RowsBefore, p.RowsAfter})
	}
	for _, p := range es.proofs {
		ch.erasures = append(ch.erasures, []driver.Value{p.Time, p.Action, p.Actor, p.SubjectHash, p.Reason, p.RowsBefore, p.RowsAfter, p.Detail, p.EraseID})
	}
	day := func(d time.Time) string { return d.Format("2006-01-02") }
	files, _, _ := auditZip(t, e, "from="+day(cwNow.AddDate(0, 0, -10))+"&to="+day(cwNow.AddDate(0, 0, 10)))
	w := files["capture-windows.csv"]
	if len(w) != 2 {
		t.Fatalf("windows %v", w)
	}
	col := map[string]int{}
	for i, h := range w[0] {
		col[h] = i
	}
	if w[1][col["keys_destroyed_at"]] == "" || w[1][col["rows_deleted_at"]] == "" || w[1][col["rows_before_deletion"]] != "7" || w[1][col["rows_after_deletion"]] != "0" {
		t.Errorf("the proofs of the window are not shown: %v", w[1])
	}
	if got := files["capture-erasures.csv"]; len(got) != 3 || got[1][1] != "erase-started" || got[2][1] != "erased" {
		t.Errorf("the erasure records are not shown: %v", got)
	}
	for _, q := range ch.queries {
		if strings.Contains(q, "capture-proof") {
			t.Errorf("the export reads a capture proof from otel_logs: %s", q)
		}
	}
}

// No query of the console reads the copies of the capture proofs in otel_logs (kind capture-proof): every place that shows a proof reads
// ambit_capture_audit_v1. A new reader of the copies must read the audit table instead.
func TestNoConsoleQueryReadsTheCaptureProofCopies(t *testing.T) {
	for _, dir := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(b), "'capture-proof'") || (strings.Contains(string(b), "CaptureProofKind") && !strings.HasSuffix(path, "capture_expiry.go")) {
				t.Errorf("%s reads or names the capture proof copies in otel_logs", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// An audit table of an older release has no erase_id column yet (the console adds it a few seconds after its start): the export is still made, and the
// erase_id of every row is empty.
func TestAuditExportReadsAnOlderTableWithoutTheEraseIDColumn(t *testing.T) {
	ch := goodCH(0)
	e := newEvidenceFixture(t, ch)
	ch.captureTables = 1
	ch.noEraseID = true
	day := time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)
	ch.erasures = [][]driver.Value{
		{day, "erase-started", "admin@example.com", "00112233445566778899aabbccddeeff", "c-1", uint64(0), uint64(0), "", "e1f2"},
		{day.Add(time.Hour), "erased", "admin@example.com", "00112233445566778899aabbccddeeff", "c-1", uint64(3), uint64(0), "", "e1f2"},
	}
	files, _, _ := auditZip(t, e, "from=2026-10-01&to=2026-10-04")
	er := files["capture-erasures.csv"]
	if len(er) != 3 || len(er[0]) != 9 || er[0][8] != "erase_id" || er[1][8] != "" || er[2][8] != "" || er[2][5] != "3" {
		t.Fatalf("erasures %v", er)
	}
}
