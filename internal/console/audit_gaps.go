package console

// The times in which audit records can be missing (issue 1136). A killed process takes its counters with it, so nobody
// can say how many records are lost. The console watches the pods of the audit path and names the time instead.
//
// What it saw is applied to one ConfigMap (gapStateMap) with optimistic concurrency. That gives one record for one event
// with two console pods and after a restart, and it keeps a record while no collector can take it.

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/craftsman-apps/ambit/internal/otlplog"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// AuditGapKind marks the records of times with missing records in otel_logs (LogAttributes['ambit.kind']).
const AuditGapKind = "audit-gap"

// The parts of the audit path. partStore (the bundled ClickHouse) is watched but never named in a record.
const (
	partGateway    = "gateway"
	partGuard      = "guard"
	partController = "controller"
	partAuth       = "auth"
	partCollector  = "collector"
	partStore      = "store"
)

// Why records can be missing, the weakest first: a gap with several causes keeps the last of them.
const (
	gapNoCollector = "no-collector" // no collector was ready
	gapPodLost     = "pod-lost"     // a pod vanished without an end state
	gapUnclean     = "unclean-stop" // a container ended with an exit code other than 0
	gapStoreAway   = "store-away"   // a collector ended while the bundled ClickHouse had no ready pod
)

var gapStrength = []string{gapNoCollector, gapPodLost, gapUnclean, gapStoreAway}

const (
	gapStateMap   = "ambit-audit-gaps"            // the ConfigMap that holds what the console knows
	gapStateLabel = "ambitproject.dev/audit-gaps" // fences it for the console only by name and by collection (admission policy)
	gapStateKey   = "state.json"
	gapKept       = 200              // gaps kept in it, sent ones included (they stop a second record)
	gapDownIDs    = 100              // ends kept with one time without a ready collector, and clean ends kept
	gapBefore     = 3 * time.Second  // loss reaches this far back: a 2 s batch, a call sent before its record, whole seconds
	gapStoreLag   = 2 * time.Second  // ClickHouse can be seen away from this long after a collector's end
	gapStoreBack  = 45 * time.Second // a failed batch can wait this long for its next try after ClickHouse is back (30 s, plus half)
	gapCleanFor   = 10 * time.Minute // a clean collector end waits this long for the news that ClickHouse was away
	gapAfter      = 3 * time.Second  // a restarted collector takes records this long after its start: until then a batch can be sent to it and lost
	gapRestart    = 10 * time.Second // the kubelet's first back-off; a container that starts later left the Service long before
	gapClaim      = time.Minute      // one console has this long to deliver a record before another may try
	gapObserved   = 1000             // observations waiting while the Kubernetes API does not answer
	gapTick       = 5 * time.Second  // how often the state is written and records are sent
	gapWriteTime  = 10 * time.Second // one write of the state
)

var auditGaps = promauto.NewCounterVec(prometheus.CounterOpts{Name: "ambit_audit_gaps_total",
	Help: "Times in which audit records can be missing, by part of the audit path and reason."}, []string{"part", "reason"})

func init() {
	// Every series starts at 0, so that increase() sees the first gap.
	for _, p := range []string{partGateway, partGuard, partController, partAuth, partCollector} {
		auditGaps.WithLabelValues(p, gapUnclean)
		auditGaps.WithLabelValues(p, gapPodLost)
	}
	auditGaps.WithLabelValues(partCollector, gapNoCollector)
	auditGaps.WithLabelValues(partCollector, gapStoreAway)
}

type gap struct {
	IDs     []string  `json:"ids"` // the events it covers; IDs[0] names the record
	Part    string    `json:"part"`
	Reason  string    `json:"reason"`
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Sent    bool      `json:"sent,omitempty"`
	Claimed time.Time `json:"claimed,omitzero"`
}

// openGap is the time without a ready collector that has not ended yet.
type openGap struct {
	From       time.Time `json:"from"`
	NotReadyAt time.Time `json:"notReadyAt,omitzero"` // when the collector was seen not ready; From can move back for an end
	Last       time.Time `json:"last,omitzero"`       // the latest end of a container that is part of it
	Reason     string    `json:"reason"`
	IDs        []string  `json:"ids,omitempty"`
}

