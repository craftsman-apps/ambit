package console

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/controller"
	"github.com/craftsman-apps/ambit/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Broker gives the gateway the calling user's own token for a Connection (the gateway's extAuth).
//
// Trust boundary: the gateway validates the user's JWT, removes it, and tells the broker who the user
// is in the X-Ambit-User header, built from the validated jwt.email claim (not from anything the client
// sends). The broker believes that header because only the gateway can reach it (NetworkPolicy
// ambit-console-broker). Keeping the JWT removed means no MCP server ever receives the company token.
//
// The gateway also sends X-Ambit-Person: a valid key's person, an Ambit OAuth token's ambit_person, or the literal
// "external" for a token of the customer's own identity provider. A token of another person's grant (or of a legacy grant
// outside the migration window) is not given. A missing header (a gateway policy before the upgrade) gives no token
// (fail closed). "external" behaves as before by email unless the address is held (docs/mcp-gateway.md, until FX8d).
//
// With no grant, or a broken one, the broker adds no token: the server refuses and the gateway leaves
// only that server out of the user's session. A refusal from the broker would instead fail the user's
// whole MCP session. The connect link travels in X-Ambit-Connect for the gateway's logs; users see it
// on "My connections".
type Broker struct {
	Conns *Connections
	// Agents reads agent records. nil: no agent gets a token.
	Agents interface {
		GetAgent(ctx context.Context, name string) (Agent, error)
	}
}

const (
	userHeader   = "X-Ambit-User"
	personHeader = "X-Ambit-Person"
	agentHeader  = "X-Ambit-Agent" // the agent's name from the verified credential; "-" for a person's own key or token

	// externalPerson is the value for a token of the customer's own identity provider (not Ambit's sign-in issuer).
	externalPerson = "external"
	// gatewayUpdatingText is the broker's answer when no X-Ambit-Person header is present: a gateway policy from before
	// the upgrade, which the console cannot trust (fail closed).
	gatewayUpdatingText = "The gateway is being updated. Try again in a minute."
)

func (b *Broker) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/connection/{name}", b.legacy)
	mux.HandleFunc("/v1/connection/{name}/server/{server}/{hash}", b.bound)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return mux
}

const staleConfig = "this gateway configuration is out of date; it will refresh within a minute"

// legacy serves Connections created before destination binding (no serverURL).
func (b *Broker) legacy(w http.ResponseWriter, r *http.Request) {
	conn, err := b.Conns.connection(r.Context(), r.PathValue("name"))
	if err != nil || conn.Spec.ServerURL != "" { // only a readable, unbound Connection may use this path
		w.Header().Set("X-Ambit-Connect", staleConfig)
		w.WriteHeader(http.StatusOK)
		return
	}
	b.token(w, r, r.PathValue("name"))
}

// bound gives a token only when the gateway's destination is the server this Connection is bound to.
func (b *Broker) bound(w http.ResponseWriter, r *http.Request) {
	connName, server, hash := r.PathValue("name"), r.PathValue("server"), r.PathValue("hash")
	var s v1.Server
	err := b.Conns.Client.Get(r.Context(), client.ObjectKey{Namespace: b.Conns.Namespace, Name: server}, &s)
	conn, cerr := b.Conns.connection(r.Context(), connName)
	ok := err == nil && cerr == nil && s.Spec.Connection == connName && controller.DestinationHash(controller.Endpoint(s)) == hash &&
		(conn.Spec.ServerURL == "" || conn.Spec.ServerURL == controller.Endpoint(s))
	if !ok {
		slog.Warn("broker: destination does not match", "connection", connName, "server", server)
		w.Header().Set("X-Ambit-Connect", staleConfig)
		w.WriteHeader(http.StatusOK)
		return
	}
	b.token(w, r, connName)
}

// agentAllowed decides, on every request, whether the caller may use email's connection connName. The gateway names the
// calling agent in X-Ambit-Agent, from the verified key or token (a header of the client is never copied); "-" is a
// person's own key or token. A request without the header is refused (a gateway of an older version, or something
// that is not the gateway). An agent gets a token only when its record is readable and active, is a person-mode agent
// of this very person, and lists the connection (the person's consent). Every other case gives no token (fail closed).
func (b *Broker) agentAllowed(r *http.Request, email, connName, person string, external, legacyOK bool) (bool, string) {
	if len(r.Header.Values(agentHeader)) != 1 {
		return false, "the gateway did not say which agent is calling, so no token is given"
	}
	name := r.Header.Get(agentHeader) // the one value, exactly as the gateway sent it: no trimming, so that a padded marker is not the marker
	if name == "-" {
		return true, ""
	}
	if !accountNamePattern.MatchString(name) {
		return false, "the gateway sent an agent name that is not valid, so no token is given"
	}
	if b.Agents == nil {
		return false, "agents cannot use connections here"
	}
	a, err := b.Agents.GetAgent(r.Context(), name)
	switch {
	case err != nil:
		slog.Warn("broker: agent record not readable; no token", "agent", name, "err", err)
		return false, "the agent's record could not be read, so no token is given"
	case a.State != StateActive || a.Mode != ModePerson || a.Owner != email:
		return false, "this agent may not use a person's connection"
	case !slices.Contains(a.ConnectionConsent, connName):
		return false, fmt.Sprintf("the owner has not allowed the agent %s to use %s: allow it in the agent's settings", name, connName)
	}
	if !external { // an agent's person belongs to the current holder of the address; "external" behaves as before by email
		if !agentMatchesOwner(a, email, person, legacyOK) {
			return false, "this agent does not belong to the current holder of this account"
		}
	}
	return true, ""
}

