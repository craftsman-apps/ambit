package console

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/identity"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The decision on a held address (docs/offboarding.md, "An address that arrives with another account"). An admin decides after a
// fresh sign-in: "the same person" (the identity provider changed the account's ID) or "a new person" (Ambit first offboards the
// former holder, then lets the new holder in with a new person ID).

const (
	DecisionSame      = "same-person"
	DecisionNew       = "new-person"
	DecisionNotThis   = "not-this-account"
	DecisionAllSource = "same-person-all-of-source"

	// triggerNewPerson is the trigger of the offboarding record that "a new person" writes.
	triggerNewPerson = "address given to a new person"
	// earlierAccount is shown for the known account when only its hash is kept (after an erase, decision D6 B).
	earlierAccount = "an earlier account"
)

// People decides held addresses. Every field except Windows and Conns is required.
type People struct {
	Keys *KeyService
	// SCIM runs the offboarding steps (SCIM.offboard with no gateway block) and writes the offboarding record.
	SCIM *SCIM
	// Windows ends the capture windows that name the address; nil: capture is not set up.
	Windows *CaptureWindows
	// Conns counts the app connections of an address; nil: none exist.
	Conns *Connections
	// Client reads the AccessRules that name an address in users.
	Client    client.Reader
	Namespace string
	// Password checks the local admin's password again (the step-up of the bootstrap admin, which has no sign-in at an identity provider); nil: it is off.
	Password *PasswordStep
}

// HeldView is one held address as the admin sees it. Subjects are the only raw account IDs that leave the person record.
type HeldView struct {
	Email  string `json:"email"`
	Source string `json:"source"`
	// Subject is the account ID of the refused sign-in; KnownSubject the known account's ID of that source ("an earlier account"
	// when only its hash is kept).
	Subject      string    `json:"subject"`
	KnownSubject string    `json:"knownSubject"`
	KnownFirst   time.Time `json:"knownFirst"`
	KnownLast    time.Time `json:"knownLast"`
	At           time.Time `json:"at"`
	Via          string    `json:"via"`
	Keys         int       `json:"keys"`
	Agents       int       `json:"agents"`
	Connections  int       `json:"connections"`
	Rules        []string  `json:"rules"`   // the AccessRules that name the address in users
	Windows      []string  `json:"windows"` // the capture windows that name the address
	Deciding     bool      `json:"deciding"`
	// FormerPerson is true when the refused account is one of the address's former person's accounts (previous[].accounts):
	// same-person is refused for such a hold; not-this-account refuses it, new-person gives the address to it.
	FormerPerson bool `json:"formerPerson"`
}

