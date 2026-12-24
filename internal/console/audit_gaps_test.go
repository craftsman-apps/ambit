package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var gapT0 = time.Date(2026, 12, 23, 10, 41, 7, 0, time.UTC)

func gapAt(s int) time.Time { return gapT0.Add(time.Duration(s) * time.Second) }

// gapPod is a running pod of a part of the audit path that has been ready since gapT0 - 1h.
func gapPod(name, app string) *corev1.Pod {
	labels := map[string]string{"app.kubernetes.io/name": app}
	if app == "gateway" {
		labels = map[string]string{"gateway.networking.k8s.io/gateway-name": "ambit"}
	}
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(name), Labels: labels},
		Status: corev1.PodStatus{
			Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue, LastTransitionTime: metav1.NewTime(gapAt(-3600))}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "c", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}},
		}}
}

func setReady(p *corev1.Pod, ready bool, at time.Time) *corev1.Pod {
	q := p.DeepCopy()
	status := map[bool]corev1.ConditionStatus{true: corev1.ConditionTrue, false: corev1.ConditionFalse}[ready]
	q.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: status, LastTransitionTime: metav1.NewTime(at)}}
	return q
}

// ended is p after its container ended at `at` with code, and no restart.
func ended(p *corev1.Pod, code int32, at time.Time) *corev1.Pod {
	q := setReady(p, false, at)
	q.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code, FinishedAt: metav1.NewTime(at)}}
	return q
}

// removing is p with its deletion requested at `at`: it has left the Service before its container stops.
func removing(p *corev1.Pod, at time.Time) *corev1.Pod {
	q := p.DeepCopy()
	q.DeletionTimestamp = &metav1.Time{Time: at}
	return q
}

// restarted is p after its container ended at `at` with code and runs again, not yet ready.
func restarted(p *corev1.Pod, code int32, at time.Time) *corev1.Pod {
	q := setReady(p, false, at)
	q.Status.ContainerStatuses[0].LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code, FinishedAt: metav1.NewTime(at)}}
	q.Status.ContainerStatuses[0].RestartCount++
	return q
}

type gapRig struct {
	*AuditGaps
	sent []map[string]string
	fail bool
	now  time.Time
}

func newGapRig(c client.Client) *gapRig {
	r := &gapRig{now: gapT0}
	r.AuditGaps = &AuditGaps{Client: c, Namespace: "ambit-system", BundledStore: true, Now: func() time.Time { return r.now },
		Deliver: func(_ context.Context, rec *logspb.LogRecord) error {
			if r.fail {
				return errors.New("no collector")
			}
			m := map[string]string{}
			for _, a := range rec.Attributes {
				m[a.Key] = a.Value.GetStringValue()
			}
			r.sent = append(r.sent, m)
			return nil
		}}
	return r
}

func (r *gapRig) see(p ...*corev1.Pod) {
	var c []podChange
	for _, p := range p {
		c = append(c, podChange{pod: p})
	}
	r.observe(c)
	r.flush(context.Background())
	r.send(context.Background())
}

func (r *gapRig) gone(p *corev1.Pod) {
	r.observe([]podChange{{pod: p, deleted: true}})
	r.flush(context.Background())
	r.send(context.Background())
}

// records are "part reason from to" of what was delivered, the times in seconds from gapT0.
func (r *gapRig) records() []string {
	out := []string{}
	for _, m := range r.sent {
		from, _ := time.Parse(time.RFC3339, m["ambit.gap.from"])
		to, _ := time.Parse(time.RFC3339, m["ambit.gap.to"])
		out = append(out, fmt.Sprintf("%s %s %d %d", m["ambit.gap.part"], m["ambit.gap.reason"], int(from.Sub(gapT0).Seconds()), int(to.Sub(gapT0).Seconds())))
	}
	return out
}

func (r *gapRig) want(t *testing.T, records ...string) {
	t.Helper()
	if got := r.records(); !slices.Equal(got, records) {
		t.Errorf("records %q, want %q", got, records)
	}
}

func audited() (gw, guard, ctl, col, ch *corev1.Pod) {
	return gapPod("gw-1", "gateway"), gapPod("guard-1", "ambit-guard"), gapPod("ctl-1", "ambit-controller"),
		gapPod("col-1", "ambit-otel-collector"), gapPod("ch-0", "ambit-clickhouse")
}

func TestAuditGapUncleanEnd(t *testing.T) {
	gw, guard, ctl, col, ch := audited()
	auth := gapPod("auth-1", "ambit-auth")
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(gw, guard, ctl, auth, col, ch)
	r.see(restarted(gw, 137, gapAt(0)))
	r.see(ended(guard, 2, gapAt(10)))
	r.see(restarted(ctl, 1, gapAt(20)))
	r.gone(auth) // deleted while its container ran: no end state
	r.want(t, "gateway unclean-stop -3 0", "guard unclean-stop 7 10", "controller unclean-stop 17 20", "auth pod-lost -3 0")
	// the same ends seen again, also as the pod goes
	r.see(restarted(gw, 137, gapAt(0)))
	r.gone(ended(guard, 2, gapAt(10)))
	if len(r.sent) != 4 {
		t.Errorf("an end seen again was recorded again: %q", r.records())
	}
}

func TestAuditGapNoCollectorReady(t *testing.T) {
	_, _, _, col, ch := audited()
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(col, ch)
	r.see(setReady(col, false, gapAt(0)))
	r.want(t)
	r.see(setReady(col, true, gapAt(30)))
	r.want(t, "collector no-collector 0 30")
}

func TestAuditGapCollectorDeletedUntilTheNextIsReady(t *testing.T) {
	_, _, _, col, ch := audited()
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(col, ch)
	leaving := col.DeepCopy()
	grace := int64(30)
	leaving.DeletionTimestamp, leaving.DeletionGracePeriodSeconds = &metav1.Time{Time: gapAt(30)}, &grace
	r.see(leaving)
	next := setReady(gapPod("col-2", "ambit-otel-collector"), false, gapAt(1))
	r.see(next)
	r.gone(ended(leaving, 0, gapAt(3)))
	r.see(setReady(next, true, gapAt(12)))
	r.want(t, "collector no-collector 0 12")
}

func TestAuditGapKilledCollectorIsOneRecord(t *testing.T) {
	_, _, _, col, ch := audited()
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(col, ch)
	down := restarted(col, 137, gapAt(0))
	r.see(down)
	r.want(t)
	r.see(setReady(down, true, gapAt(6)))
	r.want(t, "collector unclean-stop -3 6")
}