type gapState struct {
	CollectorSeen bool      `json:"collectorSeen,omitempty"` // a collector has been ready: before that nothing is missing
	Down          *openGap  `json:"down,omitempty"`
	UpAt          time.Time `json:"upAt,omitzero"` // the end of the last closed gap of the collector
	StoreSeen     bool      `json:"storeSeen,omitempty"`
	AwayFrom      time.Time `json:"awayFrom,omitzero"` // the bundled ClickHouse has no ready pod since
	AwayLastFrom  time.Time `json:"awayLastFrom,omitzero"`
	AwayLastTo    time.Time `json:"awayLastTo,omitzero"`
	Floor         time.Time `json:"floor,omitzero"` // events up to here are no longer in Gaps and are not recorded again
	Gaps          []gap     `json:"gaps,omitempty"`
	Clean         []podEnd  `json:"clean,omitempty"`   // clean collector ends of the last minutes: losses if the store was away
	Skipped       []string  `json:"skipped,omitempty"` // collector ends that lost nothing: a later console must not record them
}

// podEnd is one end of a container: seen in its status, or a pod that vanished while the container ran.
type podEnd struct {
	ID      string    `json:"id"`
	Part    string    `json:"part"`
	Since   time.Time `json:"since"`             // when the container stopped or the pod stopped being ready
	At      time.Time `json:"at"`                // when it ended or was removed
	Unclean bool      `json:"unclean,omitempty"` // exit code other than 0, or no end state
	Lost    bool      `json:"lost,omitempty"`    // no end state
	Until   time.Time `json:"until,omitzero"`    // a collector container that restarts in its pod: until it takes records again

	NeverReady bool `json:"-"` // a collector exit before its pod was ever ready: it received no record
	FirstLook  bool `json:"-"` // an earlier exit of a collector that is ready when this console sees it first
}

type readiness struct {
	Ready bool
	At    time.Time
}

// gapObservation is what one change of the pods (or the first list of them) showed.
type gapObservation struct {
	Ends             []podEnd
	Collector, Store *readiness
}

func (s *gapState) has(id string) bool {
	return slices.Contains(s.Skipped, id) || s.Down != nil && slices.Contains(s.Down.IDs, id) || slices.ContainsFunc(s.Gaps, func(g gap) bool { return slices.Contains(g.IDs, id) })
}

