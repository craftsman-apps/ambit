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
	bySubject map[string]uint64
	steps     map[string]uint64
	order     []string // what happened, in order
	never     bool     // capture was never turned on: no audit table
	failRows  error    // EraseSubject fails with it
}

func (e *eraseStore) Ready(context.Context) (bool, error) { return !e.never, nil }

// EraseRecords reads the proofs the way the audit table does: the newest erase-started of each person, and whether an erased record is later.
func (e *eraseStore) EraseRecords(context.Context) (map[string]ErasedPerson, error) {
	out := map[string]ErasedPerson{}
	finished := map[string]time.Time{}
	for _, p := range e.proofs {
		h := padHash(p.SubjectHash)
		switch p.Action {
		case ProofEraseStarted:
			if cur, ok := out[h]; !ok || p.Time.After(cur.At) {
				out[h] = ErasedPerson{SubjectHash: h, Actor: p.Actor, At: p.Time, Reason: p.Reason}
			}
		case ProofErased:
			if p.Time.After(finished[h]) {
				finished[h] = p.Time
			}
		}
	}
	for h, p := range out {
		p.Unfinished = p.At.After(finished[h]) && h != noSubjectHash
		out[h] = p
	}
	return out, nil
}

func (e *eraseStore) InsertProof(ctx context.Context, p CaptureProof) error {
	e.order = append(e.order, "proof:"+p.Action)
	return e.memStore.InsertProof(ctx, p)
}
func (e *eraseStore) EraseSubject(_ context.Context, h string) (uint64, uint64, error) {
	e.order = append(e.order, "rows")
	if e.failRows != nil {
		return 0, 0, e.failRows
	}
	n := e.bySubject[h]
	delete(e.bySubject, h)
	return n, 0, nil
}
func (e *eraseStore) EraseSteps(_ context.Context, email string) (uint64, error) {
	e.order = append(e.order, "steps")
	n := e.steps[email]
	delete(e.steps, email)
	return n, nil
}

