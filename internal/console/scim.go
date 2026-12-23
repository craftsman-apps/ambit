package console

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/craftsman-apps/ambit/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// SCIM 2.0 (RFC 7643, 7644) receiver for offboarding (journey A4). The identity provider pushes users;
// when one is deactivated or deleted, Ambit revokes every SaaS grant they authorised at its provider,
// ends their console sessions, blocks their still-valid gateway tokens, and keeps a record as proof.
//
// Only what Okta and Entra ID send is implemented: create, get, filter by userName, replace (PUT),
// PATCH of active, delete, and the discovery documents. Groups are not provisioned here; roles and
// access come from the groups claim in each sign-in.

const (
	scimUserSchema = "urn:ietf:params:scim:schemas:core:2.0:User"
	scimListSchema = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	scimErrSchema  = "urn:ietf:params:scim:api:messages:2.0:Error"
	scimPatchOp    = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	scimLabel      = "ambitproject.dev/scim-user"
	recordLabel    = "ambitproject.dev/offboarding"
	// OffboardedConfigMap lists deactivated users' emails; the controller turns it into a gateway Deny rule.
	OffboardedConfigMap = "ambit-offboarded"
)

type SCIM struct {
	Client    client.Client // users and records in Store.Namespace; the offboarded list in Namespace
	Namespace string
	Token     string // bearer token the identity provider presents
	Conns     *Connections
	Sessions  *SessionStore
	Keys      *KeyService     // personal API keys; nil when the feature is off
	Windows   *CaptureWindows // capture windows to end when a new SCIM user releases an offboarded address; nil when capture is not set up
	Now       func() time.Time
}

// SCIMUser is what Ambit keeps of a provisioned user.
type SCIMUser struct {
	ID         string    `json:"id"`
	UserName   string    `json:"userName"`
	Email      string    `json:"email"`
	ExternalID string    `json:"externalId,omitempty"`
	Active     bool      `json:"active"`
	Updated    time.Time `json:"updated"`
	// ReleaseOnActivate marks a new SCIM user created inactive for an address that was offboarded: when it is activated,
	// the owner record is released so the next sign-in binds a new person (never shown in the SCIM resource).
	ReleaseOnActivate bool `json:"releaseOnActivate,omitempty"`
}

// GrantResult is one line of offboarding evidence.
type GrantResult struct {
	Connection        string `json:"connection"`
	RevokedAtProvider bool   `json:"revokedAtProvider"`
	Error             string `json:"error,omitempty"`
}

// OffboardingRecord proves what happened when a user was deactivated.
type OffboardingRecord struct {
	Email string `json:"email"`
	// Person is the random person ID of the address at the offboarding ("" when it had none). Never an identity provider account ID.
	Person         string        `json:"person"`
	At             time.Time     `json:"at"`
	Trigger        string        `json:"trigger"` // "scim PATCH active=false", "scim DELETE", ...
	Grants         []GrantResult `json:"grants"`
	SessionsEnded  int           `json:"sessionsEnded"`
	GatewayBlocked bool          `json:"gatewayBlocked"`
	KeysDeleted    int           `json:"keysDeleted"`
	KeysExposed    int           `json:"keysExposed"` // service account keys this person issued (exposure rule)
	KeysError      string        `json:"keysError,omitempty"`
	// Agents (docs/agents.md): the person-mode agents stopped, and the itself-mode agents they own that start their
	// orphan clock (stopped after agents.orphanDays unless an admin moves them).
	AgentsStopRequested int  `json:"agentsStopRequested"` // stops started; each is confirmed by the stop state machine (the agent's state)
	AgentsStopped       int  `json:"agentsStopped"`       // of them, already confirmed by every Gateway
	AgentsOrphaned      int  `json:"agentsOrphaned"`
	CompleteSuccess     bool `json:"completeSuccess"`

	keysUnusable bool // the email cannot own keys; retrying would never help
}

// mustRetry is true when keys may remain and a later attempt can delete them.
func (r OffboardingRecord) mustRetry() bool { return r.KeysError != "" && !r.keysUnusable }

// reserved reports, and logs, a SCIM change that names an address of the service account domain (guard 4): the
// identity provider cannot create, offboard, block or reactivate a service account.
func reserved(email, what string) bool {
	if !identity.IsService(email) {
		return false
	}
	slog.Error("scim: refused; the address is reserved for service accounts", "email", email, "change", what)
	return true
}

