package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/capture"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// eraseStore adds what an erasure needs to memStore: rows by subject hash and Sessions rows by email.
type eraseStore struct {
	*memStore
	bySubject                                       map[string]uint64
	steps                                           map[string]uint64
	stepsSubjects                                   map[string][]ErasedSubject
	tombstonePairs, tombstoneSubjects, tombstoneAny []string
	tombstoneRowSubjects                            []string
	tombstoneSaltFingerprint                        string
	tombstoneScope                                  *EraseScope
	failTombstones                                  error
	order                                           []string // what happened, in order
	never                                           bool     // capture was never turned on: no audit table
	noColumn                                        bool     // the audit table is there, an older one without the column erase_id
	failRows                                        error    // EraseSubject fails with it
	onErase                                         func()   // called at the start of EraseSubject (a test does what another console does meanwhile)
	eraseIdentities                                 []ErasedIdentity
}

func (e *eraseStore) Ready(context.Context) (bool, error)       { return !e.never && !e.noColumn, nil }
func (e *eraseStore) TableExists(context.Context) (bool, error) { return !e.never, nil }

// EraseRecords reads the proofs the way the audit table does: the newest erase-started of each person, and whether an erased record with its ID
// (or, for a record without an ID, a later one without an ID) exists.
func (e *eraseStore) EraseRecords(context.Context) (map[string]ErasedPerson, error) {
	out := map[string]ErasedPerson{}
	for _, p := range e.proofs {
		h := padHash(p.SubjectHash)
		if p.Action == ProofEraseStarted {
			if cur, ok := out[h]; !ok || p.Time.After(cur.At) {
				out[h] = ErasedPerson{SubjectHash: h, Actor: p.Actor, At: p.Time, EraseID: p.EraseID}
			}
		}
	}
	for h, started := range out {
		finished := false
		for _, p := range e.proofs {
			if p.Action == ProofErased && padHash(p.SubjectHash) == h && p.EraseID == started.EraseID && (started.EraseID != "" || p.Time.After(started.At)) {
				finished = true
				started.Detail = p.Detail
			}
		}
		started.Unfinished = !finished && h != noSubjectHash
		out[h] = started
	}
	return out, nil
}

func (e *eraseStore) InsertProof(ctx context.Context, p CaptureProof) error {
	e.order = append(e.order, "proof:"+p.Action)
	return e.memStore.InsertProof(ctx, p)
}
func (e *eraseStore) EraseSubject(_ context.Context, h string) (uint64, uint64, error) {
	e.order = append(e.order, "rows")
	if e.onErase != nil {
		e.onErase()
	}
	if e.failRows != nil {
		return 0, 0, e.failRows
	}
	n := e.bySubject[h]
	delete(e.bySubject, h)
	return n, 0, nil
}

// EraseLate deletes the rows that "bySubject" holds for the people it is asked about, as ClickHouse does.
func (e *eraseStore) EraseLate(_ context.Context, hashes []string) ([]LateErasure, error) {
	e.order = append(e.order, "late")
	var out []LateErasure
	for _, h := range hashes {
		if n := e.bySubject[h]; n > 0 {
			delete(e.bySubject, h)
			out = append(out, LateErasure{SubjectHash: h, Before: n})
		}
	}
	return out, nil
}
func (e *eraseStore) FindErasedIdentity(_ context.Context, email string) (ErasedIdentity, error) {
	e.order = append(e.order, "subjects")
	return ErasedIdentity{Subjects: e.stepsSubjects[email]}, nil
}
func (e *eraseStore) EraseSteps(_ context.Context, email string, identity ErasedIdentity) (uint64, error) {
	e.order = append(e.order, "steps")
	e.eraseIdentities = append(e.eraseIdentities, identity)
	n := e.steps[email]
	delete(e.steps, email)
	return n, nil
}
func (e *eraseStore) AddSubjectTombstones(_ context.Context, saltFingerprint string, scope *EraseScope, rowSubjectHashes, pairHashes, subjectHashes, anyHashes []string) error {
	e.order = append(e.order, "tombstones")
	if e.failTombstones != nil {
		return e.failTombstones
	}
	e.tombstoneSaltFingerprint = saltFingerprint
	e.tombstoneScope = scope
	e.tombstoneRowSubjects = append(e.tombstoneRowSubjects, rowSubjectHashes...)
	e.tombstonePairs = append(e.tombstonePairs, pairHashes...)
	e.tombstoneSubjects = append(e.tombstoneSubjects, subjectHashes...)
	e.tombstoneAny = append(e.tombstoneAny, anyHashes...)
	return nil
}