// apply takes one observation into the state and returns the gaps that it completed. Applying an observation again, or
// after another console applied it, changes nothing.
func (s *gapState) apply(o gapObservation, now time.Time) []gap {
	floor := s.Floor
	if floor.After(now) { // a clock that ran ahead must not hide new events
		floor = time.Time{}
	}
	var added []gap
	if r := o.Store; r != nil {
		switch {
		case r.Ready:
			s.StoreSeen = true
			if !s.AwayFrom.IsZero() && !r.At.Before(s.AwayFrom) { // a ready before the outage is old news
				s.AwayLastFrom, s.AwayLastTo, s.AwayFrom = s.AwayFrom, later(r.At, s.AwayFrom), time.Time{}
			}
		case s.StoreSeen && s.AwayFrom.IsZero() && !r.At.Before(s.AwayLastTo):
			s.AwayFrom = r.At
		}
	}
	if r := o.Collector; r != nil && !r.Ready && s.CollectorSeen && s.Down == nil && !r.At.Before(s.UpAt) {
		s.Down = &openGap{From: r.At, NotReadyAt: r.At, Reason: gapNoCollector}
	}
	// The kept clean ends are looked at again: ClickHouse can be known to have been away only now.
	for _, e := range slices.Concat(s.Clean, o.Ends) {
		if s.has(e.ID) || !e.At.After(floor) {
			continue
		}
		// Nothing was lost: a collector exit before its pod was ever ready, or an old exit at the very first look, before
		// any ready collector was seen. It is remembered: a later console sees the pod ready and cannot know this.
		if e.NeverReady || e.FirstLook && !s.CollectorSeen {
			s.Skipped = append(s.Skipped, e.ID)
			if n := len(s.Skipped) - gapDownIDs; n > 0 {
				s.Skipped = slices.Delete(s.Skipped, 0, n)
			}
			continue
		}
		since := e.Since
		if since.IsZero() {
			since = e.At
		}
		from, reason, away := since.Add(-gapBefore), gapUnclean, false
		if e.Lost {
			reason = gapPodLost
		}
		if e.Part == partCollector {
			switch {
			case !s.AwayFrom.IsZero() && !e.At.Before(s.AwayFrom.Add(-gapStoreLag)):
				from, reason, away = earlier(from, s.AwayFrom.Add(-gapBefore)), gapStoreAway, true
			case !s.AwayLastFrom.IsZero() && !e.At.Before(s.AwayLastFrom.Add(-gapStoreLag)) && !e.At.After(s.AwayLastTo.Add(gapStoreBack)):
				from, reason, away = earlier(from, s.AwayLastFrom.Add(-gapBefore)), gapStoreAway, true
			}
		}
		if !e.Unclean && !away {
			if e.Part == partCollector && s.StoreSeen && !slices.ContainsFunc(s.Clean, func(c podEnd) bool { return c.ID == e.ID }) {
				s.Clean = append(s.Clean, e)
			}
			continue
		}
		// The end of the collector and the time without a ready collector are one event: one record.
		if e.Part == partCollector && s.Down != nil {
			if from.Before(s.Down.From) {
				s.Down.From = from
			}
			s.Down.Last = later(s.Down.Last, e.At)
			if slices.Index(gapStrength, reason) > slices.Index(gapStrength, s.Down.Reason) {
				s.Down.Reason = reason
			}
			if len(s.Down.IDs) >= gapDownIDs {
				s.Down.IDs = s.Down.IDs[1:]
			}
			s.Down.IDs = append(s.Down.IDs, e.ID)
			continue
		}
		added = append(added, gap{IDs: []string{e.ID}, Part: e.Part, Reason: reason, From: from, To: later(e.At, e.Until)})
	}
	if r := o.Collector; r != nil && r.Ready {
		s.CollectorSeen = true
		if d := s.Down; d != nil {
			notReady := d.NotReadyAt
			if notReady.IsZero() { // state of an older console
				notReady = d.From
			}
			if !r.At.Before(notReady) { // a ready seen before the collector stopped or became not ready is old news
				to := later(later(r.At, d.From), d.Last)
				id := partCollector + "/" + strconv.FormatInt(d.From.Unix(), 10)
				added = append(added, gap{IDs: append([]string{id}, d.IDs...), Part: partCollector, Reason: d.Reason, From: d.From, To: to})
				s.UpAt, s.Down = to, nil
			}
		}
	}
	for i := range added {
		added[i].From, added[i].To = added[i].From.UTC().Truncate(time.Second), added[i].To.UTC().Truncate(time.Second)
	}
	s.Gaps = append(s.Gaps, added...)
	s.Clean = slices.DeleteFunc(s.Clean, func(c podEnd) bool { return s.has(c.ID) || now.Sub(c.At).Abs() > gapCleanFor })
	if n := len(s.Clean) - gapDownIDs; n > 0 {
		s.Clean = slices.Delete(s.Clean, 0, n)
	}
	for len(s.Gaps) > gapKept {
		i := max(slices.IndexFunc(s.Gaps, func(g gap) bool { return g.Sent }), 0)
		if !s.Gaps[i].Sent {
			slog.Warn("audit gaps: too many records wait for a collector; the oldest is given up", "from", s.Gaps[i].From, "to", s.Gaps[i].To)
		}
		s.Floor = later(s.Floor, s.Gaps[i].To)
		s.Gaps = slices.Delete(s.Gaps, i, i+1)
	}
	return added
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// auditPart names the part of the audit path that pod p belongs to; "" for every other pod.
func auditPart(p *corev1.Pod) string {
	if g := p.Labels["gateway.networking.k8s.io/gateway-name"]; g == "ambit" || g == "ambit-public" {
		return partGateway
	}
	return map[string]string{"ambit-guard": partGuard, "ambit-controller": partController, "ambit-auth": partAuth,
		"ambit-otel-collector": partCollector, "ambit-clickhouse": partStore}[p.Labels["app.kubernetes.io/name"]]
}

func podReady(p *corev1.Pod) bool {
	return p.DeletionTimestamp == nil && slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
	})
}

