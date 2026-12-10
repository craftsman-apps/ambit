package console

import (
	"context"
	"testing"
	"time"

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
	if n, err := s.EraseSteps(ctx, "alice@corp.example"); err != nil || n != 0 { // no Sessions table yet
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
	if got, err := s.ErasedPeople(ctx); err != nil || len(got) != 1 || got[0].SubjectHash != alice || got[0].Actor != "second@corp.example" || !got[0].At.Equal(ts.Add(time.Hour)) {
		t.Fatalf("erased people: %+v %v", got, err)
	}

	if _, err := a.DB.ExecContext(ctx, stepsDDL(30, "2026-12-01 00:00:00")[0]); err != nil {
		t.Fatal(err)
	}
	for _, r := range [][2]string{{"alice@corp.example", "alice@corp.example"}, {"alice@corp.example", "agent-1"}, {"", "alice@corp.example"}, {"bob@corp.example", "bob@corp.example"}} {
		if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+stepsTable+" (ts, email, actor, call_id) VALUES (?, ?, ?, 'c')", ts, r[0], r[1]); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.EraseSteps(ctx, "alice@corp.example")
	if err != nil || n != 3 {
		t.Fatalf("%d %v", n, err)
	}
	var left uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&left); err != nil || left != 1 {
		t.Fatalf("%d %v", left, err)
	}
}