func TestAuditGapCollectorEndedWhileClickHouseWasAway(t *testing.T) {
	_, _, _, col, ch := audited()
	col2 := gapPod("col-2", "ambit-otel-collector")
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(col, col2, ch)
	r.see(setReady(ch, false, gapAt(-60)))
	r.see(ended(col, 0, gapAt(0))) // a clean end: what it still held for ClickHouse is gone
	r.want(t, "collector store-away -63 3")
	// with one collector the time without a ready one is part of the same record
	r = newGapRig(fake.NewClientBuilder().Build())
	r.see(col, ch)
	r.see(setReady(ch, false, gapAt(-60)))
	r.see(ended(col, 0, gapAt(0)))
	r.see(setReady(gapPod("col-3", "ambit-otel-collector"), true, gapAt(9)))
	r.want(t, "collector store-away -63 9")
}

// What must give no record.
func TestAuditGapNothingMissing(t *testing.T) {
	gw, guard, ctl, col, ch := audited()
	pending := gapPod("gw-2", "gateway")
	pending.Status = corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "c",
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}}}}
	neverRan := pending.DeepCopy()
	neverRan.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "ContainerStatusUnknown"}}
	mcp := gapPod("mcp-1", "some-server")
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(gw, guard, ctl, col, ch, pending, mcp)
	r.gone(neverRan) // never started
	r.see(restarted(mcp, 1, gapAt(0)))
	// a clean stop, and the pod goes
	r.see(ended(gw, 0, gapAt(1)))
	r.gone(ended(gw, 0, gapAt(1)))
	// a rollout: the new pod is ready before the old one stops; the collector too
	col2 := gapPod("col-2", "ambit-otel-collector")
	r.see(col2)
	r.see(ended(col, 0, gapAt(2)))
	r.gone(ended(col, 0, gapAt(2)))
	// a part switched off (scale to 0), and a node drain: clean ends
	for _, p := range []*corev1.Pod{guard, ctl, ch} {
		r.see(ended(p, 0, gapAt(60)))
		r.gone(ended(p, 0, gapAt(60)))
	}
	r.want(t)
}

// A first install: no collector was ever ready, so nothing is missing.
func TestAuditGapNotBeforeTheFirstCollector(t *testing.T) {
	_, _, _, col, _ := audited()
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(setReady(col, false, gapAt(-30)))
	r.see(col)
	r.want(t)
}

func TestAuditGapExternalClickHouseIsNotWatched(t *testing.T) {
	_, _, _, col, ch := audited()
	r := newGapRig(fake.NewClientBuilder().Build())
	r.BundledStore = false
	r.see(col, gapPod("col-2", "ambit-otel-collector"), ch)
	r.see(setReady(ch, false, gapAt(-60)))
	r.see(ended(col, 0, gapAt(0)))
	r.want(t)
}

// Two consoles and one event give one record; so does a console that starts again, also while no collector was ready.
func TestAuditGapOneRecordPerEvent(t *testing.T) {
	gw, _, _, col, ch := audited()
	c := fake.NewClientBuilder().Build()
	a, b := newGapRig(c), newGapRig(c)
	a.see(gw, col, ch)
	b.see(gw, col, ch)
	a.see(restarted(gw, 1, gapAt(0)))
	b.see(restarted(gw, 1, gapAt(0)))
	down := setReady(col, false, gapAt(5))
	a.see(down)
	b.see(down)
	a.see(setReady(col, true, gapAt(9)))
	b.see(down) // b is late
	b.see(setReady(col, true, gapAt(9)))
	again := newGapRig(c)
	again.see(restarted(gw, 1, gapAt(0)), setReady(col, true, gapAt(9)), ch)
	if got := append(append(a.records(), b.records()...), again.records()...); !slices.Equal(got, []string{"gateway unclean-stop -3 0", "collector no-collector 5 9"}) {
		t.Errorf("records %q", got)
	}
}

// Without a collector the record is kept, also over a restart of the console, and sent when one is ready.
func TestAuditGapKeptUntilACollectorIsReady(t *testing.T) {
	gw, _, _, col, ch := audited()
	c := fake.NewClientBuilder().Build()
	a := newGapRig(c)
	a.see(gw, col, ch)
	a.see(setReady(col, false, gapAt(-10)))
	a.see(restarted(gw, 1, gapAt(0)))
	a.want(t)
	b := newGapRig(c)
	b.see(setReady(col, false, gapAt(-10)), ch, restarted(gw, 1, gapAt(0)))
	b.want(t)
	b.fail = true
	b.see(setReady(col, true, gapAt(100)))
	b.want(t)
	b.fail = false
	b.send(context.Background())
	b.want(t, "gateway unclean-stop -3 0", "collector no-collector -10 100")
	b.send(context.Background())
	if len(b.sent) != 2 {
		t.Errorf("sent again: %q", b.records())
	}
}

func TestAuditGapStateIsLimited(t *testing.T) {
	var s gapState
	for i := range gapKept + 5 {
		s.apply(gapObservation{Ends: []podEnd{{ID: fmt.Sprint(i), Part: partGateway, Since: gapAt(i), At: gapAt(i), Unclean: true}}}, gapAt(0))
	}
	if len(s.Gaps) != gapKept || !s.Floor.Equal(gapAt(4)) {
		t.Fatalf("%d gaps, floor %v", len(s.Gaps), s.Floor)
	}
	if added := s.apply(gapObservation{Ends: []podEnd{{ID: "0", Part: partGateway, Since: gapAt(0), At: gapAt(0), Unclean: true}}}, gapAt(1000)); len(added) != 0 {
		t.Errorf("an event that left the list was recorded again: %v", added)
	}
}

// A floor that is later than now (a clock that ran ahead) hides nothing.
func TestAuditGapFutureFloorIsIgnored(t *testing.T) {
	s := gapState{Floor: gapAt(3600)}
	added := s.apply(gapObservation{Ends: []podEnd{{ID: "e", Part: partGateway, Since: gapAt(0), At: gapAt(0), Unclean: true}}}, gapAt(1))
	if len(added) != 1 {
		t.Errorf("an event under a future floor was dropped: %v", added)
	}
}