func eraseFixture(t *testing.T) (*CaptureErase, *eraseStore, *CaptureKeys, *[]*logspb.LogRecord) {
	t.Helper()
	keys, _ := newKeys()
	if err := keys.Provision(context.Background(), "cw-a"); err != nil {
		t.Fatal(err)
	}
	st := &eraseStore{memStore: &memStore{rows: map[string]uint64{}}, bySubject: map[string]uint64{}, steps: map[string]uint64{}, stepsSubjects: map[string][]ErasedSubject{}}
	var copies []*logspb.LogRecord
	return &CaptureErase{Keys: keys, Store: st, Emit: func(r *logspb.LogRecord) { copies = append(copies, r) }}, st, keys, &copies
}

// The person's rows go in every window, the receiver is told first so that nothing of them is stored again, and the proof says how many.
func TestEraseDeletesThePersonAndWritesTheProof(t *testing.T) {
	e, st, keys, copies := eraseFixture(t)
	hash, _ := keys.SubjectHash(context.Background(), "dev.042@corp.example")
	other, _ := keys.SubjectHash(context.Background(), "other@corp.example")
	st.bySubject[hash], st.bySubject[other] = 5, 9
	st.steps["dev.042@corp.example"] = 12
	res, err := e.Erase(context.Background(), "Sec.Lead@corp.example", "Dev.042@Corp.example", "", "Case 4411")
	if err != nil {
		t.Fatal(err)
	}
	if res.CaptureRows != 5 || res.SessionRows != 12 || st.bySubject[other] != 9 {
		t.Fatalf("%+v others: %d", res, st.bySubject[other])
	}
	// Recorded first; the marker before any deletion; the proof last.
	if strings.Join(st.order, ",") != "proof:erase-started,rows,subjects,steps,proof:erased" {
		t.Fatalf("order: %v", st.order)
	}
	reader := &capture.ConfigMapKeys{Client: keys.Kube, Namespace: testNS}
	reader.Load(canceled())
	if !reader.Erased(hash) || reader.Erased(other) {
		t.Fatal("the marker is wrong")
	}
	last := st.proofs[len(st.proofs)-1]
	if last.Action != ProofErased || last.RowsBefore != 5 || last.RowsAfter != 0 || last.SubjectHash != hash || last.Actor != "sec.lead@corp.example" || last.Reason != "Case 4411" {
		t.Fatalf("%+v", last)
	}
	for _, p := range st.proofs { // the proof holds no email
		if strings.Contains(strings.ToLower(p.Reason+p.Actor+p.SubjectHash+p.Window), "dev.042") {
			t.Fatalf("the proof names the person: %+v", p)
		}
	}
	if len(*copies) != 2 {
		t.Fatalf("copies: %d", len(*copies))
	}
	joined := strings.Join(res.Statements, "\n")
	for _, want := range []string{"otel.otel_logs DELETE WHERE lowerUTF8(LogAttributes['jwt.email']) = lowerUTF8('dev.042@corp.example')", "otel.ambit_calls_daily_v3 DELETE WHERE lowerUTF8(email) = lowerUTF8('dev.042@corp.example')"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in\n%s", want, joined)
		}
	}
}

