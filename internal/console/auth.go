package console

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/craftsman-apps/ambit/internal/identity"
	"github.com/craftsman-apps/ambit/internal/refusal"
	"golang.org/x/oauth2"
)

type AuthConfig struct {
	Issuer string // Dex issuer, e.g. http://console.localtest.me:8080/dex
	// InternalIssuer is Dex's in-cluster URL, e.g. http://ambit-dex:5556/dex. When set, the console reaches
	// Dex there (discovery, code exchange, keys); the browser and the tokens still use Issuer. The public
	// URL may not resolve inside the cluster: on kind it is 127.0.0.1, the pod itself.
	InternalIssuer string
	ClientID       string
	ClientSecret   string
	PublicURL      string // console URL; the callback is PublicURL + /auth/callback
	SessionKey     []byte
	SessionTTL     time.Duration
	Sessions       *SessionStore                        // optional; a new one is created when nil
	OnSignIn       func(ctx context.Context, s Session) // called after a verified sign-in; errors are its own to log
	// TokenMayLackAuthTime is true when the identity provider is this install's own Dex. Dex v2.45 sends no auth_time and ignores max_age, so a
	// token without auth_time is accepted for a step-up there (the console measured the time itself, see stepUp); with another provider it is
	// refused. The chart does not offer it as a setting, and a token that has an auth_time is always checked against it.
	TokenMayLackAuthTime bool
	// Offboarding is the cached offboarding list (data.emails and data.sessionsBefore) that every signed-in request
	// checks; nil leaves open sessions unchecked (tests of other parts). Set by the console server.
	Offboarding *OffboardingCache
	// ConnectorIssuers maps the ID of a Dex connector of type oidc, whose user ID is the provider's own sub, to the issuer of that
	// provider (the chart renders it from sso.connectors into AMBIT_DEX_CONNECTOR_ISSUERS). Such a connector gives the same
	// account source as ambit-auth's sign-in at that issuer; every other connector's source is dex:<connector ID>.
	ConnectorIssuers map[string]string
}

type Auth struct {
	Sessions *SessionStore
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
	codec    Codec
	ttl      time.Duration
	secure   bool
	onSignIn func(ctx context.Context, s Session)
	// authTimeOptional is AuthConfig.TokenMayLackAuthTime. now is the clock (nil: time.Now); tests replace it.
	authTimeOptional bool
	now              func() time.Time
	// onRefused records a refused sign-in (set by the console server; nil in tests of the sign-in alone).
	onRefused func(*http.Request, refusal.Event)
	// offboarded says whether the person is on the offboarding list (set by the console server). An error means the list cannot be read.
	offboarded func(ctx context.Context, email string) (bool, error)
	// offboarding checks open sessions against the offboarding list and the per-person void marks.
	offboarding *OffboardingCache
	// bind is KeyService.BindPerson (set by the console server): the one place that binds the address to the account. nil in tests of
	// the sign-in alone: such a session has no person.
	bind             func(ctx context.Context, email string, id SignInIdentity, via string) (string, error)
	connectorIssuers map[string]string
}

// loginTx is kept in a short-lived signed cookie between /auth/login and /auth/callback.
type loginTx struct {
	State, Nonce, Verifier string
	Exp                    int64
	// StepUp marks a fresh sign-in asked by a signed-in admin (capture_stepup.go); At is its start (unix seconds) and Return where to go after.
	StepUp  bool
	At      int64
	Return  string
	Session string // the session that asked for the step-up: only that session is made fresh
}