func readyChanged(p *corev1.Pod, status corev1.ConditionStatus) time.Time {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady && c.Status == status {
			return c.LastTransitionTime.Time
		}
	}
	return time.Time{}
}

// lostReady is when p stopped being ready, from the object where it can be, so that two consoles read the same time.
func lostReady(p *corev1.Pod, now time.Time) time.Time {
	if p.DeletionTimestamp != nil { // the deadline of the deletion: the grace period after the request
		t := p.DeletionTimestamp.Time
		if g := p.DeletionGracePeriodSeconds; g != nil {
			t = t.Add(-time.Duration(*g) * time.Second)
		}
		return t
	}
	if t := readyChanged(p, corev1.ConditionFalse); !t.IsZero() {
		return t
	}
	return now
}

// stoppedReady is when p stopped being ready: its Ready=False transition (or lostReady), but not earlier than the start of
// the container that ran, so a pod that went not ready before its container restarted loses nothing before that start.
func stoppedReady(p *corev1.Pod, c corev1.ContainerStatus, now time.Time) time.Time {
	t := readyChanged(p, corev1.ConditionFalse)
	if t.IsZero() {
		t = lostReady(p, now)
	}
	if c.State.Running != nil && c.State.Running.StartedAt.Time.After(t) {
		t = c.State.Running.StartedAt.Time
	}
	return t
}

// initializedAt is the LastTransitionTime of Initialized=True, or zero when the pod has no such condition.
func initializedAt(p *corev1.Pod) time.Time {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodInitialized && c.Status == corev1.ConditionTrue {
			return c.LastTransitionTime.Time
		}
	}
	return time.Time{}
}

// podNeverReady is true when the pod was never Ready: its Ready condition is False and its LastTransitionTime is not
// later than that of Initialized=True. The kubelet writes Ready=False when it first writes the pod status (the first
// status has Initialized=True too, for a pod without init containers as well), and every later change to False comes
// after the pod was Ready and so after Initialized. If either condition or time is missing, it is not sure: false.
func podNeverReady(p *corev1.Pod) bool {
	readyFalse := readyChanged(p, corev1.ConditionFalse)
	init := initializedAt(p)
	return !readyFalse.IsZero() && !init.IsZero() && !readyFalse.After(init)
}

// terminationSeen says whether prev already showed this end of the container (a pod update repeats the terminated state,
// and a restarted container keeps it in LastTerminationState). A clean stop is looked at again: it is a loss only once
// the store is known to have been away.
func terminationSeen(prev *corev1.Pod, name string, end *corev1.ContainerStateTerminated) bool {
	if prev == nil || end.FinishedAt.IsZero() || end.ExitCode == 0 {
		return false
	}
	for _, c := range prev.Status.ContainerStatuses {
		if c.Name != name {
			continue
		}
		for _, t := range []*corev1.ContainerStateTerminated{c.State.Terminated, c.LastTerminationState.Terminated} {
			if t != nil && t.ExitCode == end.ExitCode && t.FinishedAt.Equal(&end.FinishedAt) {
				return true
			}
		}
	}
	return false
}