// Nothing is deleted when the first record cannot be written: an erasure that cannot be proved does not start.
func TestEraseDoesNothingWhenTheFirstRecordFails(t *testing.T) {
	e, st, keys, _ := eraseFixture(t)
	hash, _ := keys.SubjectHash(context.Background(), "dev.042@corp.example")
	st.bySubject[hash] = 5
	st.failInsert = "erase-started"
	if _, err := e.Erase(context.Background(), "admin@corp.example", "dev.042@corp.example", "", "x"); err == nil {
		t.Fatal("no error")
	}
	if st.bySubject[hash] != 5 || len(st.order) != 1 {
		t.Fatalf("something was deleted: %v", st.order)
	}
	reader := &capture.ConfigMapKeys{Client: keys.Kube, Namespace: testNS}
	reader.Load(canceled())
	if reader.Erased(hash) {
		t.Fatal("the marker is set")
	}
	if left := noteLeft(t, keys); len(left) != 0 { // the note of an erasure that did not begin is removed again
		t.Fatalf("notes: %v", left)
	}
}

// What goes into the statements cannot break out of the quotes.
func TestEraseRefusesAnEmailThatCannotBeQuoted(t *testing.T) {
	e, st, _, _ := eraseFixture(t)
	for _, bad := range []string{"", "a'; DROP TABLE x; --@b.co", `a\@b.co`, "a b@c.co", "a\n@b.co", strings.Repeat("a", 201) + "@b.co"} {
		_, err := e.Erase(context.Background(), "admin@corp.example", bad, "", "x")
		var in *CaptureInputError
		if !errors.As(err, &in) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if len(st.order) != 0 {
		t.Fatalf("%v", st.order)
	}
	if _, err := e.Erase(context.Background(), "admin@corp.example", "dev@corp.example", "", " "); err == nil {
		t.Fatal("an erasure without a reason was accepted")
	}
}

// The HTTP route: admins only, JSON only.
func TestEraseAPI(t *testing.T) {
	e, st, keys, _ := eraseFixture(t)
	hash, _ := keys.SubjectHash(context.Background(), "dev.042@corp.example")
	st.bySubject[hash] = 2
	h, _, auth := catalogFixture(t)
	_ = h
	cat := &Catalog{Namespace: testNS, Erase: e}
	srv := NewServer(auth, testSPA, LoginOptions{}, cat)
	body := map[string]string{"email": "dev.042@corp.example", "reason": "Case 4411"}
	for _, role := range []string{RoleViewer, RoleApprover} {
		if r := do(t, srv, "POST", "/api/capture/erase", as(auth, role), body); r.Code != http.StatusForbidden {
			t.Errorf("%s: %d", role, r.Code)
		}
	}
	if r := do(t, srv, "POST", "/api/capture/erase", nil, body); r.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d", r.Code)
	}
	if len(st.order) != 0 {
		t.Fatalf("a refused call deleted something: %v", st.order)
	}
	if r := do(t, srv, "POST", "/api/capture/erase", staleAdmin(auth), body); r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "fresh-sign-in") {
		t.Errorf("an admin who signed in long ago: %d %s", r.Code, r.Body)
	}
	if len(st.order) != 0 {
		t.Fatalf("a stale sign-in deleted something: %v", st.order)
	}
	r := do(t, srv, "POST", "/api/capture/erase", freshAdmin(auth), body)
	var got EraseResult
	if err := json.NewDecoder(r.Body).Decode(&got); err != nil || r.Code != 200 || got.CaptureRows != 2 || len(got.Statements) == 0 {
		t.Fatalf("%d %+v %v", r.Code, got, err)
	}
	if r := do(t, srv, "POST", "/api/capture/erase", freshAdmin(auth), map[string]string{"email": "a'b@c.co", "reason": "x"}); r.Code != http.StatusBadRequest {
		t.Errorf("bad email: %d", r.Code)
	}
	for _, bad := range []string{"unknown", "a@b@c.co", "@c.co", "a@"} {
		if r := do(t, srv, "POST", "/api/capture/erase", freshAdmin(auth), map[string]string{"email": bad, "reason": "x"}); r.Code != http.StatusBadRequest {
			t.Errorf("%q: %d", bad, r.Code)
		}
	}
}