// A pod on a dead node stays Ready=True until the node controller marks it not ready, and is removed much later: the record
// starts when it stopped being ready.
func TestAuditGapPodLostStartsWhenItStoppedBeingReady(t *testing.T) {
	gw, _, _, col, ch := audited()
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(gw, col, ch)
	t0 := gapAt(0)
	r.see(setReady(gw, false, t0))
	r.now = gapAt(3600)
	r.gone(setReady(gw, false, t0))
	r.want(t, "gateway pod-lost -3 3600")
}

// A ready seen by a late second console that is older than the time the collector went away does not close it.
func TestAuditGapLateReadyDoesNotClose(t *testing.T) {
	var s gapState
	s.apply(gapObservation{Collector: &readiness{Ready: true, At: gapAt(-100)}}, gapAt(-100))
	s.apply(gapObservation{Collector: &readiness{Ready: false, At: gapAt(10)}}, gapAt(10))
	if added := s.apply(gapObservation{Collector: &readiness{Ready: true, At: gapAt(5)}}, gapAt(11)); len(added) != 0 || s.Down == nil {
		t.Fatalf("an old ready closed the time without a collector: %v %+v", added, s.Down)
	}
	added := s.apply(gapObservation{Collector: &readiness{Ready: true, At: gapAt(20)}}, gapAt(20))
	if len(added) != 1 || !added[0].From.Equal(gapAt(10)) || !added[0].To.Equal(gapAt(20)) {
		t.Errorf("gap %+v", added)
	}
}

// One time without a ready collector keeps at most 100 end ids.
func TestAuditGapDownIDsAreCapped(t *testing.T) {
	var s gapState
	s.apply(gapObservation{Collector: &readiness{Ready: true, At: gapAt(-100)}}, gapAt(-100))
	s.apply(gapObservation{Collector: &readiness{Ready: false, At: gapAt(0)}}, gapAt(0))
	for i := range gapDownIDs + 50 {
		s.apply(gapObservation{Ends: []podEnd{{ID: fmt.Sprint("end-", i), Part: partCollector, Since: gapAt(1), At: gapAt(1), Unclean: true}}}, gapAt(1))
	}
	if len(s.Down.IDs) != gapDownIDs || s.Down.IDs[0] != "end-50" {
		t.Errorf("%d ids, first %q", len(s.Down.IDs), s.Down.IDs[0])
	}
}

// A ClickHouse ready seen by a late second console that is older than the time ClickHouse went away does not close it.
func TestAuditGapLateStoreReadyDoesNotClose(t *testing.T) {
	var s gapState
	s.apply(gapObservation{Store: &readiness{Ready: true, At: gapAt(-100)}}, gapAt(-100))
	s.apply(gapObservation{Store: &readiness{Ready: false, At: gapAt(10)}}, gapAt(10))
	if s.AwayFrom.IsZero() {
		t.Fatal("ClickHouse is not away after its not-ready observation")
	}
	s.apply(gapObservation{Store: &readiness{Ready: true, At: gapAt(5)}}, gapAt(11))
	if s.AwayFrom.IsZero() || !s.AwayLastTo.IsZero() {
		t.Fatalf("a ready before the outage closed it: awayFrom %v, last %v-%v", s.AwayFrom, s.AwayLastFrom, s.AwayLastTo)
	}
	s.apply(gapObservation{Store: &readiness{Ready: true, At: gapAt(20)}}, gapAt(20))
	if !s.AwayFrom.IsZero() || !s.AwayLastFrom.Equal(gapAt(10)) || !s.AwayLastTo.Equal(gapAt(20)) {
		t.Errorf("away %v, last %v-%v", s.AwayFrom, s.AwayLastFrom, s.AwayLastTo)
	}
}

// An end merged into an open outage moves the record's start back; a late ready seen before the collector became not ready
// must still not close it, and the next real ready does.
func TestAuditGapLateReadyAfterCollectorEndDoesNotClose(t *testing.T) {
	var s gapState
	s.apply(gapObservation{Collector: &readiness{Ready: true, At: gapAt(-100)}, Store: &readiness{Ready: true, At: gapAt(-100)}}, gapAt(-100))
	s.apply(gapObservation{Store: &readiness{Ready: false, At: gapAt(-60)}}, gapAt(-60))
	s.apply(gapObservation{Collector: &readiness{Ready: false, At: gapAt(0)}}, gapAt(0))
	s.apply(gapObservation{Ends: []podEnd{{ID: "col/1", Part: partCollector, Since: gapAt(0), At: gapAt(0), Unclean: true}}}, gapAt(0))
	if s.Down == nil || !s.Down.From.Equal(gapAt(-63)) || s.Down.Reason != gapStoreAway {
		t.Fatalf("open outage %+v", s.Down)
	}
	if added := s.apply(gapObservation{Collector: &readiness{Ready: true, At: gapAt(-30)}}, gapAt(1)); len(added) != 0 || s.Down == nil {
		t.Fatalf("a ready from before the collector stopped closed the outage: %v %+v", added, s.Down)
	}
	added := s.apply(gapObservation{Collector: &readiness{Ready: true, At: gapAt(5)}}, gapAt(5))
	if len(added) != 1 || !added[0].From.Equal(gapAt(-63)) || !added[0].To.Equal(gapAt(5)) || added[0].Reason != gapStoreAway {
		t.Errorf("gap %+v", added)
	}
}

// A pod-lost record starts no earlier than the start of the container that ran when the pod was removed.
func TestAuditGapPodLostNotBeforeContainerStarted(t *testing.T) {
	gw, _, _, col, ch := audited()
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(gw, col, ch)
	t0 := gapAt(0)
	r.see(setReady(gw, false, t0))
	restarted := setReady(gw, false, t0)
	restarted.Status.ContainerStatuses[0].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(gapAt(10))}}
	r.see(restarted)
	r.now = gapAt(3600)
	r.gone(restarted)
	r.want(t, "gateway pod-lost 7 3600")
}