const reservedDetail = "this address is reserved for Ambit service accounts"

func scimRetry(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "30")
	scimErr(w, http.StatusServiceUnavailable, "could not finish the change (personal keys or the gateway block); retry")
}

func (s *SCIM) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *SCIM) register(mux *http.ServeMux) {
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || s.Token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(s.Token)) != 1 {
				scimErr(w, http.StatusUnauthorized, "a valid SCIM bearer token is required")
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /scim/v2/ServiceProviderConfig", auth(s.providerConfig))
	mux.HandleFunc("GET /scim/v2/ResourceTypes", auth(s.resourceTypes))
	mux.HandleFunc("GET /scim/v2/Schemas", auth(func(w http.ResponseWriter, _ *http.Request) {
		scimJSON(w, http.StatusOK, map[string]any{"schemas": []string{scimListSchema}, "totalResults": 0, "Resources": []any{}})
	}))
	mux.HandleFunc("GET /scim/v2/Users", auth(s.list))
	mux.HandleFunc("POST /scim/v2/Users", auth(s.create))
	mux.HandleFunc("GET /scim/v2/Users/{id}", auth(s.get))
	mux.HandleFunc("PUT /scim/v2/Users/{id}", auth(s.replace))
	mux.HandleFunc("PATCH /scim/v2/Users/{id}", auth(s.patch))
	mux.HandleFunc("DELETE /scim/v2/Users/{id}", auth(s.remove))
}

func scimJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/scim+json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func scimErr(w http.ResponseWriter, code int, detail string) {
	scimJSON(w, code, map[string]any{"schemas": []string{scimErrSchema}, "status": fmt.Sprint(code), "detail": detail})
}

func (s *SCIM) providerConfig(w http.ResponseWriter, _ *http.Request) {
	scimJSON(w, http.StatusOK, map[string]any{
		"schemas":        []string{"urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"},
		"patch":          map[string]bool{"supported": true},
		"bulk":           map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":         map[string]any{"supported": true, "maxResults": 200},
		"changePassword": map[string]bool{"supported": false},
		"sort":           map[string]bool{"supported": false},
		"etag":           map[string]bool{"supported": false},
		"authenticationSchemes": []map[string]any{{"type": "oauthbearertoken", "name": "Bearer token",
			"description": "The token shown on the console's Settings / Offboarding page"}},
	})
}

func (s *SCIM) resourceTypes(w http.ResponseWriter, _ *http.Request) {
	scimJSON(w, http.StatusOK, map[string]any{"schemas": []string{scimListSchema}, "totalResults": 1, "Resources": []any{map[string]any{
		"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"}, "id": "User", "name": "User",
		"endpoint": "/Users", "schema": scimUserSchema}}})
}

func (s *SCIM) resource(u *SCIMUser) map[string]any {
	return map[string]any{"schemas": []string{scimUserSchema}, "id": u.ID, "userName": u.UserName, "externalId": u.ExternalID,
		"active": u.Active, "emails": []any{map[string]any{"value": u.Email, "primary": true, "type": "work"}},
		"meta": map[string]any{"resourceType": "User", "lastModified": u.Updated.UTC().Format(time.RFC3339), "location": "/scim/v2/Users/" + u.ID}}
}

// --- storage: one Secret per user in the grants namespace (emails are personal data) ---

func (s *SCIM) store() *GrantStore { return s.Conns.Store }

func (s *SCIM) load(ctx context.Context, id string) (*SCIMUser, error) {
	var sec corev1.Secret
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.store().Namespace, Name: "scim-" + id}, &sec); err != nil {
		return nil, err
	}
	plain, err := s.store().open(sec.Data["user"])
	if err != nil {
		return nil, err
	}
	var u SCIMUser
	return &u, json.Unmarshal(plain, &u)
}

func (s *SCIM) save(ctx context.Context, u *SCIMUser) error {
	u.Updated = s.now()
	plain, _ := json.Marshal(u)
	sealed, err := s.store().seal(plain)
	if err != nil {
		return err
	}
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "scim-" + u.ID, Namespace: s.store().Namespace,
		Labels: map[string]string{scimLabel: "true", grantUserLabel: userHash(u.Email)}}, Data: map[string][]byte{"user": sealed}}
	err = s.Client.Create(ctx, sec)
	if apierrors.IsAlreadyExists(err) {
		var cur corev1.Secret
		if err := s.Client.Get(ctx, client.ObjectKeyFromObject(sec), &cur); err != nil {
			return err
		}
		cur.Data, cur.Labels = sec.Data, sec.Labels
		return s.Client.Update(ctx, &cur)
	}
	return err
}

