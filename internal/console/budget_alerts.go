package console

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/budget"
	"github.com/craftsman-apps/ambit/internal/console/notify"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var (
	mBudgetUsedRatio = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "ambit_budget_used_ratio",
		Help: "Use of a Budget group limit in its day, week or month window: the counter divided by the compiled limit number. Above 1 the gateway refuses new requests.",
	}, []string{"budget", "limit"})
	mBudgetStoreWriteOK = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "ambit_budget_store_write_ok",
		Help: "1 when the last append-file write and rewrite of the budget counter store succeeded, 0 when one failed; no value when persistence is off or unknown.",
	}, []string{})
	mBudgetStorePingOK = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "ambit_budget_store_ping_ok",
		Help: "1 when the budget counter store answered PING with PONG within 3 seconds, 0 when PING failed, timed out or answered with an error (for example a full disk or a file that is still loading).",
	}, []string{})
)

// BudgetAlerts watches the group limits of the Budgets of the day, week and month windows and sends one notification
// when a threshold of alertAtPercent is passed (80 and 100 without it): budget_warning below 100 and budget_reached
// at 100. It reads the counters in one MGET on one connection, with INFO persistence for the store write metric.
// What was sent is recorded in Budget.status.alerts before the message is queued, so a restart and two consoles do not
// send it again. Person limits and per-minute limits are not watched.
type BudgetAlerts struct {
	Client    client.Client
	Namespace string
	Valkey    Valkey
	Notify    *notify.Notifier // nil: notifications are off; no entry is written and no message is sent
	Now       func() time.Time

	listOutage      bool
	storeOutage     bool
	infoOutage      bool
	pingNotAllowed  bool
	alertsNotStored bool
	badTimes        map[string]bool
}