// A gap without an id is skipped (never a panic), and a gap that was sent keeps only the first id.
func TestAuditGapSendSkipsEmptyIDAndKeepsFirstID(t *testing.T) {
	state, err := json.Marshal(gapState{Gaps: []gap{
		{Part: partGateway, Reason: gapUnclean, From: gapAt(0), To: gapAt(1)},
		{IDs: []string{"ok/1", "extra-1", "extra-2"}, Part: partGateway, Reason: gapUnclean, From: gapAt(2), To: gapAt(3)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithObjects(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: gapStateMap, Namespace: "ambit-system"},
		Data: map[string]string{gapStateKey: string(state)}}).Build()
	r := newGapRig(c)
	r.ready = map[string]bool{partCollector: true}
	r.send(context.Background())
	if len(r.sent) != 1 || r.sent[0]["ambit.gap.id"] != "ok/1" {
		t.Fatalf("sent %v", r.sent)
	}
	cm := &corev1.ConfigMap{}
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "ambit-system", Name: gapStateMap}, cm); err != nil {
		t.Fatal(err)
	}
	var got gapState
	if err := json.Unmarshal([]byte(cm.Data[gapStateKey]), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Gaps) != 1 {
		t.Errorf("the gap without an id stayed: %+v", got.Gaps)
	}
	if g := got.Gaps[0]; !g.Sent || len(g.IDs) != 1 || g.IDs[0] != "ok/1" {
		t.Errorf("sent gap not trimmed: %+v", g)
	}
}

// A node restart: containerd reports the time the node came back as FinishedAt (reason Unknown); the record starts when
// the pod stopped being ready.
func TestAuditGapNodeRestartUsesReadyFalse(t *testing.T) {
	gw, _, _, col, ch := audited()
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(gw, col, ch)
	r.see(setReady(gw, false, gapAt(40)))
	back := setReady(gw, false, gapAt(40))
	back.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 255, Reason: "Unknown", FinishedAt: metav1.NewTime(gapAt(3600))}}
	r.now = gapAt(3600)
	r.see(back)
	r.want(t, "gateway unclean-stop 37 3600")
}

// A ready that was ignored because it was before the collector's not-ready moment does not leave the open outage stuck:
// send() closes it with the time of the send once it is older than a claim.
func TestAuditGapStaleDownClosesOnSend(t *testing.T) {
	_, _, _, col, ch := audited()
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(col, ch)
	leaving := col.DeepCopy()
	grace := int64(10)
	leaving.DeletionTimestamp = &metav1.Time{Time: gapAt(15)} // deadline: +15 - 10 = +5
	leaving.DeletionGracePeriodSeconds = &grace
	r.see(leaving)
	r.see(setReady(gapPod("col-2", "ambit-otel-collector"), true, gapAt(4)))
	if len(r.sent) != 0 {
		t.Fatalf("sent before the claim wait: %v", r.records())
	}
	r.now = gapAt(75)
	r.send(context.Background())
	r.want(t, "collector no-collector 5 75")
	r.now = gapAt(200)
	r.send(context.Background())
	if len(r.sent) != 1 {
		t.Errorf("second send: %q", r.records())
	}
}

// {"gaps":[{}]} in the ConfigMap is dropped when the state is read; it cannot stop the console.
func TestAuditGapEmptyEntryInStateIsDropped(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: gapStateMap, Namespace: "ambit-system"},
		Data: map[string]string{gapStateKey: `{"gaps":[{}]}`}}).Build()
	w := &AuditGaps{Client: c, Namespace: "ambit-system"}
	if err := w.update(context.Background(), func(s *gapState) { s.Floor = gapAt(1) }); err != nil {
		t.Fatal(err)
	}
	cm := &corev1.ConfigMap{}
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "ambit-system", Name: gapStateMap}, cm); err != nil {
		t.Fatal(err)
	}
	var s gapState
	if err := json.Unmarshal([]byte(cm.Data[gapStateKey]), &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Gaps) != 0 {
		t.Errorf("empty gap kept: %+v", s.Gaps)
	}
}

// A claim in the future (another console with a clock ahead) does not block a record.
func TestAuditGapFutureClaimIsSent(t *testing.T) {
	state, err := json.Marshal(gapState{Gaps: []gap{{IDs: []string{"future/1"}, Part: partGateway, Reason: gapUnclean, From: gapAt(0), To: gapAt(1), Claimed: gapAt(1000)}}})
	if err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithObjects(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: gapStateMap, Namespace: "ambit-system"},
		Data: map[string]string{gapStateKey: string(state)}}).Build()
	r := newGapRig(c)
	r.ready = map[string]bool{partCollector: true}
	r.send(context.Background())
	if len(r.sent) != 1 || r.sent[0]["ambit.gap.id"] != "future/1" {
		t.Fatalf("sent %v", r.sent)
	}
}

// A collector pod that loses its label is no longer a part: the time without a collector starts then.
func TestAuditGapPodLosingLabelStopsBeingCollector(t *testing.T) {
	_, _, _, col, ch := audited()
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(col, ch)
	lost := col.DeepCopy()
	lost.Labels = map[string]string{"other": "x"}
	r.now = gapAt(0)
	r.see(lost)
	r.now = gapAt(600)
	r.see(setReady(gapPod("col-2", "ambit-otel-collector"), true, gapAt(600)))
	r.want(t, "collector no-collector 0 600")
}

// trimPod drops the messages of terminated and waiting states of an audit pod, and keeps only the identity of every other
// pod.
func TestAuditGapTrimPod(t *testing.T) {
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "col-1", Namespace: "ambit-system", UID: "u1", ResourceVersion: "9",
		Labels: map[string]string{"app.kubernetes.io/name": "ambit-otel-collector"}},
		Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "c",
				State:                corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Message: "secret", ExitCode: 1}},
				LastTerminationState: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Message: "wait"}}}}}}
	out, err := trimPod(p)
	if err != nil {
		t.Fatal(err)
	}
	q := out.(*corev1.Pod)
	if q.Labels["app.kubernetes.io/name"] == "" || len(q.Status.Conditions) != 1 ||
		q.Status.ContainerStatuses[0].State.Terminated.Message != "" || q.Status.ContainerStatuses[0].LastTerminationState.Waiting.Message != "" {
		t.Errorf("audit pod trimmed wrong: %+v", q)
	}
	if p.Status.ContainerStatuses[0].State.Terminated.Message != "secret" {
		t.Error("trimPod changed the original pod")
	}
	grace := int64(5)
	plain := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "ambit-system", UID: "u2", ResourceVersion: "3",
		Labels: map[string]string{"app": "other"}, DeletionTimestamp: &metav1.Time{Time: gapAt(1)}, DeletionGracePeriodSeconds: &grace},
		Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "c", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Message: "keep"}}}}}}
	out2, err := trimPod(plain)
	if err != nil {
		t.Fatal(err)
	}
	q2 := out2.(*corev1.Pod)
	if q2.Name != "x" || q2.Namespace != "ambit-system" || q2.UID != "u2" || q2.ResourceVersion != "3" || len(q2.Labels) != 0 ||
		len(q2.Status.Conditions) != 0 || len(q2.Status.ContainerStatuses) != 0 || q2.DeletionTimestamp != nil {
		t.Errorf("plain pod kept too much: %+v", q2)
	}
}

