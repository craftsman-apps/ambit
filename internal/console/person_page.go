package console

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	limitlist "github.com/craftsman-apps/ambit/internal/budget"
	"github.com/craftsman-apps/ambit/internal/capture"
	"github.com/craftsman-apps/ambit/internal/controller"
	"github.com/craftsman-apps/ambit/internal/identity"
	"github.com/craftsman-apps/ambit/internal/otlplog"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The person page (issue 488), admins only: who a person is, what the rules let them use, and what is theirs. The page is
// addressed by the person ID, so no address is in a URL. An address can move to another person: only its present holder has
// a page.

// noSuchPerson is the one answer for a person ID or an address that Ambit does not know, an earlier holder of an address, an
// erased person and a service account.
const noSuchPerson = "Ambit has no page for this ID or address. Either it is not known, or the data of the person was erased. An erased person who is not offboarded can still use Ambit: check Settings → Offboarding."

// personViewedKind marks the record of one opening of a person page in otel_logs (LogAttributes['ambit.kind']).
const personViewedKind = "person-viewed"

// PersonRef is the answer of POST /api/people/lookup: the person ID of the address in the body.
type PersonRef struct {
	Person string `json:"person"`
}

// PersonPage is the answer of GET /api/people/{id}.
type PersonPage struct {
	Email      string     `json:"email"`
	Person     string     `json:"person"`     // for the Audit filter
	State      string     `json:"state"`      // active, held or offboarded
	Groups     []string   `json:"groups"`     // from the last console sign-in (also `ambit key create`)
	GroupsAsOf *time.Time `json:"groupsAsOf"` // its date; null: Ambit has not read them from such a sign-in
	// From the last OAuth sign-in: an agent or app that the person connected.
	OAuthGroups     []string   `json:"oauthGroups"`
	OAuthGroupsAsOf *time.Time `json:"oauthGroupsAsOf"`
	// RulesNotActive: the last rule change is not active at the gateway, so the lists below may not be what it allows.
	RulesNotActive bool               `json:"rulesNotActive"`
	Models         []PersonModel      `json:"models"`
	Servers        []PersonServerView `json:"servers"`
	Keys           []KeyView          `json:"keys"` // never the key itself or its hash
	Agents         []PersonAgent      `json:"agents"`
	Connections    []PersonConnection `json:"connections"`
	Budgets        []PersonBudget     `json:"budgets"`
	// BudgetCountsMissing: the counts were not read, so a Budget of another group that counted the person can be missing.
	BudgetCountsMissing bool                `json:"budgetCountsMissing,omitempty"`
	Offboarding         []PersonOffboarding `json:"offboarding"`
	// EarlierAgentGroups: an agent of the person can still have the groups of an earlier sign-in, for up to GrantDays (0: until
	// its grant ends), so the person may be able to use more than Models and Servers list.
	EarlierAgentGroups bool   `json:"earlierAgentGroups"`
	GrantDays          int    `json:"grantDays"`
	AccessMode         string `json:"accessMode"` // "enforce" or "audit"; "" when the published mode cannot be read
}

type PersonModel struct {
	Name        string                   `json:"name"`
	DisplayName string                   `json:"displayName"`
	Router      bool                     `json:"router"`
	Grants      []controller.PersonGrant `json:"grants"`
}

type PersonServerView struct {
	Name        string                   `json:"name"`
	DisplayName string                   `json:"displayName"`
	All         []controller.PersonGrant `json:"all"`   // the grants of every tool
	Tools       []PersonTool             `json:"tools"` // the tools that a rule names
}

type PersonTool struct {
	Name   string                   `json:"name"`
	Grants []controller.PersonGrant `json:"grants"`
}

type PersonAgent struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Mode        string `json:"mode"`
	State       string `json:"state"`
	// UseKnown is false without an audit trail that answers; LastUsed is then null too.
	UseKnown bool       `json:"useKnown"`
	LastUsed *time.Time `json:"lastUsed"` // null with UseKnown: no call in the records
}

type PersonConnection struct {
	App         string    `json:"app"`
	DisplayName string    `json:"displayName"`
	ConnectedAt time.Time `json:"connectedAt"`
	State       string    `json:"state"`
}

// PersonBudget is a Budget that counts the person, with its limits as the Budgets page has them. A limit for each person
// holds this person's own use, so that no other person is in the answer. Used is null when the count is not known.
type PersonBudget struct {
	Name          string        `json:"name"`
	Group         string        `json:"group"`
	Ready         string        `json:"ready"`
	Message       string        `json:"message"`
	CountsMissing bool          `json:"countsMissing,omitempty"` // Valkey unreachable
	Limits        []BudgetLimit `json:"limits"`
}

