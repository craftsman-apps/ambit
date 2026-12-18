package console

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
)

// #913 (1): an erased record ends only the erase-started that it finishes. The recovery of a first erasure waits for the receiver; an admin
// erases the same person during that wait; the recovery's erased record (written later) must not end the second erasure.
func TestResumeEndsOnlyTheErasureItFinishes(t *testing.T) {
	ctx := context.Background()
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(ctx, "dev.042@corp.example")
	st.bySubject[hash] = 4
	interrupt(t, e, st, keys, hash, 2) // the first erasure (ID e1) stopped after its first record
	st.onErase = func() {              // the admin asks again while the recovery waits for the receiver
		if err := keys.MarkErasing(ctx, hash, "e2"); err != nil {
			t.Error(err)
		}
		if err := e.record(ctx, CaptureProof{Time: e.Now().UTC(), Action: ProofEraseStarted, Actor: "second.admin@corp.example", SubjectHash: hash, Reason: "Case 2", EraseID: "e2"}); err != nil {
			t.Error(err)
		}
	}
	if n, err := e.Resume(ctx); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	st.onErase = nil
	last := st.proofs[len(st.proofs)-1]
	if last.Action != ProofErased || last.EraseID != "e1" {
		t.Fatalf("the recovery wrote %+v", last)
	}
	recs, _ := st.EraseRecords(ctx)
	if p := recs[hash]; p.EraseID != "e2" || !p.Unfinished || p.Actor != "second.admin@corp.example" {
		t.Fatalf("the second erasure ended with the first: %+v", p)
	}
	// Its note stays (the recovery removes only its own), so the next start finishes it.
	if notes, _ := keys.ErasingNotes(ctx); notes[hash] != "e2" {
		t.Fatalf("notes: %v", notes)
	}
	people, _ := ErasedPeople(ctx, keys, st)
	if len(people) != 1 || !people[0].Unfinished {
		t.Fatalf("%+v", people)
	}
	if n, err := e.Resume(ctx); err != nil || n != 1 {
		t.Fatalf("the next start: %d %v", n, err)
	}
	if last := st.proofs[len(st.proofs)-1]; last.Action != ProofErased || last.EraseID != "e2" {
		t.Fatalf("%+v", last)
	}
	if recs, _ = st.EraseRecords(ctx); recs[hash].Unfinished || len(noteLeft(t, keys)) != 0 {
		t.Fatalf("not finished: %+v %v", recs[hash], noteLeft(t, keys))
	}
}