func (a *Auth) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func NewAuth(ctx context.Context, c AuthConfig) (*Auth, error) {
	p, err := provider(ctx, c.Issuer, c.InternalIssuer)
	if err != nil {
		return nil, err
	}
	store := c.Sessions
	if store == nil {
		store = NewSessionStore()
	}
	a := &Auth{
		Sessions: store,
		oauth: oauth2.Config{
			ClientID: c.ClientID, ClientSecret: c.ClientSecret, Endpoint: p.Endpoint(),
			RedirectURL: strings.TrimSuffix(c.PublicURL, "/") + "/auth/callback",
			Scopes:      []string{oidc.ScopeOpenID, "email", "profile", "groups", "federated:id"},
		},
		verifier: p.Verifier(&oidc.Config{ClientID: c.ClientID}),
		codec:    Codec{Key: c.SessionKey},
		ttl:      c.SessionTTL,
		secure:   strings.HasPrefix(c.PublicURL, "https://"),
		onSignIn: c.OnSignIn, authTimeOptional: c.TokenMayLackAuthTime, offboarding: c.Offboarding, connectorIssuers: c.ConnectorIssuers,
	}
	a.bindOffboarding()
	return a, nil
}

// bindOffboarding makes a readable offboarding snapshot end the idle stored sessions of the people it blocks.
func (a *Auth) bindOffboarding() {
	if a.offboarding == nil || a.Sessions == nil {
		return
	}
	a.offboarding.onSnapshot = func(list offboardingList) {
		a.Sessions.EndWhere(func(email string, signedIn int64) bool { return list.blocks(email, signedIn) })
	}
}

func provider(ctx context.Context, issuer, internal string) (*oidc.Provider, error) {
	if internal == "" {
		p, err := oidc.NewProvider(ctx, issuer)
		if err != nil {
			return nil, fmt.Errorf("oidc discovery at %s: %w", issuer, err)
		}
		return p, nil
	}
	// Discovery comes from the internal URL. InsecureIssuerURLContext turns off go-oidc's issuer check, so
	// the discovered issuer is compared with the public one here.
	d, err := oidc.NewProvider(oidc.InsecureIssuerURLContext(ctx, issuer), internal)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery at %s (issuer %s): %w", internal, issuer, err)
	}
	var m struct {
		Issuer   string   `json:"issuer"`
		Auth     string   `json:"authorization_endpoint"`
		Token    string   `json:"token_endpoint"`
		Keys     string   `json:"jwks_uri"`
		UserInfo string   `json:"userinfo_endpoint"`
		Algs     []string `json:"id_token_signing_alg_values_supported"`
	}
	if err := d.Claims(&m); err != nil {
		return nil, fmt.Errorf("oidc discovery at %s: %w", internal, err)
	}
	if m.Issuer != issuer {
		return nil, fmt.Errorf("oidc discovery at %s names issuer %q, want %q", internal, m.Issuer, issuer)
	}
	// Server-to-server endpoints move to the internal URL; the sign-in page stays public for the browser.
	in := func(u string) string {
		if rest, ok := strings.CutPrefix(u, issuer); ok {
			return internal + rest
		}
		return u
	}
	return (&oidc.ProviderConfig{IssuerURL: issuer, AuthURL: m.Auth, TokenURL: in(m.Token),
		JWKSURL: in(m.Keys), UserInfoURL: in(m.UserInfo), Algorithms: m.Algs}).NewProvider(ctx), nil
}

func randomString() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (a *Auth) cookie(name, value string, maxAge int, path string) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: path, MaxAge: maxAge,
		HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode}
}

