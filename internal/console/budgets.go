package console

import (
	"bufio"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	limitlist "github.com/craftsman-apps/ambit/internal/budget"
	"github.com/craftsman-apps/ambit/internal/pricing"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Budgets shows each Budget's limits and how much of them is used, read from the counters envoy's ratelimit service keeps
// in Valkey. The keys are those of internal/budget (Limit.Key).
type Budgets struct {
	Client    client.Client
	Namespace string
	Valkey    Valkey
	Bundled   bool // the store is the chart's own
	Now       func() time.Time
}

const budgetDomain = "ambit-llm" // matches controller.RateLimitDomain

const (
	countersSinceKey = "ambit:counters-since" // unix time; without a lifetime, so it is missing only after the store was emptied
	rewriteKey       = "ambit:aof-rewrite"    // lives one day: one console sends the rewrite
)

type UserUse struct {
	Email string  `json:"email"`
	Used  int64   `json:"used"`
	Spent float64 `json:"spent"` // estimated dollars today
}

// LimitUse is what one person used of a person limit.
type LimitUse struct {
	Email   string  `json:"email"`
	Used    float64 `json:"used"`
	Percent int     `json:"percent"`
}

// BudgetLimit is one limit of a Budget with what is used of it in the current window.
type BudgetLimit struct {
	Window  string   `json:"window"` // "month", "week", "day" or "minute"
	Kind    string   `json:"kind"`   // "dollars" (estimated) or "requests"
	Per     string   `json:"per"`    // "group" or "person"
	Limit   float64  `json:"limit"`
	Used    *float64 `json:"used"` // of the whole group; null for a person limit and when the count is unavailable
	Percent *int     `json:"percent"`
	// Users (a person limit): who used some of it in this window, the most first.
	Users        []LimitUse `json:"users,omitempty"`
	ResetsAt     time.Time  `json:"resetsAt"`
	CountedSince *time.Time `json:"countedSince,omitempty"` // the store has counted only since then, after the window began
	// Unknown: two enforced limits can write the same counter key, so the use of this limit is not known (never 0).
	Unknown bool `json:"unknown,omitempty"`
}

type BudgetView struct {
	Name       string `json:"name"`
	Group      string `json:"group"`
	GroupLimit *int64 `json:"groupLimit"`
	UserLimit  *int64 `json:"userLimit"`
	GroupUsed  int64  `json:"groupUsed"`
	// Dollar limits (decimal strings, empty when not set) and today's estimated spend in dollars.
	GroupDollarLimit      string  `json:"groupDollarLimit"`
	UserDollarLimit       string  `json:"userDollarLimit"`
	GroupSpent            float64 `json:"groupSpent"`
	GroupWeekDollarLimit  string  `json:"groupWeekDollarLimit"`
	UserWeekDollarLimit   string  `json:"userWeekDollarLimit"`
	GroupMonthDollarLimit string  `json:"groupMonthDollarLimit"`
	UserMonthDollarLimit  string  `json:"userMonthDollarLimit"`
	// Per-minute limits (issue #85).
	GroupMinuteLimit *int64        `json:"groupMinuteLimit"`
	UserMinuteLimit  *int64        `json:"userMinuteLimit"`
	Limits           []BudgetLimit `json:"limits"`
	Places           int           `json:"places"` // of the gateway's limits that this Budget takes; 0 when another Budget covers its group
	Users            []UserUse     `json:"users"`  // today's users, most used first
	Ready            string        `json:"ready"`
	Reason           string        `json:"reason,omitempty"` // of the Ready condition: "TooManyLimits" when the gateway does not take this Budget's limits
	Message          string        `json:"message"`
	ResetsAt         time.Time     `json:"resetsAt"`                // of the daily limits
	CountsMissing    bool          `json:"countsMissing,omitempty"` // Valkey unreachable
	GitManaged       bool          `json:"gitManaged"`
	Version          string        `json:"version"` // the edit form sends it back (BudgetInput.Version)
	AlertAtPercent   []int32       `json:"alertAtPercent,omitempty"`
}

func (b *Budgets) register(mux *http.ServeMux, admin func(func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc) {
	mux.HandleFunc("GET /api/budgets", admin(func(w http.ResponseWriter, r *http.Request, _ Session) {
		out, err := b.views(r.Context())
		if err != nil {
			serverErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}))
}

func (b *Budgets) now() time.Time {
	if b.Now != nil {
		return b.Now().UTC()
	}
	return time.Now().UTC()
}

var windows = []string{limitlist.Month, limitlist.Week, limitlist.Day, limitlist.Minute} // the order of the page

func windowEnd(window string, start time.Time) time.Time {
	switch window {
	case limitlist.Minute:
		return start.Add(time.Minute)
	case limitlist.Week:
		return start.AddDate(0, 0, 7)
	case limitlist.Month:
		return start.AddDate(0, 1, 0)
	}
	return start.AddDate(0, 0, 1)
}

func suffixOf(window string, now time.Time) string {
	return "_" + strconv.FormatInt(limitlist.WindowStart(window, now).Unix(), 10)
}

// counters are the values of the current windows' counters, by key.
type counters map[string]string

// read gets, on one connection and with one scan for all Budgets, the counters of the current windows and the time since
// which the store counts (zero when unknown).
func (b *Budgets) read(ctx context.Context, now time.Time) (counters, time.Time, error) {
	var since time.Time
	conn, err := b.Valkey.dial(ctx)
	if err != nil {
		return nil, since, err
	}
	defer conn.Close()
	// A store that refuses this write only leaves "counted since" out; a broken connection fails the next command.
	_, _ = conn.send("SET", countersSinceKey, strconv.FormatInt(now.Unix(), 10), "NX")
	keys, cursor := []string{countersSinceKey}, "0"
	for {
		v, err := conn.send("SCAN", cursor, "MATCH", budgetDomain+"_*", "COUNT", "500")
		if err != nil {
			return nil, since, err
		}
		arr, ok := v.([]any)
		if !ok || len(arr) != 2 {
			return nil, since, errors.New("valkey: unexpected SCAN reply")
		}
		found, _ := arr[1].([]any)
		for _, k := range found {
			key := fmt.Sprint(k)
			if slices.ContainsFunc(windows, func(w string) bool { return strings.HasSuffix(key, suffixOf(w, now)) }) {
				keys = append(keys, key)
			}
		}
		if cursor = fmt.Sprint(arr[0]); cursor == "0" {
			break
		}
	}
	out := counters{}
	for batch := range slices.Chunk(keys, 500) {
		v, err := conn.send(append([]string{"MGET"}, batch...)...)
		if err != nil {
			return nil, since, err
		}
		values, ok := v.([]any)
		if !ok || len(values) != len(batch) {
			return nil, since, errors.New("valkey: unexpected MGET reply")
		}
		for i, n := range values {
			if n != nil {
				out[batch[i]] = fmt.Sprint(n)
			}
		}
	}
	if n, err := strconv.ParseInt(out[countersSinceKey], 10, 64); err == nil {
		since = time.Unix(n, 0).UTC()
	}
	return out, since, nil
}

// of returns what the counters of l hold in the window of now: the group's count, or each person's. ok is false when one
// of them cannot be read, so that it is never shown as 0.
func (c counters) of(l limitlist.Limit, group string, now time.Time) (total int64, users map[string]int64, ok bool) {
	if l.Scope == "group" {
		v, found := c[l.Key(budgetDomain, group, "", now)]
		if !found {
			return 0, nil, true
		}
		n, err := strconv.ParseInt(v, 10, 64)
		return n, nil, err == nil
	}
	suffix := suffixOf(l.Window, now)
	prefix := strings.TrimSuffix(l.Key(budgetDomain, group, "", now), suffix)
	users = map[string]int64{}
	for k, v := range c {
		rest, found := strings.CutPrefix(k, prefix)
		if !found {
			continue
		}
		email, found := strings.CutSuffix(rest, suffix)
		if !found {
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return 0, nil, false
		}
		users[email] = n
	}
	return 0, users, true
}

// today fills the fields of the view that show today's use.
func (c counters) today(v *BudgetView, now time.Time) bool {
	day := func(scope, groupKey, userKey string) (int64, map[string]int64, bool) {
		return c.of(limitlist.Limit{Scope: scope, Window: limitlist.Day, GroupKey: groupKey, UserKey: userKey}, v.Group, now)
	}
	used, _, ok1 := day("group", "group", "")
	_, users, ok2 := day("user", "group", "user")
	spent, _, ok3 := day("group", "spend_group", "")
	_, spends, ok4 := day("user", "spend_group", "spend_user")
	v.GroupUsed, v.GroupSpent = used, float64(spent)/pricing.UnitsPerDollar
	byEmail := map[string]UserUse{}
	for email, n := range users {
		byEmail[email] = UserUse{Email: email, Used: n}
	}
	for email, n := range spends {
		u := byEmail[email]
		u.Email, u.Spent = email, float64(n)/pricing.UnitsPerDollar
		byEmail[email] = u
	}
	v.Users = slices.AppendSeq(v.Users, maps.Values(byEmail))
	sort.Slice(v.Users, func(i, j int) bool {
		if v.Users[i].Spent != v.Users[j].Spent {
			return v.Users[i].Spent > v.Users[j].Spent
		}
		if v.Users[i].Used != v.Users[j].Used {
			return v.Users[i].Used > v.Users[j].Used
		}
		return v.Users[i].Email < v.Users[j].Email
	})
	return ok1 && ok2 && ok3 && ok4
}

// placesOf is how many of the gateway's limits a Budget with this spec takes.
func placesOf(s v1.BudgetSpec) int {
	return len(limitlist.Compile([]v1.Budget{{Spec: s}})[s.Group])
}

// limitsOf lists the limits of a Budget for the page, with what c holds of them. c is nil when the store did not answer.
// unknown holds the limits whose counter key two enforced limits can write: their use is not known, not 0.
func limitsOf(s v1.BudgetSpec, c counters, since, now time.Time, unknown map[limitID]bool) (out []BudgetLimit, ok bool) {
	ok = true
	out = []BudgetLimit{}
	for _, l := range limitlist.Compile([]v1.Budget{{Spec: s}})[s.Group] {
		limit, err := strconv.ParseFloat(l.Cap, 64)
		if err != nil {
			continue
		}
		start := limitlist.WindowStart(l.Window, now)
		bl := BudgetLimit{Window: l.Window, Kind: l.What, Per: "group", Limit: limit, ResetsAt: windowEnd(l.Window, start),
			Unknown: unknown[limitIDOf(s.Group, l)]}
		if l.Scope == "user" {
			bl.Per = "person"
		}
		if since.After(start) {
			bl.CountedSince = &since
		}
		out = append(out, bl)
		if c == nil || (bl.Unknown && l.Scope == "group") {
			continue
		}
		total, users, read := c.of(l, s.Group, now)
		if !read {
			ok = false
			continue
		}
		use := func(n int64) (float64, int) {
			used := float64(n)
			if l.What == limitlist.Dollars {
				used /= float64(l.UnitsPerDollar)
			}
			return used, int(math.Floor(used/limit*100 + 1e-9))
		}
		last := &out[len(out)-1]
		if l.Scope == "group" {
			used, pct := use(total)
			last.Used, last.Percent = &used, &pct
			continue
		}
		for email, n := range users {
			used, pct := use(n)
			last.Users = append(last.Users, LimitUse{Email: email, Used: used, Percent: pct})
		}
		slices.SortFunc(last.Users, func(a, b LimitUse) int {
			return cmp.Or(cmp.Compare(b.Used, a.Used), strings.Compare(a.Email, b.Email))
		})
	}
	// Month, week, day, minute; dollars before requests; the group's limit before the person's (the order they came in).
	slices.SortStableFunc(out, func(a, b BudgetLimit) int {
		return cmp.Or(slices.Index(windows, a.Window)-slices.Index(windows, b.Window), strings.Compare(a.Kind, b.Kind))
	})
	return out, ok
}

func (b *Budgets) views(ctx context.Context) ([]BudgetView, error) {
	var l v1.BudgetList
	if err := b.Client.List(ctx, &l, client.InNamespace(b.Namespace)); err != nil {
		return nil, err
	}
	now := b.now()
	day := limitlist.WindowStart(limitlist.Day, now)
	out := []BudgetView{}
	if len(l.Items) == 0 {
		return out, nil
	}
	c, since, err := b.read(ctx, now)
	if err != nil {
		slog.Warn("budget counts not read", "err", err)
	}
	effectiveBudgets := limitlist.EffectiveBudgets(l.Items)
	var owned assignedCounters
	if c != nil {
		owned = assignCounters(c, effectiveBudgets, now)
	}
	effective := map[string]bool{}
	for _, bu := range effectiveBudgets {
		effective[bu.Name] = true
	}
	for _, bu := range l.Items {
		s := bu.Spec
		v := BudgetView{Name: bu.Name, Group: s.Group, GroupLimit: s.GroupRequestsPerDay, UserLimit: s.UserRequestsPerDay,
			Users: []UserUse{}, Ready: "Unknown", ResetsAt: windowEnd(limitlist.Day, day), GitManaged: gitManaged(bu.Annotations), Version: objectVersion(&bu),
			GroupDollarLimit: s.GroupDollarsPerDay, UserDollarLimit: s.UserDollarsPerDay,
			GroupWeekDollarLimit: s.GroupDollarsPerWeek, UserWeekDollarLimit: s.UserDollarsPerWeek,
			GroupMonthDollarLimit: s.GroupDollarsPerMonth, UserMonthDollarLimit: s.UserDollarsPerMonth,
			GroupMinuteLimit: s.GroupRequestsPerMinute, UserMinuteLimit: s.UserRequestsPerMinute, AlertAtPercent: s.AlertAtPercent}
		if cond := meta.FindStatusCondition(bu.Status.Conditions, "Ready"); cond != nil {
			v.Ready, v.Reason, v.Message = string(cond.Status), cond.Reason, cond.Message
		}
		if effective[bu.Name] {
			v.Places = placesOf(s)
		}
		var gc counters
		if c != nil {
			gc = owned.byGroup[s.Group]
			if gc == nil {
				gc = counters{}
			}
		}
		var ok bool
		v.Limits, ok = limitsOf(s, gc, since, now, owned.unknown)
		v.CountsMissing = !ok || c == nil || !gc.today(&v, now)
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Group < out[j].Group })
	return out, nil
}

// maintain is the console's turn on the store: it writes the time since which the store counts when that is missing, and
// once a day it has the chart's own store rewrite its file, so that an address leaves the volume after its last counter
// ended.
func (b *Budgets) maintain(ctx context.Context) error {
	conn, err := b.Valkey.dial(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	now := strconv.FormatInt(b.now().Unix(), 10)
	if _, err := conn.send("SET", countersSinceKey, now, "NX"); err != nil {
		return fmt.Errorf("write %s: %w", countersSinceKey, err)
	}
	if !b.Bundled {
		return nil
	}
	cfg, err := conn.send("CONFIG", "GET", "appendonly")
	if err != nil {
		return err
	}
	if kv, ok := cfg.([]any); !ok || len(kv) != 2 || kv[1] != "yes" {
		return nil // no file
	}
	set, err := conn.send("SET", rewriteKey, now, "NX", "EX", "86400")
	if err != nil || set == nil {
		return err // nil: sent within the last day
	}
	if _, err := conn.send("BGREWRITEAOF"); err != nil {
		_, _ = conn.send("DEL", rewriteKey) // try again at the next turn
		return fmt.Errorf("BGREWRITEAOF: %w", err)
	}
	return nil
}

// Run calls maintain every minute until ctx ends.
func (b *Budgets) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	said := ""
	for {
		msg := ""
		if err := b.maintain(ctx); err != nil && ctx.Err() == nil {
			msg = err.Error()
		}
		if msg != "" && msg != said { // once for each new problem, not once a minute
			slog.Warn("budget counter store", "err", msg)
		}
		said = msg
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// --- a minimal RESP client, for the few commands of the budget view ---

// Valkey is the ratelimit counter store: the chart's own, or an external one (e.g. ElastiCache) with
// TLS and a password.
type Valkey struct {
	Addr     string // host:port
	Username string // "default" for the chart's own Valkey; empty sends AUTH <password> (external, unchanged)
	Password string // sent with AUTH before each command; empty sends none
	TLS      *tls.Config
}

// valkeyConn is one authenticated connection; its commands are answered one after the other.
type valkeyConn struct {
	net.Conn
	r *bufio.Reader
}

func (c valkeyConn) send(args ...string) (any, error) {
	if err := c.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return nil, err
	}
	return respSend(c.Conn, c.r, args...)
}

// dial opens a connection and authenticates.
func (v Valkey) dial(ctx context.Context) (valkeyConn, error) {
	d := net.Dialer{Timeout: 2 * time.Second}
	var conn net.Conn
	var err error
	if v.TLS != nil {
		conn, err = (&tls.Dialer{NetDialer: &d, Config: v.TLS}).DialContext(ctx, "tcp", v.Addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", v.Addr)
	}
	if err != nil {
		return valkeyConn{}, err
	}
	c := valkeyConn{conn, bufio.NewReader(conn)}
	if v.Password != "" {
		auth := []string{"AUTH", v.Password}
		if v.Username != "" {
			auth = []string{"AUTH", v.Username, v.Password}
		}
		if _, err := c.send(auth...); err != nil {
			conn.Close()
			return valkeyConn{}, fmt.Errorf("valkey AUTH: %w", err)
		}
	}
	return c, nil
}

// do opens a connection, authenticates, and sends one command.
func (v Valkey) do(ctx context.Context, args ...string) (any, error) {
	c, err := v.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.send(args...)
}

func respSend(w io.Writer, r *bufio.Reader, args ...string) (any, error) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&sb, "$%d\r\n%s\r\n", len(a), a)
	}
	if _, err := io.WriteString(w, sb.String()); err != nil {
		return nil, err
	}
	return respRead(r)
}

func respRead(r *bufio.Reader) (any, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(line, "\r\n")
	if line == "" {
		return nil, errors.New("resp: empty line")
	}
	switch line[0] {
	case '+':
		return line[1:], nil
	case '-':
		return nil, errors.New("valkey: " + line[1:])
	case ':':
		return strconv.ParseInt(line[1:], 10, 64)
	case '$':
		n, err := strconv.Atoi(line[1:])
		if err != nil || n < 0 {
			return nil, err // nil bulk string: key missing
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return string(buf[:n]), nil
	case '*':
		n, err := strconv.Atoi(line[1:])
		if err != nil {
			return nil, err
		}
		arr := make([]any, 0, max(n, 0))
		for range n {
			v, err := respRead(r)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		return arr, nil
	}
	return nil, fmt.Errorf("resp: unexpected %q", line)
}

// friendlyDollarError says what is wrong with a dollar limit in the form's own words.
func friendlyDollarError(err error) string {
	switch {
	case strings.Contains(err.Error(), "largest"):
		return "a dollar limit must be at most 42949.67"
	case strings.Contains(err.Error(), "decimals"):
		return "a dollar limit has at most 5 decimals"
	}
	return "a dollar limit must be greater than 0, like 50 or 0.5"
}

// friendlyMonthError is friendlyDollarError for a month limit, which has its own step and largest value.
func friendlyMonthError(err error) string {
	switch {
	case strings.Contains(err.Error(), "largest"):
		return "a dollar limit per month must be at most 429496.72"
	case strings.Contains(err.Error(), "decimals"):
		return "a dollar limit per month has at most 4 decimals"
	}
	return friendlyDollarError(err)
}

// BudgetInput is the Budgets form. Name is ignored on update (the path names the budget).
type BudgetInput struct {
	Name                string `json:"name"`
	Group               string `json:"group"`
	GroupRequestsPerDay *int64 `json:"groupRequestsPerDay"`
	UserRequestsPerDay  *int64 `json:"userRequestsPerDay"`
	GroupDollarsPerDay  string `json:"groupDollarsPerDay"`
	UserDollarsPerDay   string `json:"userDollarsPerDay"`
	// Per week (from Monday) and calendar month. An update without a field keeps the Budget's value, so that a page loaded
	// before these fields existed removes no limit; "" removes it.
	GroupDollarsPerWeek  *string `json:"groupDollarsPerWeek,omitempty"`
	UserDollarsPerWeek   *string `json:"userDollarsPerWeek,omitempty"`
	GroupDollarsPerMonth *string `json:"groupDollarsPerMonth,omitempty"`
	UserDollarsPerMonth  *string `json:"userDollarsPerMonth,omitempty"`
	// Per clock minute (issue #85); counted when a request arrives.
	GroupRequestsPerMinute *int64 `json:"groupRequestsPerMinute"`
	UserRequestsPerMinute  *int64 `json:"userRequestsPerMinute"`
	// Version (an update only): the version of the budget that the form was opened on (BudgetView.Version). When the budget has
	// changed since, the update is refused with 409, so an out-of-date form cannot write back old limits. Required: an update without it is refused with 400.
	Version        string  `json:"version,omitempty"`
	AlertAtPercent []int32 `json:"alertAtPercent,omitempty"`
	// kept (an update only) is the Budget as it is.
	kept v1.BudgetSpec
}

func (in BudgetInput) spec() v1.BudgetSpec {
	sent := func(p *string, kept string) string {
		if p == nil {
			return kept
		}
		return *p
	}
	return v1.BudgetSpec{Group: in.Group,
		GroupRequestsPerDay: in.GroupRequestsPerDay, UserRequestsPerDay: in.UserRequestsPerDay,
		GroupDollarsPerDay: in.GroupDollarsPerDay, UserDollarsPerDay: in.UserDollarsPerDay,
		GroupDollarsPerWeek: sent(in.GroupDollarsPerWeek, in.kept.GroupDollarsPerWeek), UserDollarsPerWeek: sent(in.UserDollarsPerWeek, in.kept.UserDollarsPerWeek),
		GroupDollarsPerMonth: sent(in.GroupDollarsPerMonth, in.kept.GroupDollarsPerMonth), UserDollarsPerMonth: sent(in.UserDollarsPerMonth, in.kept.UserDollarsPerMonth),
		GroupRequestsPerMinute: in.GroupRequestsPerMinute, UserRequestsPerMinute: in.UserRequestsPerMinute,
		AlertAtPercent: in.AlertAtPercent}
}

// perMinuteOK: a per-minute limit is absent or 1 to 1,000,000 (the CRD's bounds).
func perMinuteOK(n *int64) bool { return n == nil || (*n >= 1 && *n <= 1000000) }

// checkBudget validates the form; self is the budget being edited ("" when creating). A second
// budget for the same group would be refused by the controller, so it is refused here first.
func (c *Catalog) checkBudget(r *http.Request, in BudgetInput, self string) (int, error) {
	spec := in.spec()
	hasLimit := spec.GroupRequestsPerDay != nil || spec.UserRequestsPerDay != nil ||
		spec.GroupDollarsPerDay != "" || spec.UserDollarsPerDay != "" ||
		spec.GroupDollarsPerWeek != "" || spec.UserDollarsPerWeek != "" ||
		spec.GroupDollarsPerMonth != "" || spec.UserDollarsPerMonth != "" ||
		spec.GroupRequestsPerMinute != nil || spec.UserRequestsPerMinute != nil
	switch {
	case !groupRE.MatchString(in.Group):
		return http.StatusBadRequest, fmt.Errorf("group %q may only contain letters, digits and . _ @ / -", in.Group)
	case !hasLimit:
		return http.StatusBadRequest, errors.New("set at least one limit: requests per day or per minute, or dollars per day, week or month, for the whole group or for each person")
	case (in.GroupRequestsPerDay != nil && *in.GroupRequestsPerDay < 1) || (in.UserRequestsPerDay != nil && *in.UserRequestsPerDay < 1):
		return http.StatusBadRequest, errors.New("a limit must be at least 1 request per day")
	case !perMinuteOK(in.GroupRequestsPerMinute) || !perMinuteOK(in.UserRequestsPerMinute):
		return http.StatusBadRequest, errors.New("a limit per minute must be from 1 to 1,000,000 requests")
	}
	if len(in.AlertAtPercent) > 3 {
		return http.StatusBadRequest, errors.New("alertAtPercent needs 1 to 3 different whole numbers from 1 to 100")
	}
	seenAlert := map[int32]bool{}
	for _, p := range in.AlertAtPercent {
		if p < 1 || p > 100 || seenAlert[p] {
			return http.StatusBadRequest, errors.New("alertAtPercent needs 1 to 3 different whole numbers from 1 to 100")
		}
		seenAlert[p] = true
	}
	sent := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	for _, d := range []string{in.GroupDollarsPerDay, in.UserDollarsPerDay, sent(in.GroupDollarsPerWeek), sent(in.UserDollarsPerWeek)} {
		if d == "" {
			continue
		}
		if _, err := pricing.Units(d); err != nil {
			return http.StatusBadRequest, errors.New(friendlyDollarError(err))
		}
	}
	for _, d := range []string{sent(in.GroupDollarsPerMonth), sent(in.UserDollarsPerMonth)} {
		if d == "" {
			continue
		}
		if _, err := pricing.MonthUnits(d); err != nil {
			return http.StatusBadRequest, errors.New(friendlyMonthError(err))
		}
	}
	var l v1.BudgetList
	if err := c.Client.List(r.Context(), &l, client.InNamespace(c.Namespace)); err != nil {
		return http.StatusInternalServerError, err
	}
	for _, b := range l.Items {
		if b.Spec.Group == in.Group && b.Name != self {
			return http.StatusConflict, fmt.Errorf("group %s already has a budget (%s); change that one", in.Group, b.Name)
		}
	}
	// The whole set is counted before and after: a second Budget of a group takes places only once it governs the group.
	places := func(budgets []v1.Budget) (n int) {
		for _, b := range limitlist.EffectiveBudgets(budgets) {
			n += placesOf(b.Spec)
		}
		return n
	}
	after := slices.Clone(l.Items)
	if i := slices.IndexFunc(after, func(b v1.Budget) bool { return b.Name == self }); i >= 0 {
		after[i].Spec = spec
	} else {
		after = append(after, v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: in.Name}, Spec: spec})
	}
	// Above the gateway's number, only a save that does not raise it goes through.
	if needs := places(after); needs > limitlist.GatewayLimits && needs > places(l.Items) {
		remove, word := needs-limitlist.GatewayLimits, "limits"
		if remove == 1 {
			word = "limit"
		}
		msg := fmt.Sprintf("The gateway takes %d limits in all. This change needs %d. Remove %d %s first.", limitlist.GatewayLimits, needs, remove, word)
		return http.StatusBadRequest, errors.New(msg)
	}
	return 0, nil
}

func (c *Catalog) createBudget(w http.ResponseWriter, r *http.Request, s Session) {
	var in BudgetInput
	if !decodeInto(w, r, &in) {
		return
	}
	if !nameRE.MatchString(in.Name) {
		writeErr(w, http.StatusBadRequest, "name must be lowercase letters, digits and dashes, starting and ending with a letter or digit")
		return
	}
	if code, err := c.checkBudget(r, in, ""); err != nil {
		if code == http.StatusInternalServerError {
			serverErr(w, err)
		} else {
			writeErr(w, code, err.Error())
		}
		return
	}
	b := &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: in.Name, Namespace: c.Namespace, Annotations: map[string]string{createdByKey: s.Email}},
		Spec: in.spec()}
	if c.GitOps != nil {
		// A pull request for an existing file would replace that budget, not add one.
		var existing v1.Budget
		if err := c.Client.Get(r.Context(), client.ObjectKeyFromObject(b), &existing); err == nil {
			writeErr(w, http.StatusConflict, "a budget named "+in.Name+" already exists")
			return
		}
		c.propose(w, r, s, "create", "Budget", "budgets", in.Name, b.Spec, b.Labels, b.Annotations)
		return
	}
	if err := c.Client.Create(r.Context(), b); err != nil {
		if apierrors.IsAlreadyExists(err) {
			writeErr(w, http.StatusConflict, "a budget named "+in.Name+" already exists")
			return
		}
		apiErr(w, err)
		return
	}
	slog.Info("budget created", "budget", in.Name, "group", in.Group, "by", s.Email)
	writeJSON(w, http.StatusCreated, map[string]string{"name": in.Name})
}