// The state ConfigMap carries the label that fences it by name and by collection; an unlabelled one from an older console
// gets the label at its next write.
func TestAuditGapStateMapHasLabel(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()
	w := &AuditGaps{Client: c, Namespace: "ambit-system"}
	if err := w.update(ctx, func(s *gapState) { s.Floor = gapAt(1) }); err != nil {
		t.Fatal(err)
	}
	cm := &corev1.ConfigMap{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "ambit-system", Name: gapStateMap}, cm); err != nil {
		t.Fatal(err)
	}
	if cm.Labels["ambitproject.dev/audit-gaps"] != "true" {
		t.Errorf("created ConfigMap labels %v", cm.Labels)
	}
	cm.Labels = nil
	if err := c.Update(ctx, cm); err != nil {
		t.Fatal(err)
	}
	if err := w.update(ctx, func(s *gapState) { s.Floor = gapAt(2) }); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "ambit-system", Name: gapStateMap}, cm); err != nil {
		t.Fatal(err)
	}
	if cm.Labels["ambitproject.dev/audit-gaps"] != "true" {
		t.Errorf("updated ConfigMap labels %v", cm.Labels)
	}
}

// A collector container that ended before its pod was ever Ready never received a record: no unclean-stop record.
// Exits twice before Ready, then becomes Ready: the terminations are suppressed and the persisted last termination is
// not reported again.
func TestAuditGapCollectorNeverReadyThenReady(t *testing.T) {
	col, ch := gapPod("col-1", "ambit-otel-collector"), gapPod("ch-0", "ambit-clickhouse")
	notReady := neverReadyPod(col, gapAt(-1000))
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(notReady, ch)
	term := func(start, end time.Time) *corev1.Pod {
		p := neverReadyPod(col, gapAt(-1000))
		p.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: 1, StartedAt: metav1.NewTime(start), FinishedAt: metav1.NewTime(end)}}
		return p
	}
	r.see(term(gapAt(-900), gapAt(-800)))
	r.see(term(gapAt(-700), gapAt(-600)))
	ready := setReady(col, true, gapAt(-500))
	ready.Status.ContainerStatuses[0].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(gapAt(-500))}}
	ready.Status.ContainerStatuses[0].LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
		ExitCode: 1, StartedAt: metav1.NewTime(gapAt(-700)), FinishedAt: metav1.NewTime(gapAt(-600))}}
	r.see(ready)
	r.want(t)
}

// Ready, then killed: one unclean-stop record (the pod had been Ready, so records could have been lost).
func TestAuditGapReadyThenKilled(t *testing.T) {
	col, col2, ch := gapPod("col-1", "ambit-otel-collector"), gapPod("col-2", "ambit-otel-collector"), gapPod("ch-0", "ambit-clickhouse")
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(col, col2, ch)
	killed := setReady(col, false, gapAt(0))
	killed.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
		ExitCode: 137, StartedAt: metav1.NewTime(gapAt(-100)), FinishedAt: metav1.NewTime(gapAt(0))}}
	r.see(killed)
	r.want(t, "collector unclean-stop -3 3")
}

// Ready, killed, and the pod never Ready again: still one record (the other collector keeps the pipeline ready).
func TestAuditGapReadyKilledNeverReadyAgain(t *testing.T) {
	col, col2, ch := gapPod("col-1", "ambit-otel-collector"), gapPod("col-2", "ambit-otel-collector"), gapPod("ch-0", "ambit-clickhouse")
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(col, col2, ch)
	dead := setReady(col, false, gapAt(0))
	dead.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
		ExitCode: 1, StartedAt: metav1.NewTime(gapAt(-100)), FinishedAt: metav1.NewTime(gapAt(0))}}
	r.see(dead)
	r.see(setReady(col, false, gapAt(30))) // still not ready
	r.want(t, "collector unclean-stop -3 3")
}

// A pod that ended before Ready and is now Ready, seen only now (a late console): it cannot be sure it had never been
// Ready before that end, so it writes the record.
func TestAuditGapCollectorReadyNowWithEarlierEndRecords(t *testing.T) {
	col, ch := gapPod("col-1", "ambit-otel-collector"), gapPod("ch-0", "ambit-clickhouse")
	nowReady := setReady(col, true, gapAt(-700))
	nowReady.Status.ContainerStatuses[0].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(gapAt(-500))}}
	nowReady.Status.ContainerStatuses[0].LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
		ExitCode: 1, StartedAt: metav1.NewTime(gapAt(-900)), FinishedAt: metav1.NewTime(gapAt(-800))}}
	cl := fake.NewClientBuilder().Build()
	newGapRig(cl).see(gapPod("col-2", "ambit-otel-collector"), ch) // a console has seen a ready collector before
	r := newGapRig(cl)
	r.see(nowReady, ch)
	r.want(t, "collector unclean-stop -803 -797")
}

// A pod that was Ready, was killed (records were lost), and whose second run ended at once while ClickHouse was away:
// seen only after run 2, the Ready=False time is from after run 1 was Ready, later than Initialized=True, so the end of
// run 2 still gives one record.
func TestAuditGapKilledAfterReadyThenSecondRunEnds(t *testing.T) {
	col, col2, ch := gapPod("col-1", "ambit-otel-collector"), gapPod("col-2", "ambit-otel-collector"), gapPod("ch-0", "ambit-clickhouse")
	seen := col.DeepCopy()
	seen.Status.Conditions = []corev1.PodCondition{
		{Type: corev1.PodInitialized, Status: corev1.ConditionTrue, LastTransitionTime: metav1.NewTime(gapAt(-1000))},
		{Type: corev1.PodReady, Status: corev1.ConditionFalse, LastTransitionTime: metav1.NewTime(gapAt(0))}, // run 1 killed at 0
	}
	seen.Status.ContainerStatuses[0].State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
	seen.Status.ContainerStatuses[0].LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
		ExitCode: 1, StartedAt: metav1.NewTime(gapAt(10)), FinishedAt: metav1.NewTime(gapAt(10))}}
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(seen, col2, ch)
	r.want(t, "collector unclean-stop 7 13")
}