func eraseFixture(t *testing.T) (*CaptureErase, *eraseStore, *CaptureKeys, *[]*logspb.LogRecord) {
	t.Helper()
	keys, _ := newKeys()
	if err := keys.Provision(context.Background(), "cw-a"); err != nil {
		t.Fatal(err)
	}
	st := &eraseStore{memStore: &memStore{rows: map[string]uint64{}}, bySubject: map[string]uint64{}, steps: map[string]uint64{}}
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
	res, err := e.Erase(context.Background(), "Sec.Lead@corp.example", "Dev.042@Corp.example", "Case 4411")
	if err != nil {
		t.Fatal(err)
	}
	if res.CaptureRows != 5 || res.SessionRows != 12 || st.bySubject[other] != 9 {
		t.Fatalf("%+v others: %d", res, st.bySubject[other])
	}
	// Recorded first; the marker before any deletion; the proof last.
	if strings.Join(st.order, ",") != "proof:erase-started,rows,steps,proof:erased" {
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
	for _, want := range []string{"otel.otel_logs DELETE WHERE LogAttributes['jwt.email'] = 'dev.042@corp.example'", "otel.ambit_calls_daily_v3 DELETE WHERE email = 'dev.042@corp.example'"} {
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
	if _, err := e.Erase(context.Background(), "admin@corp.example", "dev.042@corp.example", "x"); err == nil {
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
}

// What goes into the statements cannot break out of the quotes.
func TestEraseRefusesAnEmailThatCannotBeQuoted(t *testing.T) {
	e, st, _, _ := eraseFixture(t)
	for _, bad := range []string{"", "a'; DROP TABLE x; --@b.co", `a\@b.co`, "a b@c.co", "a\n@b.co", strings.Repeat("a", 201) + "@b.co"} {
		_, err := e.Erase(context.Background(), "admin@corp.example", bad, "x")
		var in *CaptureInputError
		if !errors.As(err, &in) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if len(st.order) != 0 {
		t.Fatalf("%v", st.order)
	}
	if _, err := e.Erase(context.Background(), "admin@corp.example", "dev@corp.example", " "); err == nil {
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
	_, err := e.Erase(context.Background(), "admin@corp.example", "dev.042@corp.example", "request of Dev.042@corp.example")
	var in *CaptureInputError
	if !errors.As(err, &in) || len(st.order) != 0 {
		t.Fatalf("%v %v", err, st.order)
	}
}

// Capture was never used (no salt): the Sessions rows are still deleted, and no marker is written.
func TestEraseWithoutCaptureStillErasesTheSessions(t *testing.T) {
	keys, kube := newKeys() // no Provision: no ConfigMap
	st := &eraseStore{memStore: &memStore{rows: map[string]uint64{}}, bySubject: map[string]uint64{}, steps: map[string]uint64{"dev.042@corp.example": 3}}
	e := &CaptureErase{Keys: keys, Store: st}
	res, err := e.Erase(context.Background(), "admin@corp.example", "dev.042@corp.example", "Case 4411")
	if err != nil || res.SessionRows != 3 || res.CaptureRows != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if strings.Join(st.order, ",") != "proof:erase-started,steps,proof:erased" {
		t.Fatalf("%v", st.order)
	}
	if _, err := kube.CoreV1().ConfigMaps(testNS).Get(context.Background(), capture.PubKeysConfigMap, metav1.GetOptions{}); err == nil {
		t.Fatal("a marker was written for a person that capture never saw")
	}
}

// A clock that moves on at each call, so that a record written later is later (the tests do not wait).
func steppingClock() func() time.Time {
	t := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	return func() time.Time { t = t.Add(time.Second); return t }
}

// started writes the record that comes first in an erasure, as the console did before it stopped (#791).
func started(t *testing.T, e *CaptureErase, st *eraseStore, hash string) {
	t.Helper()
	if err := e.record(context.Background(), CaptureProof{Time: e.Now().UTC(), Action: ProofEraseStarted, Actor: "sec.lead@corp.example", SubjectHash: hash, Reason: "Case 4411"}); err != nil {
		t.Fatal(err)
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

// #791: an erasure that stopped after erase-started is finished at the next start, by its hash: the mark is set, the rows are deleted, and the
// erased record carries the admin and the case of the first record. A second start finds an erased record and repeats nothing.
func TestResumeFinishesAnInterruptedErasureOnce(t *testing.T) {
	e, st, keys, copies := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(context.Background(), "dev.042@corp.example")
	st.bySubject[hash] = 4
	started(t, e, st, hash) // the console stopped here: no mark, no deletion, no erased record
	recs, _ := st.EraseRecords(context.Background())
	if !recs[hash].Unfinished {
		t.Fatalf("the erasure is not seen as unfinished: %+v", recs)
	}

	n, err := e.Resume(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if strings.Join(st.order, ",") != "rows,proof:erased" {
		t.Fatalf("order: %v", st.order)
	}
	reader := &capture.ConfigMapKeys{Client: keys.Kube, Namespace: testNS}
	reader.Load(canceled())
	if !reader.Erased(hash) || st.bySubject[hash] != 0 {
		t.Fatal("the person is not marked or the rows are still there")
	}
	last := st.proofs[len(st.proofs)-1]
	if last.Action != ProofErased || last.SubjectHash != hash || last.Actor != "sec.lead@corp.example" || last.Reason != "Case 4411" || last.RowsBefore != 4 || last.RowsAfter != 0 || last.Detail != ResumedDetail {
		t.Fatalf("%+v", last)
	}
	if len(*copies) != 2 { // the copy of erase-started in started(), and of erased
		t.Fatalf("copies: %d", len(*copies))
	}

	// Two starts in a row finish it once.
	st.order = nil
	for i := 0; i < 2; i++ {
		if n, err := e.Resume(context.Background()); err != nil || n != 0 {
			t.Fatalf("restart %d: %d %v", i+2, n, err)
		}
	}
	if len(st.order) != 0 || countProofs(st, ProofErased) != 1 {
		t.Fatalf("a finished erasure was repeated: %v, %d erased records", st.order, countProofs(st, ProofErased))
	}
}

// An erased record that exists means nothing is repeated: a whole erasure, then a start.
func TestResumeLeavesAFinishedErasureAlone(t *testing.T) {
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(context.Background(), "dev.042@corp.example")
	st.bySubject[hash] = 2
	if _, err := e.Erase(context.Background(), "sec.lead@corp.example", "dev.042@corp.example", "Case 4411"); err != nil {
		t.Fatal(err)
	}
	st.order = nil
	if n, err := e.Resume(context.Background()); err != nil || n != 0 || len(st.order) != 0 {
		t.Fatalf("%d %v %v", n, err, st.order)
	}
}

// An erasure again after a finished one that stopped in the middle is unfinished again (the newest erase-started has no erased after it).
func TestResumeFinishesASecondErasureOfTheSamePerson(t *testing.T) {
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(context.Background(), "dev.042@corp.example")
	if _, err := e.Erase(context.Background(), "sec.lead@corp.example", "dev.042@corp.example", "Case 1"); err != nil {
		t.Fatal(err)
	}
	started(t, e, st, hash)
	if n, err := e.Resume(context.Background()); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if countProofs(st, ProofErased) != 2 {
		t.Fatalf("%d erased records", countProofs(st, ProofErased))
	}
}

// Edges: nothing started; a person with no rows; capture never turned on; an erasure before anything was captured (no hash to finish by).
func TestResumeEdges(t *testing.T) {
	ctx := context.Background()
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	if n, err := e.Resume(ctx); err != nil || n != 0 || len(st.order) != 0 { // empty
		t.Fatalf("empty: %d %v %v", n, err, st.order)
	}
	hash, _ := keys.SubjectHash(ctx, "norows@corp.example")
	started(t, e, st, hash) // a person with no rows
	if n, err := e.Resume(ctx); err != nil || n != 1 {
		t.Fatalf("no rows: %d %v", n, err)
	}
	if last := st.proofs[len(st.proofs)-1]; last.Action != ProofErased || last.RowsBefore != 0 || last.RowsAfter != 0 {
		t.Fatalf("%+v", last)
	}
	started(t, e, st, "") // an erasure before any capture: the Sessions rows need the email, so nothing can be finished
	if n, err := e.Resume(ctx); err != nil || n != 0 || len(st.order) != 0 {
		t.Fatalf("no hash: %d %v %v", n, err, st.order)
	}
	st.never = true
	if n, err := e.Resume(ctx); err != nil || n != 0 || len(st.order) != 0 {
		t.Fatalf("never on: %d %v %v", n, err, st.order)
	}
}

// A deletion that fails is reported (the next try finishes it) and writes no erased record.
func TestResumeReportsAFailedDeletion(t *testing.T) {
	e, st, keys, _ := eraseFixture(t)
	e.Now = steppingClock()
	hash, _ := keys.SubjectHash(context.Background(), "dev.042@corp.example")
	started(t, e, st, hash)
	st.failRows = errors.New("clickhouse is down")
	if n, err := e.Resume(context.Background()); err == nil || n != 0 || countProofs(st, ProofErased) != 0 {
		t.Fatalf("%d %v", n, err)
	}
	st.failRows = nil
	if n, err := e.Resume(context.Background()); err != nil || n != 1 {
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
		res, err := e.Erase(context.Background(), "admin@corp.example", "dev.042@corp.example", "Case 1")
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