// A note of an older console (value "1", no ID) is finished by a record with no ID; it still works.
func TestResumeFinishesTheNoteOfAnOlderConsole(t *testing.T) {
	ctx := context.Background()
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(ctx, "dev.042@corp.example")
	st.bySubject[hash] = 3
	if err := keys.MarkErasing(ctx, hash, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.record(ctx, CaptureProof{Time: e.Now().UTC(), Action: ProofEraseStarted, Actor: "sec.lead@corp.example", SubjectHash: hash, Reason: "Case 1"}); err != nil {
		t.Fatal(err)
	}
	if n, err := e.Resume(ctx); err != nil || n != 1 || len(noteLeft(t, keys)) != 0 {
		t.Fatalf("%d %v %v", n, err, noteLeft(t, keys))
	}
	if recs, _ := st.EraseRecords(ctx); recs[hash].Unfinished {
		t.Fatalf("%+v", recs[hash])
	}
}

// #913 (3): the audit rows expired (a short evidence.retention) while the console was stopped: the recovery starts from its note in the ConfigMap, which
// does not expire, so it still deletes, still writes the record and still removes the note.
func TestResumeWorksWhenTheAuditRowsHaveExpired(t *testing.T) {
	ctx := context.Background()
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(ctx, "dev.042@corp.example")
	st.bySubject[hash] = 6
	interrupt(t, e, st, keys, hash, 2)
	st.proofs = nil // the erase-started record expired
	n, err := e.Resume(ctx)
	if err != nil || n != 1 || st.bySubject[hash] != 0 || len(noteLeft(t, keys)) != 0 {
		t.Fatalf("%d %v rows %d notes %v", n, err, st.bySubject[hash], noteLeft(t, keys))
	}
	if len(st.proofs) != 1 || st.proofs[0].Action != ProofErased || st.proofs[0].RowsBefore != 6 || st.proofs[0].EraseID != "e1" || st.proofs[0].Detail != ResumedDetail {
		t.Fatalf("%+v", st.proofs)
	}
	reader := &capture.ConfigMapKeys{Client: keys.Kube, Namespace: testNS}
	reader.Load(canceled())
	if !reader.Erased(hash) {
		t.Fatal("the person is not marked")
	}
	// The person is still listed (from the mark), without a date, when the records are gone too.
	st.proofs = nil
	if people, err := ErasedPeople(ctx, keys, st); err != nil || len(people) != 1 || people[0].Unfinished || !people[0].At.IsZero() {
		t.Fatalf("%+v %v", people, err)
	}
}

// #913 (6): during a rollout two consoles recover the same erasure. Every step is safe to repeat: the end state is one finished erasure, no note, no
// rows (the second recovery may write a second erased record with the same ID).
func TestTwoRecoveriesOfOneErasureLeaveAFinishedErasure(t *testing.T) {
	ctx := context.Background()
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(ctx, "dev.042@corp.example")
	st.bySubject[hash] = 5
	interrupt(t, e, st, keys, hash, 2)
	other := &CaptureErase{Keys: keys, Store: st, Now: e.Now}
	st.onErase = func() { // the second console runs its recovery while the first one deletes
		st.onErase = nil
		if n, err := other.Resume(ctx); err != nil || n != 1 {
			t.Errorf("second recovery: %d %v", n, err)
		}
	}
	if n, err := e.Resume(ctx); err != nil || n != 1 {
		t.Fatalf("first recovery: %d %v", n, err)
	}
	if n := countProofs(st, ProofErased); n < 1 || n > 2 {
		t.Fatalf("%d erased records", n)
	}
	for _, p := range st.proofs {
		if p.Action == ProofErased && (p.EraseID != "e1" || p.RowsAfter != 0) {
			t.Fatalf("%+v", p)
		}
	}
	recs, _ := st.EraseRecords(ctx)
	if recs[hash].Unfinished || st.bySubject[hash] != 0 || len(noteLeft(t, keys)) != 0 {
		t.Fatalf("end state: %+v rows %d notes %v", recs[hash], st.bySubject[hash], noteLeft(t, keys))
	}
	if n, err := e.Resume(ctx); err != nil || n != 0 {
		t.Fatalf("a third start: %d %v", n, err)
	}
}

// #903: a row that ClickHouse stored after the erasure is deleted by the sweep, with a record that says so; also for a person whose erasure did not
// finish (a note and the mark: the rows are an erased person's rows); the people without rows are left alone; a second sweep does nothing.
func TestSweepDeletesRowsThatAreStoredAfterTheErasure(t *testing.T) {
	ctx := context.Background()
	e, st, keys, copies := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(ctx, "dev.042@corp.example")
	other, _ := keys.SubjectHash(ctx, "other@corp.example")
	unfinished, _ := keys.SubjectHash(ctx, "unfinished@corp.example")
	st.bySubject[hash] = 2
	if _, err := e.Erase(ctx, "admin@corp.example", "dev.042@corp.example", "", "Case 1"); err != nil {
		t.Fatal(err)
	}
	if err := keys.MarkErased(ctx, other); err != nil { // erased before, no late rows
		t.Fatal(err)
	}
	if err := keys.MarkErasing(ctx, unfinished, "e9"); err != nil { // an erasure that did not finish: its note stays
		t.Fatal(err)
	}
	if err := keys.MarkErased(ctx, unfinished); err != nil {
		t.Fatal(err)
	}
	st.bySubject[hash] = 3 // the late write
	st.bySubject[unfinished] = 8
	st.order, *copies = nil, nil
	n, err := e.SweepErased(ctx)
	if err != nil || n != 2 || st.bySubject[hash] != 0 || st.bySubject[unfinished] != 0 {
		t.Fatalf("%d %v rows %d, the unfinished person's rows %d", n, err, st.bySubject[hash], st.bySubject[unfinished])
	}
	if notes, _ := keys.ErasingNotes(ctx); notes[unfinished] != "e9" {
		t.Fatalf("the sweep removed a note: %v", notes) // only the erasure's own finish removes it
	}
	last := st.proofs[len(st.proofs)-1]
	if st.proofs[len(st.proofs)-2].SubjectHash == hash {
		last = st.proofs[len(st.proofs)-2]
	}
	if last.Action != ProofErasedLate || last.SubjectHash != hash || last.RowsBefore != 3 || last.RowsAfter != 0 || last.Actor != "ambit-console" || last.Detail != ProofErasedLateDetail {
		t.Fatalf("%+v", last)
	}
	if len(*copies) != 2 {
		t.Fatalf("copies: %d", len(*copies))
	}
	st.order = nil
	if n, err := e.SweepErased(ctx); err != nil || n != 0 || countProofs(st, ProofErasedLate) != 2 {
		t.Fatalf("second sweep: %d %v", n, err)
	}
	// An erased-late record is not an erasure: the person is not unfinished and not erased twice.
	if recs, _ := st.EraseRecords(ctx); recs[hash].Unfinished {
		t.Fatalf("%+v", recs[hash])
	}
}

// The sweep needs the audit table (the record of what it deleted), and does nothing when nobody was erased.
func TestSweepDoesNothingWithoutMarksOrTable(t *testing.T) {
	ctx := context.Background()
	e, st, keys, _ := eraseFixture(t)
	if n, err := e.SweepErased(ctx); err != nil || n != 0 || len(st.order) != 0 {
		t.Fatalf("no marks: %d %v %v", n, err, st.order)
	}
	hash, _ := keys.SubjectHash(ctx, "dev.042@corp.example")
	if err := keys.MarkErased(ctx, hash); err != nil {
		t.Fatal(err)
	}
	st.bySubject[hash] = 1
	st.never = true
	if n, err := e.SweepErased(ctx); err != nil || n != 0 || st.bySubject[hash] != 1 {
		t.Fatalf("no table: %d %v", n, err)
	}
}

// #913 (5): with capture turned on and no audit table yet, the erase route says "starting" (503 with Retry-After and a code); with capture off it
// keeps the 409 "never turned on".
func TestEraseRouteAnswersStartingWhileTheTableIsNotThereYet(t *testing.T) {
	e, st, _, _ := eraseFixture(t)
	st.never = true
	_, _, auth := catalogFixture(t)
	for _, enabled := range []bool{true, false} {
		e.Enabled = enabled
		srv := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Namespace: testNS, Erase: e})
		r := do(t, srv, "POST", "/api/capture/erase", freshAdmin(auth), map[string]string{"email": "dev.042@corp.example", "reason": "Case 4411"})
		if enabled {
			if r.Code != http.StatusServiceUnavailable || r.Header().Get("Retry-After") != "5" ||
				!strings.Contains(r.Body.String(), `"code":"capture-starting"`) || !strings.Contains(r.Body.String(), "Capture is starting. Try again in a few seconds.") {
				t.Fatalf("enabled: %d %v %s", r.Code, r.Header(), r.Body)
			}
		} else if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "Capture was never turned on") {
			t.Fatalf("disabled: %d %s", r.Code, r.Body)
		}
	}
	if len(st.order) != 0 {
		t.Fatalf("something was written: %v", st.order)
	}
	// With the table there, the same request erases.
	st.never, e.Enabled = false, true
	srv := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Namespace: testNS, Erase: e})
	if r := do(t, srv, "POST", "/api/capture/erase", freshAdmin(auth), map[string]string{"email": "dev.042@corp.example", "reason": "Case 4411"}); r.Code != http.StatusOK {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// #920: a start while the audit table is not made yet answers 503 "capture-starting" and leaves no window; after the table is there, the window starts.
func TestStartAnswersStartingWhileTheAuditTableIsNotThereYet(t *testing.T) {
	f := newCapFix(t)
	f.store.insertErr = &clickhouse.Exception{Code: 60, Name: "DB::Exception", Message: "Table otel.ambit_capture_audit_v1 does not exist"}
	ck, _ := f.admin()
	r := f.req("POST", "/api/capture/windows", ck, startBody())
	if r.Code != http.StatusServiceUnavailable || r.Header().Get("Retry-After") != "5" ||
		!strings.Contains(r.Body.String(), `"code":"capture-starting"`) || !strings.Contains(r.Body.String(), "Capture is starting. Try again in a few seconds.") {
		t.Fatalf("%d %v %s", r.Code, r.Header(), r.Body)
	}
	if all, _ := f.win.Windows(t.Context()); len(all) != 0 {
		t.Fatalf("a window exists: %v", all)
	}
	if got := f.store.records_("stop"); len(got) != 0 {
		t.Fatalf("a stop was recorded for a start that was never recorded: %+v", got)
	}
	// Another ClickHouse error stays a failed start.
	f.store.insertErr = &clickhouse.Exception{Code: 159, Name: "DB::Exception", Message: "Timeout exceeded"}
	if r := f.req("POST", "/api/capture/windows", ck, startBody()); r.Code != http.StatusInternalServerError || !strings.Contains(r.Body.String(), "start-failed") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	f.store.insertErr = nil
	f.start() // the table is there: the window starts
}

// #913 (4): the expiry treats "a DELETE of this window is still running" as not yet: no error, no proof of the deletion, the window stays; the next pass
// finishes it.
func TestExpiryWaitsForARunningDelete(t *testing.T) {
	end := cwNow.Add(-8 * 24 * time.Hour)
	e, st, k, _ := expiryFixture(t, endedWindow("cw-a", end, 168*time.Hour))
	st.rows["cw-a"] = 4
	st.running = true
	if err := e.Once(t.Context()); err != nil {
		t.Fatalf("a running DELETE is not a failure: %v", err)
	}
	if countProofs(&eraseStore{memStore: st}, ProofRowsDeleted) != 0 || stateOf(t, k, "cw-a").State == v1.CaptureDeleted {
		t.Fatalf("the window was finished while the DELETE still ran: %+v", st.proofs)
	}
	st.running = false
	if err := e.Once(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(t, k, "cw-a").State; got != v1.CaptureDeleted || countProofs(&eraseStore{memStore: st}, ProofRowsDeleted) != 1 || st.proofs[len(st.proofs)-1].RowsBefore != 4 {
		t.Fatalf("state %s, proofs %+v", got, st.proofs)
	}
}

// Review: an erasure that left a note (its first record was written, its mark was not) and is asked again: when the second erasure cannot write its
// first record, the note of the first one is put back, so the next start still finishes the first one.
func TestAnErasureThatDoesNotStartPutsTheEarlierNoteBack(t *testing.T) {
	ctx := context.Background()
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(ctx, "dev.042@corp.example")
	interrupt(t, e, st, keys, hash, 2) // the first erasure (ID e1) stopped after its first record
	st.failInsert = ProofEraseStarted
	if _, err := e.Erase(ctx, "sec.lead@corp.example", "dev.042@corp.example", "", "Case 4411"); err == nil {
		t.Fatal("the erasure started without its first record")
	}
	if notes, _ := keys.ErasingNotes(ctx); notes[hash] != "e1" {
		t.Fatalf("the note of the first erasure is gone: %v", notes)
	}
	// With no earlier note, a failed start leaves none.
	other, _ := keys.SubjectHash(ctx, "other@corp.example")
	st.failInsert = ProofEraseStarted
	if _, err := e.Erase(ctx, "sec.lead@corp.example", "other@corp.example", "", "Case 4412"); err == nil {
		t.Fatal("the erasure started without its first record")
	}
	if notes, _ := keys.ErasingNotes(ctx); len(notes) != 1 || notes[other] != "" {
		t.Fatalf("notes: %v", notes)
	}
}

// Review: capture is off, and the audit table is one of an older release (no erase_id): the console adds the column; with no table it does nothing and
// does not fail; another error is an error.
func TestEnsureAuditColumnAddsErasureIDWithoutCaptureOn(t *testing.T) {
	var got []string
	ok := &fakeExec{f: func(q string) error { got = append(got, q); return nil }}
	if err := EnsureAuditColumn(t.Context(), ok); err != nil || len(got) != 1 || !strings.Contains(got[0], "ADD COLUMN IF NOT EXISTS erase_id") {
		t.Fatalf("%v %v", err, got)
	}
	noTable := &fakeExec{f: func(string) error {
		return &clickhouse.Exception{Code: 60, Name: "DB::Exception", Message: "Table does not exist"}
	}}
	if err := EnsureAuditColumn(t.Context(), noTable); err != nil {
		t.Fatalf("capture was never on: %v", err)
	}
	down := &fakeExec{f: func(string) error { return &clickhouse.Exception{Code: 159, Name: "DB::Exception", Message: "Timeout"} }}
	if err := EnsureAuditColumn(t.Context(), down); err == nil {
		t.Fatal("a timeout is not success")
	}
}

type fakeExec struct{ f func(string) error }

func (e *fakeExec) ExecContext(_ context.Context, q string, _ ...any) (sql.Result, error) {
	return nil, e.f(q)
}

// Review: an erasure that runs in this console is not asked for a second time at once, and the sweep leaves it alone (its answer counts its own rows).
func TestAnErasureThatRunsHereIsNotStartedTwiceAndNotSwept(t *testing.T) {
	ctx := context.Background()
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(ctx, "dev.042@corp.example")
	st.bySubject[hash] = 5
	if err := keys.MarkErased(ctx, hash); err != nil {
		t.Fatal(err)
	}
	if !e.begin(hash) {
		t.Fatal("begin")
	}
	if _, err := e.Erase(ctx, "admin@corp.example", "dev.042@corp.example", "", "Case 1"); !errors.Is(err, ErrErasureRunning) {
		t.Fatalf("%v", err)
	}
	if n, err := e.SweepErased(ctx); err != nil || n != 0 || st.bySubject[hash] != 5 {
		t.Fatalf("the sweep took the rows of a running erasure: %d %v rows %d", n, err, st.bySubject[hash])
	}
	e.end(hash)
	if n, err := e.SweepErased(ctx); err != nil || n != 1 || st.bySubject[hash] != 0 {
		t.Fatalf("after it ended: %d %v rows %d", n, err, st.bySubject[hash])
	}
}

// Review F1: capture is off and the audit table is one of an older release (no erase_id yet): the erase route says "try again" (503) and writes nothing;
// with no table at all and capture off, it is still "never turned on" (409).
func TestEraseRouteWithCaptureOffAndATableWithoutTheColumnAnswersStarting(t *testing.T) {
	e, st, _, _ := eraseFixture(t)
	e.Enabled = false
	_, _, auth := catalogFixture(t)
	srv := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Namespace: testNS, Erase: e})
	st.noColumn = true
	r := do(t, srv, "POST", "/api/capture/erase", freshAdmin(auth), map[string]string{"email": "dev.042@corp.example", "reason": "Case 4411"})
	if r.Code != http.StatusServiceUnavailable || r.Header().Get("Retry-After") != "5" || !strings.Contains(r.Body.String(), `"code":"capture-starting"`) {
		t.Fatalf("%d %v %s", r.Code, r.Header(), r.Body)
	}
	if len(st.order) != 0 || len(st.proofs) != 0 {
		t.Fatalf("something was written: %v %v", st.order, st.proofs)
	}
	st.noColumn, st.never = false, true
	if r := do(t, srv, "POST", "/api/capture/erase", freshAdmin(auth), map[string]string{"email": "dev.042@corp.example", "reason": "Case 4411"}); r.Code != http.StatusConflict {
		t.Fatalf("no table: %d %s", r.Code, r.Body)
	}
	// The sweep does nothing while the table is not ready, and does not fail.
	ctx := context.Background()
	keys := e.Keys
	h, _ := keys.SubjectHash(ctx, "dev.042@corp.example")
	if err := keys.MarkErased(ctx, h); err != nil {
		t.Fatal(err)
	}
	st.never, st.noColumn = false, true
	if n, err := e.SweepErased(ctx); err != nil || n != 0 {
		t.Fatalf("%d %v", n, err)
	}
}