// podEnds lists the ends that p shows; prev is the pod as it was seen before (nil: not seen).
func podEnds(prev, p *corev1.Pod, deleted bool, now time.Time) []podEnd {
	part := auditPart(p)
	ran := func(name string) bool {
		return prev != nil && slices.ContainsFunc(prev.Status.ContainerStatuses, func(c corev1.ContainerStatus) bool {
			return c.Name == name && c.State.Running != nil
		})
	}
	var out []podEnd
	for _, c := range p.Status.ContainerStatuses {
		id := string(p.UID) + "/" + c.Name + "/"
		lost := deleted && c.State.Running != nil
		for _, t := range []*corev1.ContainerStateTerminated{c.State.Terminated, c.LastTerminationState.Terminated} {
			switch {
			case t == nil:
			case t.Reason == "ContainerStatusUnknown": // the kubelet does not know how it ended; a container that never ran has this too
				lost = lost || ran(c.Name)
			default:
				at := t.FinishedAt.Time
				if terminationSeen(prev, c.Name, t) {
					continue
				}
				if at.IsZero() {
					at = now
				}
				// A collector that ended before its pod was ever ready never received a record (the new pod starts while
				// ClickHouse restarts and exits at start). When the console cannot be sure it records the end.
				failed := part == partCollector && t.ExitCode != 0
				neverReady := failed && podNeverReady(p) && (prev == nil || !podReady(prev))
				since := at
				if t.Reason == "Unknown" { // containerd did not see the end (the node restarted): FinishedAt is when it came back
					for _, q := range []*corev1.Pod{prev, p} {
						if q != nil {
							if r := readyChanged(q, corev1.ConditionFalse); !r.IsZero() && r.Before(since) {
								since = r
							}
						}
					}
				}
				// A collector that restarts in its pod: the pod stays in the Service for a moment, and what is sent to it before the new
				// container listens is lost, also while another collector is ready. A pod that is being removed left the Service first.
				var until time.Time
				if part == partCollector && !deleted && p.DeletionTimestamp == nil {
					start := at
					if r := c.State.Running; r != nil && r.StartedAt.Time.After(at) && r.StartedAt.Time.Sub(at) <= gapRestart {
						start = r.StartedAt.Time
					}
					until = start.Add(gapAfter)
				}
				out = append(out, podEnd{ID: id + strconv.FormatInt(t.FinishedAt.Unix(), 10), Part: part, Since: since, At: at, Until: until, Unclean: t.ExitCode != 0,
					NeverReady: neverReady, FirstLook: failed && prev == nil && podReady(p)})
			}
		}
		if lost { // the time from when the pod stopped being ready: a node can die long before its pod is removed
			out = append(out, podEnd{ID: id + "lost", Part: part, Since: stoppedReady(p, c, now), At: now, Unclean: true, Lost: true})
		}
	}
	return out
}

type podChange struct {
	pod     *corev1.Pod
	deleted bool
}

// AuditGaps watches the pods of the audit path in Namespace and records the times in which records can be missing.
type AuditGaps struct {
	Kube      kubernetes.Interface
	Client    client.Client
	Namespace string
	// BundledStore is set with the chart's own ClickHouse.
	BundledStore bool
	// Deliver sends one record to the collector and says whether it took it.
	Deliver func(context.Context, *logspb.LogRecord) error
	Now     func() time.Time // nil: time.Now

	pods  map[types.UID]*corev1.Pod
	ready map[string]bool // collector and store, as last observed
	queue []gapObservation
}

// Deliver sends one record now; see otlplog.Exporter.Deliver.
func (r *AppRecorder) Deliver(ctx context.Context, rec *logspb.LogRecord) error {
	return r.exp.Deliver(ctx, rec)
}

