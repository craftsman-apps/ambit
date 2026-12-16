package console

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// memStore is CaptureStore in memory. failInsert makes InsertProof fail once for an action (a crash between two steps).
type memStore struct {
	proofs     []CaptureProof
	rows       map[string]uint64
	deleted    int
	failInsert string // an action whose proof fails once
	running    bool   // an earlier DELETE of the window is not done: DeleteRows submits nothing and says so
}

func (m *memStore) HasProof(_ context.Context, w, a string) (bool, error) {
	for _, p := range m.proofs {
		if p.Window == w && p.Action == a {
			return true, nil
		}
	}
	return false, nil
}
func (m *memStore) InsertProof(_ context.Context, p CaptureProof) error {
	if p.Action == m.failInsert {
		m.failInsert = ""
		return errors.New("clickhouse is down")
	}
	m.proofs = append(m.proofs, p)
	return nil
}
func (m *memStore) CountRows(_ context.Context, w string) (uint64, error)  { return m.rows[w], nil }
func (m *memStore) CountDownloads(context.Context, string) (uint64, error) { return 0, nil }
func (m *memStore) DeleteRows(_ context.Context, w string) error {
	if m.running {
		return fmt.Errorf("%w: window %s", ErrDeleteRunning, w)
	}
	m.deleted++
	delete(m.rows, w)
	return nil
}

func endedWindow(name string, end time.Time, retention time.Duration) *v1.CaptureWindow {
	return &v1.CaptureWindow{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNS},
		Spec: v1.CaptureWindowSpec{Scope: v1.CaptureScope{People: []string{"a@b.co"}}, Start: metav1.NewTime(end.Add(-time.Hour)), End: metav1.NewTime(end),
			Retention: metav1.Duration{Duration: retention}, StartedBy: "admin@corp.example"},
		Status: v1.CaptureWindowStatus{State: v1.CaptureEnded}}
}

func expiryFixture(t *testing.T, ws ...*v1.CaptureWindow) (*CaptureExpiry, *memStore, client.Client, *[]*logspb.LogRecord) {
	t.Helper()
	var objs []client.Object
	for _, w := range ws {
		objs = append(objs, w)
	}
	c, k := captureFixture(t, nil, objs...)
	keys, _ := newKeys()
	c.Keys = keys
	for _, w := range ws {
		if err := keys.Provision(t.Context(), w.Name); err != nil {
			t.Fatal(err)
		}
	}
	st := &memStore{rows: map[string]uint64{}}
	var copies []*logspb.LogRecord
	return &CaptureExpiry{Windows: c, Keys: keys, Store: st, Emit: func(r *logspb.LogRecord) { copies = append(copies, r) }}, st, k, &copies
}

// The content of a window is destroyed when its last row has expired: retention after the end, not before.
func TestExpiryWaitsForTheRetention(t *testing.T) {
	end := cwNow.Add(-24 * time.Hour)
	e, st, k, _ := expiryFixture(t, endedWindow("cw-a", end, 48*time.Hour))
	st.rows["cw-a"] = 7
	if err := e.Once(t.Context()); err != nil { // 24 h after the end: 24 h of the 48 h are left
		t.Fatal(err)
	}
	if st.deleted != 0 || len(st.proofs) != 0 || stateOf(t, k, "cw-a").State != v1.CaptureEnded {
		t.Fatalf("expired too early: %+v", st.proofs)
	}
	if _, err := e.Keys.PrivateKey(t.Context(), "cw-a"); err != nil {
		t.Fatal("the key is gone before the content expired")
	}
	e.Windows.at(end.Add(48*time.Hour + time.Second))
	if err := e.Once(t.Context()); err != nil {
		t.Fatal(err)
	}
	if stateOf(t, k, "cw-a").State != v1.CaptureDeleted {
		t.Fatalf("%+v", stateOf(t, k, "cw-a"))
	}
}