// Held lists the held addresses with what each owns.
func (p *People) Held(ctx context.Context) ([]HeldView, error) {
	owners, err := p.Keys.HeldOwners(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]HeldView, 0, len(owners))
	for _, o := range owners {
		v, err := p.view(ctx, o)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (p *People) view(ctx context.Context, o Owner) (HeldView, error) {
	h := o.Held
	subject := h.Subject
	if subject == "" {
		subject = earlierAccount
	}
	v := HeldView{Email: o.Email, Source: h.Source, Subject: subject, KnownSubject: earlierAccount, At: h.At, Via: h.Via,
		Rules: []string{}, Windows: []string{}, Deciding: o.Resolving != nil, FormerPerson: accountInPrevious(o, h.Source, h.SubjectHash)}
	for _, idn := range o.Identities {
		if idn.Source == h.Source {
			v.KnownFirst, v.KnownLast = idn.First, idn.Last
			if idn.Subject != "" {
				v.KnownSubject = idn.Subject
			}
		}
	}
	keys, err := p.Keys.List(ctx, o.Email)
	if err != nil {
		return v, err
	}
	v.Keys = len(keys)
	agents, err := p.Keys.agentsOwnedBy(ctx, o.Email)
	if err != nil {
		return v, err
	}
	v.Agents = len(agents)
	if p.Conns != nil {
		grants, err := p.Conns.Store.ListAny(ctx, o.Email)
		if err != nil {
			return v, err
		}
		v.Connections = len(grants)
	}
	var rules v1.AccessRuleList
	if err := p.Client.List(ctx, &rules, client.InNamespace(p.Namespace)); err != nil {
		return v, err
	}
	for _, r := range rules.Items {
		if slices.ContainsFunc(r.Spec.Users, func(u string) bool { c, _ := identity.CanonicalEmail(u); return c == o.Email }) {
			v.Rules = append(v.Rules, r.Name)
		}
	}
	if p.Windows != nil {
		ws, err := p.Windows.WindowsNaming(ctx, o.Email)
		if err != nil {
			return v, err
		}
		for _, w := range ws {
			v.Windows = append(v.Windows, w.Name)
		}
	}
	return v, nil
}

// ResolveRequest is the body of POST /api/people/{email}/resolve. At (the held view's time) is optional and, when
// given, must match the hold now: a hold that ended and came back is refused (409).
type ResolveRequest struct {
	Decision     string     `json:"decision"`
	RulesChecked bool       `json:"rulesChecked"`
	Confirm      string     `json:"confirm"`
	At           *time.Time `json:"at,omitempty"`
}

// ResolveResult is the answer to a decision.
type ResolveResult struct {
	Decision string `json:"decision"`
	Person   string `json:"person,omitempty"` // the person ID that holds the address now
	Count    int    `json:"count,omitempty"`  // same-person-all-of-source: the addresses decided
	// Skipped: addresses of the source that same-person-all-of-source did not decide because their refused account is one of
	// the address's former person's accounts.
	Skipped []string `json:"skipped,omitempty"`
	// Done is false when a step of "a new person" failed: the address stays held, Step names the step, and the hourly repair runs
	// the decision again.
	Done bool   `json:"done"`
	Step string `json:"step,omitempty"`
}

var errRulesNotChecked = fmt.Errorf("%w: Check the access rules that name this address first", ErrBadInput)

// Resolve runs a decision of an admin (by is the admin's email; the caller has checked the role and the fresh sign-in).
func (p *People) Resolve(ctx context.Context, by, email string, req ResolveRequest) (ResolveResult, error) {
	email, ok := identity.CanonicalEmail(email)
	if !ok {
		return ResolveResult{}, ErrBadInput
	}
	holdAt := time.Time{}
	if req.At != nil {
		holdAt = *req.At
	}
	res := ResolveResult{Decision: req.Decision}
	switch req.Decision {
	case DecisionSame:
		person, err := p.Keys.ResolveSame(ctx, email, by, holdAt)
		res.Person, res.Done = person, err == nil
		return res, err
	case DecisionNotThis:
		person, err := p.Keys.ResolveNotThisAccount(ctx, email, by, holdAt)
		res.Person, res.Done = person, err == nil
		return res, err
	case DecisionNew:
		if !req.RulesChecked {
			return res, errRulesNotChecked
		}
		id, err := p.Keys.BeginNewPerson(ctx, email, by, holdAt)
		if err != nil {
			return res, err
		}
		return p.runNewPerson(ctx, email, by, id)
	case DecisionAllSource:
		return p.resolveSource(ctx, by, email, req.Confirm, req.At)
	}
	return res, fmt.Errorf("%w: the decision is same-person, new-person, not-this-account or same-person-all-of-source", ErrBadInput)
}

// resolveSource is "the provider changed every account ID": the same-person decision for every held address whose refused account has
// the same source as this one. The admin types the source to confirm.
func (p *People) resolveSource(ctx context.Context, by, email, confirm string, at *time.Time) (ResolveResult, error) {
	res := ResolveResult{Decision: DecisionAllSource}
	held, err := p.Keys.HeldOwners(ctx)
	if err != nil {
		return res, err
	}
	i := slices.IndexFunc(held, func(o Owner) bool { return o.Email == email })
	if i < 0 {
		return res, ErrNotHeld
	}
	if at != nil && !held[i].Held.At.Equal(*at) {
		return res, ErrHoldChanged // the anchor hold shown in the dialog was replaced
	}
	source := held[i].Held.Source
	if confirm != source {
		return res, fmt.Errorf("%w: To decide for every held address of this source, type the source exactly: %s", ErrBadInput, source)
	}
	var errs []error
	for _, o := range held {
		if NormalizeSource(o.Held.Source) != NormalizeSource(source) {
			continue
		}
		if accountInPrevious(o, o.Held.Source, o.Held.SubjectHash) {
			res.Skipped = append(res.Skipped, o.Email) // an earlier account: same-person is not for it (not-this-account is)
			continue
		}
		switch _, err := p.Keys.ResolveSameOf(ctx, o.Email, by, source, o.Held.At); {
		case err == nil:
			res.Count++
		case errors.Is(err, ErrNotHeld), errors.Is(err, ErrResolving):
			// decided meanwhile, or a "new person" decision is running on it: not this decision's
		case errors.Is(err, ErrHoldChanged):
			// the hold shown in the bulk snapshot was replaced since: do not decide the newer hold
			errs = append(errs, err)
		default:
			errs = append(errs, err)
		}
	}
	res.Done = len(errs) == 0
	return res, errors.Join(errs...)
}

// agentStopWait is how long a "new person" decision waits for the gateways to confirm the stop of the former person's agents before it
// ends the hold. The hold is what refuses the former person's tokens until then; a decision that does not see the stops confirmed in
// this time stays held, and the repair finishes it.
var agentStopWait, agentStopStep = 45 * time.Second, time.Second

// runNewPerson runs the steps of "a new person" in order, each safe to repeat; the repair calls it again for a decision that did not
// finish. The address stays held until every step but the last has completed, and a step that deletes something runs only while this
// run (id) is the one that holds the address.
func (p *People) runNewPerson(ctx context.Context, email, by, id string) (ResolveResult, error) {
	res := ResolveResult{Decision: DecisionNew}
	liveLost := false
	live := func(step string) bool {
		if liveLost {
			return false
		}
		if err := p.Keys.DecisionLive(ctx, email, id); err != nil {
			slog.Warn("decision: this run does not hold the address any more", "email", email, "step", step, "err", err)
			res.Step = "another run of the decision has the address"
			liveLost = true
			return false
		}
		return true
	}
	// Every mutation checks this fence at commit (under its own lock): a run that was superseded does nothing.
	fenced := withDecisionFence(ctx, func() error {
		if err := p.Keys.DecisionLive(ctx, email, id); err != nil {
			if errors.Is(err, ErrNotHeld) || errors.Is(err, ErrResolving) {
				return errDecisionLost
			}
			return err
		}
		return nil
	})
	// 1. Offboard the former person with the steps of SCIM's offboarding, except the gateway block: the address is held, so the gateway
	// refuses it all the time. Then clear the record's offboarded flag, so that the new person can make keys.
	if !live("offboarding") {
		return res, nil
	}
	rec := p.SCIM.offboard(fenced, email, triggerNewPerson, false, live)
	if liveLost {
		return res, nil
	}
	if !rec.CompleteSuccess {
		res.Step = "offboarding of the former person"
		return res, nil
	}
	// The former person's agents are stopped when the gateways have confirmed it: until then their tokens work, and the hold refuses them.
	if err := p.waitAgentsStopped(fenced, email); err != nil {
		slog.Warn("decision: the agents of the former person are not confirmed stopped yet", "email", email, "err", err)
		res.Step = "waiting for the gateways to confirm the stop of the agents"
		return res, nil
	}
	if !live("reactivation") {
		return res, nil
	}
	if err := p.Keys.Reactivate(fenced, email); err != nil {
		slog.Error("decision: the offboarded flag was not cleared", "email", email, "err", err)
		res.Step = "clearing the offboarded flag"
		return res, nil
	}
	// 2. End the capture windows that name the address.
	if p.Windows != nil {
		if !live("capture") {
			return res, nil
		}
		if _, err := p.Windows.EndNaming(fenced, email, by, "the address was given to a new person"); err != nil {
			slog.Error("decision: capture windows were not ended", "email", email, "err", err)
			res.Step = "ending the capture windows"
			return res, nil
		}
	}
	// 3 and 4. A new person ID, the refused account as the only identity, and the end of the hold.
	_, person, err := p.Keys.FinishNewPerson(ctx, email, id)
	switch {
	case errors.Is(err, ErrNotHeld): // finished by another run
		res.Done = true
		return res, nil
	case errors.Is(err, ErrResolving):
		res.Step = "another run of the decision has the address"
		return res, nil
	case err != nil:
		slog.Error("decision: the new person was not written", "email", email, "err", err)
		res.Step = "writing the new person"
		return res, nil
	}
	res.Person, res.Done = person, true
	return res, nil
}

// waitAgentsStopped waits until no person-mode agent of the address is active or stopping (the stop state machine ends in stopped
// once every gateway has the stop list), for at most agentStopWait.
func (p *People) waitAgentsStopped(ctx context.Context, email string) error {
	deadline := time.Now().Add(agentStopWait)
	for {
		agents, err := p.Keys.agentsOwnedBy(ctx, email)
		if err != nil {
			return err
		}
		pending := 0
		for _, a := range agents {
			if a.Mode == ModePerson && (a.State == StateActive || a.State == StateStopping) {
				pending++
			}
		}
		if pending == 0 {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%d agents not stopped", pending)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(agentStopStep):
		}
	}
}

// Resume runs again the "new person" decisions that did not finish (marked resolving more than ten minutes ago). The hourly repair
// calls it.
func (p *People) Resume(ctx context.Context) error {
	stale, err := p.Keys.StaleResolving(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, o := range stale {
		by := o.Resolving.By
		oldID := o.Resolving.ID
		var holdAt time.Time
		if o.Held != nil {
			holdAt = o.Held.At
		}
		id, err := p.Keys.TakeOverNewPerson(ctx, o.Email, oldID, holdAt) // only the same hold and the same stale run
		if err != nil {
			if errors.Is(err, ErrNotHeld) || errors.Is(err, ErrResolving) || errors.Is(err, ErrHoldChanged) {
				slog.Info("decision: the stale run no longer holds this address or hold; left for the admin", "email", o.Email, "err", err)
				continue
			}
			errs = append(errs, err)
			continue
		}
		if res, err := p.runNewPerson(ctx, o.Email, by, id); err != nil {
			errs = append(errs, err)
		} else if !res.Done {
			slog.Warn("held address: the decision is not finished; the next repair tries again", "email", o.Email, "step", res.Step)
		}
	}
	return errors.Join(errs...)
}

func (c *Catalog) registerPeople(mux *http.ServeMux, auth *Auth, read func(func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc,
	allow func(string, func(http.ResponseWriter, *http.Request, Session), ...string) http.HandlerFunc) {
	p := c.People
	if p == nil {
		return
	}
	mux.HandleFunc("GET /api/people/held", read(func(w http.ResponseWriter, r *http.Request, s Session) {
		if s.Role != RoleAdmin {
			writeErr(w, http.StatusForbidden, "only admins can see held addresses")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		held, err := p.Held(r.Context())
		if err != nil {
			keyErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"held": held})
	}))
	mux.HandleFunc("POST /api/people/password", allow("only admins can decide on a held address", func(w http.ResponseWriter, r *http.Request, s Session) {
		passwordStep(w, r, s, auth, p.Password)
	}, RoleAdmin))
	mux.HandleFunc("POST /api/people/{email}/resolve", allow("only admins can decide on a held address", func(w http.ResponseWriter, r *http.Request, s Session) {
		w.Header().Set("Cache-Control", "no-store")
		if _, ok := c.needFresh(w, s, auth); !ok { // the same step-up as capture
			return
		}
		var in ResolveRequest
		if err := readJSON(r, &in); err != nil {
			writeErr(w, http.StatusBadRequest, `Send {"decision": "same-person" | "new-person" | "not-this-account" | "same-person-all-of-source", "rulesChecked": true, "confirm": "<source>", "at": "<held at>"}.`)
			return
		}
		res, err := p.Resolve(r.Context(), s.Email, r.PathValue("email"), in)
		switch {
		case errors.Is(err, ErrNotHeld):
			writeErr(w, http.StatusNotFound, err.Error())
		case errors.Is(err, ErrHoldChanged), errors.Is(err, errFormerAccount), errors.Is(err, ErrResolving):
			writeErr(w, http.StatusConflict, err.Error())
		case err != nil:
			keyErr(w, err)
		case !res.Done: // a step failed: the address stays held and the repair finishes the decision
			writeJSON(w, http.StatusAccepted, res)
		default:
			writeJSON(w, http.StatusOK, res)
		}
	}, RoleAdmin))
}