func (w *AuditGaps) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// observe takes changed pods into the watcher's view and queues one observation of them.
func (w *AuditGaps) observe(changes []podChange) {
	if w.pods == nil {
		w.pods, w.ready = map[types.UID]*corev1.Pod{}, map[string]bool{}
	}
	now := w.now()
	var o gapObservation
	lost := map[string]time.Time{}
	for _, c := range changes {
		part := auditPart(c.pod)
		prev := w.pods[c.pod.UID]
		if part == "" && prev != nil { // it lost its label: it is no longer a part
			if podReady(prev) {
				lost[auditPart(prev)] = later(lost[auditPart(prev)], now)
			}
			delete(w.pods, c.pod.UID)
			continue
		}
		if part == "" || part == partStore && !w.BundledStore {
			continue
		}
		if part != partStore {
			o.Ends = append(o.Ends, podEnds(prev, c.pod, c.deleted, now)...)
		}
		if prev != nil && podReady(prev) && (c.deleted || !podReady(c.pod)) {
			lost[part] = later(lost[part], lostReady(c.pod, now))
		}
		if c.deleted {
			delete(w.pods, c.pod.UID)
		} else {
			w.pods[c.pod.UID] = c.pod
		}
	}
	role := func(part string) *readiness {
		var upAt, downAt time.Time
		ready := false
		for _, p := range w.pods {
			switch {
			case auditPart(p) != part:
			case podReady(p):
				if t := readyChanged(p, corev1.ConditionTrue); !ready || t.Before(upAt) {
					upAt = t
				}
				ready = true
			default:
				downAt = later(downAt, lostReady(p, now))
			}
		}
		if was, seen := w.ready[part]; seen && was == ready {
			return nil
		}
		w.ready[part] = ready
		at := upAt
		if !ready {
			if at = lost[part]; at.IsZero() {
				at = downAt // the first look: since the pods that are there are not ready
			}
		}
		if at.IsZero() {
			at = now
		}
		return &readiness{Ready: ready, At: at}
	}
	o.Collector = role(partCollector)
	if w.BundledStore {
		o.Store = role(partStore)
	}
	if o.Collector == nil && o.Store == nil && len(o.Ends) == 0 {
		return
	}
	if len(w.queue) >= gapObserved {
		w.queue = w.queue[1:]
		slog.Warn("audit gaps: the state could not be written for a long time; the oldest observation is given up")
	}
	w.queue = append(w.queue, o)
}

// update changes the state with f and writes it, again after a conflict with another console. f can run more than once.
func (w *AuditGaps) update(ctx context.Context, f func(*gapState)) error {
	ctx, cancel := context.WithTimeout(ctx, gapWriteTime)
	defer cancel()
	var err error
	for range 10 {
		var cm corev1.ConfigMap
		err = w.Client.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: gapStateMap}, &cm)
		exists := err == nil
		if err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		var s gapState
		if v := cm.Data[gapStateKey]; v != "" {
			if jerr := json.Unmarshal([]byte(v), &s); jerr != nil {
				slog.Warn("audit gaps: the ConfigMap "+gapStateMap+" cannot be read and is replaced", "err", jerr)
				s = gapState{}
			}
		}
		s.Gaps = slices.DeleteFunc(s.Gaps, func(g gap) bool { return len(g.IDs) == 0 })
		before, _ := json.Marshal(s)
		f(&s)
		after, err2 := json.Marshal(s)
		if err2 != nil {
			return err2
		}
		if string(before) == string(after) {
			return nil
		}
		data := map[string]string{gapStateKey: string(after)}
		if exists { // an object of an older console without the label gets it here, at its next write
			if cm.Labels == nil {
				cm.Labels = map[string]string{}
			}
			cm.Labels[gapStateLabel] = "true"
			cm.Data = data
			err = w.Client.Update(ctx, &cm)
		} else {
			cm.ObjectMeta = metav1.ObjectMeta{Name: gapStateMap, Namespace: w.Namespace, Labels: map[string]string{gapStateLabel: "true"}}
			cm.Data = data
			err = w.Client.Create(ctx, &cm)
		}
		if !apierrors.IsConflict(err) && !apierrors.IsAlreadyExists(err) {
			return err
		}
	}
	return err
}

// flush applies the queued observations to the state. They stay queued when it cannot be written.
func (w *AuditGaps) flush(ctx context.Context) {
	if len(w.queue) == 0 {
		return
	}
	var added []gap
	if err := w.update(ctx, func(s *gapState) {
		added = nil
		now := w.now()
		for _, o := range w.queue {
			added = append(added, s.apply(o, now)...)
		}
	}); err != nil {
		slog.Warn("audit gaps: the state was not written", "err", err)
		return
	}
	w.queue = nil
	for _, g := range added {
		auditGaps.WithLabelValues(g.Part, g.Reason).Inc()
		slog.Warn("audit records can be missing", "part", g.Part, "reason", g.Reason, "from", g.From, "to", g.To)
	}
}