// The reason is kept in the record of the erasure: the person's email must not be in it.
func TestEraseRefusesAReasonThatNamesThePerson(t *testing.T) {
	e, st, _, _ := eraseFixture(t)
	_, err := e.Erase(context.Background(), "admin@corp.example", "dev.042@corp.example", "", "request of Dev.042@corp.example")
	var in *CaptureInputError
	if !errors.As(err, &in) || len(st.order) != 0 {
		t.Fatalf("%v %v", err, st.order)
	}
}

// Capture was never used (no salt and no ConfigMap): an erasure makes the salt, writes the erased mark and deletes the
// Sessions rows, so nothing of the person can be restored later.
func TestEraseWithoutCaptureStillErasesTheSessions(t *testing.T) {
	keys, kube := newKeys() // no Provision: no ConfigMap
	st := &eraseStore{memStore: &memStore{rows: map[string]uint64{}}, bySubject: map[string]uint64{}, steps: map[string]uint64{"dev.042@corp.example": 3}}
	e := &CaptureErase{Keys: keys, Store: st}
	res, err := e.Erase(context.Background(), "admin@corp.example", "dev.042@corp.example", "", "Case 4411")
	if err != nil || res.SessionRows != 3 || res.CaptureRows != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if strings.Join(st.order, ",") != "proof:erase-started,rows,subjects,steps,proof:erased" {
		t.Fatalf("%v", st.order)
	}
	cm, err := kube.CoreV1().ConfigMaps(testNS).Get(context.Background(), capture.PubKeysConfigMap, metav1.GetOptions{})
	if err != nil || cm.Data["salt"] == "" {
		t.Fatalf("no install salt was made: %v %v", cm, err)
	}
	hash, _ := keys.SubjectHash(context.Background(), "dev.042@corp.example")
	reader := &capture.ConfigMapKeys{Client: kube, Namespace: testNS}
	reader.Load(canceled())
	if !reader.Erased(hash) {
		t.Fatal("the erased mark was not written")
	}
}

// A clock that moves on at each call, so that a record written later is later (the tests do not wait).
func steppingClock() func() time.Time {
	t := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	return func() time.Time { t = t.Add(time.Second); return t }
}

// The writes of Erase, in order: (1) the note erasing.<hash> in the ConfigMap, (2) the record erase-started, (3) the mark erased.<hash>, (4) the
// deletion of the rows, (5) the record erased. interrupt does the first n of them, as the console did before it stopped (#791). The record of
// the step 6 (the note is removed) is the end of Erase.
func interrupt(t *testing.T, e *CaptureErase, st *eraseStore, keys *CaptureKeys, hash string, n int) {
	t.Helper()
	ctx := context.Background()
	if err := keys.MarkErasing(ctx, hash, "e1"); err != nil {
		t.Fatal(err)
	}
	if n >= 2 {
		if err := e.record(ctx, CaptureProof{Time: e.Now().UTC(), Action: ProofEraseStarted, Actor: "sec.lead@corp.example", SubjectHash: hash, Reason: "Case 4411", EraseID: "e1"}); err != nil {
			t.Fatal(err)
		}
	}
	if n >= 3 {
		if err := keys.MarkErased(ctx, hash); err != nil {
			t.Fatal(err)
		}
	}
	if n >= 4 {
		if _, _, err := st.EraseSubject(ctx, hash); err != nil {
			t.Fatal(err)
		}
	}
	if n >= 5 {
		if err := e.record(ctx, CaptureProof{Time: e.Now().UTC(), Action: ProofErased, Actor: "sec.lead@corp.example", SubjectHash: hash, Reason: "Case 4411", RowsBefore: 4, EraseID: "e1"}); err != nil {
			t.Fatal(err)
		}
	}
	st.order = nil
}

func countProofs(st *eraseStore, action string) (n int) {
	for _, p := range st.proofs {
		if p.Action == action {
			n++
		}
	}
	return
}

