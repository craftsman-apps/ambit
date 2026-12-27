package console

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	limitlist "github.com/craftsman-apps/ambit/internal/budget"
	"github.com/craftsman-apps/ambit/internal/identity"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// MyBudget is the answer of GET /api/me/budget: what the signed-in person may use of their Budgets, and nothing of anybody
// else. The person and the groups come from the session only.
type MyBudget struct {
	Budgets       []MyBudgetView `json:"budgets"`
	CountsMissing bool           `json:"countsMissing"` // the counter store was not read: all use is unknown
}

// MyBudgetView is one effective Budget of one of the person's groups. Enforced is false when the gateway does not take its
// limits; the reason is for admins and is not sent.
type MyBudgetView struct {
	Group    string          `json:"group"`
	Enforced bool            `json:"enforced"`
	Limits   []MyBudgetLimit `json:"limits"`
}

// MyBudgetLimit is one limit of a Budget. A person limit has Limit, Used and Percent (Used and Percent are nil when the use
// is unknown: never 0). A group limit has State only, never the group's limit, use or percent: in a small group those would
// show what another person used. State is empty when the use is unknown.
type MyBudgetLimit struct {
	Per      string    `json:"per"`               // "person" or "group"
	Window   string    `json:"window"`            // "month", "week", "day" or "minute"
	Kind     string    `json:"kind"`              // "dollars" (estimated) or "requests"
	Limit    *float64  `json:"limit,omitempty"`   // a person limit only
	Used     *float64  `json:"used,omitempty"`    // a person limit only
	Percent  *int      `json:"percent,omitempty"` // a person limit only
	State    string    `json:"state,omitempty"`   // a group limit only: "available", "almost used" or "reached"
	ResetsAt time.Time `json:"resetsAt"`
	// CountedSince: the store has counted only since then, after the window began (the store was emptied).
	CountedSince *time.Time `json:"countedSince,omitempty"`
}