func (s *SCIM) all(ctx context.Context) ([]*SCIMUser, error) {
	var l corev1.SecretList
	if err := s.Client.List(ctx, &l, client.InNamespace(s.store().Namespace), client.MatchingLabels{scimLabel: "true"}); err != nil {
		return nil, err
	}
	var out []*SCIMUser
	for i := range l.Items {
		plain, err := s.store().open(l.Items[i].Data["user"])
		if err != nil {
			return nil, err
		}
		var u SCIMUser
		if err := json.Unmarshal(plain, &u); err != nil {
			return nil, err
		}
		out = append(out, &u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UserName < out[j].UserName })
	return out, nil
}

// --- request bodies ---

type scimBody struct {
	UserName   string `json:"userName"`
	ExternalID string `json:"externalId"`
	Active     *bool  `json:"active"`
	Emails     []struct {
		Value   string `json:"value"`
		Primary bool   `json:"primary"`
	} `json:"emails"`
}

func (b scimBody) email() string {
	for _, e := range b.Emails {
		if e.Primary {
			return scimEmail(e.Value)
		}
	}
	if len(b.Emails) > 0 {
		return scimEmail(b.Emails[0].Value)
	}
	if strings.Contains(b.UserName, "@") {
		return scimEmail(b.UserName)
	}
	return ""
}

// scimEmail is the canonical email (A-Z lower-cased only, as key owners and the gateway's lowerAscii); an
// unusable one is kept as sent, trimmed (it can own no keys, and offboarding reports that).
func scimEmail(v string) string {
	if c, ok := identity.CanonicalEmail(v); ok {
		return c
	}
	return strings.TrimSpace(v)
}

