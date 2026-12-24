package console

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"golang.org/x/oauth2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Connections lets users connect SaaS apps with their own accounts (journeys U1, U4) and gives the
// gateway each user's token through the broker. Grants never leave the console except as the
// Authorization header of that user's own requests.
type Connections struct {
	Client    client.Client // Connection objects in Namespace
	Namespace string
	Store     *GrantStore // grants and Connection client secrets, in Store.Namespace
	// Keys is the key service of the console: the migration window of the grants and accounts (nil in tests of the
	// store alone: the window is then closed, fail closed).
	Keys      *KeyService
	PublicURL string
	Codec     Codec // signs the short-lived OAuth state cookie
	HTTP      *http.Client
	Now       func() time.Time

	locksMu sync.Mutex
	locks   map[string]*sync.Mutex // one per grant: its renewals and revocation never interleave (single console replica)

	stylesMu sync.Mutex
	styles   map[string]authStyle // client authentication that worked, per (Connection, client ID, secret)
}

const connCookie = "ambit_connect"

type ConnectionView struct {
	Name        string    `json:"name"`
	DisplayName string    `json:"displayName"`
	State       string    `json:"state"` // "not-connected", "connected" or "broken"
	Error       string    `json:"error,omitempty"`
	ConnectedAt time.Time `json:"connectedAt,omitzero"`
	CheckedAt   time.Time `json:"checkedAt,omitzero"`
	Revocable   bool      `json:"revocable"`
	ConnectURL  string    `json:"connectURL"`
	Servers     []string  `json:"servers"` // MCP servers that use this connection
}

func (c *Connections) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Connections) windowOpen(ctx context.Context) (bool, error) {
	if c.Keys == nil {
		return false, nil
	}
	return c.Keys.migrationWindowOpen(ctx)
}

// legacyAllowed says whether legacy grants (no person) count for this bound person: the migration window is open and the
// address's binding is the eligible first bind inside the window (M2/M3). A replacement person never uses legacy grants.
func (c *Connections) legacyAllowed(ctx context.Context, email, person string) (bool, error) {
	if c.Keys == nil {
		return false, nil
	}
	return c.Keys.legacyAllowed(ctx, email, person)
}

func (c *Connections) connectURL(name string) string {
	return strings.TrimSuffix(c.PublicURL, "/") + "/connections/" + url.PathEscape(name) + "/connect"
}

func (c *Connections) connection(ctx context.Context, name string) (*v1.Connection, error) {
	var conn v1.Connection
	if err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: name}, &conn); err != nil {
		return nil, err
	}
	return &conn, nil
}

// oauthConfig reads the app's client secret from the grants namespace, the only place the console
// may read Secrets freely.
func (c *Connections) oauthConfig(ctx context.Context, conn *v1.Connection) (*oauth2.Config, error) {
	var sec corev1.Secret
	if err := c.Store.Client.Get(ctx, client.ObjectKey{Namespace: c.Store.Namespace, Name: conn.Spec.ClientSecretRef.Name}, &sec); err != nil {
		return nil, fmt.Errorf("client secret %s/%s: %w", c.Store.Namespace, conn.Spec.ClientSecretRef.Name, err)
	}
	return &oauth2.Config{ClientID: conn.Spec.ClientID, ClientSecret: string(sec.Data["clientSecret"]),
		Endpoint:    oauth2.Endpoint{AuthURL: conn.Spec.AuthorizationURL, TokenURL: conn.Spec.TokenURL},
		RedirectURL: strings.TrimSuffix(c.PublicURL, "/") + "/connections/callback", Scopes: conn.Spec.Scopes}, nil
}

func (c *Connections) register(mux *http.ServeMux, auth *Auth) {
	signedIn := func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			s, ok := auth.Current(r)
			if !ok {
				if strings.HasPrefix(r.URL.Path, "/api/") {
					writeErr(w, http.StatusUnauthorized, "not signed in")
				} else {
					http.Redirect(w, r, "/login", http.StatusFound)
				}
				return
			}
			h(w, r, s)
		}
	}
	mux.HandleFunc("GET /api/connections", signedIn(c.list))
	mux.HandleFunc("DELETE /api/connections/{name}", signedIn(c.disconnect))
	mux.HandleFunc("POST /api/connections/check", signedIn(func(w http.ResponseWriter, r *http.Request, s Session) {
		if s.Role != RoleAdmin {
			writeErr(w, http.StatusForbidden, "only admins can start a check")
			return
		}
		n, broken := c.CheckAll(r.Context(), true)
		writeJSON(w, http.StatusOK, map[string]int{"checked": n, "broken": broken})
	}))
	mux.HandleFunc("GET /connections/{name}/connect", signedIn(c.start))
	mux.HandleFunc("GET /connections/callback", signedIn(c.callback))
}

