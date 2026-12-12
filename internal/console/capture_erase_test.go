package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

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
}

func (e *eraseStore) InsertProof(ctx context.Context, p CaptureProof) error {
	e.order = append(e.order, "proof:"+p.Action)
	return e.memStore.InsertProof(ctx, p)
}
func (e *eraseStore) EraseSubject(_ context.Context, h string) (uint64, uint64, error) {
	e.order = append(e.order, "rows")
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