// Review F2: an erasure that stopped after its mark. At the console's start the recovery goes first, and the erased record counts the rows; the sweep, which
// starts after the first attempt, finds nothing and writes no erased-late record.
func TestRecoveryCountsTheRowsOfAnUnfinishedErasureBeforeTheFirstSweep(t *testing.T) {
	ctx := context.Background()
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(ctx, "dev.042@corp.example")
	st.bySubject[hash] = 7
	interrupt(t, e, st, keys, hash, 3) // the note, erase-started and the mark; no deletion
	first := make(chan struct{})
	done := make(chan struct{})
	go func() { e.RunResume(ctx, first); close(done) }()
	<-first
	<-done
	if n, err := e.SweepErased(ctx); err != nil || n != 0 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if countProofs(st, ProofErasedLate) != 0 {
		t.Fatalf("the rows of the unfinished erasure were recorded as late: %+v", st.proofs)
	}
	var erased *CaptureProof
	for i := range st.proofs {
		if st.proofs[i].Action == ProofErased {
			erased = &st.proofs[i]
		}
	}
	if erased == nil || erased.RowsBefore != 7 || erased.EraseID != "e1" {
		t.Fatalf("%+v", st.proofs)
	}
}

// The first attempt closes the channel also when it fails (the sweep must not wait for a recovery that cannot work).
func TestRunResumeSaysThatItsFirstAttemptIsOverAlsoWhenItFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(ctx, "dev.042@corp.example")
	interrupt(t, e, st, keys, hash, 2)
	st.failRows = errors.New("clickhouse is down")
	e.Settle = 0
	first := make(chan struct{})
	go e.RunResume(ctx, first)
	select {
	case <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("the first attempt did not end")
	}
}

// Review F3: a note that Resume skips because an erasure of that person runs here is an error, so that RunResume tries it again.
func TestResumeReportsANoteItSkipsBecauseAnErasureRuns(t *testing.T) {
	ctx := context.Background()
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(ctx, "dev.042@corp.example")
	interrupt(t, e, st, keys, hash, 2)
	if !e.begin(hash) {
		t.Fatal("begin")
	}
	if n, err := e.Resume(ctx); err == nil || n != 0 {
		t.Fatalf("%d %v", n, err)
	}
	e.end(hash)
	if n, err := e.Resume(ctx); err != nil || n != 1 {
		t.Fatalf("after the erasure ended: %d %v", n, err)
	}
}