func (c *Connections) list(w http.ResponseWriter, r *http.Request, s Session) {
	var conns v1.ConnectionList
	if err := c.Client.List(r.Context(), &conns, client.InNamespace(c.Namespace)); err != nil {
		serverErr(w, err)
		return
	}
	var servers v1.ServerList
	if err := c.Client.List(r.Context(), &servers, client.InNamespace(c.Namespace)); err != nil {
		serverErr(w, err)
		return
	}
	legacy, err := c.legacyAllowed(r.Context(), s.Email, s.Person)
	if err != nil {
		serverErr(w, err)
		return
	}
	grants, err := c.Store.List(r.Context(), s.Email, s.Person, legacy)
	if err != nil {
		serverErr(w, err)
		return
	}
	out := []ConnectionView{}
	for _, conn := range conns.Items {
		v := ConnectionView{Name: conn.Name, DisplayName: conn.Spec.DisplayName, State: "not-connected",
			Revocable: conn.Spec.RevocationURL != "", ConnectURL: c.connectURL(conn.Name), Servers: []string{}}
		for _, g := range grants {
			if g.Connection == conn.Name {
				v.State, v.Error, v.ConnectedAt, v.CheckedAt = g.State, grantErrorFor(s, g.Error), g.ConnectedAt, g.CheckedAt
			}
		}
		for _, srv := range servers.Items {
			if srv.Spec.Connection == conn.Name {
				v.Servers = append(v.Servers, srv.Name)
			}
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, out)
}

var errAppChanged = errors.New("this app changed while you were connecting; connect again")

type connectState struct {
	State, Verifier, Connection string
	Exp                         int64
	// The signed-in session, person and address that started the flow; the callback refuses if the session or the address
	// changed meanwhile (another person signed in, the address was held or offboarded, the person changed).
	Session string
	Email   string
	Person  string
	// The configuration that started the flow; the callback refuses if any of it changed.
	ConnUID  string
	ConnGen  int64
	SecretRV string
}

func (c *Connections) secretRV(ctx context.Context, conn *v1.Connection) (string, error) {
	var sec corev1.Secret
	if err := c.Store.Client.Get(ctx, client.ObjectKey{Namespace: c.Store.Namespace, Name: conn.Spec.ClientSecretRef.Name}, &sec); err != nil {
		return "", err
	}
	return sec.ResourceVersion, nil
}

// snapshotMatches returns the Connection only if it is the one that started the flow, unchanged.
func (c *Connections) snapshotMatches(ctx context.Context, st connectState) (*v1.Connection, error) {
	conn, err := c.connection(ctx, st.Connection)
	if err != nil {
		return nil, err
	}
	rv, err := c.secretRV(ctx, conn)
	if err != nil {
		return nil, err
	}
	if string(conn.UID) != st.ConnUID || conn.Generation != st.ConnGen || rv != st.SecretRV {
		return nil, errAppChanged
	}
	return conn, nil
}

// start sends the user to the provider to approve access (authorization code with PKCE).
func (c *Connections) start(w http.ResponseWriter, r *http.Request, s Session) {
	conn, err := c.connection(r.Context(), r.PathValue("name"))
	if err != nil {
		http.Error(w, "no connection named "+r.PathValue("name"), http.StatusNotFound)
		return
	}
	cfg, err := c.oauthConfig(r.Context(), conn)
	if err != nil {
		slog.Error("connection config", "connection", conn.Name, "err", err)
		http.Error(w, "this connection is not set up completely; ask an admin", http.StatusInternalServerError)
		return
	}
	rv, err := c.secretRV(r.Context(), conn)
	if err != nil {
		slog.Error("connection secret", "connection", conn.Name, "err", err)
		http.Error(w, "this connection is not set up completely; ask an admin", http.StatusInternalServerError)
		return
	}
	st := connectState{State: randomString(), Verifier: oauth2.GenerateVerifier(), Connection: conn.Name, Exp: c.now().Add(10 * time.Minute).Unix(),
		Session: s.ID, Email: s.Email, Person: s.Person, ConnUID: string(conn.UID), ConnGen: conn.Generation, SecretRV: rv}
	http.SetCookie(w, &http.Cookie{Name: connCookie, Value: c.Codec.Encode(st), Path: "/connections/", HttpOnly: true,
		Secure: strings.HasPrefix(c.PublicURL, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: 600})
	opts := []oauth2.AuthCodeOption{oauth2.AccessTypeOffline, oauth2.S256ChallengeOption(st.Verifier)}
	if conn.Spec.Resource != "" {
		opts = append(opts, oauth2.SetAuthURLParam("resource", conn.Spec.Resource))
	}
	keys := make([]string, 0, len(conn.Spec.AuthorizeParams))
	for k := range conn.Spec.AuthorizeParams {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		opts = append(opts, oauth2.SetAuthURLParam(k, conn.Spec.AuthorizeParams[k]))
	}
	http.Redirect(w, r, cfg.AuthCodeURL(st.State, opts...), http.StatusFound)
}

func (c *Connections) callback(w http.ResponseWriter, r *http.Request, s Session) {
	ck, err := r.Cookie(connCookie)
	var st connectState
	if err == nil {
		err = c.Codec.Decode(ck.Value, &st)
	}
	if err != nil || st.State == "" || st.State != r.URL.Query().Get("state") || c.now().Unix() > st.Exp {
		http.Error(w, "this connect link expired or did not start here; start again from My connections", http.StatusBadRequest)
		return
	}
	if st.Session == "" || st.Session != s.ID || st.Email == "" || st.Email != s.Email || st.Person == "" || st.Person != s.Person {
		http.Error(w, "this connect link belongs to another sign-in; start again from My connections", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: connCookie, Value: "", Path: "/connections/", HttpOnly: true,
		Secure: strings.HasPrefix(c.PublicURL, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: -1})
	if e := r.URL.Query().Get("error"); e != "" {
		http.Redirect(w, r, "/connections?error="+url.QueryEscape(e), http.StatusFound)
		return
	}
	conn, err := c.snapshotMatches(r.Context(), st)
	if errors.Is(err, errAppChanged) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "the connection was removed", http.StatusNotFound)
		return
	}
	cfg, err := c.oauthConfig(r.Context(), conn)
	if err != nil {
		http.Error(w, "this connection is not set up completely; ask an admin", http.StatusInternalServerError)
		return
	}
	tok, err := c.tokenRequest(r.Context(), conn, cfg.ClientSecret, url.Values{"grant_type": {"authorization_code"},
		"code": {r.URL.Query().Get("code")}, "redirect_uri": {cfg.RedirectURL}, "code_verifier": {st.Verifier}})
	if err != nil {
		slog.Warn("connect: code exchange failed", "connection", conn.Name, "user", s.Email, "err", err)
		http.Redirect(w, r, "/connections?error="+url.QueryEscape("the provider refused the approval; try again"), http.StatusFound)
		return
	}
	now := c.now()
	g := &Grant{Email: st.Email, Person: st.Person, Connection: conn.Name, AccessToken: tok.AccessToken, RefreshToken: tok.RefreshToken,
		Expiry: tok.Expiry, State: grantConnectedState, ConnectedAt: now, CheckedAt: now,
		Resource: conn.Spec.Resource, ServerURL: conn.Spec.ServerURL}
	conflict := false
	put := func() error {
		unlock := c.lockGrant(g.Email, g.Connection) // a renewal holding the old grant must not save over the new one
		defer unlock()
		return c.Store.Put(r.Context(), g)
	}
	if c.Keys != nil {
		still, cerr := c.Keys.WithPersonStillCurrent(r.Context(), st.Email, st.Person, put)
		if cerr != nil {
			serverErr(w, cerr)
			return
		}
		if !still {
			conflict = true
		}
	} else if err = put(); err != nil {
		serverErr(w, err)
		return
	}
	if conflict {
		http.Error(w, "the address or its sign-in changed while you were connecting; start again from My connections", http.StatusConflict)
		return
	}
	slog.Info("connection added", "connection", conn.Name, "user", s.Email)
	http.Redirect(w, r, "/connections?connected="+url.QueryEscape(conn.Name), http.StatusFound)
}

// Revoke asks the provider to revoke the grant (RFC 7009), then forgets it. It reports whether the
// provider confirmed; offboarding (step 6) logs that answer as proof.
// Revoke ends a grant at its provider (in the provider's format, see revoke.go) and deletes Ambit's copy.
// It holds the connections lock throughout and re-reads the grant, so a renewal running at the same time
// cannot be overwritten or leave a newer token unrevoked. Errors never contain the grant's tokens.
func (c *Connections) Revoke(ctx context.Context, g *Grant) (bool, error) {
	revoked, _, err := c.revokeMatching(ctx, g, func(*Grant) bool { return true })
	return revoked, err
}

// revokeMatching revokes and deletes the grant only while accept says the stored grant is still the one to end (the
// repair of another person's grant). It returns whether the provider confirmed and whether the grant was deleted.
func (c *Connections) revokeMatching(ctx context.Context, g *Grant, accept func(*Grant) bool) (revoked, deleted bool, err error) {
	defer c.lockGrant(g.Email, g.Connection)()
	if err := checkDecisionFence(ctx); err != nil {
		return false, false, err
	}
	cur, rerr := c.Store.GetAny(ctx, g.Email, g.Connection)
	if rerr != nil {
		return false, false, rerr
	}
	if cur == nil || !accept(cur) {
		return false, false, nil
	}
	g = cur
	conn, err := c.connection(ctx, g.Connection)
	if err != nil && !apierrors.IsNotFound(err) {
		return false, false, fmt.Errorf("read connection %s: %w", g.Connection, err)
	}
	if err == nil && conn.Spec.RevocationURL != "" {
		cfg, err := c.oauthConfig(ctx, conn)
		if err != nil {
			return false, false, err
		}
		// Formats that send the access token need a current one: renew an expired token first. If renewal
		// fails, the old token is sent and the provider's refusal is reported.
		if revokesAccessToken(conn.Spec.RevocationURL) {
			if _, renewed, rerr := c.renewLocked(ctx, g, false); rerr == nil && renewed != nil && renewed.State == grantConnectedState {
				g = renewed
			}
		}
		fail := func(err error) (bool, bool, error) {
			return false, false, fmt.Errorf("revoke at %s: %s", conn.Spec.RevocationURL, redactTokens(err.Error(), g))
		}
		req, check, err := revocationRequest(ctx, conn.Spec.RevocationURL, cfg.ClientID, cfg.ClientSecret, g)
		if err != nil {
			return fail(err)
		}
		hc := c.HTTP
		if hc == nil {
			hc = &http.Client{Timeout: 10 * time.Second}
		}
		resp, err := hc.Do(req)
		if err != nil {
			return fail(err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if err := check(resp.StatusCode, body); err != nil {
			return fail(err)
		}
		revoked = true
	}
	if err := c.Store.Delete(ctx, g.Email, g.Connection); err != nil {
		return revoked, false, err
	}
	return revoked, true, nil
}

func (c *Connections) disconnect(w http.ResponseWriter, r *http.Request, s Session) {
	legacy, err := c.legacyAllowed(r.Context(), s.Email, s.Person)
	if err != nil {
		serverErr(w, err)
		return
	}
	g, err := c.Store.Get(r.Context(), s.Email, r.PathValue("name"), s.Person, legacy)
	if err != nil {
		serverErr(w, err)
		return
	}
	if g == nil {
		writeErr(w, http.StatusNotFound, "you have not connected "+r.PathValue("name"))
		return
	}
	// Revoke the grant that was read: if the person reconnected meanwhile it is the newer grant and this request refuses.
	// Eligibility is re-evaluated under the grant lock, and the stable revision tells a reconnect from the same grant.
	var legacyErr error
	revoked, deleted, err := c.revokeMatching(r.Context(), g, func(cur *Grant) bool {
		legacyNow, lerr := c.legacyAllowed(r.Context(), s.Email, s.Person)
		if lerr != nil {
			legacyErr = lerr
			return false
		}
		same := g.Revision != "" && cur.Revision == g.Revision
		if g.Revision == "" || cur.Revision == "" {
			same = cur.ConnectedAt.Equal(g.ConnectedAt)
		}
		return same && grantMatches(cur, s.Person, legacyNow)
	})
	if err != nil {
		msg := "the provider did not confirm the revocation, so the grant was kept"
		if seesAll(s) {
			msg += ": " + err.Error()
		} else {
			msg += ". Try again later, or ask an admin"
			slog.Warn("revocation not confirmed", "connection", g.Connection, "user", s.Email, "err", err)
		}
		writeErr(w, http.StatusBadGateway, msg)
		return
	}
	if !deleted {
		if legacyErr != nil {
			serverErr(w, legacyErr)
			return
		}
		writeErr(w, http.StatusConflict, "this app connection changed while you were disconnecting it; reload the page")
		return
	}
	slog.Info("connection removed", "connection", g.Connection, "user", s.Email, "revokedAtProvider", revoked)
	writeJSON(w, http.StatusOK, map[string]bool{"revokedAtProvider": revoked})
}

// Token returns a valid access token for the user's person, refreshing it when it is close to expiry: only the grant of
// person (or a legacy grant while the migration window is open) is used. A failed refresh marks the grant broken, so the
// user sees "reconnect" before their agent fails again.
func (c *Connections) Token(ctx context.Context, email, connName, person string) (string, *Grant, error) {
	legacy, err := c.legacyAllowed(ctx, email, person)
	if err != nil {
		return "", nil, err
	}
	return c.token(ctx, email, connName, func(g *Grant) bool { return grantMatches(g, person, legacy) })
}

// TokenAny returns a valid access token of the address by email when accept approves its grant (the broker's "external"
// tokens accept a legacy grant or one of the address's current person; the caller checks the address is not held first).
func (c *Connections) TokenAny(ctx context.Context, email, connName string, accept func(*Grant) bool) (string, *Grant, error) {
	return c.token(ctx, email, connName, accept)
}

func (c *Connections) token(ctx context.Context, email, connName string, accept func(*Grant) bool) (string, *Grant, error) {
	defer c.lockGrant(email, connName)()
	g, err := c.Store.GetAny(ctx, email, connName)
	if err != nil || g == nil || !accept(g) {
		return "", nil, err
	}
	return c.renewLocked(ctx, g, false)
}

// bindGrants runs update (which sets the Connection's serverURL) and gives every grant issued before it,
// for the same resource, that serverURL: those tokens were issued while the app had that one server. It
// holds the grants' locks throughout, so no renewal sees the bound Connection with an unbound grant.
func (c *Connections) bindGrants(ctx context.Context, conn *v1.Connection, serverURL string, update func() error) error {
	all, err := c.Store.ListAny(ctx, "")
	if err != nil {
		return err
	}
	var grants []*Grant
	for _, g := range all {
		if g.Connection == conn.Name {
			grants = append(grants, g)
		}
	}
	slices.SortFunc(grants, func(a, b *Grant) int { return strings.Compare(a.Email, b.Email) }) // one lock order for every bind
	for _, g := range grants {
		defer c.lockGrant(g.Email, g.Connection)()
	}
	if err := update(); err != nil {
		return err
	}
	for _, listed := range grants {
		g, err := c.Store.GetAny(ctx, listed.Email, listed.Connection)
		if err != nil {
			return err
		}
		if g == nil || g.ServerURL != "" || g.Resource != conn.Spec.Resource {
			continue
		}
		g.ServerURL = serverURL
		if err := c.Store.Put(ctx, g); err != nil {
			return err
		}
	}
	return nil
}

// lockGrant locks one grant and returns the unlock function.
// ponytail: the map keeps one small mutex per grant ever seen; prune it if grants number in the millions.
func (c *Connections) lockGrant(email, conn string) func() {
	c.locksMu.Lock()
	if c.locks == nil {
		c.locks = map[string]*sync.Mutex{}
	}
	k := email + "\x00" + conn
	m := c.locks[k]
	if m == nil {
		m = &sync.Mutex{}
		c.locks[k] = m
	}
	c.locksMu.Unlock()
	m.Lock()
	return m.Unlock
}

// renewLocked returns a usable access token for g, renewing it when needed (or always, with force). The
// caller holds the grant's lock (lockGrant), so renewal, revocation and consent changes never interleave.
func (c *Connections) renewLocked(ctx context.Context, g *Grant, force bool) (string, *Grant, error) {
	conn, err := c.connection(ctx, g.Connection)
	if apierrors.IsNotFound(err) {
		return "", nil, nil // a removed app hands out nothing
	} else if err != nil {
		return "", g, err
	}
	if g.State == grantBrokenState {
		return "", g, nil
	}
	if g.Resource != conn.Spec.Resource || g.ServerURL != conn.Spec.ServerURL {
		g.State, g.Error = grantBrokenState, grantServerChanged
		return "", g, c.Store.Put(ctx, g)
	}
	valid := g.Expiry.IsZero() || c.now().Add(time.Minute).Before(g.Expiry)
	if g.RefreshToken == "" {
		if valid { // nothing to renew with: use it until it expires, even on a forced check
			return g.AccessToken, g, nil
		}
		g.State, g.Error = grantBrokenState, grantNotRenewable
		return "", g, c.Store.Put(ctx, g)
	}
	if !force && valid {
		return g.AccessToken, g, nil
	}
	return c.refresh(ctx, conn, g)
}

func (c *Connections) refresh(ctx context.Context, conn *v1.Connection, g *Grant) (string, *Grant, error) {
	cfg, err := c.oauthConfig(ctx, conn)
	if err != nil {
		return "", g, err
	}
	g.CheckedAt = c.now()
	tok, err := c.tokenRequest(ctx, conn, cfg.ClientSecret, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {g.RefreshToken}})
	var te *TokenError
	if errors.As(err, &te) && te.Transient {
		slog.Warn("grant renewal failed; will retry", "connection", g.Connection, "user", g.Email, "err", redactTokens(err.Error(), g))
		if c.now().Before(g.Expiry) { // the stored token still works
			return g.AccessToken, g, err
		}
		return "", g, err
	}
	if err != nil {
		g.State, g.Error = grantBrokenState, grantRefused+": "+short(redactTokens(err.Error(), g))
		slog.Warn("grant broken", "connection", g.Connection, "user", g.Email, "err", redactTokens(err.Error(), g))
		return "", g, c.Store.Put(ctx, g)
	}
	g.AccessToken, g.Expiry, g.State, g.Error = tok.AccessToken, tok.Expiry, grantConnectedState, ""
	if tok.RefreshToken != "" {
		g.RefreshToken = tok.RefreshToken
	}
	// A rotated refresh token exists only here now: try hard to save it, even if the caller gave up.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	for i := 0; ; i++ {
		if err = c.Store.Put(saveCtx, g); err == nil || i == 2 {
			break
		}
		select {
		case <-saveCtx.Done():
		case <-time.After(time.Duration(i+1) * 100 * time.Millisecond):
		}
	}
	if err != nil {
		slog.Error("a renewed refresh token could not be saved; the user may need to reconnect", "connection", g.Connection, "user", g.Email)
	}
	return g.AccessToken, g, err
}

func short(s string) string {
	if len(s) > 200 {
		return s[:200]
	}
	return s
}

// CheckAll renews every grant that would expire before the next check (all of them when force is
// set), so a broken grant is found overnight rather than in the middle of a task.
func (c *Connections) CheckAll(ctx context.Context, force bool) (checked, broken int) {
	grants, err := c.Store.ListAny(ctx, "")
	if err != nil {
		slog.Error("grant check", "err", err)
		return 0, 0
	}
	for _, listed := range grants {
		c.checkOne(ctx, listed, force, &checked, &broken)
	}
	return checked, broken
}

// checkOne renews one grant under its own lock, so a slow provider delays only that grant.
func (c *Connections) checkOne(ctx context.Context, listed *Grant, force bool, checked, broken *int) {
	defer c.lockGrant(listed.Email, listed.Connection)()
	g, err := c.Store.GetAny(ctx, listed.Email, listed.Connection) // re-read under the lock: it may be revoked by now
	if err != nil || g == nil {
		return
	}
	if g.State == grantBrokenState {
		*broken++
		return
	}
	if !force && c.now().Add(CheckInterval+5*time.Minute).Before(g.Expiry) {
		return
	}
	*checked++
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second) // an HTTP client without a timeout cannot hold the lock for long
	defer cancel()
	_, g2, err := c.renewLocked(ctx, g, true)
	if err != nil {
		slog.Warn("grant check", "connection", g.Connection, "user", g.Email, "err", redactTokens(err.Error(), g))
	}
	if g2 != nil && g2.State == grantBrokenState {
		*broken++
	}
}

// CheckInterval is how often RunChecks renews grants.
var CheckInterval = time.Hour

func (c *Connections) RunChecks(ctx context.Context) {
	t := time.NewTicker(CheckInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, b := c.CheckAll(ctx, false)
			slog.Info("grant check", "renewed", n, "broken", b)
		}
	}
}