// addressHeld reports whether email is held: the owner record's held mark (written before the list) or key held of
// ambit-offboarded. An unreadable record or list is an error (fail closed).
func (b *Broker) addressHeld(ctx context.Context, email string) (bool, error) {
	email, ok := identity.CanonicalEmail(email)
	if !ok {
		return false, nil
	}
	if b.Conns.Keys == nil {
		return false, fmt.Errorf("the broker has no key service to read the held addresses")
	}
	o, err := b.Conns.Keys.owner(ctx, email)
	switch {
	case err == nil:
		if o.Kind != "" {
			return false, fmt.Errorf("the owner record %s is not a person", email)
		}
		if o.Held != nil {
			return true, nil
		}
	case apierrors.IsNotFound(err):
	case errors.Is(err, errBadOwner), errors.Is(err, errOwnerUnlabelled):
		return false, fmt.Errorf("the owner record of %s is not readable", email)
	default:
		return false, err
	}
	var cm corev1.ConfigMap
	err = b.Conns.Client.Get(ctx, client.ObjectKey{Namespace: b.Conns.Namespace, Name: OffboardedConfigMap}, &cm)
	if apierrors.IsNotFound(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	held, err := readHeldList(&cm)
	if err != nil {
		return false, err
	}
	return slices.Contains(held, email), nil
}

// currentPerson reads the address's bound person and whether the record is usable (not offboarded, not released, not held).
// An unreadable record returns an error (fail closed); a missing record is a non-match.
func (b *Broker) currentPerson(ctx context.Context, email string) (Owner, bool, error) {
	if b.Conns.Keys == nil {
		return Owner{}, false, fmt.Errorf("the broker has no key service")
	}
	o, err := b.Conns.Keys.owner(ctx, email)
	switch {
	case apierrors.IsNotFound(err):
		return Owner{}, false, nil
	case errors.Is(err, errBadOwner), errors.Is(err, errOwnerUnlabelled):
		return Owner{}, false, fmt.Errorf("the owner record of %s is not readable", email)
	case err != nil:
		return Owner{}, false, err
	}
	if o.Kind != "" || o.Person == "" || o.Released || o.Offboarded || o.Held != nil {
		return o, false, nil
	}
	return o, true, nil
}

// externalState reads what an "external" token's address may use: cur/current describe the bound current person, and
// legacyOK says whether a legacy grant (person "") counts by the same rule as the person-checked path: an eligible
// first bind inside the window, or an address with no person (not released, offboarded or held) inside the open
// window. An unreadable record or migration state is an error (fail closed).
func (b *Broker) externalState(ctx context.Context, email string) (cur Owner, current, legacyOK bool, err error) {
	cur, current, err = b.currentPerson(ctx, email)
	if err != nil {
		return cur, false, false, err
	}
	if current {
		legacyOK, err = b.Conns.Keys.legacyAllowed(ctx, email, cur.Person)
		return cur, true, legacyOK, err
	}
	if cur.Kind != "" || cur.Person != "" || cur.Released || cur.Offboarded || cur.Held != nil {
		return cur, false, false, nil
	}
	legacyOK, err = b.Conns.Keys.migrationWindowOpen(ctx)
	return cur, false, legacyOK, err
}

// externalGrantOK says whether an "external" request may use the grant: a grant of the address's current person
// (bound, not released, offboarded or held), or a legacy grant (person "") only where the person-checked path accepts
// it. An unreadable record is an error (fail closed).
func (b *Broker) externalGrantOK(ctx context.Context, email string, g *Grant) (bool, error) {
	if g == nil {
		return false, nil
	}
	cur, current, legacyOK, err := b.externalState(ctx, email)
	if err != nil {
		return false, err
	}
	if g.Person == "" {
		return legacyOK, nil
	}
	return current && g.Person == cur.Person, nil
}

// authorize runs the live authorization checks: the held address (owner record and list), the current person for Ambit
// credentials, the migration eligibility and the agent's consent. The broker runs it before waiting for the grant and again
// after the wait, before returning its bearer token.
func (b *Broker) authorize(r *http.Request, canonical, connName, person string, external bool) (bool, string) {
	held, herr := b.addressHeld(r.Context(), canonical)
	if herr != nil {
		slog.Warn("broker: held addresses not readable; no token", "user", canonical, "err", herr)
		return false, "the console could not read the held addresses, so no token is given"
	}
	if held {
		return false, "this address is on hold until an admin decides"
	}
	legacyOK := false
	if !external {
		cur, current, cerr := b.currentPerson(r.Context(), canonical)
		if cerr != nil {
			slog.Warn("broker: owner record not readable; no token", "user", canonical, "err", cerr)
			return false, "the console could not read the person of this address, so no token is given"
		}
		if !current {
			return false, "this address has no current person, so no token is given"
		}
		if cur.Person != person {
			return false, "this credential belongs to another person than the current holder of the address"
		}
		var lerr error
		legacyOK, lerr = b.Conns.legacyAllowed(r.Context(), canonical, person)
		if lerr != nil {
			slog.Warn("broker: migration window not readable; no token", "err", lerr)
			return false, "the migration window could not be read, so no token is given"
		}
	}
	return b.agentAllowed(r, canonical, connName, person, external, legacyOK)
}

func (b *Broker) token(w http.ResponseWriter, r *http.Request, connName string) {
	email := strings.TrimSpace(r.Header.Get(userHeader))
	link := b.Conns.connectURL(connName)
	if email == "" {
		w.Header().Set("X-Ambit-Connect", "the gateway token has no email claim, which Ambit uses to find your connections")
		w.WriteHeader(http.StatusOK)
		return
	}
	vals := r.Header.Values(personHeader)
	if len(vals) != 1 {
		w.Header().Set("X-Ambit-Connect", gatewayUpdatingText) // a gateway policy from before the upgrade: fail closed
		w.WriteHeader(http.StatusOK)
		return
	}
	person := vals[0] // exactly as the gateway sent it: "external" a token of another issuer, a person ID for Ambit credentials
	external := person == externalPerson
	if !external && (person == "" || !personIDPattern.MatchString(person)) {
		w.Header().Set("X-Ambit-Connect", "the gateway sent a person ID that is not valid, so no token is given")
		w.WriteHeader(http.StatusOK)
		return
	}
	canonical, okEmail := identity.CanonicalEmail(email)
	if !okEmail || identity.IsService(canonical) {
		w.Header().Set("X-Ambit-Connect", "the gateway sent an email that is not valid, so no token is given")
		w.WriteHeader(http.StatusOK)
		return
	}
	if ok, why := b.authorize(r, canonical, connName, person, external); !ok {
		w.Header().Set("X-Ambit-Connect", why)
		w.WriteHeader(http.StatusOK)
		return
	}
	var token string
	var g *Grant
	var err error
	if external {
		cur, current, legacyOK, cerr := b.externalState(r.Context(), canonical)
		if cerr != nil {
			slog.Warn("broker: owner record not readable; no token", "user", canonical, "err", cerr)
			w.Header().Set("X-Ambit-Connect", "the console could not read the person of this address, so no token is given")
			w.WriteHeader(http.StatusOK)
			return
		}
		token, g, err = b.Conns.TokenAny(r.Context(), canonical, connName, func(g *Grant) bool {
			if g.Person == "" {
				return legacyOK
			}
			return current && g.Person == cur.Person
		})
	} else {
		token, g, err = b.Conns.Token(r.Context(), canonical, connName, person)
	}
	// The owner record, held list, agent or person may have changed while the grant lock or a renewal was awaited: check
	// again after the wait and give no token when it did (MINOR2 of the review).
	if token != "" || g != nil {
		if ok, why := b.authorize(r, canonical, connName, person, external); !ok {
			w.Header().Set("X-Ambit-Connect", why)
			w.WriteHeader(http.StatusOK)
			return
		}
		if external {
			ok, gerr := b.externalGrantOK(r.Context(), canonical, g)
			if gerr != nil {
				slog.Warn("broker: owner record not readable; no token", "user", canonical, "err", gerr)
				w.Header().Set("X-Ambit-Connect", "the console could not read the person of this address, so no token is given")
				w.WriteHeader(http.StatusOK)
				return
			}
			if !ok {
				w.Header().Set("X-Ambit-Connect", "this app connection belongs to another person than the current holder of the address")
				w.WriteHeader(http.StatusOK)
				return
			}
		}
	}
	switch {
	case err != nil && token != "": // a usable token with a failed save or renewal: use it
		slog.Warn("broker", "connection", connName, "user", email, "err", err)
		w.Header().Set("Authorization", "Bearer "+token)
	case err != nil:
		slog.Error("broker", "connection", connName, "user", email, "err", err)
		w.Header().Set("X-Ambit-Connect", "the console could not read the connection")
	case g == nil:
		w.Header().Set("X-Ambit-Connect", fmt.Sprintf("connect %s: %s", connName, link))
	case g.State == grantBrokenState:
		w.Header().Set("X-Ambit-Connect", fmt.Sprintf("reconnect %s (%s): %s", connName, g.Error, link))
	default:
		w.Header().Set("Authorization", "Bearer "+token)
	}
	w.WriteHeader(http.StatusOK)
}
