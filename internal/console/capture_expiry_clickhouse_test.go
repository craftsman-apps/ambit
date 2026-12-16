package console

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/craftsman-apps/ambit/internal/capture"
)

// The store on a real ClickHouse (skipped unless AMBIT_TEST_CLICKHOUSE_ADDR is set): the partitions of one window are dropped and no
// other window is touched; a proof is found again after it was written; downloads are counted.
func TestCaptureStoreOnClickHouse(t *testing.T) {
	a := clickhouseTestDB(t, "capture_counters_test")
	ctx := context.Background()
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	for _, tbl := range []string{capture.CaptureTable, capture.AuditTable} {
		a.DB.ExecContext(ctx, "TRUNCATE TABLE "+tbl)
	}
	insert := func(window string, ts time.Time, subject string) {
		t.Helper()
		if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.CaptureTable+" (ts, `window`, subject_hash, step_id, part, sealed, expires_at) VALUES (?, ?, unhex(?), 's', 'answer', 'x', now() + 3600)",
			ts, window, subject); err != nil {
			t.Fatal(err)
		}
	}
	d1 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	for _, d := range []time.Time{d1, d1.Add(24 * time.Hour), d1.Add(48 * time.Hour)} { // three days of one window
		insert("cw-1", d, "0102030405060708090a0b0c0d0e0f10")
	}
	insert("cw-1x", d1, "0102030405060708090a0b0c0d0e0f10") // a window whose name starts the same
	insert("cw-2", d1, "0102030405060708090a0b0c0d0e0f10")
	s := ClickHouseCaptureStore{DB: a.DB}

	if n, err := s.CountRows(ctx, "cw-1"); err != nil || n != 3 {
		t.Fatalf("%d %v", n, err)
	}
	if err := s.DeleteRows(ctx, "cw-1"); err != nil {
		t.Fatal(err)
	}
	for w, want := range map[string]uint64{"cw-1": 0, "cw-1x": 1, "cw-2": 1} {
		if n, err := s.CountRows(ctx, w); err != nil || n != want {
			t.Fatalf("%s: %d rows, want %d (%v)", w, n, want, err)
		}
	}
	if err := s.DeleteRows(ctx, "cw-1"); err != nil { // nothing left: not an error
		t.Fatal(err)
	}

	if has, err := s.HasProof(ctx, "cw-1", ProofKeysDestroyed); err != nil || has {
		t.Fatalf("%v %v", has, err)
	}
	now := d1.Add(10 * 24 * time.Hour)
	if err := s.InsertProof(ctx, CaptureProof{Time: now, Action: ProofKeysDestroyed, Window: "cw-1", Actor: "ambit-console"}); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertProof(ctx, CaptureProof{Time: now, Action: ProofRowsDeleted, Window: "cw-1", Actor: "ambit-console", RowsBefore: 3, RowsAfter: 0, Downloads: 2}); err != nil {
		t.Fatal(err)
	}
	if has, err := s.HasProof(ctx, "cw-1", ProofKeysDestroyed); err != nil || !has {
		t.Fatalf("%v %v", has, err)
	}
	if has, _ := s.HasProof(ctx, "cw-2", ProofKeysDestroyed); has {
		t.Fatal("a proof of another window")
	}
	var before, after, downloads uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT rows_before, rows_after, downloads FROM "+capture.AuditTable+" WHERE action = ?", ProofRowsDeleted).Scan(&before, &after, &downloads); err != nil {
		t.Fatal(err)
	}
	if before != 3 || after != 0 || downloads != 2 {
		t.Fatalf("%d %d %d", before, after, downloads)
	}

	// Downloads are the sum of the download records.
	for _, n := range []int{1, 2} {
		if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.AuditTable+" (time, action, `window`, downloads) VALUES (?, 'download', 'cw-9', ?)", now, n); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.CountDownloads(ctx, "cw-9"); err != nil || n != 3 {
		t.Fatalf("%d %v", n, err)
	}
}

