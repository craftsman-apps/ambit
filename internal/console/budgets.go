package console

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/pricing"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Budgets shows how much of each group's daily LLM budget is used (journey A3), read from the counters
// envoy's ratelimit service keeps in Valkey. Key format (ratelimit's cache_key.go):
// "<domain>_group_<group>_<dayStartUnix>" and "<domain>_group_<group>_user_<email>_<dayStartUnix>".
type Budgets struct {
	Client    client.Client
	Namespace string
	Valkey    Valkey
	Now       func() time.Time
}

const budgetDomain = "ambit-llm" // matches controller.RateLimitDomain

type UserUse struct {
	Email string  `json:"email"`
	Used  int64   `json:"used"`
	Spent float64 `json:"spent"` // estimated dollars today
}

type BudgetView struct {
	Name       string `json:"name"`
	Group      string `json:"group"`
	GroupLimit *int64 `json:"groupLimit"`
	UserLimit  *int64 `json:"userLimit"`
	GroupUsed  int64  `json:"groupUsed"`
	// Dollar limits (decimal strings, empty when not set) and today's estimated spend in dollars.
	GroupDollarLimit string  `json:"groupDollarLimit"`
	UserDollarLimit  string  `json:"userDollarLimit"`
	GroupSpent       float64 `json:"groupSpent"`
	// Per-minute limits (issue #85). Their use is not shown: a minute's count is gone in a minute.
	GroupMinuteLimit *int64    `json:"groupMinuteLimit"`
	UserMinuteLimit  *int64    `json:"userMinuteLimit"`
	Users            []UserUse `json:"users"` // today's users, most used first
	Ready            string    `json:"ready"`
	Reason           string    `json:"reason,omitempty"` // of the Ready condition: "TooManyLimits" when the gateway does not take this Budget's limits
	Message          string    `json:"message"`
	ResetsAt         time.Time `json:"resetsAt"`
	CountsMissing    bool      `json:"countsMissing,omitempty"` // Valkey unreachable
	GitManaged       bool      `json:"gitManaged"`
	Version          string    `json:"version"` // the edit form sends it back (BudgetInput.Version)
	AlertAtPercent   []int32   `json:"alertAtPercent,omitempty"`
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

func (b *Budgets) views(ctx context.Context) ([]BudgetView, error) {
	var l v1.BudgetList
	if err := b.Client.List(ctx, &l, client.InNamespace(b.Namespace)); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if b.Now != nil {
		now = b.Now().UTC()
	}
	day := now.Truncate(24 * time.Hour)
	suffix := "_" + strconv.FormatInt(day.Unix(), 10)
	out := []BudgetView{}
	for _, bu := range l.Items {
		v := BudgetView{Name: bu.Name, Group: bu.Spec.Group, GroupLimit: bu.Spec.GroupRequestsPerDay, UserLimit: bu.Spec.UserRequestsPerDay,
			Users: []UserUse{}, Ready: "Unknown", ResetsAt: day.Add(24 * time.Hour), GitManaged: gitManaged(bu.Annotations), Version: objectVersion(&bu),
			GroupDollarLimit: bu.Spec.GroupDollarsPerDay, UserDollarLimit: bu.Spec.UserDollarsPerDay,
			GroupMinuteLimit: bu.Spec.GroupRequestsPerMinute, UserMinuteLimit: bu.Spec.UserRequestsPerMinute, AlertAtPercent: bu.Spec.AlertAtPercent}
		if c := meta.FindStatusCondition(bu.Status.Conditions, "Ready"); c != nil {
			v.Ready, v.Reason, v.Message = string(c.Status), c.Reason, c.Message
		}
		groupKey := budgetDomain + "_group_" + bu.Spec.Group
		counts, err := b.Valkey.counts(ctx, groupKey+"_*"+suffix)
		if err != nil {
			v.CountsMissing = true
			out = append(out, v)
			continue
		}
		for k, n := range counts {
			if strings.HasPrefix(k, groupKey+"_user_") {
				v.Users = append(v.Users, UserUse{Email: strings.TrimSuffix(strings.TrimPrefix(k, groupKey+"_user_"), suffix), Used: n})
			}
		}
		// A read that fails shows "counts unavailable", never a misleading 0 or $0.
		n, err := b.Valkey.get(ctx, groupKey+suffix) // the group key has no "_user_" part
		v.GroupUsed, v.CountsMissing = n, err != nil
		// Dollar spend, in units of $0.00001: "<domain>_spend_group_<group>[_spend_user_<email>]_<day>".
		spendKey := budgetDomain + "_spend_group_" + bu.Spec.Group
		spend, err := b.Valkey.counts(ctx, spendKey+"_spend_user_*"+suffix)
		v.CountsMissing = v.CountsMissing || err != nil
		if err == nil {
			for k, n := range spend {
				email := strings.TrimSuffix(strings.TrimPrefix(k, spendKey+"_spend_user_"), suffix)
				i := slices.IndexFunc(v.Users, func(u UserUse) bool { return u.Email == email })
				if i < 0 {
					v.Users = append(v.Users, UserUse{Email: email})
					i = len(v.Users) - 1
				}
				v.Users[i].Spent = float64(n) / pricing.UnitsPerDollar
			}
		}
		n, err = b.Valkey.get(ctx, spendKey+suffix)
		v.GroupSpent, v.CountsMissing = float64(n)/pricing.UnitsPerDollar, v.CountsMissing || err != nil
		sort.Slice(v.Users, func(i, j int) bool {
			if v.Users[i].Spent != v.Users[j].Spent {
				return v.Users[i].Spent > v.Users[j].Spent
			}
			if v.Users[i].Used != v.Users[j].Used {
				return v.Users[i].Used > v.Users[j].Used
			}
			return v.Users[i].Email < v.Users[j].Email
		})
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Group < out[j].Group })
	return out, nil
}