type PersonOffboarding struct {
	At                  time.Time     `json:"at"`
	Trigger             string        `json:"trigger"`
	KeysDeleted         int           `json:"keysDeleted"`
	SessionsEnded       int           `json:"sessionsEnded"`
	GatewayBlocked      bool          `json:"gatewayBlocked"`
	AgentsStopRequested int           `json:"agentsStopRequested"`
	Grants              []GrantResult `json:"grants"`
}

// holder is the present holder of an address.
type holder struct {
	Owner
	earlier bool      // another person held the address before
	since   time.Time // when the present holder got it, if earlier
	adopts  bool      // a thing without a person ID is theirs (legacyAllowed, as everywhere else in the console)
}

// is says whether a thing marked with a person ID is the present holder's.
func (h holder) is(person string) bool {
	return person == h.Person && person != "" || person == "" && h.adopts
}

// errNoPerson is a person or an address that has no person page.
var errNoPerson = errors.New(noSuchPerson)

// holderByID returns the present holder with the person ID; errNoPerson for every other ID.
func (c *Catalog) holderByID(ctx context.Context, id string) (holder, error) {
	if !personIDPattern.MatchString(id) {
		return holder{}, errNoPerson
	}
	owners, err := c.Keys.ownerRecords(ctx)
	if err != nil {
		return holder{}, err
	}
	i := slices.IndexFunc(owners, func(o Owner) bool { return o.Person == id })
	if i < 0 {
		return holder{}, errNoPerson
	}
	h, err := c.holder(ctx, owners[i].Email)
	if err == nil && h.Person != id { // a released or erased holder, or the address moved just now
		err = errNoPerson
	}
	return h, err
}

func (c *Catalog) holder(ctx context.Context, email string) (holder, error) {
	o, err := c.Keys.owner(ctx, email)
	switch {
	case apierrors.IsNotFound(err):
		return holder{}, errNoPerson
	case err != nil:
		return holder{}, err
	case o.Kind != "" || o.service():
		return holder{}, errNoPerson
	}
	h := holderOf(o)
	erased, err := readErasures(ctx, c.Erased)
	if err != nil {
		return holder{}, err
	}
	if erased.covers(email, h.since) {
		return holder{}, errNoPerson
	}
	h.adopts, err = c.Keys.legacyAllowed(ctx, email, h.Person)
	return h, err
}

// holderOf is the present holder that a person's owner record names, before the erasure marks and the migration state.
func holderOf(o Owner) holder {
	h := holder{Owner: o}
	if people := personsOf(o); len(people) > 1 {
		h.earlier, h.since = true, people[len(people)-1].Since
	}
	// A record that was bound to this holder before a bind cleared the groups still has the former holder's. A sign-in time has
	// whole seconds, so the bind time is cut to them.
	if h.earlier && !h.SignedIn.IsZero() && h.SignedIn.Before(h.BoundAt.Truncate(time.Second)) {
		h.Groups, h.SignedIn = nil, time.Time{}
	}
	if o.Released { // the address was provisioned again and its next person has not signed in: nothing of the record is theirs
		h.earlier, h.Person, h.Groups, h.SignedIn, h.OAuthGroups, h.OAuthSignedIn = true, "", nil, time.Time{}, nil, time.Time{}
	}
	return h
}

// erasures are the erasure marks (POST /api/capture/erase) and the salt they are keyed with; no salt: capture was never on.
type erasures struct {
	salt  []byte
	marks map[string][]erasePeriod
}

// readErasures reads the pubkeys ConfigMap once for the salt and the erased marks: the console's plain kube client is
// limited to 5 requests a second, and the admin pages and the own-budget route share it with erasures and key cleanup.
func readErasures(ctx context.Context, k *CaptureKeys) (erasures, error) {
	if k == nil {
		return erasures{}, nil
	}
	cm, err := k.Kube.CoreV1().ConfigMaps(k.Namespace).Get(ctx, capture.PubKeysConfigMap, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return erasures{}, nil
	}
	if err != nil {
		return erasures{}, err
	}
	salt := decodeSalt(cm.Data)
	if salt == nil {
		return erasures{}, nil // ErrCaptureNoSalt: nothing was ever captured
	}
	marks, err := erasedMarks(cm.Data)
	if err != nil {
		return erasures{}, err
	}
	return erasures{salt, marks}, nil
}