func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(v); err != nil {
		scimErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

// --- handlers ---

var filterRE = regexp.MustCompile(`(?i)^\s*userName\s+eq\s+"([^"]*)"\s*$`)

func (s *SCIM) list(w http.ResponseWriter, r *http.Request) {
	users, err := s.all(r.Context())
	if err != nil {
		scimErr(w, http.StatusInternalServerError, "could not read users")
		return
	}
	if f := r.URL.Query().Get("filter"); f != "" {
		m := filterRE.FindStringSubmatch(f)
		if m == nil {
			scimErr(w, http.StatusBadRequest, `only filter=userName eq "..." is supported`)
			return
		}
		var keep []*SCIMUser
		for _, u := range users {
			if strings.EqualFold(u.UserName, m[1]) {
				keep = append(keep, u)
			}
		}
		users = keep
	}
	res := []any{}
	for _, u := range users {
		res = append(res, s.resource(u))
	}
	scimJSON(w, http.StatusOK, map[string]any{"schemas": []string{scimListSchema}, "totalResults": len(res), "itemsPerPage": len(res), "startIndex": 1, "Resources": res})
}

func (s *SCIM) create(w http.ResponseWriter, r *http.Request) {
	var b scimBody
	if !readBody(w, r, &b) {
		return
	}
	if b.UserName == "" || b.email() == "" {
		scimErr(w, http.StatusBadRequest, "userName and an email are required")
		return
	}
	if reserved(b.email(), "create") {
		scimErr(w, http.StatusBadRequest, reservedDetail)
		return
	}
	users, err := s.all(r.Context())
	if err != nil {
		scimErr(w, http.StatusInternalServerError, "could not read users")
		return
	}
	for _, u := range users {
		if strings.EqualFold(u.UserName, b.UserName) {
			scimJSON(w, http.StatusConflict, map[string]any{"schemas": []string{scimErrSchema}, "status": "409", "scimType": "uniqueness", "detail": "userName already exists"})
			return
		}
	}
	u := &SCIMUser{ID: scimID(), UserName: b.UserName, Email: b.email(), ExternalID: b.ExternalID, Active: b.Active == nil || *b.Active}
	if !u.Active {
		if s.Offboard(r.Context(), u.Email, "scim POST active=false").mustRetry() {
			scimRetry(w) // nothing saved: the identity provider's retry runs the offboarding again
			return
		}
		// The create just offboarded the address; when this user is activated, it must release it (a new person).
		u.ReleaseOnActivate = true
	} else if off := s.wasOffboarded(r.Context(), u.Email); off { // a new user with an offboarded address is a new person: the next sign-in binds a new person
		if err := s.activate(r.Context(), u.Email, true); err != nil {
			scimRetry(w)
			return
		}
	} else if err := s.activate(r.Context(), u.Email, false); err != nil {
		scimRetry(w)
		return
	}
	if err := s.save(r.Context(), u); err != nil {
		slog.Error("scim: save user", "err", err)
		scimErr(w, http.StatusInternalServerError, "could not save the user")
		return
	}
	slog.Info("scim: user provisioned", "email", u.Email, "active", u.Active)
	scimJSON(w, http.StatusCreated, s.resource(u))
}

func (s *SCIM) get(w http.ResponseWriter, r *http.Request) {
	u, err := s.load(r.Context(), r.PathValue("id"))
	if err != nil {
		scimErr(w, http.StatusNotFound, "no such user")
		return
	}
	scimJSON(w, http.StatusOK, s.resource(u))
}

// setActive applies an activation change; deactivation offboards, reactivation lifts the gateway block
// and clears the keys "offboarded" flag. A non-nil error means the change is incomplete: the caller
// answers 503 and does not save the user, so the identity provider retries (every step is idempotent).
// prev is the email the user had before this request; when a PUT changes the email and deactivates, both
// are offboarded so keys under the old email do not survive.
func (s *SCIM) setActive(ctx context.Context, u *SCIMUser, active bool, trigger, prev string) error {
	was := u.Active
	u.Active = active
	switch {
	case was && !active:
		retry := s.Offboard(ctx, prev, trigger).mustRetry()
		if u.Email != prev && s.Offboard(ctx, u.Email, trigger).mustRetry() {
			retry = true
		}
		if retry {
			return errScimRetry
		}
	case active:
		// also when the stored user was already active: an offboarding that answered 503 may have left the
		// person blocked. Both steps are idempotent and write nothing when there is nothing to undo.
		release := u.ReleaseOnActivate
		if err := s.activate(ctx, u.Email, release); err != nil {
			return err
		}
		if release {
			u.ReleaseOnActivate = false
		}
		if !was {
			slog.Info("scim: user reactivated", "email", u.Email)
		}
	}
	return nil
}

// activate lifts the gateway block, then clears the keys "offboarded" flag. Both steps are idempotent. With release
// (a new SCIM user for an offboarded address) the owner record is marked released, so the next sign-in binds a new person.
func (s *SCIM) activate(ctx context.Context, email string, release bool) error {
	if reserved(email, "activate") {
		return nil
	}
	// Write the owner record and the held list first: while the gateway block (emails) is still there, a failed step
	// leaves the address refused and a retry completes the rest.
	released := release
	if s.Keys != nil {
		var err error
		if release {
			released, err = s.Keys.ReactivateForNewUser(ctx, email)
		} else {
			released = false
			err = s.Keys.Reactivate(ctx, email)
		}
		if err != nil && !errors.Is(err, ErrBadInput) {
			slog.Error("scim: reactivate keys", "email", email, "err", err)
			return err
		}
	}
	if released && s.Windows != nil {
		// The same as the decision "a new person": the former person's capture windows must not capture the new person.
		if _, err := s.Windows.EndNaming(ctx, email, consoleActor, "the address was given to a new person"); err != nil {
			slog.Error("scim: end capture windows", "email", email, "err", err)
			return err
		}
	}
	if _, err := s.setBlocked(ctx, email, false); err != nil {
		slog.Error("scim: unblock", "email", email, "err", err)
		return err
	}
	return nil
}

// wasOffboarded says whether the address was offboarded before a new SCIM user is created for it: its owner record
// carries the offboarded flag, or the gateway block list holds the address.
func (s *SCIM) wasOffboarded(ctx context.Context, email string) bool {
	who := scimEmail(email)
	if s.Keys != nil {
		if c, ok := identity.CanonicalEmail(who); ok {
			if o, err := s.Keys.owner(ctx, c); err == nil && o.Offboarded {
				return true
			}
		}
	}
	var cm corev1.ConfigMap
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: OffboardedConfigMap}, &cm); err != nil {
		if !apierrors.IsNotFound(err) {
			slog.Warn("scim: read the offboarded list", "email", email, "err", err)
		}
		return false
	}
	var emails []string
	if err := json.Unmarshal([]byte(cm.Data[offboardedEmailsKey]), &emails); err != nil {
		return false
	}
	for _, e := range emails {
		if scimEmail(e) == who {
			return true
		}
	}
	return false
}