// Login starts the authorization code flow with PKCE. ?connector=local skips Dex's chooser.
func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	now := a.clock()
	tx := loginTx{State: randomString(), Nonce: randomString(), Verifier: oauth2.GenerateVerifier(), Exp: now.Add(10 * time.Minute).Unix()}
	opts := []oauth2.AuthCodeOption{oidc.Nonce(tx.Nonce), oauth2.S256ChallengeOption(tx.Verifier)}
	if r.URL.Query().Get("stepup") == "1" { // a fresh sign-in of the admin who is signed in (capture_stepup.go); without a session it is an ordinary sign-in
		if cur, ok := a.Current(r); ok {
			tx.StepUp, tx.At, tx.Exp, tx.Return, tx.Session = true, now.Unix(), now.Add(StepUpWindow).Unix(), safeReturn(r.URL.Query().Get("return")), cur.ID
			opts = append(opts, oauth2.SetAuthURLParam("max_age", strconv.Itoa(int(StepUpWindow/time.Second))), oauth2.SetAuthURLParam("prompt", "login"))
		}
	}
	http.SetCookie(w, a.cookie(txCookie, a.codec.Encode(tx), int(time.Until(time.Unix(tx.Exp, 0)).Seconds())+1, "/auth"))
	if c := r.URL.Query().Get("connector"); c != "" {
		opts = append(opts, oauth2.SetAuthURLParam("connector_id", c))
	}
	http.Redirect(w, r, a.oauth.AuthCodeURL(tx.State, opts...), http.StatusFound)
}