func noteLeft(t *testing.T, keys *CaptureKeys) []string {
	t.Helper()
	left, err := keys.ErasingMarks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return left
}

// #791: a console that stopped after any one of the writes of an erasure finishes it at the next start, by the hash that its own note names:
// the mark is set, the rows are gone, the note is removed, and there is one erased record (none is added when it was written already). A second
// start repeats nothing.
func TestResumeFinishesAnErasureStoppedAfterAnyWrite(t *testing.T) {
	for n := 1; n <= 5; n++ {
		e, st, keys, _ := eraseFixture(t)
		e.Now = steppingClock()
		hash, _ := keys.SubjectHash(context.Background(), "dev.042@corp.example")
		st.bySubject[hash] = 4
		interrupt(t, e, st, keys, hash, n)
		before := countProofs(st, ProofErased)

		got, err := e.Resume(context.Background())
		want := 1
		if n == 5 {
			want = 0 // the erased record was written: only the note is removed
		}
		if err != nil || got != want {
			t.Fatalf("stopped after write %d: %d %v", n, got, err)
		}
		reader := &capture.ConfigMapKeys{Client: keys.Kube, Namespace: testNS}
		reader.Load(canceled())
		if !reader.Erased(hash) && n < 5 {
			t.Fatalf("stopped after write %d: the person is not marked", n)
		}
		if st.bySubject[hash] != 0 || len(noteLeft(t, keys)) != 0 {
			t.Fatalf("stopped after write %d: rows %d, notes %v", n, st.bySubject[hash], noteLeft(t, keys))
		}
		if countProofs(st, ProofErased) != 1 || (n < 5 && before != 0) {
			t.Fatalf("stopped after write %d: %d erased records", n, countProofs(st, ProofErased))
		}
		if n < 5 {
			last := st.proofs[len(st.proofs)-1]
			// The console signs in its own name: it never copies an admin or a case from a row it read.
			if last.Action != ProofErased || last.SubjectHash != hash || last.Actor != "ambit-console" || last.Reason != "" || last.RowsAfter != 0 || last.Detail != ResumedDetail {
				t.Fatalf("stopped after write %d: %+v", n, last)
			}
		}
		st.order = nil
		for i := 0; i < 2; i++ { // two more starts in a row
			if got, err := e.Resume(context.Background()); err != nil || got != 0 {
				t.Fatalf("stopped after write %d, restart %d: %d %v", n, i+2, got, err)
			}
		}
		if len(st.order) != 0 || countProofs(st, ProofErased) != 1 {
			t.Fatalf("stopped after write %d: a finished erasure was repeated: %v", n, st.order)
		}
	}
}

// A row in the audit table alone is not an erasure of the console: nothing is marked, deleted or proved, and the person is not listed (#791).
func TestResumeIgnoresAnAuditRowWithoutTheConsolesNote(t *testing.T) {
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(context.Background(), "dev.042@corp.example")
	st.bySubject[hash] = 4
	if err := st.InsertProof(context.Background(), CaptureProof{Time: e.Now().UTC(), Action: ProofEraseStarted, Actor: "someone@corp.example", SubjectHash: hash, Reason: "x"}); err != nil {
		t.Fatal(err)
	}
	st.order = nil
	if n, err := e.Resume(context.Background()); err != nil || n != 0 {
		t.Fatalf("%d %v", n, err)
	}
	reader := &capture.ConfigMapKeys{Client: keys.Kube, Namespace: testNS}
	reader.Load(canceled())
	if reader.Erased(hash) || st.bySubject[hash] != 4 || len(st.order) != 0 || countProofs(st, ProofErased) != 0 {
		t.Fatalf("a forged record had an effect: marked %v, rows %d, %v, %d erased records", reader.Erased(hash), st.bySubject[hash], st.order, countProofs(st, ProofErased))
	}
	if got, err := ErasedPeople(context.Background(), keys, st); err != nil || len(got) != 0 {
		t.Fatalf("a forged record is listed: %+v %v", got, err)
	}
}