var errScimRetry = errors.New("offboarding left keys behind")

func (s *SCIM) replace(w http.ResponseWriter, r *http.Request) {
	u, err := s.load(r.Context(), r.PathValue("id"))
	if err != nil {
		scimErr(w, http.StatusNotFound, "no such user")
		return
	}
	var b scimBody
	if !readBody(w, r, &b) {
		return
	}
	if reserved(b.email(), "replace") {
		scimErr(w, http.StatusBadRequest, reservedDetail)
		return
	}
	prev := u.Email
	if b.UserName != "" {
		u.UserName = b.UserName
	}
	if e := b.email(); e != "" {
		u.Email = e
	}
	u.ExternalID = b.ExternalID
	if u.Email != prev {
		// The release flag is for the address this new user was created for; a PUT to another email does not release
		// that address or clear a hold on it.
		u.ReleaseOnActivate = false
	}
	if b.Active != nil {
		if err := s.setActive(r.Context(), u, *b.Active, "scim PUT active=false", prev); err != nil {
			scimRetry(w)
			return
		}
	}
	if u.Email != prev && s.Keys != nil && !reserved(prev, "email change") {
		if u.Active { // keys follow the identity: new keys go under the new email
			if _, err := s.Keys.OffboardKeys(r.Context(), prev, "scim PUT email change"); err != nil && !errors.Is(err, ErrBadInput) {
				slog.Error("scim: delete keys of the previous email", "email", prev, "err", err)
				scimRetry(w)
				return
			}
		}
		// the person under the old email saw the service account keys they issued: the exposure rule applies, also
		// for an inactive user (idempotent: the deactivation already exposed them)
		if _, err := s.Keys.ExposeIssuedBy(r.Context(), prev, "scim PUT email change"); err != nil && !errors.Is(err, ErrBadInput) {
			slog.Error("scim: expose service account keys issued under the previous email", "email", prev, "err", err)
			scimRetry(w)
			return
		}
	}
	if err := s.save(r.Context(), u); err != nil {
		scimErr(w, http.StatusInternalServerError, "could not save the user")
		return
	}
	scimJSON(w, http.StatusOK, s.resource(u))
}

// patch handles {"Operations":[{"op":"replace","path":"active","value":false}]} and the forms Entra ID
// sends ("Replace", "False" as a string, or {"active": false} as the value with no path).
func (s *SCIM) patch(w http.ResponseWriter, r *http.Request) {
	u, err := s.load(r.Context(), r.PathValue("id"))
	if err != nil {
		scimErr(w, http.StatusNotFound, "no such user")
		return
	}
	var body struct {
		Operations []struct {
			Op    string          `json:"op"`
			Path  string          `json:"path"`
			Value json.RawMessage `json:"value"`
		} `json:"Operations"`
	}
	if !readBody(w, r, &body) {
		return
	}
	for _, op := range body.Operations {
		if !strings.EqualFold(op.Op, "replace") && !strings.EqualFold(op.Op, "add") {
			continue
		}
		var active *bool
		if strings.EqualFold(op.Path, "active") {
			active = parseBool(op.Value)
		} else if op.Path == "" {
			var m map[string]json.RawMessage
			if json.Unmarshal(op.Value, &m) == nil {
				if v, ok := m["active"]; ok {
					active = parseBool(v)
				}
			}
		}
		if active != nil {
			if err := s.setActive(r.Context(), u, *active, fmt.Sprintf("scim PATCH active=%t", *active), u.Email); err != nil {
				scimRetry(w)
				return
			}
		}
	}
	if err := s.save(r.Context(), u); err != nil {
		scimErr(w, http.StatusInternalServerError, "could not save the user")
		return
	}
	scimJSON(w, http.StatusOK, s.resource(u))
}

// scimID is a user id that is also valid in a Kubernetes object name (lowercase hex).
func scimID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func parseBool(raw json.RawMessage) *bool {
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return &b
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		v := strings.EqualFold(str, "true")
		if v || strings.EqualFold(str, "false") {
			return &v
		}
	}
	return nil
}

func (s *SCIM) remove(w http.ResponseWriter, r *http.Request) {
	u, err := s.load(r.Context(), r.PathValue("id"))
	if err != nil {
		scimErr(w, http.StatusNotFound, "no such user")
		return
	}
	if u.Active && s.Offboard(r.Context(), u.Email, "scim DELETE").mustRetry() {
		scimRetry(w) // the user stays, so the retry finds it and offboards again
		return
	}
	_ = s.Client.Delete(r.Context(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: s.store().Namespace, Name: "scim-" + u.ID}})
	w.WriteHeader(http.StatusNoContent)
}