// Run looks once at start and then once a minute until ctx ends.
func (a *BudgetAlerts) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		_ = a.Look(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// watchedLimit is a group limit of the day, week or month window with the key of its current window.
type watchedLimit struct {
	budget      *v1.Budget
	limit       budget.Limit
	key         string
	windowStart time.Time
	windowEnd   time.Time
}

type budgetAlertPlan struct {
	budget  *v1.Budget
	watched []watchedLimit
	adds    []v1.BudgetAlert
	msgs    []notify.BudgetEvent
}

// Look makes one pass: list the Budgets, read the counters of the effective group limits, write the entries of the
// thresholds that passed and then send one message for each limit whose threshold passed.
func (a *BudgetAlerts) Look(ctx context.Context) error {
	now := time.Now().UTC()
	if a.Now != nil {
		now = a.Now().UTC()
	}
	var list v1.BudgetList
	if err := a.Client.List(ctx, &list, client.InNamespace(a.Namespace)); err != nil {
		if !a.listOutage {
			a.listOutage = true
			slog.Warn("budget alerts: cannot read budgets", "err", err)
		}
		return err
	}
	a.listOutage = false
	a.warnBadAlertDates(list.Items)

	watched := a.watchedLimits(list.Items, now)
	keys := make([]string, len(watched))
	for i, w := range watched {
		keys[i] = w.key
	}
	counters, persistence, ping, err := a.Valkey.mgetPersistence(ctx, keys)
	a.publishStorePing(ping)
	if err != nil {
		// A reply error from MGET still asked INFO persistence: publish what INFO said before reporting the outage.
		a.publishStoreWrite(persistence)
		if !a.storeOutage {
			a.storeOutage = true
			slog.Warn("budget alerts: the counter store is not reachable", "err", err)
		}
		mBudgetUsedRatio.Reset()
		return nil
	}
	a.storeOutage = false
	a.publishStoreWrite(persistence)

	mBudgetUsedRatio.Reset()
	for i, w := range watched {
		mBudgetUsedRatio.WithLabelValues(w.budget.Name, w.limit.Label()).Set(usedRatio(counters[i], w.limit.Number))
	}
	if len(watched) == 0 {
		return nil
	}

	// One plan for each Budget: all passed thresholds (with an enabled event) are written in one status patch; only
	// after the patch succeeds are the messages (one for each limit, for the highest passed threshold) queued.
	var plans []*budgetAlertPlan
	byBudget := map[string]*budgetAlertPlan{}
	for i, w := range watched {
		p := byBudget[w.budget.Name]
		if p == nil {
			p = &budgetAlertPlan{budget: w.budget}
			byBudget[w.budget.Name] = p
			plans = append(plans, p)
		}
		p.watched = append(p.watched, w)

		passed := passedThresholds(w.budget.Spec, w.limit.Number, counters[i])
		if len(passed) == 0 {
			continue
		}
		// An entry counts only for the same limit, window, threshold and cap: a changed limit sends again, and a lost
		// counter does not, because the entry stays in the status for the whole window.
		have := map[int32]bool{}
		for _, e := range w.budget.Status.Alerts {
			if alertEntryMatches(e, w) {
				have[e.Percent] = true
			}
		}
		stamp := now.UTC().Truncate(time.Second).Format(time.RFC3339)
		highest := int32(0)
		for _, pct := range passed {
			if have[pct] || !a.Notify.Sends(eventFor(pct)) {
				continue
			}
			if pct > highest {
				highest = pct
			}
			p.adds = append(p.adds, v1.BudgetAlert{Group: w.budget.Spec.Group, Limit: w.limit.Label(),
				WindowStart: w.windowStart.UTC().Format(time.RFC3339), Percent: pct, Cap: w.limit.Cap, Time: stamp})
		}
		if highest > 0 {
			p.msgs = append(p.msgs, notify.BudgetEvent{Event: eventFor(highest), Budget: w.budget.Name, Limit: w.limit.Label(),
				Window: w.limit.Window, What: w.limit.What, Percent: int(highest), Ends: w.windowEnd})
		}
	}

	for _, p := range plans {
		if len(p.adds) == 0 {
			continue
		}
		alerts := cleanupAlerts(p.budget.Status.Alerts, p.watched)
		alerts = append(alerts, p.adds...)
		stored, err := a.writeAlerts(ctx, p.budget, alerts)
		if err != nil {
			if !apierrors.IsConflict(err) {
				slog.Warn("budget alerts: cannot write the alerts of a Budget", "budget", p.budget.Name, "err", err)
			}
			continue // a conflict sends nothing; the next look reads the status again
		}
		if !alertsKept(stored.Status.Alerts, p.adds) {
			if !a.alertsNotStored {
				a.alertsNotStored = true
				slog.Warn("budget alerts: the Budget status did not keep the alerts; is ambit-crds upgraded?", "budget", p.budget.Name)
			}
			continue
		}
		a.alertsNotStored = false
		for _, m := range p.msgs {
			a.Notify.Budget(m)
		}
	}
	return nil
}

// alertPercents returns the thresholds of a Budget, sorted and without repeats: 80 and 100 when none are set.
func alertPercents(spec v1.BudgetSpec) []int32 {
	if len(spec.AlertAtPercent) == 0 {
		return []int32{80, 100}
	}
	seen := map[int32]bool{}
	out := make([]int32, 0, len(spec.AlertAtPercent))
	for _, p := range spec.AlertAtPercent {
		if p >= 1 && p <= 100 && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// thresholdPassed is the refusal's own test: the counter is above percent of the compiled number. At 100 percent it
// is counter > number, the point at which the gateway refuses the next request. A daily request limit is compiled as
// the Budget's number minus one.
func thresholdPassed(counter int64, number uint32, percent int32) bool {
	if counter <= 0 || percent <= 0 {
		return false
	}
	return counter > int64(number)*int64(percent)/100
}

// usedRatio is the counter divided by the compiled limit number. A daily request limit of 1 is compiled as 0:
// there the ratio is 0 at counter 0 and above 1 (counter + 1) once the counter is above 0, so AmbitBudgetReached
// (above 1) fires when the gateway refuses the next request.
func usedRatio(counter int64, number uint32) float64 {
	if number == 0 {
		if counter <= 0 {
			return 0
		}
		return float64(counter) + 1
	}
	return float64(counter) / float64(number)
}

func passedThresholds(spec v1.BudgetSpec, number uint32, counter int64) []int32 {
	var out []int32
	for _, pct := range alertPercents(spec) {
		if thresholdPassed(counter, number, pct) {
			out = append(out, pct)
		}
	}
	return out
}

func eventFor(percent int32) notify.Event {
	if percent >= 100 {
		return notify.BudgetReached
	}
	return notify.BudgetWarning
}

// alertTimesOK reads the two dates of an entry with time.Parse. A date the console cannot read makes that entry count
// as not sent; the controller does not read these fields.
func alertTimesOK(e v1.BudgetAlert) (time.Time, bool) {
	start, err := time.Parse(time.RFC3339, e.WindowStart)
	if err != nil {
		return time.Time{}, false
	}
	if _, err := time.Parse(time.RFC3339, e.Time); err != nil {
		return time.Time{}, false
	}
	return start.UTC(), true
}

// warnBadAlertDates logs once for each entry date the console cannot read; the entry still counts as no entry.
func (a *BudgetAlerts) warnBadAlertDates(items []v1.Budget) {
	for _, b := range items {
		for i, e := range b.Status.Alerts {
			for _, f := range []struct{ name, value string }{{"windowStart", e.WindowStart}, {"time", e.Time}} {
				if _, err := time.Parse(time.RFC3339, f.value); err != nil {
					key := b.Name + "|" + strconv.Itoa(i) + "|" + f.name + "|" + f.value
					if a.badTimes == nil {
						a.badTimes = map[string]bool{}
					}
					if !a.badTimes[key] {
						a.badTimes[key] = true
						slog.Warn("budget alerts: cannot read a date in Budget status; the entry counts as not sent",
							"budget", b.Name, "field", f.name, "value", f.value, "err", err)
					}
				}
			}
		}
	}
}

// alertEntryMatches says whether an entry was sent for this limit of this Budget as it is now: the same group, limit,
// window, threshold and cap, with dates the console can read.
func alertEntryMatches(e v1.BudgetAlert, w watchedLimit) bool {
	start, ok := alertTimesOK(e)
	return ok && e.Group == w.budget.Spec.Group && e.Limit == w.limit.Label() &&
		start.Equal(w.windowStart) && e.Cap == w.limit.Cap
}

// cleanupAlerts keeps the entries that still belong to this Budget's current group limits and windows: entries of an
// old window, of another cap or of another group are removed at the next write.
func cleanupAlerts(alerts []v1.BudgetAlert, watched []watchedLimit) []v1.BudgetAlert {
	byLabel := map[string]watchedLimit{}
	for _, w := range watched {
		byLabel[w.limit.Label()] = w
	}
	out := make([]v1.BudgetAlert, 0, len(alerts))
	for _, e := range alerts {
		w, ok := byLabel[e.Limit]
		if ok && alertEntryMatches(e, w) {
			out = append(out, e)
		}
	}
	return out
}

// alertsKept reports whether every entry written is in the Budget status after the patch. An older Budget CRD without
// status.alerts drops the field and answers the patch with success; no message may go out then.
func alertsKept(stored, want []v1.BudgetAlert) bool {
	for _, w := range want {
		found := false
		for _, s := range stored {
			if s.Group == w.Group && s.Limit == w.Limit && s.WindowStart == w.WindowStart && s.Time == w.Time &&
				s.Percent == w.Percent && s.Cap == w.Cap {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// writeAlerts patches status.alerts and returns the Budget from the API server's answer (not a later read: a failed
// read after a good patch would lose the message for ever while the entry is stored).
func (a *BudgetAlerts) writeAlerts(ctx context.Context, b *v1.Budget, alerts []v1.BudgetAlert) (*v1.Budget, error) {
	old := b.DeepCopy()
	cur := b.DeepCopy()
	cur.Status.Alerts = alerts
	data, err := client.MergeFromWithOptions(old, client.MergeFromWithOptimisticLock{}).Data(cur)
	if err != nil {
		return nil, err
	}
	stored := &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: b.Name, Namespace: b.Namespace}}
	if err := a.Client.Status().Patch(ctx, stored, client.RawPatch(types.MergePatchType, data)); err != nil {
		return nil, err
	}
	return stored, nil
}

// watchedLimits lists the group limits of the day, week and month windows of the Budgets the gateway enforces, in a
// stable order, with their keys for the current window. A Budget that does not fit the gateway's 16 limits is not
// enforced and is not watched; the enforced limits never exceed 16 in all.
func (a *BudgetAlerts) watchedLimits(items []v1.Budget, now time.Time) []watchedLimit {
	if len(items) == 0 {
		return nil
	}
	eff := budget.EffectiveBudgets(items)
	limits := budget.Compile(eff)
	enforced := budget.EnforcedBudgets(eff, limits)
	sort.SliceStable(eff, func(i, j int) bool { return eff[i].Name < eff[j].Name })
	var out []watchedLimit
	for i := range eff {
		b := &eff[i]
		if !enforced[b.Name] {
			continue
		}
		for _, l := range limits[b.Spec.Group] {
			if l.Scope != "group" || (l.Window != budget.Day && l.Window != budget.Week && l.Window != budget.Month) {
				continue
			}
			start := budget.WindowStart(l.Window, now)
			out = append(out, watchedLimit{budget: b, limit: l, key: l.Key(budgetDomain, b.Spec.Group, "", now),
				windowStart: start, windowEnd: windowEnd(l.Window, start)})
		}
	}
	return out
}

// persistence is what INFO persistence says about the append file: On is aof_enabled, OK is true only when the last
// append write and the last rewrite both succeeded. Err is set when INFO itself failed (some external stores refuse it).
type persistence struct {
	On  bool
	OK  bool
	Err error
}

// storePing is what PING said: PONG, a failed or timed-out PING, or NOPERM (the store's ACL does not allow PING,
// which is unknown, not a failure: counting still works).
type storePing int

const (
	pingFailed storePing = iota
	pingSucceeded
	pingNotAllowed
)

func (a *BudgetAlerts) publishStorePing(p storePing) {
	if p == pingNotAllowed {
		if !a.pingNotAllowed {
			a.pingNotAllowed = true
			slog.Warn("budget alerts: the counter store refused PING; no ping status metric; grant PING in its ACL", "err", "NOPERM")
		}
		mBudgetStorePingOK.Reset()
		return
	}
	a.pingNotAllowed = false
	mBudgetStorePingOK.Reset()
	v := 0.0
	if p == pingSucceeded {
		v = 1
	}
	mBudgetStorePingOK.WithLabelValues().Set(v)
}

func (a *BudgetAlerts) publishStoreWrite(p persistence) {
	if p.Err != nil {
		if !a.infoOutage {
			a.infoOutage = true
			slog.Warn("budget alerts: the counter store did not answer INFO persistence; no write status metric", "err", p.Err)
		}
		mBudgetStoreWriteOK.Reset()
		return
	}
	a.infoOutage = false
	mBudgetStoreWriteOK.Reset()
	if p.On {
		v := 0.0
		if p.OK {
			v = 1
		}
		mBudgetStoreWriteOK.WithLabelValues().Set(v)
	}
}

// mgetPersistence sends PING, reads the counters with one MGET and asks INFO persistence, on one connection. PING
// catches a store that looks Ready but cannot serve (a full disk, a file that is still loading, a hanging volume);
// NOPERM for PING is unknown (no value), not a failure. A reply error from MGET keeps the connection usable, so INFO
// persistence is still asked and its answer published. When keys is empty no MGET is sent.
func (v Valkey) mgetPersistence(ctx context.Context, keys []string) ([]int64, persistence, storePing, error) {
	if len(keys) > budget.GatewayLimits {
		return nil, persistence{}, pingFailed, fmt.Errorf("valkey: %d keys, at most %d", len(keys), budget.GatewayLimits)
	}
	conn, err := v.dial(ctx)
	if err != nil {
		return nil, persistence{}, pingFailed, err
	}
	defer conn.Close()
	ping := pingFailed
	raw, perr := conn.send("PING")
	switch {
	case perr == nil:
		if s, ok := raw.(string); ok && s == "PONG" {
			ping = pingSucceeded
		}
	case strings.HasPrefix(perr.Error(), "valkey: NOPERM"):
		ping = pingNotAllowed
	case !strings.HasPrefix(perr.Error(), "valkey: "):
		// A network error or the 3 second deadline: the store did not answer PING; do not wait again for MGET.
		return nil, persistence{}, pingFailed, perr
	}
	// A RESP error from PING (for example MISCONF on a full disk or LOADING) leaves the connection usable: read the
	// counters and INFO persistence too, and publish ping_ok = 0.
	counters := make([]int64, len(keys))
	var mgetErr error
	if len(keys) > 0 {
		raw, err := conn.send(append([]string{"MGET"}, keys...)...)
		if err != nil {
			if !strings.HasPrefix(err.Error(), "valkey: ") {
				return nil, persistence{}, ping, err
			}
			mgetErr = err // a reply error: ask INFO persistence below
		} else if arr, ok := raw.([]any); !ok || len(arr) != len(keys) {
			mgetErr = errors.New("valkey: unexpected MGET reply")
		} else {
			for i, x := range arr {
				if x == nil {
					continue
				}
				s, ok := x.(string)
				if !ok {
					mgetErr = fmt.Errorf("valkey: unexpected MGET value %T", x)
					break
				}
				n, err := strconv.ParseInt(s, 10, 64)
				if err != nil {
					mgetErr = fmt.Errorf("valkey: counter is not a number: %w", err)
					break
				}
				counters[i] = n
			}
		}
	}
	p := persistence{}
	raw, err = conn.send("INFO", "persistence")
	if err != nil {
		p.Err = err
		return counters, p, ping, mgetErr
	}
	text, ok := raw.(string)
	if !ok {
		p.Err = errors.New("valkey: unexpected INFO reply")
		return counters, p, ping, mgetErr
	}
	vals := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if k, v, ok := strings.Cut(line, ":"); ok {
			vals[k] = v
		}
	}
	if vals["aof_enabled"] == "1" {
		p.On = true
		p.OK = vals["aof_last_write_status"] == "ok" && vals["aof_last_bgrewrite_status"] == "ok"
	}
	if mgetErr != nil {
		return nil, p, ping, mgetErr
	}
	return counters, p, ping, nil
}