// gapID is the name of a gap's record: its first id, or "" for a gap without one (skipped, never sent).
func gapID(g gap) string {
	if len(g.IDs) == 0 {
		return ""
	}
	return g.IDs[0]
}

// send delivers the records that wait, when a collector is ready.
func (w *AuditGaps) send(ctx context.Context) {
	if !w.ready[partCollector] || w.Deliver == nil {
		return
	}
	var claimed, closed []gap
	if err := w.update(ctx, func(s *gapState) {
		claimed, closed = nil, nil
		now := w.now().UTC()
		if d := s.Down; d != nil && now.Sub(later(d.From, d.Last)) > gapClaim {
			// the only ready that arrived was older than the outage and was ignored: close it now
			closed = s.apply(gapObservation{Collector: &readiness{Ready: true, At: now}}, now)
		}
		for i := range s.Gaps {
			g := &s.Gaps[i]
			if g.Sent || len(g.IDs) == 0 || now.Sub(g.Claimed).Abs() <= gapClaim {
				continue
			}
			g.Claimed = now
			claimed = append(claimed, *g)
		}
	}); err != nil {
		slog.Warn("audit gaps: the state was not written", "err", err)
		return
	}
	for _, g := range closed {
		auditGaps.WithLabelValues(g.Part, g.Reason).Inc()
		slog.Warn("audit records can be missing", "part", g.Part, "reason", g.Reason, "from", g.From, "to", g.To)
	}
	if len(claimed) == 0 {
		return
	}
	sent := map[string]bool{}
	for _, g := range claimed {
		if err := w.Deliver(ctx, gapRecord(g)); err != nil {
			slog.Warn("audit gaps: the record waits for the collector", "err", err)
			break
		}
		sent[gapID(g)] = true
	}
	if err := w.update(ctx, func(s *gapState) {
		for i := range s.Gaps {
			g := &s.Gaps[i]
			id := gapID(*g)
			if id == "" || !slices.ContainsFunc(claimed, func(c gap) bool { return gapID(c) == id }) {
				continue
			}
			g.Claimed = time.Time{}
			if sent[id] {
				g.Sent = true
				g.IDs = g.IDs[:1] // the record's name only: the state stays small after delivery
			}
		}
	}); err != nil {
		slog.Warn("audit gaps: the state was not written", "err", err)
	}
}

func gapRecord(g gap) *logspb.LogRecord {
	return otlplog.Record(g.To, AuditGapKind, otlplog.Str("ambit.kind", AuditGapKind), otlplog.Str("ambit.gap.id", gapID(g)),
		otlplog.Str("ambit.gap.part", g.Part), otlplog.Str("ambit.gap.reason", g.Reason),
		otlplog.Str("ambit.gap.from", g.From.Format(time.RFC3339)), otlplog.Str("ambit.gap.to", g.To.Format(time.RFC3339)))
}

// trimPod keeps of a pod what this watcher reads, so that the cache of the namespace's pods stays small. A pod that is
// not part of the audit path keeps only its identity (so a label that makes it a part is noticed); the messages of
// terminated and waiting states are dropped.
func trimPod(o any) (any, error) {
	p, ok := o.(*corev1.Pod)
	if !ok {
		return o, nil
	}
	meta := metav1.ObjectMeta{Name: p.Name, Namespace: p.Namespace, UID: p.UID, ResourceVersion: p.ResourceVersion}
	if auditPart(p) == "" {
		return &corev1.Pod{ObjectMeta: meta}, nil
	}
	meta.Labels = p.Labels
	meta.DeletionTimestamp = p.DeletionTimestamp
	meta.DeletionGracePeriodSeconds = p.DeletionGracePeriodSeconds
	statuses := make([]corev1.ContainerStatus, len(p.Status.ContainerStatuses))
	for i := range p.Status.ContainerStatuses {
		c := p.Status.ContainerStatuses[i].DeepCopy()
		if c.State.Terminated != nil {
			c.State.Terminated.Message = ""
		}
		if c.State.Waiting != nil {
			c.State.Waiting.Message = ""
		}
		if c.LastTerminationState.Terminated != nil {
			c.LastTerminationState.Terminated.Message = ""
		}
		if c.LastTerminationState.Waiting != nil {
			c.LastTerminationState.Waiting.Message = ""
		}
		statuses[i] = *c
	}
	return &corev1.Pod{ObjectMeta: meta, Status: corev1.PodStatus{
		Conditions: append([]corev1.PodCondition(nil), p.Status.Conditions...), ContainerStatuses: statuses}}, nil
}