// covers says whether the person who holds the address since then was erased. The mark of an earlier holder's erasure ends at
// or before since.
func (e erasures) covers(email string, since time.Time) bool {
	if e.salt == nil {
		return false
	}
	periods, marked := e.marks[capture.SubjectHash(e.salt, strings.ToLower(strings.TrimSpace(email)))]
	if !marked || periods == nil {
		return marked
	}
	return slices.ContainsFunc(periods, func(p erasePeriod) bool { return p.To.IsZero() || p.To.After(since) })
}

// periodsOf returns the erasure marks of an address: marked says whether it was ever erased, and periods is nil for a mark
// without a period (the whole history is erased).
func (e erasures) periodsOf(email string) (periods []erasePeriod, marked bool) {
	if e.salt == nil {
		return nil, false
	}
	periods, marked = e.marks[capture.SubjectHash(e.salt, strings.ToLower(strings.TrimSpace(email)))]
	return periods, marked
}

func (c *Catalog) personPage(w http.ResponseWriter, r *http.Request, s Session) {
	w.Header().Set("Cache-Control", "no-store")
	h, err := c.holderByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, errNoPerson) {
		writeErr(w, http.StatusNotFound, noSuchPerson)
		return
	}
	if err != nil {
		serverErr(w, err)
		return
	}
	p, err := c.describePerson(r, h.Email, h)
	if err != nil {
		serverErr(w, err)
		return
	}
	c.recordPersonViewed(s, h.Person)
	writeJSON(w, http.StatusOK, p)
}

// personLookup finds the person ID of an address, which is in the body so that it is in no URL and in no access log.
func (c *Catalog) personLookup(w http.ResponseWriter, r *http.Request, _ Session) {
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "send the address as JSON")
		return
	}
	email, ok := identity.CanonicalEmail(in.Email)
	if !ok {
		writeErr(w, http.StatusNotFound, noSuchPerson)
		return
	}
	h, err := c.holder(r.Context(), email)
	switch {
	case errors.Is(err, errNoPerson) || err == nil && h.Person == "":
		writeErr(w, http.StatusNotFound, noSuchPerson)
	case err != nil:
		serverErr(w, err)
	default:
		writeJSON(w, http.StatusOK, PersonRef{Person: h.Person})
	}
}

// recordPersonViewed records one opening of a person page: who looked, at whom, when. It names the person by their ID, never
// by their address, so that it stays after an erasure without naming them. Like every other admin read it does not wait for
// the audit store: a record that cannot be delivered is counted (appSendFailures).
func (c *Catalog) recordPersonViewed(s Session, person string) {
	slog.Info("person page opened", "by", s.Email, "person", person)
	if c.AppAudit == nil {
		return
	}
	c.AppAudit.SendRecord(otlplog.Record(time.Now().UTC(), personViewedKind, otlplog.Str("ambit.kind", personViewedKind),
		otlplog.Str("ambit.actor", s.Email), otlplog.Str("ambit.actor.role", s.Role), otlplog.Str("ambit.viewed.person", person)))
}