// An erased record that exists means nothing is repeated: a whole erasure, then a start. The note is gone at the end of the erasure.
func TestResumeLeavesAFinishedErasureAlone(t *testing.T) {
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(context.Background(), "dev.042@corp.example")
	st.bySubject[hash] = 2
	if _, err := e.Erase(context.Background(), "sec.lead@corp.example", "dev.042@corp.example", "", "Case 4411"); err != nil {
		t.Fatal(err)
	}
	if left := noteLeft(t, keys); len(left) != 0 {
		t.Fatalf("notes after a finished erasure: %v", left)
	}
	st.order = nil
	if n, err := e.Resume(context.Background()); err != nil || n != 0 || len(st.order) != 0 {
		t.Fatalf("%d %v %v", n, err, st.order)
	}
}

// An erasure that failed in the middle (the admin saw the error) leaves the note, so that the next start finishes it.
func TestAnErasureThatFailsLeavesTheNoteForTheNextStart(t *testing.T) {
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(context.Background(), "dev.042@corp.example")
	st.bySubject[hash] = 3
	st.failRows = errors.New("clickhouse is down")
	if _, err := e.Erase(context.Background(), "sec.lead@corp.example", "dev.042@corp.example", "", "Case 4411"); err == nil {
		t.Fatal("no error")
	}
	if left := noteLeft(t, keys); len(left) != 1 || left[0] != hash {
		t.Fatalf("notes: %v", left)
	}
	people, _ := ErasedPeople(context.Background(), keys, st)
	if len(people) != 1 || !people[0].Unfinished || people[0].Actor != "sec.lead@corp.example" {
		t.Fatalf("%+v", people)
	}
	st.failRows = nil
	if n, err := e.Resume(context.Background()); err != nil || n != 1 || st.bySubject[hash] != 0 {
		t.Fatalf("%d %v rows %d", n, err, st.bySubject[hash])
	}
	if people, _ = ErasedPeople(context.Background(), keys, st); len(people) != 1 || people[0].Unfinished {
		t.Fatalf("%+v", people)
	}
}

// An erasure again after a finished one that stopped in the middle is unfinished again (the newest erase-started has no erased after it).
func TestResumeFinishesASecondErasureOfTheSamePerson(t *testing.T) {
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(context.Background(), "dev.042@corp.example")
	if _, err := e.Erase(context.Background(), "sec.lead@corp.example", "dev.042@corp.example", "", "Case 1"); err != nil {
		t.Fatal(err)
	}
	interrupt(t, e, st, keys, hash, 2)
	if n, err := e.Resume(context.Background()); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if countProofs(st, ProofErased) != 2 {
		t.Fatalf("%d erased records", countProofs(st, ProofErased))
	}
}

// Edges: nothing started; a person with no rows; capture never turned on; a failed deletion is reported and tried again.
func TestResumeEdges(t *testing.T) {
	ctx := context.Background()
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	if n, err := e.Resume(ctx); err != nil || n != 0 || len(st.order) != 0 { // empty
		t.Fatalf("empty: %d %v %v", n, err, st.order)
	}
	hash, _ := keys.SubjectHash(ctx, "norows@corp.example")
	interrupt(t, e, st, keys, hash, 2) // a person with no rows
	if n, err := e.Resume(ctx); err != nil || n != 1 {
		t.Fatalf("no rows: %d %v", n, err)
	}
	if last := st.proofs[len(st.proofs)-1]; last.Action != ProofErased || last.RowsBefore != 0 || last.RowsAfter != 0 {
		t.Fatalf("%+v", last)
	}

	other, _ := keys.SubjectHash(ctx, "other@corp.example")
	interrupt(t, e, st, keys, other, 2)
	st.never = true
	// No audit table (or no erase_id column yet) with a note: nothing is written, and the error makes RunResume try again when the console has made it.
	if n, err := e.Resume(ctx); err == nil || n != 0 || len(st.order) != 0 {
		t.Fatalf("not ready: %d %v %v", n, err, st.order)
	}
	st.never = false
	st.failRows = errors.New("clickhouse is down")
	before := countProofs(st, ProofErased)
	if n, err := e.Resume(ctx); err == nil || n != 0 || countProofs(st, ProofErased) != before || len(noteLeft(t, keys)) != 1 {
		t.Fatalf("failed deletion: %d %v", n, err)
	}
	st.failRows = nil
	if n, err := e.Resume(ctx); err != nil || n != 1 || len(noteLeft(t, keys)) != 0 {
		t.Fatalf("%d %v", n, err)
	}
}