func (c *Catalog) editableBudget(w http.ResponseWriter, r *http.Request) (*v1.Budget, bool) {
	var b v1.Budget
	if err := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: r.PathValue("name")}, &b); err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, http.StatusNotFound, "no budget named "+r.PathValue("name"))
		} else {
			serverErr(w, err)
		}
		return nil, false
	}
	if c.GitOps == nil && gitManaged(b.Annotations) {
		writeErr(w, http.StatusConflict, "this budget is managed in Git; change it with a pull request")
		return nil, false
	}
	return &b, true
}

func (c *Catalog) updateBudget(w http.ResponseWriter, r *http.Request, s Session) {
	var in BudgetInput
	if !decodeInto(w, r, &in) {
		return
	}
	b, ok := c.editableBudget(w, r)
	if !ok {
		return
	}
	if refuseStale(w, r, s, "budget", b.Name, in.Version, objectVersion(b)) {
		return
	}
	in.kept = b.Spec
	if code, err := c.checkBudget(r, in, b.Name); err != nil {
		if code == http.StatusInternalServerError {
			serverErr(w, err)
		} else {
			writeErr(w, code, err.Error())
		}
		return
	}
	before := *b.Spec.DeepCopy()
	b.Spec = in.spec()
	if c.GitOps != nil {
		c.proposeUpdate(w, r, s, "Budget", "budgets", b.Name, before, b.Spec, b.Labels, consoleAnnotations(b.Annotations))
		return
	}
	if b.Annotations == nil {
		b.Annotations = map[string]string{}
	}
	b.Annotations[updatedByKey] = s.Email
	if err := c.Client.Update(r.Context(), b); err != nil {
		if apierrors.IsConflict(err) { // changed between the read and the write (a status update counts too): nothing was saved
			writeConflictAnswer(w, r, s, "budget", b.Name)
			return
		}
		apiErr(w, err)
		return
	}
	slog.Info("budget updated", "budget", b.Name, "group", in.Group, "by", s.Email)
	writeJSON(w, http.StatusOK, map[string]string{"name": b.Name})
}

func (c *Catalog) deleteBudget(w http.ResponseWriter, r *http.Request, s Session) {
	b, ok := c.editableBudget(w, r)
	if !ok {
		return
	}
	if c.GitOps != nil {
		c.propose(w, r, s, "delete", "Budget", "budgets", b.Name, nil, nil, nil)
		return
	}
	if err := c.Client.Delete(r.Context(), b); err != nil && !apierrors.IsNotFound(err) {
		apiErr(w, err)
		return
	}
	slog.Info("budget deleted", "budget", b.Name, "by", s.Email)
	w.WriteHeader(http.StatusNoContent)
}
