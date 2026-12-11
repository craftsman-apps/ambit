package console

import (
	"bytes"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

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
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("%s: %v %v %s", query, resp.StatusCode, err, body)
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
		{day.Add(4 * time.Hour), "erase-started", "admin@example.com", "00112233445566778899aabbccddeeff", "=CASE-7", uint64(0), uint64(0)},
		{day.Add(5 * time.Hour), "erased", "admin@example.com", "00112233445566778899aabbccddeeff", "=CASE-7", uint64(7), uint64(0)},
		{day.Add(6 * time.Hour), "erased", "admin@example.com", "00000000000000000000000000000000", "case-8", uint64(0), uint64(0)}, // before any capture: no hash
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
	if ana[col["scope_type"]] != "people" || ana[col["scope"]] != "Ana@Example.com" || ana[col["start"]] != "2026-10-02T09:00:00Z" || ana[col["end"]] != "2026-10-02T10:00:00Z" ||
		ana[col["retention_hours"]] != "168" || ana[col["started_by"]] != "admin@example.com" || ana[col["started_at"]] != "2026-10-02T08:59:00Z" ||
		ana[col["state"]] != "Deleted" || ana[col["calls"]] != "7" || ana[col["bytes"]] != "700" || ana[col["people"]] != "1" ||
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
	er := files["capture-erasures.csv"]
	if len(er) != 4 || er[1][1] != "erase-started" || er[2][1] != "erased" || er[2][3] != "00112233445566778899aabbccddeeff" || er[2][5] != "7" || !strings.HasPrefix(er[2][4], "'=") || er[3][3] != "" {
		t.Errorf("erasures %v", er)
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
	for _, want := range []string{"capture-windows.csv has one row per capture window", "capture-erasures.csv has the erasure records", "calls.csv has two columns at the end"} {
		if !strings.Contains(notes, want) {
			t.Errorf("no note %q", want)
		}
	}
	if !strings.Contains(m.Queries["capture-windows.csv"], "keys-destroyed") || !strings.Contains(m.Queries["capture-erasures.csv"], "erase-started") {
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

// The windows and erasures count toward evidence.exports.maxRows.
func TestAuditExportCaptureRowsCountTowardTheLimit(t *testing.T) {
	ch := goodCH(0)
	ch.count = 998 // calls.csv and the other files
	e := newEvidenceFixture(t, ch)
	ch.captureTables = 1
	ch.erasures = [][]driver.Value{{time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC), "erased", "admin@example.com", "00112233445566778899aabbccddeeff", "c-1", uint64(1), uint64(0)}}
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
	if len(files["calls.csv"]) != 9 || strings.Join(files["calls.csv"][0][len(files["calls.csv"][0])-2:], ",") != "session,capture_window" {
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