// neverReadyPod adds Initialized=True before Ready=False to a pod that was never Ready (the kubelet writes both with
// the first status, in the same second).
func neverReadyPod(p *corev1.Pod, readyFalse time.Time) *corev1.Pod {
	q := setReady(p, false, readyFalse)
	q.Status.Conditions = append([]corev1.PodCondition{{Type: corev1.PodInitialized, Status: corev1.ConditionTrue, LastTransitionTime: metav1.NewTime(readyFalse)}}, q.Status.Conditions...)
	return q
}

// A pod that was never Ready and whose main container ended: no unclean-stop record. Two ends in the same observation
// both stay silent.
func TestAuditGapNeverReadyTwoEnds(t *testing.T) {
	col, ch := gapPod("col-1", "ambit-otel-collector"), gapPod("ch-0", "ambit-clickhouse")
	p := neverReadyPod(col, gapAt(-1000))
	p.Status.ContainerStatuses[0].State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
	p.Status.ContainerStatuses[0].LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
		ExitCode: 1, StartedAt: metav1.NewTime(gapAt(-900)), FinishedAt: metav1.NewTime(gapAt(-800))}}
	earlier := p.DeepCopy()
	earlier.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
		ExitCode: 1, StartedAt: metav1.NewTime(gapAt(-1100)), FinishedAt: metav1.NewTime(gapAt(-1050))}}
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(earlier, ch)
	r.see(p)
	r.want(t)
}

// A clean stop gives no record when first seen, but it is looked at again when ClickHouse is known to have been away:
// the end is still reported as store-away from the moment ClickHouse was away.
func TestAuditGapCleanStopThenStoreAway(t *testing.T) {
	col, col2, ch := gapPod("col-1", "ambit-otel-collector"), gapPod("col-2", "ambit-otel-collector"), gapPod("ch-0", "ambit-clickhouse")
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(col, col2, ch)
	clean := setReady(col, false, gapAt(5))
	clean.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
		ExitCode: 0, StartedAt: metav1.NewTime(gapAt(0)), FinishedAt: metav1.NewTime(gapAt(5))}}
	r.see(clean)
	r.want(t)
	r.see(setReady(ch, false, gapAt(3)))
	again := setReady(col, true, gapAt(6))
	again.Status.ContainerStatuses[0].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(gapAt(6))}}
	again.Status.ContainerStatuses[0].LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
		ExitCode: 0, StartedAt: metav1.NewTime(gapAt(0)), FinishedAt: metav1.NewTime(gapAt(5))}}
	r.see(again)
	r.want(t, "collector store-away 0 8")
}

// A pod the console has just seen Ready was Ready, whatever its Initialized time says (a node clock can be wrong):
// its killed container still gives an unclean-stop record.
func TestAuditGapReadyPodWithFutureInitializedThenKilled(t *testing.T) {
	col, col2, ch := gapPod("col-1", "ambit-otel-collector"), gapPod("col-2", "ambit-otel-collector"), gapPod("ch-0", "ambit-clickhouse")
	col.Status.Conditions = append(col.Status.Conditions, corev1.PodCondition{Type: corev1.PodInitialized, Status: corev1.ConditionTrue, LastTransitionTime: metav1.NewTime(gapAt(600))})
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(col, col2, ch)
	killed := col.DeepCopy()
	killed.Status.Conditions[0] = corev1.PodCondition{Type: corev1.PodReady, Status: corev1.ConditionFalse, LastTransitionTime: metav1.NewTime(gapAt(0))}
	killed.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
		ExitCode: 137, StartedAt: metav1.NewTime(gapAt(-100)), FinishedAt: metav1.NewTime(gapAt(0))}}
	r.see(killed)
	r.want(t, "collector unclean-stop -3 3")
}

// A kill can take records that are older than 2 s: the collector batches for 2 s and a call is sent before its record is
// written, so the record starts 3 s before the end.
func TestAuditGapStartsBeforeTheOldestLostCall(t *testing.T) {
	var s gapState
	added := s.apply(gapObservation{Ends: []podEnd{{ID: "gw/1", Part: partGateway, Since: gapAt(0), At: gapAt(0), Unclean: true}}}, gapAt(0))
	if len(added) != 1 || !added[0].From.Equal(gapAt(-3)) {
		t.Errorf("gap %+v", added)
	}
}

// A collector and ClickHouse that stop together can be seen in that order: the collector's clean end while ClickHouse
// still looks ready, then ClickHouse away from at or before that end (or a moment after it). That end lost records.
func TestAuditGapCleanEndSeenBeforeStoreAway(t *testing.T) {
	for _, c := range []struct {
		name  string
		away  int // when ClickHouse stopped being ready; the collector ended at 0
		want  string
		reuse bool // the pod stays and its container restarts, else it is deleted
	}{
		{"deleted, store away before", -1, "collector store-away -4 0", false},
		{"deleted, store away in the same second", 0, "collector store-away -3 0", false},
		{"deleted, store away 2 s later", 2, "collector store-away -3 0", false},
		{"restarted, store away before", -1, "collector store-away -4 3", true},
		{"restarted, store away 1 s later", 1, "collector store-away -3 3", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, _, col, ch := audited()
			col2 := gapPod("col-2", "ambit-otel-collector")
			cl := fake.NewClientBuilder().Build()
			a, b := newGapRig(cl), newGapRig(cl)
			a.see(col, col2, ch)
			b.see(col, col2, ch)
			for _, r := range []*gapRig{a, b} {
				if c.reuse {
					r.see(restarted(col, 0, gapAt(0)))
				} else {
					r.see(ended(removing(col, gapAt(0)), 0, gapAt(0)))
					r.gone(ended(removing(col, gapAt(0)), 0, gapAt(0)))
				}
			}
			a.want(t)
			a.see(setReady(ch, false, gapAt(c.away)))
			b.see(setReady(ch, false, gapAt(c.away)))
			again := newGapRig(cl)
			again.see(col2, setReady(ch, false, gapAt(c.away)))
			if got := append(append(a.records(), b.records()...), again.records()...); !slices.Equal(got, []string{c.want}) {
				t.Errorf("records %q, want %q", got, c.want)
			}
		})
	}
}