// #794 (1): capture was never turned on: the route answers 409 with a plain reason, and nothing is written.
func TestEraseRouteAnswers409WhenCaptureWasNeverOn(t *testing.T) {
	e, st, _, _ := eraseFixture(t)
	st.never = true
	h, _, auth := catalogFixture(t)
	_ = h
	srv := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Namespace: testNS, Erase: e})
	r := do(t, srv, "POST", "/api/capture/erase", freshAdmin(auth), map[string]string{"email": "dev.042@corp.example", "reason": "Case 4411"})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "Capture was never turned on") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if len(st.order) != 0 {
		t.Fatalf("something was written: %v", st.order)
	}
}

// #794 (1): an error of the erasure reaches the admin with its own text.
func TestEraseRoutePassesTheErasureError(t *testing.T) {
	e, st, _, _ := eraseFixture(t)
	st.failRows = errors.New("delete the rows of the person: the mutation was killed")
	_, _, auth := catalogFixture(t)
	srv := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Namespace: testNS, Erase: e})
	r := do(t, srv, "POST", "/api/capture/erase", freshAdmin(auth), map[string]string{"email": "dev.042@corp.example", "reason": "Case 4411"})
	if r.Code != http.StatusInternalServerError || !strings.Contains(r.Body.String(), "the mutation was killed") || !strings.Contains(r.Body.String(), "Ask again") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// #794 (3): the statements name the configured database.
func TestEraseStatementsUseTheConfiguredDatabase(t *testing.T) {
	for db, want := range map[string]string{"": "otel", "ambit_prod": "ambit_prod", "my-db": "`my-db`", "a`b": "`a\\`b`"} {
		e, _, _, _ := eraseFixture(t)
		e.Database = db
		res, err := e.Erase(context.Background(), "admin@corp.example", "dev.042@corp.example", "", "Case 1")
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(res.Statements, "\n")
		for _, tbl := range []string{"otel_logs DELETE", "ambit_calls_daily_v3 DELETE"} {
			if !strings.Contains(joined, "ALTER TABLE "+want+"."+tbl) {
				t.Errorf("database %q: want %q in\n%s", db, want, joined)
			}
		}
		if db != "" && db != "otel" && strings.Contains(joined, "otel.") {
			t.Errorf("database %q: the statements still name otel:\n%s", db, joined)
		}
	}
}

// The tombstones of the subjects are stored before the Sessions rows of the person are deleted: a failed tombstone write
// leaves the Sessions rows for a later try, and the order is subjects, tombstones, steps.
func TestEraseWritesTombstonesBeforeStepsDelete(t *testing.T) {
	e, st, _, _ := eraseFixture(t)
	const email = "dev.042@corp.example"
	st.steps[email] = 2
	st.stepsSubjects[email] = []ErasedSubject{{Subject: "sub-a", Issuer: "https://issuer-a.example"}, {Subject: "shared"}}
	res, err := e.Erase(context.Background(), "admin@corp.example", email, "", "Case 7")
	if err != nil || res.SessionRows != 2 {
		t.Fatalf("Erase: %+v (%v)", res, err)
	}
	if got, want := strings.Join(st.order, ","), "proof:erase-started,rows,subjects,tombstones,steps,proof:erased"; got != want {
		t.Fatalf("order: %s, want %s", got, want)
	}
	if len(st.tombstonePairs) != 1 || len(st.tombstoneSubjects) != 2 || len(st.tombstoneAny) != 1 || len(st.tombstoneSaltFingerprint) != 16 {
		t.Errorf("tombstones: pairs %v subjects %v any %v fingerprint %q", st.tombstonePairs, st.tombstoneSubjects, st.tombstoneAny, st.tombstoneSaltFingerprint)
	}
}