// --- offboarding ---

// Offboard revokes every grant the user authorised at its provider, ends their console sessions,
// blocks their gateway tokens, and writes a record. It logs one line per grant as evidence.
func (s *SCIM) Offboard(ctx context.Context, email, trigger string) OffboardingRecord {
	return s.offboard(ctx, email, trigger, true, nil)
}

// offboard is the one list of offboarding steps (Offboard and the decision "a new person" both run it). With block false the gateway
// block (the address in the list emails and the void mark of its sessions) is left out: a held address is refused by the gateway
// already, and the new person who holds it next must not be blocked.
// live (nil: always) says whether the run still holds the address before each step that deletes or ends something: a "new
// person" run that stopped for a while must not act after another run took over (L-4/R4). It returns false to stop.
func (s *SCIM) offboard(ctx context.Context, email, trigger string, block bool, live func(step string) bool) OffboardingRecord {
	rec := OffboardingRecord{Email: email, At: s.now(), Trigger: trigger, Grants: []GrantResult{}, CompleteSuccess: true}
	if s.Keys != nil {
		if person, _, err := s.Keys.CurrentPerson(ctx, email); err != nil {
			slog.Warn("offboarding: the person of the address was not read", "email", email, "err", err)
		} else {
			rec.Person = person
		}
	}
	if reserved(email, "offboard") { // nothing is changed, and nothing is retried
		rec.CompleteSuccess = false
		return rec
	}
	stop := func(step string) bool {
		if live == nil || live(step) {
			return false
		}
		rec.CompleteSuccess = false
		s.saveRecord(ctx, rec)
		return true
	}
	if stop("grants") {
		return rec
	}
	// A grant is identified by its connection and stored revision, so a new one stored by a connection callback between
	// this step and OffboardKeys is told apart and revoked after the keys (under the key lock).
	handled := map[string]bool{}
	grantKey := func(g *Grant) string { return g.Connection + "\x00" + g.Revision }
	revokeOne := func(g *Grant) {
		revoked, err := s.Conns.Revoke(ctx, g)
		res := GrantResult{Connection: g.Connection, RevokedAtProvider: revoked}
		if err != nil {
			res.Error = err.Error()
			rec.CompleteSuccess = false
		}
		rec.Grants = append(rec.Grants, res)
		slog.Info("offboarding: grant", "email", email, "connection", g.Connection, "revokedAtProvider", revoked, "err", res.Error)
	}
	grants, err := s.Conns.Store.ListAny(ctx, email)
	if err != nil {
		slog.Error("offboarding: list grants", "email", email, "err", err)
		rec.CompleteSuccess = false
	}
	for _, g := range grants {
		if stop("grants") {
			return rec
		}
		handled[grantKey(g)] = true
		revokeOne(g)
	}
	if stop("sessions") {
		return rec
	}
	if s.Sessions != nil {
		if s.Keys != nil {
			var ended int
			err := s.Keys.WithDecisionFence(ctx, func() error {
				ended = s.Sessions.RevokeUser(email)
				return nil
			})
			if err != nil {
				rec.CompleteSuccess = false
				s.saveRecord(ctx, rec)
				return rec
			}
			rec.SessionsEnded = ended
		} else {
			if err := checkDecisionFence(ctx); err != nil {
				rec.CompleteSuccess = false
				s.saveRecord(ctx, rec)
				return rec
			}
			rec.SessionsEnded = s.Sessions.RevokeUser(email)
		}
	}
	if block {
		if stop("block") {
			return rec
		}
		emailOK, blockErr := s.setBlocked(ctx, email, true)
		if emailOK {
			rec.GatewayBlocked = true
		}
		if blockErr != nil {
			slog.Error("offboarding: block gateway tokens", "email", email, "err", blockErr)
			rec.CompleteSuccess = false
		}
	}
	if s.Keys != nil { // after the block, which alone already stops keys at the gateway
		if stop("keys") {
			return rec
		}
		n, err := s.Keys.OffboardKeys(ctx, email, trigger)
		rec.KeysDeleted = n
		if err != nil {
			slog.Error("offboarding: keys", "email", email, "err", err)
			rec.KeysError, rec.CompleteSuccess = err.Error(), false
			rec.keysUnusable = errors.Is(err, ErrBadInput)
		}
		// A callback that stored a grant after the grant step (before OffboardKeys set the offboarded flag) is still here:
		// list and revoke grants again under the key lock, so no callback can store one in between.
		if s.Conns != nil && s.Keys != nil {
			if stop("grants") {
				return rec
			}
			if err := s.Keys.withKeyLock(func() error {
				again, lerr := s.Conns.Store.ListAny(ctx, email)
				if lerr != nil {
					return lerr
				}
				for _, g := range again {
					if handled[grantKey(g)] {
						continue
					}
					handled[grantKey(g)] = true
					revokeOne(g)
				}
				return nil
			}); err != nil {
				slog.Error("offboarding: list or revoke later grants", "email", email, "err", err)
				rec.CompleteSuccess = false
			}
		}
		// Exposure rule: the service account keys this person issued stop within serviceAccounts.exposureDays.
		if stop("exposure") {
			return rec
		}
		n, err = s.Keys.ExposeIssuedBy(ctx, email, trigger)
		rec.KeysExposed = n
		if err != nil {
			slog.Error("offboarding: expose service account keys", "email", email, "err", err)
			rec.KeysError, rec.CompleteSuccess = strings.TrimPrefix(rec.KeysError+"; "+err.Error(), "; "), false
			rec.keysUnusable = rec.keysUnusable && errors.Is(err, ErrBadInput)
		}
	}
	if s.Keys != nil { // agents: stopped with the state machine, after the keys
		if stop("agents") {
			return rec
		}
		requested, stopped, orphaned, err := s.Keys.OffboardAgents(ctx, email, trigger)
		rec.AgentsStopRequested, rec.AgentsStopped, rec.AgentsOrphaned = requested, stopped, orphaned
		if err != nil && !errors.Is(err, ErrBadInput) {
			slog.Error("offboarding: agents", "email", email, "err", err)
			rec.KeysError, rec.CompleteSuccess = strings.TrimPrefix(rec.KeysError+"; "+err.Error(), "; "), false
			rec.keysUnusable = false
		}
	}
	s.saveRecord(ctx, rec)
	slog.Info("offboarding: done", "email", email, "trigger", trigger, "grants", len(rec.Grants), "sessionsEnded", rec.SessionsEnded, "complete", rec.CompleteSuccess)
	return rec
}