// Both proofs, once each, with the row counts; the keys are gone; a copy of each goes to otel_logs; the window is Deleted.
func TestExpiryDestroysKeysAndRowsAndWritesEachProofOnce(t *testing.T) {
	end := cwNow.Add(-8 * 24 * time.Hour)
	e, st, k, copies := expiryFixture(t, endedWindow("cw-a", end, 168*time.Hour), endedWindow("cw-b", end.Add(100*24*time.Hour), 168*time.Hour))
	st.rows["cw-a"], st.rows["cw-b"] = 7, 3
	for range 3 { // the job runs again and again
		if err := e.Once(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(st.proofs) != 2 || st.proofs[0].Action != ProofKeysDestroyed || st.proofs[1].Action != ProofRowsDeleted ||
		st.proofs[1].RowsBefore != 7 || st.proofs[1].RowsAfter != 0 || st.proofs[1].Window != "cw-a" {
		t.Fatalf("proofs: %+v", st.proofs)
	}
	if len(*copies) != 2 || st.deleted != 1 {
		t.Fatalf("copies %d, deletions %d", len(*copies), st.deleted)
	}
	if got := attrOf((*copies)[1], "ambit.capture.action"); got != ProofRowsDeleted || attrOf((*copies)[1], "ambit.kind") != CaptureProofKind ||
		attrOf((*copies)[1], "ambit.capture.rows_before") != "7" {
		t.Fatalf("copy: %v", (*copies)[1])
	}
	if _, err := e.Keys.PrivateKey(t.Context(), "cw-a"); !apierrors.IsNotFound(err) {
		t.Fatalf("the key is still readable: %v", err)
	}
	if _, ok := pubKeysFor(t, e, "cw-a"); ok {
		t.Fatal("the receiver can still seal to the window")
	}
	st2 := stateOf(t, k, "cw-a")
	if st2.State != v1.CaptureDeleted || st2.KeysDestroyedAt == nil {
		t.Fatalf("%+v", st2)
	}
	if st3 := stateOf(t, k, "cw-b"); st3.State != v1.CaptureEnded || st.rows["cw-b"] != 3 {
		t.Fatal("a window that has not expired was touched")
	}
}

// A crash after the keys but before the second proof: the next run finishes, and nothing is written twice.
func TestExpiryResumesAfterACrash(t *testing.T) {
	end := cwNow.Add(-8 * 24 * time.Hour)
	e, st, k, copies := expiryFixture(t, endedWindow("cw-a", end, 168*time.Hour))
	st.rows["cw-a"] = 4
	st.failInsert = ProofRowsDeleted
	if err := e.Once(t.Context()); err == nil {
		t.Fatal("no error")
	}
	if stateOf(t, k, "cw-a").State == v1.CaptureDeleted || len(st.proofs) != 1 {
		t.Fatalf("%+v", st.proofs)
	}
	e.Windows.at(cwNow.Add(time.Minute)) // the restart is a minute later
	if err := e.Once(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(st.proofs) != 2 || len(*copies) != 2 || stateOf(t, k, "cw-a").State != v1.CaptureDeleted {
		t.Fatalf("proofs %d copies %d", len(st.proofs), len(*copies))
	}
	// The rows were deleted by the first run: the proof still says how many there were, and the keys were destroyed at the first run's time.
	if st.proofs[1].RowsBefore != 4 || st.proofs[1].RowsAfter != 0 {
		t.Fatalf("rows-deleted after a restart: %+v", st.proofs[1])
	}
	if got := stateOf(t, k, "cw-a").KeysDestroyedAt; got == nil || !got.Time.Equal(cwNow) || !st.proofs[0].Time.Equal(cwNow) {
		t.Fatalf("keys destroyed at %v, proof at %v; want %v", got, st.proofs[0].Time, cwNow)
	}
}

// A window stopped early does not wait for its planned end: nothing is stored after the stop.
func TestExpiryOfAStoppedWindowCountsFromTheStop(t *testing.T) {
	end := cwNow.Add(5 * 24 * time.Hour)
	w := endedWindow("cw-a", end, 24*time.Hour)
	stop := metav1.NewTime(cwNow.Add(-26 * time.Hour))
	w.Status = v1.CaptureWindowStatus{State: v1.CaptureStopped, Stopped: v1.CaptureStop{By: "admin@corp.example", At: &stop}}
	e, st, k, _ := expiryFixture(t, w)
	if err := e.Once(t.Context()); err != nil {
		t.Fatal(err)
	}
	if stateOf(t, k, "cw-a").State != v1.CaptureDeleted || len(st.proofs) != 2 {
		t.Fatalf("%+v %+v", stateOf(t, k, "cw-a"), st.proofs)
	}
}

// A window that is still Active is never expired, even when its retention is short.
func TestExpiryLeavesActiveWindowsAlone(t *testing.T) {
	w := endedWindow("cw-a", cwNow.Add(-10*24*time.Hour), time.Hour)
	w.Status.State = v1.CaptureActive
	e, st, _, _ := expiryFixture(t, w)
	if err := e.Once(t.Context()); err != nil || len(st.proofs) != 0 {
		t.Fatalf("%v %+v", err, st.proofs)
	}
}

func attrOf(r *logspb.LogRecord, key string) string {
	for _, kv := range r.Attributes {
		if kv.Key == key {
			return kv.Value.GetStringValue()
		}
	}
	return ""
}

func pubKeysFor(t *testing.T, e *CaptureExpiry, window string) (string, bool) {
	t.Helper()
	cm, err := e.Keys.Kube.CoreV1().ConfigMaps(testNS).Get(context.Background(), "ambit-capture-pubkeys", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	v, ok := cm.Data["window."+window]
	return v, ok
}

// A window that held nothing expires at its end plus the retention, and is proved with zero rows.
func TestExpiryOfAnEmptyWindow(t *testing.T) {
	e, st, k, _ := expiryFixture(t, endedWindow("cw-a", cwNow.Add(-72*time.Hour), time.Hour))
	if err := e.Once(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(st.proofs) != 2 || st.proofs[1].RowsBefore != 0 || st.proofs[1].RowsAfter != 0 || stateOf(t, k, "cw-a").State != v1.CaptureDeleted {
		t.Fatalf("%+v", st.proofs)
	}
}