// When the tombstone write fails, the Sessions DELETE does not run (the link between the email and the subject is not
// lost), and the erasure says so.
func TestEraseStopsWhenTombstonesCannotBeStored(t *testing.T) {
	e, st, _, _ := eraseFixture(t)
	const email = "dev.042@corp.example"
	st.steps[email] = 2
	st.stepsSubjects[email] = []ErasedSubject{{Subject: "sub-a", Issuer: "https://issuer-a.example"}}
	st.failTombstones = errors.New("state table is missing")
	_, err := e.Erase(context.Background(), "admin@corp.example", email, "", "Case 7")
	if err == nil || !strings.Contains(err.Error(), "tombstone") || !strings.Contains(err.Error(), "state table is missing") {
		t.Fatalf("Erase: %v", err)
	}
	if st.steps[email] != 2 {
		t.Errorf("the Sessions rows were deleted after a failed tombstone write: %d left", st.steps[email])
	}
	if strings.Join(st.order, ",") != "proof:erase-started,rows,subjects,tombstones" {
		t.Errorf("order: %v", st.order)
	}
	if countProofs(st, ProofErased) != 0 {
		t.Errorf("an erased proof was written: %+v", st.proofs)
	}
}

// The statements printed for stores the console does not delete by itself are issuer-aware and lower-case the email with
// lowerUTF8; a subject found with an empty issuer (cannot tell) is matched without an issuer clause.
func TestEraseStatementsAreIssuerAwareAndLowerCase(t *testing.T) {
	stmts := eraseStatements("otel", "alice@example.com", []ErasedSubject{{Subject: "sub-a", Issuer: "https://issuer-a.example"}, {Subject: "shared"}})
	joined := strings.Join(stmts, "\n")
	for _, want := range []string{
		"lowerUTF8(LogAttributes['jwt.email']) = lowerUTF8('alice@example.com')",
		"(LogAttributes['jwt.email'] = '' AND LogAttributes['jwt.sub'] = 'sub-a' AND (LogAttributes['ambit.token_issuer'] = '' OR LogAttributes['ambit.token_issuer'] = 'https://issuer-a.example'))",
		"(LogAttributes['jwt.email'] = '' AND LogAttributes['jwt.sub'] = 'shared')",
		"lowerUTF8(email) = lowerUTF8('alice@example.com')",
		"OR (email = '' AND subject IN ('shared', 'sub-a'))",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "LogAttributes['jwt.email'] = 'alice@example.com'") || strings.Contains(joined, "email = 'alice@example.com'") {
		t.Errorf("an exact email comparison is printed:\n%s", joined)
	}
	if strings.Contains(joined, "LogAttributes['jwt.sub'] = 'shared' AND") {
		t.Errorf("the subject with an empty issuer is matched with an issuer clause:\n%s", joined)
	}
}

// The identifiers of an erasure go in statements with at most 100 values each.
func TestBoundedChunks(t *testing.T) {
	var items []int
	for i := 0; i < 250; i++ {
		items = append(items, i)
	}
	chunks := boundedChunks(items, 100)
	if len(chunks) != 3 || len(chunks[0]) != 100 || len(chunks[1]) != 100 || len(chunks[2]) != 50 || chunks[2][0] != 200 {
		t.Fatalf("chunks of 250: %d chunks, sizes %d %d %d", len(chunks), len(chunks[0]), len(chunks[1]), len(chunks[2]))
	}
	if got := boundedChunks([]int{1, 2, 3}, 100); len(got) != 1 || len(got[0]) != 3 {
		t.Fatalf("short list: %v", got)
	}
	if got := boundedChunks[int](nil, 100); len(got) != 0 {
		t.Fatalf("empty list: %v", got)
	}
}