// setBlocked adds or removes the email in the ConfigMap the controller turns into a gateway Deny rule,
// so tokens the identity provider already issued stop working now rather than when they expire. When it
// blocks the person it also writes data.sessionsBefore (unix seconds, never lowered): open console sessions
// signed in at or before that time are void, also after a later reactivation. Both entries are changed on
// the ConfigMap read with its resourceVersion and RetryOnConflict re-reads the list, so a concurrent edit
// of data.emails is not lost. It returns whether the emails entry is in the requested state and any error
// after the emails write (a mark that could not be parsed leaves the mark entry as it is).
func (s *SCIM) setBlocked(ctx context.Context, email string, blocked bool) (bool, error) {
	if reserved(email, "block") {
		return false, nil
	}
	who := scimEmail(email)
	emailOK := false
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		emailOK = false
		var cm corev1.ConfigMap
		err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: OffboardedConfigMap}, &cm)
		create := apierrors.IsNotFound(err)
		if err != nil && !create {
			return err
		}
		if create {
			cm = corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: s.Namespace,
				Labels: map[string]string{"app.kubernetes.io/managed-by": "ambit-console"}}}
		}
		var emails []string
		if raw := cm.Data[offboardedEmailsKey]; raw != "" {
			if err := json.Unmarshal([]byte(raw), &emails); err != nil {
				return fmt.Errorf("%s: data.%s: %w", OffboardedConfigMap, offboardedEmailsKey, err) // never replace an unreadable list
			}
		}
		present := false
		keep := []string{}
		for _, e := range emails {
			if scimEmail(e) == who {
				present = true
			} else {
				keep = append(keep, e)
			}
		}
		marks := map[string]int64{}
		var marksErr error
		if raw := cm.Data[offboardedSessionsBeforeKey]; raw != "" {
			marks, marksErr = decodeSessionsBefore(raw)
		}
		if !blocked && marksErr != nil {
			return marksErr // validate the mark before removing the email: a failed reactivation keeps the gateway block
		}
		emailChanged := present != blocked
		markChanged := false
		if blocked && marksErr == nil {
			now := s.now().Unix()
			if at, ok := marks[who]; !ok || (emailChanged && at < now) {
				marks[who] = now
				markChanged = true
			}
		}
		if emailChanged || markChanged {
			if err := checkDecisionFence(ctx); err != nil {
				return err
			}
			if cm.Data == nil {
				cm.Data = map[string]string{}
			}
			if emailChanged {
				if blocked {
					keep = append(keep, who)
				}
				sort.Strings(keep)
				b, _ := json.Marshal(keep)
				cm.Data[offboardedEmailsKey] = string(b)
			}
			if markChanged {
				b, _ := json.Marshal(marks)
				cm.Data[offboardedSessionsBeforeKey] = string(b)
			}
			if create {
				if err := s.Client.Create(ctx, &cm); apierrors.IsAlreadyExists(err) {
					return apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, cm.Name, err) // retry as an update
				} else if err != nil {
					return err
				}
			} else if err := s.Client.Update(ctx, &cm); err != nil {
				return err
			}
		}
		emailOK = true // the email is in the requested state (written now or already so)
		if marksErr != nil {
			return marksErr // emails is written (or already right); the mark entry is left as it is; record incomplete
		}
		return nil
	})
	return emailOK, err
}