// The console that saw the clean end stops; the next one sees ClickHouse away in its first look.
func TestAuditGapCleanEndKeptOverConsoleRestart(t *testing.T) {
	_, _, _, col, ch := audited()
	col2 := gapPod("col-2", "ambit-otel-collector")
	cl := fake.NewClientBuilder().Build()
	a := newGapRig(cl)
	a.see(col, col2, ch)
	a.gone(ended(col, 0, gapAt(0)))
	b := newGapRig(cl)
	b.see(col2, setReady(ch, false, gapAt(-1)))
	b.want(t, "collector store-away -4 0")
}

// With one collector the clean end joins the time without a ready collector.
func TestAuditGapCleanEndSeenBeforeStoreAwayOneCollector(t *testing.T) {
	_, _, _, col, ch := audited()
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(col, ch)
	r.gone(ended(col, 0, gapAt(0)))
	r.see(setReady(ch, false, gapAt(-1)))
	r.see(setReady(gapPod("col-3", "ambit-otel-collector"), true, gapAt(9)))
	r.want(t, "collector store-away -4 9")
}

// A clean end is not a loss when ClickHouse goes away later, also not in a normal rolling restart.
func TestAuditGapCleanEndLongBeforeStoreAway(t *testing.T) {
	for _, away := range []int{3, 600} {
		_, _, _, col, ch := audited()
		r := newGapRig(fake.NewClientBuilder().Build())
		r.see(col, ch)
		r.see(gapPod("col-2", "ambit-otel-collector")) // the pod that takes over is ready before the old one stops
		r.see(ended(col, 0, gapAt(0)))
		r.gone(ended(col, 0, gapAt(0)))
		r.see(setReady(ch, false, gapAt(away)))
		r.see(setReady(ch, true, gapAt(away+30)))
		r.want(t)
	}
}

// The kept clean ends are few and recent, and the Floor rule holds for them.
func TestAuditGapCleanEndsAreLimited(t *testing.T) {
	var s gapState
	s.apply(gapObservation{Store: &readiness{Ready: true, At: gapAt(-100)}}, gapAt(-100))
	end := func(id string, at int) gapObservation {
		return gapObservation{Ends: []podEnd{{ID: id, Part: partCollector, Since: gapAt(at), At: gapAt(at)}}}
	}
	for i := range gapDownIDs + 50 {
		s.apply(end(fmt.Sprint("end-", i), 0), gapAt(0))
		s.apply(end(fmt.Sprint("end-", i), 0), gapAt(0)) // seen again: kept once
	}
	if len(s.Clean) != gapDownIDs || s.Clean[0].ID != "end-50" {
		t.Fatalf("%d clean ends", len(s.Clean))
	}
	s.apply(end("new", 3600), gapAt(3600))
	if len(s.Clean) != 1 {
		t.Errorf("old clean ends stayed: %d", len(s.Clean))
	}
	s.Floor = gapAt(3600)
	if added := s.apply(gapObservation{Store: &readiness{Ready: false, At: gapAt(3599)}}, gapAt(3601)); len(added) != 0 {
		t.Errorf("an end under the floor was recorded: %v", added)
	}
}

// A batch that failed while ClickHouse was away waits for its next try, also after ClickHouse is back: a collector that
// ends in that time loses it.
func TestAuditGapCollectorEndsSoonAfterStoreBack(t *testing.T) {
	for _, c := range []struct {
		name     string
		code     int32
		at       int // when the collector ended; ClickHouse was ready again at -5
		recorded []string
	}{
		{"clean end", 0, 0, []string{"collector store-away -33 0"}},
		{"clean end 45 s after", 0, 40, []string{"collector store-away -33 40"}},
		{"clean end 46 s after", 0, 41, []string{}},
		{"unclean end", 137, 0, []string{"collector store-away -33 0"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, _, col, ch := audited()
			r := newGapRig(fake.NewClientBuilder().Build())
			r.see(col, gapPod("col-2", "ambit-otel-collector"), ch)
			r.see(setReady(ch, false, gapAt(-30)))
			r.see(setReady(ch, true, gapAt(-5)))
			r.now = gapAt(c.at)
			r.see(ended(removing(col, gapAt(c.at)), c.code, gapAt(c.at)))
			r.gone(ended(removing(col, gapAt(c.at)), c.code, gapAt(c.at)))
			r.want(t, c.recorded...)
		})
	}
}

// A clean end with a time far ahead (a wrong node clock) is not kept: it must not become a loss when ClickHouse goes
// away later.
func TestAuditGapCleanEndFromTheFutureIsNotKept(t *testing.T) {
	_, _, _, col, ch := audited()
	r := newGapRig(fake.NewClientBuilder().Build())
	r.see(col, gapPod("col-2", "ambit-otel-collector"), ch)
	r.gone(ended(col, 0, gapAt(7200)))
	r.now = gapAt(1200)
	r.see(setReady(ch, false, gapAt(1200)))
	r.want(t)
}

// exitedThenReady is a new collector pod that exited with code 1 at `at` before it was ever ready, and is ready now.
func exitedThenReady(name string, at int) (exited, ready *corev1.Pod) {
	p := gapPod(name, "ambit-otel-collector")
	end := &corev1.ContainerStateTerminated{ExitCode: 1, StartedAt: metav1.NewTime(gapAt(at - 5)), FinishedAt: metav1.NewTime(gapAt(at))}
	exited = neverReadyPod(p, gapAt(at-100))
	exited.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: end}
	ready = setReady(p, true, gapAt(at+20))
	ready.Status.ContainerStatuses[0].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(gapAt(at + 10))}}
	ready.Status.ContainerStatuses[0].LastTerminationState = corev1.ContainerState{Terminated: end}
	return exited, ready
}

// A collector exit before the pod was ever ready lost nothing. A later console sees the pod only when it is ready, with
// that exit as its last state: it must know it from the state.
func TestAuditGapNeverReadyEndIsKnownToLaterConsoles(t *testing.T) {
	for _, away := range []bool{true, false} {
		t.Run(fmt.Sprintf("ClickHouse away %v", away), func(t *testing.T) {
			_, _, _, col, ch := audited()
			exited, ready := exitedThenReady("col-3", -30)
			cl := fake.NewClientBuilder().Build()
			a := newGapRig(cl)
			a.see(col, ch)
			if away {
				a.see(setReady(ch, false, gapAt(-60)))
			}
			a.see(exited)
			if away {
				a.see(setReady(ch, true, gapAt(-20)))
			}
			a.see(ready)
			a.want(t)
			for range 2 { // two console restarts
				b := newGapRig(cl)
				b.see(col, ready, ch)
				b.want(t)
			}
			// the same pod is killed for real
			b := newGapRig(cl)
			b.see(col, ready, ch)
			b.see(restarted(ready, 137, gapAt(100)))
			b.want(t, "collector unclean-stop 97 103")
		})
	}
}