func (a *Auth) Callback(w http.ResponseWriter, r *http.Request) {
	fail := func(reason, msg string, err error) { // reason is the fixed word of the record; msg is for the person
		if a.onRefused != nil {
			a.onRefused(r, refusal.Event{Area: refusal.ConsoleSignIn, Reason: reason, Status: http.StatusBadRequest})
		}
		slog.Warn("sign-in failed", "reason", msg, "err", err)
		http.Error(w, "Sign-in failed: "+msg+". Start again from /login.", http.StatusBadRequest)
	}
	ck, err := r.Cookie(txCookie)
	if err != nil {
		fail("no-sign-in", "no sign-in in progress", err)
		return
	}
	var tx loginTx
	if err := a.codec.Decode(ck.Value, &tx); err != nil || a.clock().Unix() > tx.Exp {
		fail("sign-in-expired", "sign-in expired", err)
		return
	}
	http.SetCookie(w, a.cookie(txCookie, "", -1, "/auth"))
	if r.URL.Query().Get("state") != tx.State {
		fail("state-mismatch", "state mismatch", nil)
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		fail("idp-error", "identity provider returned "+e, nil)
		return
	}
	tok, err := a.oauth.Exchange(r.Context(), r.URL.Query().Get("code"), oauth2.VerifierOption(tx.Verifier))
	if err != nil {
		// The library puts the provider's answer into its error, and the answer may repeat what it got.
		said := redact(err.Error(), r.URL.Query().Get("code"), tx.Verifier)
		fail("idp-exchange", "code exchange", errors.New(redactClient(said, a.oauth.ClientID, a.oauth.ClientSecret)))
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := a.verifier.Verify(r.Context(), raw)
	if err != nil {
		fail("id-token-invalid", "ID token invalid", err)
		return
	}
	if idt.Nonce != tx.Nonce {
		fail("nonce-mismatch", "nonce mismatch", nil)
		return
	}
	var cl struct {
		AuthTime      int64    `json:"auth_time"` // 0 when the token has none (Dex sends none)
		Email         string   `json:"email"`
		EmailVerified any      `json:"email_verified"` // only the boolean true counts: a missing or other value is not verified
		Name          string   `json:"name"`
		Groups        []string `json:"groups"`
		Federated     struct {
			ConnectorID string `json:"connector_id"`
			UserID      string `json:"user_id"`
		} `json:"federated_claims"`
	}
	if err := idt.Claims(&cl); err != nil || cl.Email == "" {
		fail("no-email", "ID token has no email", err)
		return
	}
	if cl.EmailVerified != true { // the address is only a claim of the identity provider: it is not written as the person
		slog.Warn("sign-in refused: email not verified", "connector", cl.Federated.ConnectorID)
		if a.onRefused != nil {
			a.onRefused(r, refusal.Event{Area: refusal.ConsoleSignIn, Reason: "email-unverified", Status: http.StatusForbidden})
		}
		http.Error(w, "Sign-in refused: your identity provider did not say that your email address is verified.", http.StatusForbidden)
		return
	}
	if identity.IsService(cl.Email) { // guard 2: only a service account's key may carry this domain
		slog.Warn("sign-in refused: reserved address", "email", cl.Email, "connector", cl.Federated.ConnectorID)
		if a.onRefused != nil { // the address is only a claim of the identity provider: it is not written as the person
			a.onRefused(r, refusal.Event{Area: refusal.ConsoleSignIn, Reason: "service-domain", Status: http.StatusForbidden})
		}
		http.Error(w, "Sign-in refused: this address is reserved for service accounts.", http.StatusForbidden)
		return
	}
	boot := cl.Federated.ConnectorID == "local" && cl.Email == BootstrapEmail
	// A person on the offboarding list does not get a session, and a list that cannot be read lets nobody in (the bootstrap
	// admin is not a person of the identity provider: it can never be on the list, and it is the way in when the cluster is unwell).
	if a.offboarded != nil && !boot {
		off, err := a.offboarded(r.Context(), cl.Email)
		if err != nil || off {
			reason := "offboarded"
			if err != nil {
				reason = "deny-unreadable"
				slog.Error("sign-in: the offboarding list is not readable", "err", err)
			}
			if a.onRefused != nil { // the address matched the list: it names the person who was offboarded
				ev := refusal.Event{Area: refusal.ConsoleSignIn, Reason: reason, Status: http.StatusForbidden}
				if off {
					ev.Actor = cl.Email
				}
				a.onRefused(r, ev)
			}
			slog.Warn("sign-in refused", "reason", reason, "email", cl.Email)
			http.Error(w, "Sign-in refused: this account cannot sign in.", http.StatusForbidden)
			return
		}
	}
	if tx.StepUp {
		a.finishStepUp(w, r, tx, idt.Subject, cl.Email, roleFor(cl.Federated.ConnectorID, cl.Email, cl.Groups), cl.AuthTime)
		return
	}
	// The last check: bind the address to the account that signed in. Every check above (signature, issuer, nonce, audience, expiry,
	// verified email, service domain, offboarding list) has passed, so a refused sign-in never holds an address.
	person := ""
	if a.bind != nil {
		id, ok := signInIdentity(a.connectorIssuers, cl.Federated.ConnectorID, cl.Federated.UserID)
		if !ok { // Dex always sends federated_claims; a token without them cannot be compared with the account of the address
			fail("no-federated-claims", "ID token has no account", nil)
			return
		}
		var err error
		if person, err = a.bind(r.Context(), cl.Email, id, ViaConsole); err != nil {
			a.refuseBind(w, r, cl.Email, err)
			return
		}
	}
	now := a.clock()
	s := Session{ID: randomString(), Sub: idt.Subject, Email: cl.Email, Name: cl.Name, Groups: cl.Groups, Bootstrap: boot, Person: person,
		Role: roleFor(cl.Federated.ConnectorID, cl.Email, cl.Groups), Exp: now.Add(a.ttl).Unix(), SignedIn: now.Unix()}
	a.Sessions.AddSession(s)
	// The sign-in just made is a fresh sign-in, unless the identity provider says the person authenticated earlier (a silent sign-in).
	a.Sessions.SetFresh(s.ID, signInTime(now, cl.AuthTime))
	http.SetCookie(w, a.cookie(SessionCookie, a.codec.Encode(s), int(a.ttl.Seconds()), "/"))
	slog.Info("signed in", "email", s.Email, "role", s.Role, "connector", cl.Federated.ConnectorID)
	if a.onSignIn != nil { // the hook is called in line; it must not block (the console's hook starts a goroutine)
		a.onSignIn(context.WithoutCancel(r.Context()), s)
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

// signInIdentity is the account of a console sign-in: the upstream issuer and the provider's own account ID for a connector in the
// map (so a Dex connector for issuer X and ambit-auth signing in at X give one identity), else dex:<connector ID> and the user ID
// that Dex's connector gave. ok is false when the token named no connector or no user.
func signInIdentity(issuers map[string]string, connectorID, userID string) (SignInIdentity, bool) {
	if connectorID == "" || userID == "" {
		return SignInIdentity{}, false
	}
	if iss := issuers[connectorID]; iss != "" {
		return SignInIdentity{Source: NormalizeSource(iss), Subject: userID}, true // M-1c: a trailing slash is not another source
	}
	return SignInIdentity{Source: "dex:" + connectorID, Subject: userID}, true
}

// refuseBind answers a sign-in that BindPerson did not let in. A refused address gets the sentence of the hold and a refusal record;
// anything else (no key Lease, an unreadable record) is a 503: the sign-in is not allowed when the account cannot be checked.
func (a *Auth) refuseBind(w http.ResponseWriter, r *http.Request, email string, err error) {
	reason := ""
	switch {
	case errors.Is(err, ErrAddressReused):
		reason = "address-reused"
	case errors.Is(err, ErrAddressHeld):
		reason = "address-held"
	}
	if reason == "" {
		slog.Error("sign-in: the address could not be bound to the account", "email", email, "err", err)
		if a.onRefused != nil {
			a.onRefused(r, refusal.Event{Area: refusal.ConsoleSignIn, Reason: "person-unavailable", Actor: email, Status: http.StatusServiceUnavailable})
		}
		http.Error(w, SignInUnavailableText, http.StatusServiceUnavailable)
		return
	}
	slog.Warn("sign-in refused", "reason", reason, "email", email)
	if a.onRefused != nil {
		a.onRefused(r, refusal.Event{Area: refusal.ConsoleSignIn, Reason: reason, Actor: email, Status: http.StatusForbidden})
	}
	// The login page shows the sentence of the hold in its plain layout and the person can start again from there.
	http.Redirect(w, r, "/login?error="+url.QueryEscape(reason), http.StatusSeeOther)
}

func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "Use POST to sign out.", http.StatusMethodNotAllowed)
		return
	}
	// Remove the stored session whenever the cookie's signature is valid, whatever the offboarding check says: a
	// person must be able to sign out while the list cannot be read.
	if ck, err := r.Cookie(SessionCookie); err == nil {
		var s Session
		if a.codec.Decode(ck.Value, &s) == nil {
			a.Sessions.Remove(s.ID)
		}
	}
	http.SetCookie(w, a.cookie(SessionCookie, "", -1, "/"))
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// Current returns the signed-in session, or false if there is none, it expired, or the person was offboarded or
// their session predates their void mark.
func (a *Auth) Current(r *http.Request) (Session, bool) {
	var s Session
	ck, err := r.Cookie(SessionCookie)
	if err != nil || a.codec.Decode(ck.Value, &s) != nil || time.Now().Unix() > s.Exp || !a.Sessions.Valid(s.ID) || identity.IsService(s.Email) {
		return Session{}, false
	}
	if !a.SessionAllowed(r.Context(), s) {
		return Session{}, false
	}
	// The offboarding check may refresh the list (a GET of up to 5 seconds): a session revoked or expired during it
	// is refused.
	if time.Now().Unix() > s.Exp || !a.Sessions.Valid(s.ID) {
		return Session{}, false
	}
	return s, true
}

// SessionAllowed reports whether a live session is still allowed by the offboarding list and the void marks. A
// session refused because the person is on the list or signed in at or before their void mark is removed from the
// session store, so it must sign in again. A list that is not readable refuses everyone except the bootstrap admin
// without ending the session in the store.
func (a *Auth) SessionAllowed(ctx context.Context, s Session) bool {
	if a.offboarding == nil || s.Bootstrap {
		return true
	}
	switch a.offboarding.Check(ctx, s.Email, s.SignedIn, s.Bootstrap) {
	case sessionAllowed:
		return true
	case sessionBlocked:
		a.Sessions.Remove(s.ID)
		return false
	default:
		return false
	}
}