// carryGrants adds the grants of this person's earlier incomplete attempts (newer than their last complete
// record; not those of another holder of the address) to rec, so a retry's record still shows what the first attempt revoked.
func (s *SCIM) carryGrants(ctx context.Context, rec *OffboardingRecord) {
	var l corev1.SecretList
	if err := s.Client.List(ctx, &l, client.InNamespace(s.store().Namespace), client.MatchingLabels{recordLabel: "true", grantUserLabel: userHash(rec.Email)}); err != nil {
		slog.Error("offboarding: read earlier records", "email", rec.Email, "err", err)
		return
	}
	var prior []OffboardingRecord
	var lastComplete time.Time
	for i := range l.Items {
		plain, err := s.store().open(l.Items[i].Data["record"])
		var p OffboardingRecord
		if err != nil || json.Unmarshal(plain, &p) != nil {
			continue
		}
		if p.Person != "" && p.Person != rec.Person { // an earlier holder of the address
			continue
		}
		if p.CompleteSuccess && p.At.After(lastComplete) {
			lastComplete = p.At
		}
		prior = append(prior, p)
	}
	have := map[string]bool{}
	for _, g := range rec.Grants {
		have[g.Connection] = true
	}
	for _, p := range prior {
		if p.CompleteSuccess || !p.At.After(lastComplete) {
			continue
		}
		for _, g := range p.Grants {
			if !have[g.Connection] {
				have[g.Connection] = true
				rec.Grants = append(rec.Grants, g)
			}
		}
	}
}

func (s *SCIM) saveRecord(ctx context.Context, rec OffboardingRecord) {
	s.carryGrants(ctx, &rec)
	plain, _ := json.Marshal(rec)
	sealed, err := s.store().seal(plain)
	if err == nil {
		name := fmt.Sprintf("offboarding-%s-%d", userHash(rec.Email)[:12], rec.At.Unix())
		sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: s.store().Namespace,
			Labels: map[string]string{recordLabel: "true", grantUserLabel: userHash(rec.Email)}}, Data: map[string][]byte{"record": sealed}}
		err = s.Client.Create(ctx, sec)
		if apierrors.IsAlreadyExists(err) { // a retry in the same second supersedes the earlier attempt
			var cur corev1.Secret
			if err = s.Client.Get(ctx, client.ObjectKeyFromObject(sec), &cur); err == nil {
				cur.Data = sec.Data
				err = s.Client.Update(ctx, &cur)
			}
		}
	}
	if err != nil {
		slog.Error("offboarding: save record", "email", rec.Email, "err", err)
	}
}

// Records returns offboarding records, newest first.
func (s *SCIM) Records(ctx context.Context) ([]OffboardingRecord, error) {
	var l corev1.SecretList
	if err := s.Client.List(ctx, &l, client.InNamespace(s.store().Namespace), client.MatchingLabels{recordLabel: "true"}); err != nil {
		return nil, err
	}
	out := []OffboardingRecord{}
	for i := range l.Items {
		plain, err := s.store().open(l.Items[i].Data["record"])
		if err != nil {
			return nil, err
		}
		var rec OffboardingRecord
		if json.Unmarshal(plain, &rec) == nil {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out, nil
}