func (c *Catalog) describePerson(r *http.Request, email string, h holder) (PersonPage, error) {
	ctx := r.Context()
	p := PersonPage{Email: email, Person: h.Person, State: "active", Groups: nonNil(h.Groups), OAuthGroups: nonNil(h.OAuthGroups), Models: []PersonModel{},
		Servers: []PersonServerView{}, Keys: []KeyView{}, Agents: []PersonAgent{}, Connections: []PersonConnection{},
		Budgets: []PersonBudget{}, Offboarding: []PersonOffboarding{}}
	var published corev1.ConfigMap
	switch err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: controller.AccessModeConfigMap}, &published); {
	case err == nil || apierrors.IsNotFound(err):
		p.AccessMode = cmp.Or(published.Data["mode"], c.AccessMode, "enforce")
	default:
		slog.Error("person page: the access mode is not known", "err", err)
	}
	if !h.SignedIn.IsZero() {
		p.GroupsAsOf = &h.SignedIn
	}
	if !h.OAuthSignedIn.IsZero() {
		p.OAuthGroupsAsOf = &h.OAuthSignedIn
	}
	// The gateway allows what the groups of a key or of a token allow, so the page lists what either sign-in gave.
	groups := slices.Concat(h.Groups, h.OAuthGroups)
	slices.Sort(groups)
	groups = slices.Compact(groups)
	switch {
	case h.Offboarded && !h.Released:
		p.State = "offboarded"
	case h.Held != nil:
		p.State = "held"
	}
	if p.State == "active" {
		var signIns [][]string // the groups of each sign-in that is known
		if !h.SignedIn.IsZero() {
			signIns = append(signIns, h.Groups)
		}
		if !h.OAuthSignedIn.IsZero() {
			signIns = append(signIns, h.OAuthGroups)
		}
		if err := c.personAccess(r, email, groups, signIns, &p); err != nil {
			return p, err
		}
	}
	keys, err := c.Keys.ListFor(ctx, Session{Email: email, Person: h.Person})
	if err != nil {
		return p, err
	}
	p.Keys = c.views(ctx, slices.DeleteFunc(keys, func(k Key) bool { return !h.is(k.Person) }), false, true)
	agents, err := c.Keys.agentsOwnedBy(ctx, email)
	if err != nil {
		return p, err
	}
	var refs []agentRef
	for _, a := range agents {
		if h.is(a.OwnerPerson) {
			v := c.agentView(ctx, a, Session{Email: email, Person: h.Person})
			p.Agents = append(p.Agents, PersonAgent{Name: v.Name, DisplayName: v.DisplayName, Mode: v.Mode, State: v.State})
			refs = append(refs, agentRef{a.Name, a.Created})
			// Only a connected agent has a sign-in of its own: the last one before it was made. Its groups end with its grant,
			// which is not older than the agent.
			live := c.OAuthGrantDays == 0 || c.Keys.now().Sub(a.Created) < time.Duration(c.OAuthGrantDays+1)*24*time.Hour
			if p.State == "active" && a.Mode == ModePerson && a.State == StateActive && len(a.Grants) > 0 && live &&
				(h.OAuthSignedIn.IsZero() || h.OAuthSignedIn.After(a.Created)) {
				p.EarlierAgentGroups, p.GrantDays = true, c.OAuthGrantDays
			}
		}
	}
	c.personAgentUse(ctx, refs, p.Agents)
	if err := c.personConnections(ctx, email, h, &p); err != nil {
		return p, err
	}
	if err := c.personBudgets(ctx, email, h, groups, &p); err != nil {
		return p, err
	}
	if c.SCIM != nil {
		records, err := c.SCIM.Records(ctx)
		if err != nil {
			return p, err
		}
		for _, x := range records {
			if x.Email == email && h.is(x.Person) {
				p.Offboarding = append(p.Offboarding, PersonOffboarding{At: x.At, Trigger: x.Trigger, KeysDeleted: x.KeysDeleted,
					SessionsEnded: x.SessionsEnded, GatewayBlocked: x.GatewayBlocked, AgentsStopRequested: x.AgentsStopRequested, Grants: x.Grants})
			}
		}
	}
	return p, nil
}

// personAgentUse sets the last call of each agent. A store that does not answer leaves it not known; the rest of the page stays.
func (c *Catalog) personAgentUse(ctx context.Context, refs []agentRef, agents []PersonAgent) {
	if c.Audit == nil || len(refs) == 0 {
		return
	}
	use, _, err := c.Audit.AgentUse(ctx, refs, time.Now())
	if err != nil {
		slog.Error("person page: agent use", "err", err)
		return
	}
	last := map[string]*time.Time{}
	for _, u := range use {
		last[u.Name] = u.LastUsed
	}
	for i := range agents {
		agents[i].UseKnown, agents[i].LastUsed = true, last[agents[i].Name]
	}
}