func (c *Catalog) myBudget(w http.ResponseWriter, r *http.Request, s Session) {
	out := MyBudget{Budgets: []MyBudgetView{}}
	if c.Budgets != nil { // limits.enabled=false: an empty list, so the card says that no Budget applies
		var err error
		out, err = c.ownBudget(r.Context(), c.Budgets, s)
		if err != nil {
			serverErr(w, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// ownUseHistory are the facts of an address that make a window's counter not only the session person's use: an earlier
// holder, or an erased holder (also the present holder erased). A window that overlaps one of them is unknown.
type ownUseHistory struct {
	hideAll  bool
	moved    bool
	since    time.Time
	erased   []erasePeriod
	noPeriod bool
}

func (h ownUseHistory) hidden(window string, now time.Time) bool {
	if h.hideAll || h.noPeriod {
		return true
	}
	start := limitlist.WindowStart(window, now)
	if h.moved && !h.since.Before(start) {
		return true
	}
	end := windowEnd(window, start)
	for _, p := range h.erased {
		if !p.From.IsZero() && !p.From.Before(end) {
			continue // the erased holder started at or after the end of this window
		}
		if !p.To.IsZero() && p.To.Before(start) {
			continue // the erased holder ended before this window began
		}
		return true
	}
	return false
}

// erasureCacheTTL is how long the own-budget route keeps the pubkeys ConfigMap's salt and marks in memory, and
// erasureFailTTL how long it remembers a failed read. The plain kube client is limited to 5 requests a second and is
// shared with erasures and key cleanup, so the Overview must not spend a read for every open page.
const (
	erasureCacheTTL = 30 * time.Second
	erasureFailTTL  = 5 * time.Second
)

// erasureCache holds only the content of the pubkeys ConfigMap (the salt and the erased marks) or the error of a failed
// read, never a person's history or use. One call reads the ConfigMap while the others wait and then use the stored result.
type erasureCache struct {
	mu      sync.Mutex
	at      time.Time
	erased  erasures
	err     error
	fetched bool
	ok      bool
}

func (c *Catalog) cachedErasures(ctx context.Context) (erasures, error) {
	c.erasureCache.mu.Lock()
	defer c.erasureCache.mu.Unlock()
	if c.erasureCache.fetched {
		ttl := erasureFailTTL
		if c.erasureCache.ok {
			ttl = erasureCacheTTL
		}
		if time.Since(c.erasureCache.at) < ttl {
			if !c.erasureCache.ok {
				return erasures{}, c.erasureCache.err
			}
			return c.erasureCache.erased, nil
		}
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	erased, err := readErasures(readCtx, c.Erased)
	c.erasureCache.at, c.erasureCache.fetched = time.Now(), true
	if err != nil {
		c.erasureCache.ok, c.erasureCache.err, c.erasureCache.erased = false, err, erasures{}
		return erasures{}, err
	}
	c.erasureCache.ok, c.erasureCache.err, c.erasureCache.erased = true, nil, erased
	return erased, nil
}

// readOwnUseHistory reads the owner record and the erasure marks directly, also when the present holder was erased and
// holder() answers errNoPerson: the address's earlier and erased holders still share its counters. The owner record is read
// for every call; only the pubkeys ConfigMap (salt and marks) is cached, for this route.
func (c *Catalog) readOwnUseHistory(ctx context.Context, email, sessionPerson string, h *ownUseHistory) error {
	o, err := c.Keys.owner(ctx, email)
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return err
	case o.Kind != "" || o.service():
		h.hideAll = true
		return nil
	default:
		held := holderOf(o)
		h.moved, h.since = held.earlier, held.since
		if o.Released {
			h.hideAll = true
		}
		if sessionPerson != "" && held.Person != "" && sessionPerson != held.Person {
			h.hideAll = true
		}
	}
	erased, err := c.cachedErasures(ctx)
	if err != nil {
		return err
	}
	periods, marked := erased.periodsOf(email)
	if marked {
		if len(periods) == 0 {
			h.noPeriod = true
		} else {
			h.erased = periods
		}
	}
	return nil
}

// ownBudget reads the person's own counters by exact key (no scan): a person limit's key carries the session's address,
// and a group limit's key is the group's total, of which only the state is sent.
func (c *Catalog) ownBudget(ctx context.Context, b *Budgets, s Session) (MyBudget, error) {
	out := MyBudget{Budgets: []MyBudgetView{}}
	var items v1.BudgetList
	if err := b.Client.List(ctx, &items, client.InNamespace(b.Namespace)); err != nil {
		return out, err
	}
	now := b.now()
	eff := limitlist.EffectiveBudgets(items.Items)
	compiled := limitlist.Compile(eff)
	enforced := limitlist.EnforcedBudgets(eff, compiled)
	patterns := patternsOf(eff, now)
	email, ok := identity.CanonicalEmail(s.Email)
	if !ok {
		email = strings.ToLower(strings.TrimSpace(s.Email))
	}
	groups := map[string]bool{}
	for _, g := range s.Groups {
		groups[g] = true
	}
	// The history of the address (owner record and erasure marks) is read only when an enforced Budget with a person limit
	// applies to the session's groups: a group-only or not-enforced Budget needs no per-person use.
	needHistory := false
	for _, bu := range eff {
		if !enforced[bu.Name] || !groups[bu.Spec.Group] {
			continue
		}
		if slices.ContainsFunc(compiled[bu.Spec.Group], func(l limitlist.Limit) bool { return l.Scope == "user" }) {
			needHistory = true
			break
		}
	}
	// The counters are kept by address. When the address moved to another person or a holder was erased, a window in which
	// that holder used it is not this person's count. A session that names another person than the present holder gets no
	// own use.
	var history ownUseHistory
	if c.Keys != nil && needHistory {
		if err := c.readOwnUseHistory(ctx, email, s.Person, &history); err != nil {
			slog.Warn("my budget: the holder of the address is not known", "err", err)
			history.hideAll = true
		}
	}
	type readSpec struct {
		view   int
		limit  int
		key    string
		spec   limitlist.Limit
		cap    float64
		person bool
		hidden bool // unknown without reading: an ambiguous key, an earlier holder, or another person
	}
	var reads []readSpec
	for _, bu := range eff {
		if !groups[bu.Spec.Group] {
			continue
		}
		v := MyBudgetView{Group: bu.Spec.Group, Enforced: enforced[bu.Name], Limits: []MyBudgetLimit{}}
		budgetIndex := len(out.Budgets)
		for _, l := range compiled[bu.Spec.Group] {
			cap, err := strconv.ParseFloat(l.Cap, 64)
			if err != nil || cap <= 0 {
				continue
			}
			start := limitlist.WindowStart(l.Window, now)
			row := MyBudgetLimit{Per: "group", Window: l.Window, Kind: l.What, ResetsAt: windowEnd(l.Window, start)}
			if l.Scope == "user" {
				row.Per = "person"
				row.Limit = &cap
			}
			p := readSpec{view: budgetIndex, limit: len(v.Limits), spec: l, cap: cap, person: l.Scope == "user", hidden: !enforced[bu.Name]}
			if l.Scope == "group" {
				p.key = l.Key(budgetDomain, bu.Spec.Group, "", now)
				p.hidden = p.hidden || !keyIsMine(patterns, p.key, bu.Spec.Group, l, "")
			} else {
				p.key = l.Key(budgetDomain, bu.Spec.Group, email, now)
				p.hidden = p.hidden || !keyIsMine(patterns, p.key, bu.Spec.Group, l, email) || history.hidden(l.Window, now)
			}
			v.Limits = append(v.Limits, row)
			reads = append(reads, p)
		}
		out.Budgets = append(out.Budgets, v)
	}
	var keys []string
	seen := map[string]bool{}
	for _, p := range reads {
		if p.hidden || seen[p.key] {
			continue
		}
		seen[p.key] = true
		keys = append(keys, p.key)
	}
	if len(keys) > 0 {
		keys = append(keys, countersSinceKey) // the store was emptied: from when does it count?
	}
	values, err := b.readExact(ctx, keys)
	if err != nil {
		slog.Warn("my budget: counts not read", "err", err)
		out.CountsMissing = true
		values = nil
	}
	for _, p := range reads {
		if p.hidden || values == nil {
			continue
		}
		n := int64(0)
		if raw, found := values[p.key]; found {
			n, err = strconv.ParseInt(raw, 10, 64)
			if err != nil {
				continue // unreadable: unknown, never 0
			}
		}
		limit := &out.Budgets[p.view].Limits[p.limit]
		used := float64(n)
		if p.spec.What == limitlist.Dollars {
			used /= float64(p.spec.UnitsPerDollar)
		}
		percent := int(math.Floor(used/p.cap*100 + 1e-9))
		if p.person {
			limit.Used, limit.Percent = &used, &percent
			continue
		}
		switch {
		case percent >= 100:
			limit.State = "reached"
		case percent >= 80:
			limit.State = "almost used"
		default:
			limit.State = "available"
		}
	}
	var countedSince time.Time
	if values != nil {
		if raw, ok := values[countersSinceKey]; ok {
			if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
				countedSince = time.Unix(n, 0).UTC()
			}
		}
	}
	// Month, week, day, minute; dollars before requests; the group's limit before the person's (the order they came in).
	for i := range out.Budgets {
		for j := range out.Budgets[i].Limits {
			l := &out.Budgets[i].Limits[j]
			if out.Budgets[i].Enforced && !countedSince.IsZero() && countedSince.After(limitlist.WindowStart(l.Window, now)) {
				l.CountedSince = &countedSince
			}
		}
		slices.SortStableFunc(out.Budgets[i].Limits, func(a, b MyBudgetLimit) int {
			return cmp.Or(slices.Index(windows, a.Window)-slices.Index(windows, b.Window), strings.Compare(a.Kind, b.Kind))
		})
	}
	return out, nil
}

// readExact gets the values of exact keys on one connection with one MGET per batch. It never scans the store.
func (b *Budgets) readExact(ctx context.Context, keys []string) (counters, error) {
	if len(keys) == 0 {
		return counters{}, nil
	}
	conn, err := b.Valkey.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	out := counters{}
	for batch := range slices.Chunk(keys, 500) {
		v, err := conn.send(append([]string{"MGET"}, batch...)...)
		if err != nil {
			return nil, err
		}
		values, ok := v.([]any)
		if !ok || len(values) != len(batch) {
			return nil, errors.New("valkey: unexpected MGET reply")
		}
		for i, n := range values {
			if n != nil {
				out[batch[i]] = fmt.Sprint(n)
			}
		}
	}
	return out, nil
}