// A pod that was ready and was killed still gives exactly one record, seen live or only by the next console.
func TestAuditGapKilledEndAfterConsoleRestart(t *testing.T) {
	_, _, _, col, ch := audited()
	col2 := gapPod("col-2", "ambit-otel-collector")
	again := setReady(col, true, gapAt(20))
	again.Status.ContainerStatuses[0].LastTerminationState = restarted(col, 137, gapAt(0)).Status.ContainerStatuses[0].LastTerminationState
	for _, live := range []bool{true, false} {
		cl := fake.NewClientBuilder().Build()
		a, b := newGapRig(cl), newGapRig(cl)
		a.see(col, col2, ch)
		if live {
			a.see(restarted(col, 137, gapAt(0)))
		}
		b.see(again, col2, ch)
		if got := append(a.records(), b.records()...); !slices.Equal(got, []string{"collector unclean-stop -3 3"}) {
			t.Errorf("live %v: records %q", live, got)
		}
	}
}

// Two consoles at once: one looks only when the pod is ready, and writes after the other one.
func TestAuditGapNeverReadyEndAppliedByTheSecondConsole(t *testing.T) {
	_, _, _, col, ch := audited()
	exited, ready := exitedThenReady("col-3", -30)
	cl := fake.NewClientBuilder().Build()
	a, b := newGapRig(cl), newGapRig(cl)
	a.see(col, ch)
	b.observe([]podChange{{pod: col}, {pod: ready}, {pod: ch}})
	a.see(exited)
	b.flush(context.Background())
	b.send(context.Background())
	a.want(t)
	b.want(t)
}

// The first console that keeps a state: before it has seen a ready collector nothing is missing, so an old exit of a
// ready collector is not a loss, also not for the next console.
func TestAuditGapOldEndAtTheVeryFirstLook(t *testing.T) {
	_, _, _, col, ch := audited()
	_, ready := exitedThenReady("col-3", -30)
	cl := fake.NewClientBuilder().Build()
	for range 2 {
		r := newGapRig(cl)
		r.see(col, ready, ch)
		r.want(t)
	}
}

func TestAuditGapSkippedEndsAreLimited(t *testing.T) {
	var s gapState
	for i := range gapDownIDs + 50 {
		o := gapObservation{Ends: []podEnd{{ID: fmt.Sprint("end-", i), Part: partCollector, At: gapAt(i), Unclean: true, NeverReady: true}}}
		if added := s.apply(o, gapAt(i)); len(added) != 0 {
			t.Fatalf("recorded: %v", added)
		}
		s.apply(o, gapAt(i)) // seen again: kept once
	}
	if len(s.Skipped) != gapDownIDs || s.Skipped[0] != "end-50" {
		t.Fatalf("%d skipped ends, the first %q", len(s.Skipped), s.Skipped[0])
	}
	// an older console reads the state; one without skipped ends is written as before
	var older struct {
		CollectorSeen bool `json:"collectorSeen"`
	}
	b, err := json.Marshal(s)
	if err != nil || json.Unmarshal(b, &older) != nil {
		t.Fatalf("state cannot be read: %v", err)
	}
	if b, _ = json.Marshal(gapState{}); strings.Contains(string(b), "skipped") {
		t.Errorf("empty state %s", b)
	}
}

// runningSince is p with a running container that started at `at`.
func runningSince(p *corev1.Pod, at time.Time) *corev1.Pod {
	q := p.DeepCopy()
	q.Status.ContainerStatuses[0].State.Running = &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(at)}
	return q
}

// With a second collector ready there is no time without one. The senders still reach the replaced container before it
// listens, and a batch sent then is lost: the record lasts until the replacement can take records.
func TestAuditGapCollectorRestartLastsUntilTheReplacementTakesRecords(t *testing.T) {
	for _, c := range []struct {
		name  string
		start int // when the new container started; 0: it is not running yet
		want  string
	}{
		{"started in the same second", 11, "collector unclean-stop 8 14"},
		{"started a second later: a call dispatched at 13.09 is covered", 12, "collector unclean-stop 8 15"},
		{"not running yet", 0, "collector unclean-stop 8 14"},
		// after the kubelet's first back-off the pod has left the Service long ago: the later start adds no time
		{"started after a back-off", 311, "collector unclean-stop 8 14"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, _, col, ch := audited()
			r := newGapRig(fake.NewClientBuilder().Build())
			r.see(col, gapPod("col-2", "ambit-otel-collector"), ch)
			after := ended(col, 137, gapAt(11))
			if c.start != 0 {
				after = runningSince(restarted(col, 137, gapAt(11)), gapAt(c.start))
			}
			r.see(after)
			r.want(t, c.want)
		})
	}
}

// Two consoles can see the same end first as terminated and then as running again: one record.
func TestAuditGapCollectorRestartSeenByTwoConsolesIsOneRecord(t *testing.T) {
	cl := fake.NewClientBuilder().Build()
	_, _, _, col, ch := audited()
	col2 := gapPod("col-2", "ambit-otel-collector")
	a, b := newGapRig(cl), newGapRig(cl)
	a.see(col, col2, ch)
	b.see(col, col2, ch)
	a.see(ended(col, 137, gapAt(11)))
	b.see(runningSince(restarted(col, 137, gapAt(11)), gapAt(12)))
	a.want(t, "collector unclean-stop 8 14")
	b.want(t)
}

// A clean stop while ClickHouse is away: a restarted container as above; a pod that is being removed has left the Service
// before its container stops.
func TestAuditGapCleanCollectorEndDuringStoreAway(t *testing.T) {
	for _, c := range []struct {
		name     string
		removing bool
		want     string
	}{
		{"restarted in the same pod", false, "collector store-away -63 4"},
		{"pod being removed", true, "collector store-away -63 0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, _, col, ch := audited()
			r := newGapRig(fake.NewClientBuilder().Build())
			r.see(col, gapPod("col-2", "ambit-otel-collector"), ch)
			r.see(setReady(ch, false, gapAt(-60)))
			after := runningSince(restarted(col, 0, gapAt(0)), gapAt(1))
			if c.removing {
				after = ended(removing(col, gapAt(0)), 0, gapAt(0))
			}
			r.see(after)
			r.want(t, c.want)
		})
	}
}