// Run watches until ctx ends.
func (w *AuditGaps) Run(ctx context.Context) {
	var mu sync.Mutex
	var changes []podChange
	wake := make(chan struct{}, 1)
	push := func(o any, deleted bool) {
		if d, ok := o.(cache.DeletedFinalStateUnknown); ok {
			o = d.Obj
		}
		p, ok := o.(*corev1.Pod)
		if !ok {
			return
		}
		mu.Lock()
		changes = append(changes, podChange{p, deleted})
		mu.Unlock()
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	take := func() []podChange {
		mu.Lock()
		defer mu.Unlock()
		c := changes
		changes = nil
		return c
	}
	factory := informers.NewSharedInformerFactoryWithOptions(w.Kube, 0, informers.WithNamespace(w.Namespace), informers.WithTransform(trimPod))
	reg, err := factory.Core().V1().Pods().Informer().AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(o any) { push(o, false) },
		UpdateFunc: func(_, o any) { push(o, false) },
		DeleteFunc: func(o any) { push(o, true) },
	})
	if err != nil {
		slog.Error("audit gaps: pods are not watched", "err", err)
		return
	}
	factory.Start(ctx.Done())
	if !cache.WaitForCacheSync(ctx.Done(), reg.HasSynced) {
		return
	}
	w.observe(take()) // the first list is one look: who is ready is known only with all of them
	t := time.NewTicker(gapTick)
	defer t.Stop()
	for {
		w.flush(ctx)
		w.send(ctx)
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-t.C:
		}
		for _, c := range take() {
			w.observe([]podChange{c})
		}
	}
}

// AuditGap is one time with possibly missing records, as the Audit page shows it.
type AuditGap struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Part   string    `json:"part"`
	Reason string    `json:"reason"`
}

// auditGapsSQL reads the gaps that overlap [from, to), newest first. A record delivered twice counts once.
const auditGapsSQL = `SELECT parseDateTime64BestEffortOrZero(any(LogAttributes['ambit.gap.from'])) AS gap_from, max(Timestamp) AS gap_to,
       any(LogAttributes['ambit.gap.part']), any(LogAttributes['ambit.gap.reason'])
FROM otel_logs
WHERE LogAttributes['ambit.kind'] = '` + AuditGapKind + `' AND Timestamp >= {from:DateTime64(9)}
  AND parseDateTime64BestEffortOrZero(LogAttributes['ambit.gap.from']) < {to:DateTime64(9)}
GROUP BY LogAttributes['ambit.gap.id']
ORDER BY gap_to DESC, gap_from DESC`

var auditGapsHeader = []string{"from", "to", "part", "reason"}

// Gaps lists the times in [from, to) in which records can be missing.
func (a *Audit) Gaps(ctx context.Context, from, to time.Time) ([]AuditGap, error) {
	ctx = clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"from": chTime(from), "to": chTime(to)}), clickhouse.WithSettings(guardReadSettings))
	rows, err := a.DB.QueryContext(ctx, auditGapsSQL+"\nLIMIT 1000")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditGap{}
	for rows.Next() {
		var g AuditGap
		if err := rows.Scan(&g.From, &g.To, &g.Part, &g.Reason); err != nil {
			return nil, fmt.Errorf("audit gap: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (a *Audit) gaps(w http.ResponseWriter, r *http.Request, _ Session) {
	from, to, err := period(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	list, err := a.Gaps(r.Context(), from, to)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"gaps": list})
}