// An erasure on a real ClickHouse: one person's rows in every window and in the Sessions table; the others' stay. Without a Sessions
// table the erasure still works.
func TestCaptureEraseOnClickHouse(t *testing.T) {
	a := clickhouseTestDB(t, "capture_counters_test")
	ctx := context.Background()
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	for _, tbl := range []string{capture.CaptureTable, capture.AuditTable} {
		a.DB.ExecContext(ctx, "TRUNCATE TABLE "+tbl)
	}
	s := ClickHouseCaptureStore{DB: a.DB}
	const alice, bob = "0102030405060708090a0b0c0d0e0f10", "ffffffffffffffffffffffffffffffff"
	ts := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	for _, r := range [][2]string{{"cw-1", alice}, {"cw-1", alice}, {"cw-2", alice}, {"cw-1", bob}, {"cw-2", bob}} {
		if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.CaptureTable+" (ts, `window`, subject_hash, step_id, part, sealed, expires_at) VALUES (?, ?, unhex(?), 's', 'answer', 'x', now() + 3600)", ts, r[0], r[1]); err != nil {
			t.Fatal(err)
		}
	}
	if subjects, err := s.FindErasedIdentity(ctx, "alice@corp.example"); err != nil || len(subjects.Subjects) != 0 {
		t.Fatalf("subjects without a Sessions table: %v %v", subjects, err)
	}
	if n, err := s.EraseSteps(ctx, "alice@corp.example", ErasedIdentity{}); err != nil || n != 0 { // no Sessions table yet
		t.Fatalf("%d %v", n, err)
	}
	before, after, err := s.EraseSubject(ctx, alice)
	if err != nil || before != 3 || after != 0 {
		t.Fatalf("%d %d %v", before, after, err)
	}
	if n, _ := s.CountRows(ctx, "cw-1"); n != 1 {
		t.Fatalf("bob's rows: %d", n)
	}
	if n, _ := s.CountRows(ctx, "cw-2"); n != 1 {
		t.Fatalf("bob's rows: %d", n)
	}
	// The list for the start form: who was erased, when, and by which admin (the newest record of a person).
	for i, at := range []time.Time{ts, ts.Add(time.Hour)} {
		if err := s.InsertProof(ctx, CaptureProof{Time: at, Actor: []string{"first@corp.example", "second@corp.example"}[i], Action: ProofEraseStarted, SubjectHash: alice, Reason: "case"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.InsertProof(ctx, CaptureProof{Time: ts, Actor: "ambit-console", Action: ProofKeysDestroyed, Window: "cw-1"}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.EraseRecords(ctx); err != nil || len(got) != 1 || got[alice].Actor != "second@corp.example" || !got[alice].At.Equal(ts.Add(time.Hour)) {
		t.Fatalf("erase records: %+v %v", got, err)
	}

	// #791: the second erase-started has no erased record after it: unfinished, with its admin and case. An erased record after it ends that.
	if got, _ := s.EraseRecords(ctx); !got[alice].Unfinished {
		t.Fatalf("erase records: %+v", got)
	}
	if err := s.InsertProof(ctx, CaptureProof{Time: ts.Add(2 * time.Hour), Actor: "second@corp.example", Action: ProofErased, SubjectHash: alice, Reason: "case", Detail: ResumedDetail}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.EraseRecords(ctx); err != nil || got[alice].Unfinished || got[alice].Actor != "second@corp.example" {
		t.Fatalf("erase records: %+v %v", got, err)
	}
	// An erasure with no hash (nothing was captured yet) is never unfinished: there is nothing to finish by hash.
	if err := s.InsertProof(ctx, CaptureProof{Time: ts, Actor: "second@corp.example", Action: ProofEraseStarted, Reason: "case"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.EraseRecords(ctx); got[noSubjectHash].Unfinished {
		t.Fatalf("an erasure without a hash is unfinished: %+v", got)
	}
	if ok, err := s.Ready(ctx); err != nil || !ok {
		t.Fatalf("ready: %v %v", ok, err)
	}

	if _, err := a.DB.ExecContext(ctx, stepsDDL(30, "2026-12-01 00:00:00")[0]); err != nil {
		t.Fatal(err)
	}
	for _, r := range [][2]string{{"alice@corp.example", "alice@corp.example"}, {"alice@corp.example", "agent-1"}, {"", "alice@corp.example"}, {"bob@corp.example", "bob@corp.example"}} {
		if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+stepsTable+" (ts, email, actor, call_id) VALUES (?, ?, ?, 'c')", ts, r[0], r[1]); err != nil {
			t.Fatal(err)
		}
	}
	subjects, err := s.FindErasedIdentity(ctx, "alice@corp.example")
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.EraseSteps(ctx, "alice@corp.example", subjects)
	if err != nil || n != 3 {
		t.Fatalf("%d %v", n, err)
	}
	var left uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&left); err != nil || left != 1 {
		t.Fatalf("%d %v", left, err)
	}
}

// #792: with a limit of one byte for the partition drop (the session setting), the rows of an expired window are still deleted. The statement
// of the console sets the limit to 0 for itself; a server that refuses anyway is the case of TestDeleteRowsFallsBackToDeleteWhenTheDropIsRefused.
func TestCaptureDeleteRowsOverTheDropLimitOnClickHouse(t *testing.T) {
	a := clickhouseTestDB(t, "capture_counters_test")
	ctx := context.Background()
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	a.DB.ExecContext(ctx, "TRUNCATE TABLE "+capture.CaptureTable)
	opts := clickhouseOptions(ClickHouse{Addr: os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR"), User: os.Getenv("AMBIT_TEST_CLICKHOUSE_USER"),
		Password: os.Getenv("AMBIT_TEST_CLICKHOUSE_PASSWORD"), Database: "capture_counters_test"})
	opts.Settings = clickhouse.Settings{"max_partition_size_to_drop": 1}
	tiny := clickhouse.OpenDB(opts)
	defer tiny.Close()
	ts := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 20; i++ {
		if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.CaptureTable+" (ts, `window`, subject_hash, step_id, part, sealed, expires_at) VALUES (?, 'cw-big', unhex('0102030405060708090a0b0c0d0e0f10'), ?, 'answer', 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx', now() + 3600)", ts, string(rune('a'+i))); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := a.DB.QueryContext(ctx, "SELECT DISTINCT partition_id FROM system.parts WHERE database = currentDatabase() AND `table` = ? AND active", capture.CaptureTable)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for rows.Next() {
		_ = rows.Scan(&id)
	}
	rows.Close()
	// The limit is in force on this connection: a plain drop is refused (the test would prove nothing otherwise).
	if _, err := tiny.ExecContext(ctx, "ALTER TABLE "+capture.CaptureTable+" DROP PARTITION ID '"+id+"'"); err == nil {
		t.Fatal("this ClickHouse does not apply max_partition_size_to_drop per connection")
	}
	s := ClickHouseCaptureStore{DB: tiny}
	if err := s.DeleteRows(ctx, "cw-big"); err != nil {
		t.Fatal(err)
	}
	if n, err := (ClickHouseCaptureStore{DB: a.DB}).CountRows(ctx, "cw-big"); err != nil || n != 0 {
		t.Fatalf("%d rows left (%v)", n, err)
	}
}

// #903, #913 on a real ClickHouse: a row committed after the erasure's deletion is deleted by the sweep (and the record says how many); an erased record
// ends only the erase-started with its ID; while an unfinished DELETE of a window exists, no second one is submitted.
func TestCaptureErasureFollowUpsOnClickHouse(t *testing.T) {
	a := clickhouseTestDB(t, "capture_counters_test")
	ctx := context.Background()
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	for _, tbl := range []string{capture.CaptureTable, capture.AuditTable} {
		a.DB.ExecContext(ctx, "TRUNCATE TABLE "+tbl)
	}
	s := ClickHouseCaptureStore{DB: a.DB}
	// The store is ready only with the last column of the audit table: before the console adds it, no record of an erasure can be written.
	if ok, err := s.Ready(ctx); err != nil || !ok {
		t.Fatalf("ready with the column: %v %v", ok, err)
	}
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+capture.AuditTable+" DROP COLUMN erase_id"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Ready(ctx); err != nil || ok {
		t.Fatalf("ready without the column: %v %v", ok, err)
	}
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Ready(ctx); err != nil || !ok {
		t.Fatalf("ready after the console adds the column: %v %v", ok, err)
	}
	// Review: a table that is not there. The table exists with the column missing: TableExists is true and Ready false. With no table at all,
	// ClickHouse's answer over HTTP is recognised (error code 60): EnsureAuditColumn is not an error, and an insert says "table missing" (the start
	// route's "capture is starting").
	if ok, err := s.TableExists(ctx); err != nil || !ok {
		t.Fatalf("table exists: %v %v", ok, err)
	}
	if _, err := a.DB.ExecContext(ctx, "DROP TABLE "+capture.AuditTable); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.TableExists(ctx); err != nil || ok {
		t.Fatalf("table exists after the drop: %v %v", ok, err)
	}
	if err := EnsureAuditColumn(ctx, a.DB); err != nil {
		t.Fatalf("EnsureAuditColumn on a missing table: %v", err)
	}
	if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.AuditTable+" (action) VALUES ('start')"); err == nil || !unknownTable(err) {
		t.Fatalf("an insert into a missing table: %v", err)
	}
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	const alice, bob = "0102030405060708090a0b0c0d0e0f10", "ffffffffffffffffffffffffffffffff"
	ts := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	insert := func(window, subject string) {
		t.Helper()
		if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.CaptureTable+" (ts, `window`, subject_hash, step_id, part, sealed, expires_at) VALUES (?, ?, unhex(?), 's', 'answer', 'x', now() + 3600)", ts, window, subject); err != nil {
			t.Fatal(err)
		}
	}

	// #903: the erasure ran; then ClickHouse commits a write that the receiver had given up on. The sweep removes it, and not Bob's rows.
	insert("cw-1", alice)
	if before, after, err := s.EraseSubject(ctx, alice); err != nil || before != 1 || after != 0 {
		t.Fatalf("%d %d %v", before, after, err)
	}
	insert("cw-1", alice) // the late commit
	insert("cw-2", alice)
	insert("cw-1", bob)
	late, err := s.EraseLate(ctx, []string{alice, "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"})
	if err != nil || len(late) != 1 || late[0].SubjectHash != alice || late[0].Before != 2 || late[0].After != 0 {
		t.Fatalf("%+v %v", late, err)
	}
	if n, _ := s.CountRows(ctx, "cw-1"); n != 1 {
		t.Fatalf("Bob's row: %d rows in cw-1", n)
	}
	if late, err = s.EraseLate(ctx, []string{alice}); err != nil || len(late) != 0 {
		t.Fatalf("a second sweep: %+v %v", late, err)
	}

	// #913 (1): the erased record of the first erasure (ID e1) does not end the second one (e2), which was started before it was written.
	rec := func(at time.Duration, action, id, actor string) {
		t.Helper()
		if err := s.InsertProof(ctx, CaptureProof{Time: ts.Add(at), Actor: actor, Action: action, SubjectHash: alice, Reason: "case", EraseID: id}); err != nil {
			t.Fatal(err)
		}
	}
	rec(time.Hour, ProofEraseStarted, "e1", "first@corp.example")
	rec(2*time.Hour, ProofEraseStarted, "e2", "second@corp.example")
	rec(3*time.Hour, ProofErased, "e1", "ambit-console")
	if got, err := s.EraseRecords(ctx); err != nil || got[alice].EraseID != "e2" || !got[alice].Unfinished || got[alice].Actor != "second@corp.example" {
		t.Fatalf("%+v %v", got, err)
	}
	rec(4*time.Hour, ProofErased, "e2", "second@corp.example")
	if got, _ := s.EraseRecords(ctx); got[alice].Unfinished {
		t.Fatalf("%+v", got[alice])
	}
	// A record with no ID (an older console) is ended by a later one with no ID.
	rec(5*time.Hour, ProofEraseStarted, "", "old@corp.example")
	if got, _ := s.EraseRecords(ctx); !got[alice].Unfinished || got[alice].EraseID != "" {
		t.Fatalf("%+v", got[alice])
	}
	rec(6*time.Hour, ProofErased, "", "old@corp.example")
	if got, _ := s.EraseRecords(ctx); got[alice].Unfinished {
		t.Fatalf("%+v", got[alice])
	}

	// #913 (4): with merges stopped, a DELETE stays unfinished, and mutationRunning finds it by the window name and by the subject hash (the text that
	// ClickHouse keeps for it); a name that only starts the same is not found. DeleteRows submits nothing while it is found (TestDeleteRowsDoesNotSubmit...).
	insert("cw-big", bob)
	if _, err := a.DB.ExecContext(ctx, "SYSTEM STOP MERGES "+capture.CaptureTable); err != nil {
		t.Fatal(err)
	}
	defer a.DB.ExecContext(ctx, "SYSTEM START MERGES "+capture.CaptureTable)
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+capture.CaptureTable+" DELETE WHERE `window` = ? SETTINGS mutations_sync = 0", "cw-big"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+capture.CaptureTable+" DELETE WHERE subject_hash = unhex(?) SETTINGS mutations_sync = 0", bob); err != nil {
		t.Fatal(err)
	}
	for needle, want := range map[string]bool{"'cw-big'": true, "'cw-bi'": false, "'cw-1'": false, bob: true, alice: false} {
		if got, err := s.mutationRunning(ctx, capture.CaptureTable, needle); err != nil || got != want {
			t.Fatalf("mutationRunning(%s) = %v %v, want %v", needle, got, err, want)
		}
	}
	if _, err := a.DB.ExecContext(ctx, "SYSTEM START MERGES "+capture.CaptureTable); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		running, err := s.mutationRunning(ctx, capture.CaptureTable, "'cw-big'")
		if err != nil {
			t.Fatal(err)
		}
		if !running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the DELETE did not finish")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// EraseSteps deletes the person's rows by email, actor and the subjects found in their rows with that email: calls with no
// email, only a subject (an agent's or a key's), go too, and the count is the rows before the deletion.
func TestCaptureEraseStepsDeletesBySubject(t *testing.T) {
	a := clickhouseTestDB(t, "capture_counters_test")
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, stepsDDL(30, "2026-12-01 00:00:00")[0]); err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	for _, r := range []struct{ email, actor, subject string }{
		{"alice@corp.example", "alice@corp.example", "sub-alice"},
		{"alice@corp.example", "grok-bot", "sub-alice"},
		{"", "grok-bot", "sub-alice"},     // agent call with no email, only the subject
		{"", "kkkkkkkkkkkk", "sub-alice"}, // key call with no email, only the subject
		{"bob@corp.example", "bob@corp.example", "sub-bob"},
		{"", "grok-bot", "sub-bob"},
	} {
		if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+stepsTable+" (ts, email, actor, subject, call_id) VALUES (?, ?, ?, ?, 'c')", ts, r.email, r.actor, r.subject); err != nil {
			t.Fatal(err)
		}
	}
	s := ClickHouseCaptureStore{DB: a.DB}
	subjects, err := s.FindErasedIdentity(ctx, "alice@corp.example")
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.EraseSteps(ctx, "alice@corp.example", subjects)
	if err != nil || n != 4 {
		t.Fatalf("EraseSteps: %d rows (%v), want 4", n, err)
	}
	rows, err := a.DB.QueryContext(ctx, "SELECT email, actor, subject FROM "+stepsTable+" ORDER BY actor")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var left []string
	for rows.Next() {
		var email, actor, subject string
		if err := rows.Scan(&email, &actor, &subject); err != nil {
			t.Fatal(err)
		}
		left = append(left, email+"|"+actor+"|"+subject)
	}
	slices.Sort(left)
	wantRows := []string{"|grok-bot|sub-bob", "bob@corp.example|bob@corp.example|sub-bob"}
	slices.Sort(wantRows)
	if !slices.Equal(left, wantRows) {
		t.Errorf("rows left: %q, want %q", left, wantRows)
	}
	// An older Sessions table without the subject column cannot be deleted by subject, but the deletion by email still works.
	oldDDL := strings.Replace(stepsDDL(30, "2026-12-01 00:00:00")[0], ", subject String, issuer String", "", 1)
	if _, err := a.DB.ExecContext(ctx, "DROP TABLE "+stepsTable+" SYNC"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, oldDDL); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+stepsTable+" (ts, email, actor, call_id) VALUES (?, 'alice@corp.example', 'alice@corp.example', 'c')", ts); err != nil {
		t.Fatal(err)
	}
	oldSubjects, err := s.FindErasedIdentity(ctx, "alice@corp.example")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.EraseSteps(ctx, "alice@corp.example", oldSubjects); err != nil || n != 1 {
		t.Fatalf("old table EraseSteps: %d rows (%v), want 1", n, err)
	}
}