// --- a minimal RESP client: AUTH, GET and SCAN only, which is all the budget view needs ---

// Valkey is the ratelimit counter store: the chart's own, or an external one (e.g. ElastiCache) with
// TLS and a password.
type Valkey struct {
	Addr     string // host:port
	Username string // "default" for the chart's own Valkey; empty sends AUTH <password> (external, unchanged)
	Password string // sent with AUTH before each command; empty sends none
	TLS      *tls.Config
}

// do opens a connection, authenticates, and sends one command.
func (v Valkey) do(ctx context.Context, args ...string) (any, error) {
	d := net.Dialer{Timeout: 2 * time.Second}
	var conn net.Conn
	var err error
	if v.TLS != nil {
		conn, err = (&tls.Dialer{NetDialer: &d, Config: v.TLS}).DialContext(ctx, "tcp", v.Addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", v.Addr)
	}
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	r := bufio.NewReader(conn)
	if v.Password != "" {
		auth := []string{"AUTH", v.Password}
		if v.Username != "" {
			auth = []string{"AUTH", v.Username, v.Password}
		}
		if _, err := respSend(conn, r, auth...); err != nil {
			return nil, fmt.Errorf("valkey AUTH: %w", err)
		}
	}
	return respSend(conn, r, args...)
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

func (vk Valkey) get(ctx context.Context, key string) (int64, error) {
	v, err := vk.do(ctx, "GET", key)
	if err != nil || v == nil {
		return 0, err
	}
	return strconv.ParseInt(fmt.Sprint(v), 10, 64)
}

// counts returns every counter matching pattern. ponytail: SCAN plus one GET per key; fine for
// hundreds of users per group, use MGET or a Lua script beyond.
func (vk Valkey) counts(ctx context.Context, pattern string) (map[string]int64, error) {
	out := map[string]int64{}
	cursor := "0"
	for {
		v, err := vk.do(ctx, "SCAN", cursor, "MATCH", pattern, "COUNT", "500")
		if err != nil {
			return nil, err
		}
		arr, ok := v.([]any)
		if !ok || len(arr) != 2 {
			return nil, errors.New("valkey: unexpected SCAN reply")
		}
		keys, _ := arr[1].([]any)
		for _, k := range keys {
			n, err := vk.get(ctx, fmt.Sprint(k))
			if err != nil {
				return nil, err
			}
			out[fmt.Sprint(k)] = n
		}
		if cursor = fmt.Sprint(arr[0]); cursor == "0" {
			return out, nil
		}
	}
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

// BudgetInput is the Budgets form. Name is ignored on update (the path names the budget).
type BudgetInput struct {
	Name                string `json:"name"`
	Group               string `json:"group"`
	GroupRequestsPerDay *int64 `json:"groupRequestsPerDay"`
	UserRequestsPerDay  *int64 `json:"userRequestsPerDay"`
	GroupDollarsPerDay  string `json:"groupDollarsPerDay"`
	UserDollarsPerDay   string `json:"userDollarsPerDay"`
	// Per clock minute (issue #85); counted when a request arrives.
	GroupRequestsPerMinute *int64 `json:"groupRequestsPerMinute"`
	UserRequestsPerMinute  *int64 `json:"userRequestsPerMinute"`
	// Version (an update only): the version of the budget that the form was opened on (BudgetView.Version). When the budget has
	// changed since, the update is refused with 409, so an out-of-date form cannot write back old limits. Required: an update without it is refused with 400.
	Version        string  `json:"version,omitempty"`
	AlertAtPercent []int32 `json:"alertAtPercent,omitempty"`
	// kept (an update only) is the Budget as it is: the form has no week or month fields, so a save keeps those.
	kept v1.BudgetSpec
}

func (in BudgetInput) spec() v1.BudgetSpec {
	return v1.BudgetSpec{Group: in.Group,
		GroupDollarsPerWeek: in.kept.GroupDollarsPerWeek, UserDollarsPerWeek: in.kept.UserDollarsPerWeek,
		GroupDollarsPerMonth: in.kept.GroupDollarsPerMonth, UserDollarsPerMonth: in.kept.UserDollarsPerMonth, GroupRequestsPerDay: in.GroupRequestsPerDay, UserRequestsPerDay: in.UserRequestsPerDay,
		GroupDollarsPerDay: in.GroupDollarsPerDay, UserDollarsPerDay: in.UserDollarsPerDay,
		GroupRequestsPerMinute: in.GroupRequestsPerMinute, UserRequestsPerMinute: in.UserRequestsPerMinute,
		AlertAtPercent: in.AlertAtPercent}
}

// perMinuteOK: a per-minute limit is absent or 1 to 1,000,000 (the CRD's bounds).
func perMinuteOK(n *int64) bool { return n == nil || (*n >= 1 && *n <= 1000000) }

// checkBudget validates the form; self is the budget being edited ("" when creating). A second
// budget for the same group would be refused by the controller, so it is refused here first.
func (c *Catalog) checkBudget(r *http.Request, in BudgetInput, self string) (int, error) {
	switch {
	case !groupRE.MatchString(in.Group):
		return http.StatusBadRequest, fmt.Errorf("group %q may only contain letters, digits and . _ @ / -", in.Group)
	case in.GroupRequestsPerDay == nil && in.UserRequestsPerDay == nil && in.GroupDollarsPerDay == "" && in.UserDollarsPerDay == "" &&
		in.GroupRequestsPerMinute == nil && in.UserRequestsPerMinute == nil &&
		in.kept.GroupDollarsPerWeek+in.kept.UserDollarsPerWeek+in.kept.GroupDollarsPerMonth+in.kept.UserDollarsPerMonth == "":
		return http.StatusBadRequest, errors.New("set at least one limit: requests per day or per minute, or dollars per day, for the whole group or for each person")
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
	for _, d := range []string{in.GroupDollarsPerDay, in.UserDollarsPerDay} {
		if d == "" {
			continue
		}
		if _, err := pricing.Units(d); err != nil {
			return http.StatusBadRequest, errors.New(friendlyDollarError(err))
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