// personAccess fills Models and Servers with controller.PersonAccessOf, which reads the rules as the gateway policy does.
func (c *Catalog) personAccess(r *http.Request, email string, groups []string, signIns [][]string, p *PersonPage) error {
	models, rules, err := c.load(r)
	if err != nil {
		return err
	}
	servers, err := c.servers(r)
	if err != nil {
		return err
	}
	var routers v1.ModelRouterList
	var conns v1.ConnectionList
	if err := c.Client.List(r.Context(), &routers, client.InNamespace(c.Namespace)); err != nil {
		return err
	}
	if err := c.Client.List(r.Context(), &conns, client.InNamespace(c.Namespace)); err != nil {
		return err
	}
	p.RulesNotActive = slices.ContainsFunc(rules, func(ar v1.AccessRule) bool {
		ready := meta.FindStatusCondition(ar.Status.Conditions, "Ready")
		return ready != nil && (ready.Reason == "RulesNotActive" || ready.Reason == "ModeSwitchStalled")
	})
	names, display := []string{}, map[string]string{}
	for _, m := range routers.Items {
		names = append(names, m.Name)
	}
	for _, m := range models {
		display[m.Name] = m.Spec.DisplayName
	}
	var dollarGroups []string
	if c.Budgets != nil { // limits are on, as the controller's --ratelimit-service is
		var budgets v1.BudgetList
		if err := c.Client.List(r.Context(), &budgets, client.InNamespace(c.Namespace)); err != nil {
			return err
		}
		dollarGroups = controller.DollarGroups(budgets.Items)
	}
	// The gateway refuses a model without a price to a credential whose groups have a dollar budget. It is hidden only when the
	// groups of every known sign-in have one: the page may show a little too much, never too little.
	capped := func(set []string) bool {
		return slices.ContainsFunc(dollarGroups, func(g string) bool { return slices.Contains(set, g) })
	}
	if slices.ContainsFunc(signIns, func(set []string) bool { return !capped(set) }) {
		dollarGroups = nil
	}
	access := controller.PersonAccessOf(controller.PersonAccessInput{Models: models, Routers: routers.Items, Servers: servers,
		Conns: conns.Items, Rules: rules, OwnSecrets: c.OwnSecrets, DollarGroups: dollarGroups, Email: email, Groups: groups})
	for name, grants := range access.Models {
		p.Models = append(p.Models, PersonModel{Name: name, DisplayName: display[name], Router: slices.Contains(names, name), Grants: grants})
	}
	sort.Slice(p.Models, func(i, j int) bool { return p.Models[i].Name < p.Models[j].Name })
	for _, s := range servers {
		a, ok := access.Servers[s.Name]
		if !ok {
			continue
		}
		v := PersonServerView{Name: s.Name, DisplayName: s.Spec.DisplayName, All: append([]controller.PersonGrant{}, a.All...), Tools: []PersonTool{}}
		for tool, grants := range a.Tools {
			v.Tools = append(v.Tools, PersonTool{Name: tool, Grants: grants})
		}
		sort.Slice(v.Tools, func(i, j int) bool { return v.Tools[i].Name < v.Tools[j].Name })
		p.Servers = append(p.Servers, v)
	}
	return nil
}

func (c *Catalog) personConnections(ctx context.Context, email string, h holder, p *PersonPage) error {
	if c.Conns == nil {
		return nil
	}
	grants, err := c.Conns.Store.ListAny(ctx, email)
	if err != nil {
		return err
	}
	var conns v1.ConnectionList
	if err := c.Client.List(ctx, &conns, client.InNamespace(c.Namespace)); err != nil {
		return err
	}
	display := map[string]string{}
	for _, x := range conns.Items {
		display[x.Name] = x.Spec.DisplayName
	}
	for _, g := range grants {
		if h.is(g.Person) {
			p.Connections = append(p.Connections, PersonConnection{App: g.Connection, DisplayName: display[g.Connection], ConnectedAt: g.ConnectedAt, State: g.State})
		}
	}
	sort.Slice(p.Connections, func(i, j int) bool { return p.Connections[i].App < p.Connections[j].App })
	return nil
}

// personBudgets lists the Budgets in force of the person's groups, and those that counted their use in a current window.
// The counters are kept by address: in a window in which the address moved, the person's own count is not known.
func (c *Catalog) personBudgets(ctx context.Context, email string, h holder, groups []string, p *PersonPage) error {
	if c.Budgets == nil {
		return nil
	}
	now := c.Budgets.now() // before the counters are read: a window that ends in between then hides too much, not too little
	views, err := c.Budgets.views(ctx)
	if err != nil {
		return err
	}
	for _, b := range views {
		if b.Places == 0 { // another Budget of the group is the one in force
			continue
		}
		p.BudgetCountsMissing = p.BudgetCountsMissing || b.CountsMissing
		counted := false
		for i := range b.Limits {
			l := &b.Limits[i]
			users := l.Users
			l.Users = nil
			own := l.Per == "person"
			if b.CountsMissing || own && h.earlier && !h.since.Before(limitlist.WindowStart(l.Window, now)) {
				l.Used, l.Percent = nil, nil
				continue
			}
			if own {
				j := slices.IndexFunc(users, func(u LimitUse) bool { return u.Email == email })
				if j < 0 && l.Unknown { // the limit was marked because two limits can write a key, and this person is not in the list
					l.Used, l.Percent = nil, nil
					continue
				}
				use := LimitUse{}
				if j >= 0 {
					use, counted = users[j], true
				}
				l.Used, l.Percent = &use.Used, &use.Percent
				continue
			}
			if l.Unknown {
				l.Used, l.Percent = nil, nil
			}
		}
		if !counted && !slices.Contains(groups, b.Group) {
			continue
		}
		p.Budgets = append(p.Budgets, PersonBudget{Name: b.Name, Group: b.Group, Ready: b.Ready, Message: b.Message, CountsMissing: b.CountsMissing, Limits: b.Limits})
	}
	return nil
}
