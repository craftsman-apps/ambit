package console

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// fakeSaaS is an OAuth 2.0 provider such as Jira: it issues tokens per code, renews them, revokes them.
type fakeSaaS struct {
	srv            *httptest.Server
	mu             sync.Mutex
	refuseRenew    bool
	revoked        []string
	issued         int
	lastVerifier   string
	rotate         bool // renewal returns a new refresh token "rt2-<user>"
	noRefreshToken bool // the code exchange issues no refresh token
	renewed        int
	beforeRenew    func() // called before a renewal is answered, outside mu; set it under mu
}

func newFakeSaaS(t *testing.T) *fakeSaaS {
	f := &fakeSaaS{}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		f.mu.Lock()
		hook := f.beforeRenew
		f.mu.Unlock()
		if hook != nil && r.PostForm.Get("grant_type") == "refresh_token" {
			hook()
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if u, p, ok := r.BasicAuth(); !(ok && u == "ambit" && p == "conn-secret") && r.PostForm.Get("client_secret") != "conn-secret" {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
			return
		}
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			f.lastVerifier = r.PostForm.Get("code_verifier")
			user := r.PostForm.Get("code") // the test uses the user's name as the code
			f.issued++
			out := map[string]any{"access_token": "at-" + user, "refresh_token": "rt-" + user, "token_type": "Bearer", "expires_in": 3600}
			if f.noRefreshToken {
				delete(out, "refresh_token")
			}
			json.NewEncoder(w).Encode(out)
		case "refresh_token":
			f.renewed++
			if f.refuseRenew {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant", "error_description": "Session not active"})
				return
			}
			rt := r.PostForm.Get("refresh_token")
			user := strings.TrimPrefix(rt, "rt-")
			out := map[string]any{"access_token": "renewed-" + user, "token_type": "Bearer", "expires_in": 3600}
			if f.rotate {
				out["refresh_token"] = "rt2-" + user
			}
			json.NewEncoder(w).Encode(out)
		}
	})
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		f.mu.Lock()
		f.revoked = append(f.revoked, r.PostForm.Get("token"))
		f.mu.Unlock()
	})
	// GitHub's format: DELETE /applications/{client_id}/grant, app credentials, the access token in JSON.
	mux.HandleFunc("DELETE /applications/{client}/grant", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			AccessToken string `json:"access_token"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if u, p, ok := r.BasicAuth(); !ok || u != "ambit" || p != "conn-secret" || r.PathValue("client") != "ambit" {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		f.mu.Lock()
		f.revoked = append(f.revoked, in.AccessToken)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// bindConnUser ensures email is bound to an identity provider account (a test person) and returns its person ID.
func bindConnUser(t *testing.T, conns *Connections, email string) string {
	t.Helper()
	if p, _, err := conns.Keys.CurrentPerson(t.Context(), email); err == nil && p != "" {
		return p
	}
	p, err := conns.Keys.BindPerson(t.Context(), email, signIn1(srcAcme, "conn-"+email), ViaConsole)
	if err != nil {
		t.Fatalf("bind %s: %v", email, err)
	}
	return p
}

// boundCookie is a signed-in session bound to person p.
func boundCookie(a *Auth, email, role, person string) *http.Cookie {
	s := Session{ID: randomString(), Email: email, Role: role, Person: person, Exp: time.Now().Add(time.Hour).Unix()}
	a.Sessions.Add(s.ID, s.Email, s.Exp)
	return &http.Cookie{Name: SessionCookie, Value: a.codec.Encode(s)}
}

// connToken is Conn.Token for the address's current person (the tests' callers are bound by connect or bindConnUser).
func connToken(t *testing.T, conns *Connections, email, conn string) (string, *Grant, error) {
	t.Helper()
	p, _, err := conns.Keys.CurrentPerson(t.Context(), email)
	if err != nil {
		return "", nil, err
	}
	return conns.Token(t.Context(), email, conn, p)
}

func connFixture(t *testing.T, saas *fakeSaaS) (*Connections, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&v1.Connection{ObjectMeta: metav1.ObjectMeta{Name: "jira", Namespace: testNS}, Spec: v1.ConnectionSpec{
			DisplayName: "Jira", AuthorizationURL: saas.srv.URL + "/authorize", TokenURL: saas.srv.URL + "/token",
			RevocationURL: saas.srv.URL + "/revoke", ClientID: "ambit", ClientSecretRef: v1.SecretRef{Name: "ambit-conn-jira"}, Scopes: []string{"read"}}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ambit-conn-jira", Namespace: "ambit-grants"}, Data: map[string][]byte{"clientSecret": []byte("conn-secret")}},
	).Build()
	keys := &KeyService{Client: c, Namespace: testNS, Now: time.Now, Settings: KeySettings{Enabled: true, InactivityDays: 30, MaxDays: 365},
		Services: ServiceSettings{Enabled: true, MaxDays: 90, ExposureDays: 7}}
	keys.PersonKey, keys.Sessions = testPersonKey, NewSessionStore()
	if err := keys.StartTerm(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &Connections{Client: c, Namespace: testNS, PublicURL: "https://console.example.com", Codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")},
		Store: &GrantStore{Client: c, Namespace: "ambit-grants", Key: []byte("fedcba9876543210fedcba9876543210")}, Keys: keys}, c
}

// connectLegacy makes a pre-upgrade fixture: it connects through the now person-checked flow and then removes the owner binding and
// stores the grant as a legacy grant (no person), as a 0.8.2 grant of an unbound address was.
func connectLegacy(t *testing.T, conns *Connections, a *Auth, email, code string) *http.Response {
	t.Helper()
	r := connect(t, conns, a, email, code)
	if r.StatusCode != http.StatusFound {
		return r
	}
	var sec corev1.Secret
	if err := conns.Client.Get(t.Context(), client.ObjectKey{Namespace: conns.Namespace, Name: "ambit-key-owner-" + ownerHash(email)}, &sec); err == nil {
		if err := conns.Client.Delete(t.Context(), &sec); err != nil {
			t.Fatal(err)
		}
	}
	g, err := conns.Store.GetAny(t.Context(), email, "jira")
	if err != nil || g == nil {
		t.Fatalf("legacy fixture grant: %+v %v", g, err)
	}
	g.Person = ""
	if err := conns.Store.Put(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	return r
}

// connect walks the flow as a browser would: start -> provider (skipped: the code is the user name) -> callback.
func connect(t *testing.T, conns *Connections, a *Auth, email, code string) *http.Response {
	t.Helper()
	mux := http.NewServeMux()
	conns.register(mux, a)
	p := bindConnUser(t, conns, email)
	ck := boundCookie(a, email, RoleViewer, p)
	req := httptest.NewRequest("GET", "/connections/jira/connect", nil)
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if loc.Query().Get("code_challenge_method") != "S256" || loc.Query().Get("redirect_uri") != "https://console.example.com/connections/callback" {
		t.Fatalf("authorize URL %s", loc)
	}
	req = httptest.NewRequest("GET", "/connections/callback?code="+code+"&state="+loc.Query().Get("state"), nil)
	req.AddCookie(ck)
	for _, c := range rec.Result().Cookies() {
		req.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Result()
}

func testAuthOnly() *Auth {
	return &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore()}
}

func TestConnectStoresEachUsersOwnGrantSealed(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	a := testAuthOnly()
	if r := connect(t, conns, a, "user01@example.com", "user01"); r.StatusCode != http.StatusFound || !strings.HasPrefix(r.Header.Get("Location"), "/connections?connected=jira") {
		t.Fatalf("callback: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	connect(t, conns, a, "user02@example.com", "user02")
	if saas.lastVerifier == "" {
		t.Fatal("no PKCE verifier sent")
	}
	ga, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira")
	gb, _ := conns.Store.GetAny(t.Context(), "user02@example.com", "jira")
	if ga == nil || gb == nil || ga.AccessToken != "at-user01" || gb.AccessToken != "at-user02" {
		t.Fatalf("grants %+v %+v", ga, gb)
	}
	var secrets corev1.SecretList
	c.List(t.Context(), &secrets, client.InNamespace("ambit-grants"), client.HasLabels{grantConnLabel})
	if len(secrets.Items) != 2 {
		t.Fatalf("want the two grant Secrets, got %d", len(secrets.Items))
	}
	hashes := map[string]string{
		userHash("user01@example.com"): "user01",
		userHash("user02@example.com"): "user02",
	}
	if len(hashes) != 2 {
		t.Fatalf("fixture user hashes collide")
	}
	wantNames := map[string]bool{
		grantName("user01@example.com", "jira"): true,
		grantName("user02@example.com", "jira"): true,
	}
	markers := []string{"user01@", "user02@", "at-user01", "at-user02", "rt-user01", "rt-user02", "access_token", "refresh_token", "\"email\""}
	for _, s := range secrets.Items {
		if !wantNames[s.Name] {
			t.Fatalf("unexpected grant Secret name %s; want %v", s.Name, wantNames)
		}
		h, ok := hashes[s.Labels[grantUserLabel]]
		if !ok || s.Name != "grant-jira-"+s.Labels[grantUserLabel] {
			t.Fatalf("grant Secret %s has user label %q, want a hash of %q", s.Name, s.Labels[grantUserLabel], h)
		}
		if len(s.Labels) != 3 || s.Labels[grantConnLabel] != "jira" || s.Labels["app.kubernetes.io/managed-by"] != "ambit-console" {
			t.Fatalf("grant Secret %s has labels %v", s.Name, s.Labels)
		}
		if len(s.Annotations) != 0 {
			t.Fatalf("grant Secret %s has annotations %v", s.Name, s.Annotations)
		}
		meta, _ := json.Marshal(s.ObjectMeta)
		for _, marker := range markers {
			if strings.Contains(string(meta), marker) {
				t.Fatalf("grant Secret metadata shows %q", marker)
			}
		}
		if len(s.Data) != 1 {
			keys := make([]string, 0, len(s.Data))
			for k := range s.Data {
				keys = append(keys, k)
			}
			t.Fatalf("grant Secret %s has data keys %v, want only grant", s.Name, keys)
		}
		raw := s.Data["grant"]
		if len(raw) == 0 {
			t.Fatalf("grant Secret %s has no data.grant", s.Name)
		}
		var parsed map[string]any
		if json.Unmarshal(raw, &parsed) == nil {
			t.Fatalf("grant Secret %s holds plain JSON in data.grant, not sealed data", s.Name)
		}
		for _, marker := range markers {
			if strings.Contains(string(raw), marker) {
				t.Fatalf("grant Secret %s shows %q in data.grant", s.Name, marker)
			}
		}
	}
}

func TestCallbackDeletesTheStateCookieWithTheAttributesOfTheCookieThatSetIt(t *testing.T) {
	for _, tc := range []struct {
		name, publicURL string
		secure          bool
	}{{"https console", "https://console.example.com", true}, {"http console", "http://console.example.com", false}} {
		t.Run(tc.name, func(t *testing.T) {
			saas := newFakeSaaS(t)
			conns, _ := connFixture(t, saas)
			conns.PublicURL = tc.publicURL
			mux := http.NewServeMux()
			a := testAuthOnly()
			conns.register(mux, a)
			ck := boundCookie(a, "user01@example.com", RoleViewer, bindConnUser(t, conns, "user01@example.com"))
			req := httptest.NewRequest("GET", "/connections/jira/connect", nil)
			req.AddCookie(ck)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			set := rec.Result().Cookies()
			if len(set) != 1 || set[0].Secure != tc.secure || !set[0].HttpOnly || set[0].SameSite != http.SameSiteLaxMode {
				t.Fatalf("the cookie that sets the state: %+v", set)
			}
			loc, _ := url.Parse(rec.Header().Get("Location"))
			req = httptest.NewRequest("GET", "/connections/callback?code=user01&state="+loc.Query().Get("state"), nil)
			req.AddCookie(ck)
			req.AddCookie(set[0])
			rec = httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			var del string
			for _, h := range rec.Header().Values("Set-Cookie") {
				if strings.HasPrefix(h, connCookie+"=") {
					del = h
				}
			}
			if del == "" {
				t.Fatalf("the callback did not delete %s: %v", connCookie, rec.Header().Values("Set-Cookie"))
			}
			for _, want := range []string{"Max-Age=0", "HttpOnly", "SameSite=Lax", "Path=/connections/"} {
				if !strings.Contains(del, want) {
					t.Errorf("deletion header %q lacks %s", del, want)
				}
			}
			if got := strings.Contains(del, "Secure"); got != tc.secure {
				t.Errorf("deletion header %q: Secure=%v, want %v", del, got, tc.secure)
			}
		})
	}
}

func TestCallbackRefusesAForeignState(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	a := testAuthOnly()
	mux := http.NewServeMux()
	conns.register(mux, a)
	req := httptest.NewRequest("GET", "/connections/callback?code=user01&state=forged", nil)
	req.AddCookie(boundCookie(a, "user01@example.com", RoleViewer, bindConnUser(t, conns, "user01@example.com")))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || saas.issued != 0 {
		t.Fatalf("forged state: %d, tokens issued %d", rec.Code, saas.issued)
	}
}

// brokerCall is the gateway's extAuth request: the user named by the validated jwt.email claim.
func brokerCall(t *testing.T, b *Broker, email string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/v1/connection/jira", nil)
	req.Header.Set(agentHeader, "-") // the gateway always names the agent; "-": a person's own key or token
	if email != "" {
		req.Header.Set(userHeader, email)
		p := bindConnUser(t, b.Conns, email)
		req.Header.Set(personHeader, p)
	}
	rec := httptest.NewRecorder()
	b.Handler().ServeHTTP(rec, req)
	return rec
}

func TestBrokerGivesEachUserTheirOwnToken(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	a := testAuthOnly()
	connect(t, conns, a, "user01@example.com", "user01")
	connect(t, conns, a, "user02@example.com", "user02")
	b := &Broker{Conns: conns}
	for who, want := range map[string]string{"user01@example.com": "Bearer at-user01", "user02@example.com": "Bearer at-user02"} {
		if r := brokerCall(t, b, who); r.Code != 200 || r.Header().Get("Authorization") != want {
			t.Fatalf("%s: %d %q", who, r.Code, r.Header().Get("Authorization"))
		}
	}
	// No grant or no user: no token, so the server refuses and only it drops out of the session.
	for _, who := range []string{"user03@example.com", ""} {
		r := brokerCall(t, b, who)
		if r.Code != 200 || r.Header().Get("Authorization") != "" || r.Header().Get("X-Ambit-Connect") == "" {
			t.Fatalf("%q: %d auth=%q", who, r.Code, r.Header().Get("Authorization"))
		}
	}
	if r := brokerCall(t, b, "user03@example.com"); !strings.Contains(r.Header().Get("X-Ambit-Connect"), "https://console.example.com/connections/jira/connect") {
		t.Fatalf("link %q", r.Header().Get("X-Ambit-Connect"))
	}
}

func TestExpiredTokenIsRenewedAndAFailedRenewalMarksTheGrantBroken(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	a := testAuthOnly()
	connect(t, conns, a, "user01@example.com", "user01")
	conns.Now = func() time.Time { return time.Now().Add(2 * time.Hour) } // past expiry
	tok, g, err := connToken(t, conns, "user01@example.com", "jira")
	if err != nil || tok != "renewed-user01" || g.State != grantConnectedState {
		t.Fatalf("renew: %q %+v %v", tok, g, err)
	}
	saas.refuseRenew = true
	checked, broken := conns.CheckAll(t.Context(), true)
	g, _ = conns.Store.GetAny(t.Context(), "user01@example.com", "jira")
	if checked != 1 || broken != 1 || g.State != grantBrokenState || !strings.Contains(g.Error, "Session not active") {
		t.Fatalf("check: %d %d %+v", checked, broken, g)
	}
	if tok, _, _ := connToken(t, conns, "user01@example.com", "jira"); tok != "" {
		t.Fatal("a broken grant still produced a token")
	}
}

func TestDisconnectRevokesAtTheProvider(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	a := testAuthOnly()
	connect(t, conns, a, "user01@example.com", "user01")
	g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira")
	revoked, err := conns.Revoke(t.Context(), g)
	if err != nil || !revoked || len(saas.revoked) != 1 || saas.revoked[0] != "rt-user01" {
		t.Fatalf("revoke: %v %v %v", revoked, err, saas.revoked)
	}
	if g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira"); g != nil {
		t.Fatal("grant kept after revocation")
	}
}

// A provider format that sends the access token gets a current one: an expired grant is renewed first.
func TestRevokeRenewsAnExpiredAccessTokenFirst(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	var conn v1.Connection
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
	conn.Spec.RevocationURL = saas.srv.URL + "/applications/{client_id}/grant"
	if err := c.Update(t.Context(), &conn); err != nil {
		t.Fatal(err)
	}
	g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira")
	g.Expiry = time.Now().Add(-time.Hour)
	_ = conns.Store.Put(t.Context(), g)

	revoked, err := conns.Revoke(t.Context(), g)
	if err != nil || !revoked || len(saas.revoked) != 1 || saas.revoked[0] != "renewed-user01" {
		t.Fatalf("revoke: %v %v %v", revoked, err, saas.revoked)
	}
	if g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira"); g != nil {
		t.Fatal("grant kept after revocation")
	}
	// A refusal is reported, and the grant is kept (nothing was revoked).
	connect(t, conns, testAuthOnly(), "user02@example.com", "user02")
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
	conn.Spec.RevocationURL = saas.srv.URL + "/applications/x/grant"
	conn.Spec.ClientID = "not-ambit"
	_ = c.Update(t.Context(), &conn)
	g, _ = conns.Store.GetAny(t.Context(), "user02@example.com", "jira")
	if revoked, err := conns.Revoke(t.Context(), g); revoked || err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("refused revocation: %v %v", revoked, err)
	}
}

// A provider that echoes the token in its error does not put it into the error Ambit records.
func TestRevokeErrorsNeverContainTokens(t *testing.T) {
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		http.Error(w, `{"error":"invalid_token","token":"`+r.PostForm.Get("token")+`"}`, http.StatusBadRequest)
	}))
	t.Cleanup(echo.Close)
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	var conn v1.Connection
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
	conn.Spec.RevocationURL = echo.URL + "/revoke"
	_ = c.Update(t.Context(), &conn)
	g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira")
	_, err := conns.Revoke(t.Context(), g)
	if err == nil || strings.Contains(err.Error(), "rt-user01") || !strings.Contains(err.Error(), "[token]") {
		t.Fatalf("error: %v", err)
	}
}

// A provider that echoes what it got puts neither the app's client secret nor the header that carries it into the error,
// which the offboarding record and the person page show; also not a part of it where a long answer is cut.
func TestRevokeErrorsNeverContainTheClientSecret(t *testing.T) {
	for _, padding := range []int{0, 150, 175, 190} {
		echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, secret, _ := r.BasicAuth()
			http.Error(w, strings.Repeat("x", padding)+" "+secret+" "+r.Header.Get("Authorization"), http.StatusUnauthorized)
		}))
		t.Cleanup(echo.Close)
		saas := newFakeSaaS(t)
		conns, c := connFixture(t, saas)
		connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
		var conn v1.Connection
		_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
		conn.Spec.RevocationURL = echo.URL + "/revoke"
		_ = c.Update(t.Context(), &conn)
		g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira")
		_, err := conns.Revoke(t.Context(), g)
		if err == nil {
			t.Fatal("no error")
		}
		basic := base64.StdEncoding.EncodeToString([]byte("ambit:conn-secret"))
		for _, part := range []string{"conn-s", basic[:8]} {
			if strings.Contains(err.Error(), part) {
				t.Errorf("padding %d: %v", padding, err)
			}
		}
	}
}

func TestAuthorizeSendsResourceAndParams(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	var conn v1.Connection
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
	conn.Spec.Resource = "https://mcp.jira.test/mcp"
	conn.Spec.AuthorizeParams = map[string]string{"prompt": "consent"}
	if err := c.Update(t.Context(), &conn); err != nil {
		t.Fatal(err)
	}
	a := testAuthOnly()
	mux := http.NewServeMux()
	conns.register(mux, a)
	req := httptest.NewRequest("GET", "/connections/jira/connect", nil)
	req.AddCookie(boundCookie(a, "user01@example.com", RoleViewer, bindConnUser(t, conns, "user01@example.com")))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if loc.Query().Get("resource") != "https://mcp.jira.test/mcp" || loc.Query().Get("prompt") != "consent" {
		t.Fatalf("authorize URL %s", loc)
	}
}

// startThenChange starts a connect flow, runs change while the user is at the provider, then calls back.
func startThenChange(t *testing.T, change func(c client.Client, saas *fakeSaaS)) (*httptest.ResponseRecorder, *fakeSaaS) {
	t.Helper()
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	a := testAuthOnly()
	mux := http.NewServeMux()
	conns.register(mux, a)
	ck := boundCookie(a, "user01@example.com", RoleViewer, bindConnUser(t, conns, "user01@example.com"))
	req := httptest.NewRequest("GET", "/connections/jira/connect", nil)
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	loc, _ := url.Parse(rec.Header().Get("Location"))
	change(c, saas)
	req = httptest.NewRequest("GET", "/connections/callback?code=user01&state="+loc.Query().Get("state"), nil)
	req.AddCookie(ck)
	for _, k := range rec.Result().Cookies() {
		req.AddCookie(k)
	}
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req)
	return rec2, saas
}

func TestCallbackRefusesWhenAppChanged(t *testing.T) {
	rec, saas := startThenChange(t, func(c client.Client, _ *fakeSaaS) {
		// The admin changes the client secret while user01 is at the provider.
		var sec corev1.Secret
		_ = c.Get(t.Context(), client.ObjectKey{Namespace: "ambit-grants", Name: "ambit-conn-jira"}, &sec)
		sec.Data["clientSecret"] = []byte("rotated")
		_ = c.Update(t.Context(), &sec)
	})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "changed while you were connecting") {
		t.Fatalf("callback: %d %s", rec.Code, rec.Body)
	}
	if saas.issued != 0 {
		t.Fatal("the code was exchanged with the new configuration")
	}
}

func TestCallbackRefusesRecreatedApp(t *testing.T) {
	rec, _ := startThenChange(t, func(c client.Client, _ *fakeSaaS) {
		// The app is deleted and added again under the same name (new UID) while user01 is at the provider.
		var conn v1.Connection
		_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
		_ = c.Delete(t.Context(), &conn)
		conn.ResourceVersion, conn.UID = "", "new-uid"
		_ = c.Create(t.Context(), &conn)
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("callback after recreate: %d %s", rec.Code, rec.Body)
	}
}

func TestCallbackRefusesChangedGeneration(t *testing.T) {
	rec, _ := startThenChange(t, func(c client.Client, _ *fakeSaaS) {
		var conn v1.Connection
		_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
		conn.Spec.Scopes = []string{"read", "write"}
		conn.Generation++ // the fake client does not bump generation on spec changes
		_ = c.Update(t.Context(), &conn)
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("callback after edit: %d %s", rec.Code, rec.Body)
	}
}

func TestGrantForOldResourceIsBroken(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01") // grant issued with no resource
	var conn v1.Connection
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
	conn.Spec.Resource = "https://mcp.other.test/mcp"
	_ = c.Update(t.Context(), &conn)
	tok, g, err := connToken(t, conns, "user01@example.com", "jira")
	if err != nil || tok != "" || g == nil || g.State != grantBrokenState || !strings.Contains(g.Error, "app's server changed") {
		t.Fatalf("token %q grant %+v err %v", tok, g, err)
	}
}

// A vendor may ignore resource (or the preset sends none): the server URL alone must also invalidate old grants.
func TestGrantForOldServerURLIsBroken(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	var conn v1.Connection
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
	conn.Spec.ServerURL = "https://mcp.jira.test/mcp"
	_ = c.Update(t.Context(), &conn)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
	conn.Spec.ServerURL = "https://mcp.elsewhere.test/mcp" // resource unchanged (empty)
	_ = c.Update(t.Context(), &conn)
	if tok, g, _ := connToken(t, conns, "user01@example.com", "jira"); tok != "" || g.State != grantBrokenState {
		t.Fatalf("old grant used for a new server URL: %q %+v", tok, g)
	}
}

func expireAll(conns *Connections) {
	conns.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
}

func TestRefreshTransientErrorKeepsGrant(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	saas.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", 503) })
	expireAll(conns)
	_, g, err := connToken(t, conns, "user01@example.com", "jira")
	if err == nil || g == nil || g.State != grantConnectedState {
		t.Fatalf("grant %+v err %v", g, err)
	}
}

func TestRotatedRefreshTokenIsStored(t *testing.T) {
	saas := newFakeSaaS(t)
	saas.rotate = true // fake returns refresh_token "rt2-<user>" on renewal (add this field to fakeSaaS)
	conns, _ := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	expireAll(conns)
	if _, _, err := connToken(t, conns, "user01@example.com", "jira"); err != nil {
		t.Fatal(err)
	}
	g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira")
	if g.RefreshToken != "rt2-user01" {
		t.Fatalf("refresh token %q", g.RefreshToken)
	}
}

func TestNoRefreshTokenMeansReconnectAfterExpiry(t *testing.T) {
	saas := newFakeSaaS(t)
	saas.noRefreshToken = true // fake issues no refresh_token at the code exchange (add this field)
	conns, _ := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	if tok, _, _ := connToken(t, conns, "user01@example.com", "jira"); tok != "at-user01" {
		t.Fatalf("valid token refused: %q", tok)
	}
	conns.CheckAll(t.Context(), true) // a forced check must not break a still-valid grant it cannot renew
	if g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira"); g.State != grantConnectedState {
		t.Fatalf("forced check broke a valid grant: %+v", g)
	}
	expireAll(conns)
	tok, g, _ := connToken(t, conns, "user01@example.com", "jira")
	if tok != "" || g.State != grantBrokenState || !strings.Contains(g.Error, "reconnect") {
		t.Fatalf("token %q grant %+v", tok, g)
	}
}

func TestCheckAllAppliesResourceRule(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	var conn v1.Connection
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &conn)
	conn.Spec.Resource = "https://mcp.jira.test/mcp"
	_ = c.Update(t.Context(), &conn)
	conns.CheckAll(t.Context(), true)
	g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira")
	if g.State != grantBrokenState || saas.renewed != 0 { // add a renewal counter to fakeSaaS
		t.Fatalf("grant %+v renewals %d", g, saas.renewed)
	}
}

func TestRefreshAndRevokeNeverOverlap(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	expireAll(conns)
	g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira")
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); connToken(t, conns, "user01@example.com", "jira") }()
	go func() { defer wg.Done(); conns.Revoke(t.Context(), g) }()
	go func() { conns.CheckAll(t.Context(), true) }() // the hourly check racing the same grant
	wg.Wait()
	conns.CheckAll(t.Context(), true)
	if g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira"); g != nil {
		t.Fatal("a renewal recreated the grant after it was revoked")
	}
}

// failingUpdates makes the next n grant updates fail, as an API server outage would.
type failingUpdates struct {
	client.Client
	mu sync.Mutex
	n  int
}

func (f *failingUpdates) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n > 0 {
		f.n--
		return errors.New("the API server is unavailable")
	}
	return f.Client.Update(ctx, obj, opts...)
}

func TestRotatedRefreshTokenSurvivesAFailedSave(t *testing.T) {
	saas := newFakeSaaS(t)
	saas.rotate = true
	conns, c := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	expireAll(conns)
	conns.Store.Client = &failingUpdates{Client: c, n: 1}
	if tok, _, err := connToken(t, conns, "user01@example.com", "jira"); err != nil || tok != "renewed-user01" {
		t.Fatalf("token %q err %v", tok, err)
	}
	if g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira"); g.RefreshToken != "rt2-user01" {
		t.Fatalf("refresh token %q", g.RefreshToken)
	}
}

func TestBrokerUsesARenewedTokenThatCouldNotBeSaved(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	expireAll(conns)
	conns.Store.Client = &failingUpdates{Client: c, n: 3}
	if r := brokerCall(t, &Broker{Conns: conns}, "user01@example.com"); r.Header().Get("Authorization") != "Bearer renewed-user01" {
		t.Fatalf("headers %v", r.Header())
	}
}

func TestTransientErrorKeepsUsingAStillValidToken(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	saas.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", 503) })
	conns.Now = func() time.Time { return time.Now().Add(time.Hour - 30*time.Second) } // inside the renewal minute
	tok, g, err := connToken(t, conns, "user01@example.com", "jira")
	if err == nil || tok != "at-user01" || g.State != grantConnectedState {
		t.Fatalf("token %q grant %+v err %v", tok, g, err)
	}
}

func TestBlockedRenewalDoesNotDelayOtherUsers(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	a := testAuthOnly()
	connect(t, conns, a, "user01@example.com", "user01")
	connect(t, conns, a, "user02@example.com", "user02")
	arrived, release := make(chan struct{}), make(chan struct{})
	next := saas.srv.Config.Handler
	saas.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.PostForm.Get("refresh_token") == "rt-user01" {
			close(arrived)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		next.ServeHTTP(w, r)
	})
	done := make(chan struct{})
	go func() { defer close(done); conns.CheckAll(t.Context(), true) }()
	<-arrived
	start := time.Now()
	tok, _, err := connToken(t, conns, "user02@example.com", "jira")
	took := time.Since(start)
	close(release)
	<-done
	if err != nil || tok == "" || took > 2*time.Second {
		t.Fatalf("token %q err %v after %v", tok, err, took)
	}
}

// cancelOnWrite cancels the caller's request when the first write starts, then honours the context like
// a real API client does.
type cancelOnWrite struct {
	client.Client
	cancel context.CancelFunc
}

func (f *cancelOnWrite) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	f.cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	return f.Client.Create(ctx, obj, opts...)
}

func (f *cancelOnWrite) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return f.Client.Update(ctx, obj, opts...)
}

func TestRotatedRefreshTokenIsSavedAfterTheRequestIsCancelled(t *testing.T) {
	saas := newFakeSaaS(t)
	saas.rotate = true
	conns, c := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	expireAll(conns)
	_, cancel := context.WithCancel(t.Context())
	conns.Store.Client = &cancelOnWrite{Client: c, cancel: cancel}
	connToken(t, conns, "user01@example.com", "jira")
	if g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira"); g.RefreshToken != "rt2-user01" {
		t.Fatalf("refresh token %q", g.RefreshToken)
	}
}

// GitHub OAuth Apps (and Slack without rotation) issue a token with no expires_in and no refresh token:
// it stays valid until the provider refuses it, so Ambit must not break it after an assumed hour.
func TestNonExpiringTokenWithoutRefreshTokenStaysUsable(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	saas.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"gho_16C7e42F292c6912E7710c838347Ae178B4a","token_type":"bearer","scope":"repo"}`))
	})
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	expireAll(conns) // two hours later
	conns.CheckAll(t.Context(), false)
	tok, g, err := connToken(t, conns, "user01@example.com", "jira")
	if err != nil || tok != "gho_16C7e42F292c6912E7710c838347Ae178B4a" || g.State != grantConnectedState || !g.Expiry.IsZero() {
		t.Fatalf("token %q grant %+v err %v", tok, g, err)
	}
}

// "Connect again" on a connected grant (a non-expiring token the provider cancelled) replaces it.
func TestConnectAgainReplacesAConnectedGrant(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	a := testAuthOnly()
	connect(t, conns, a, "user01@example.com", "user01")
	if r := connect(t, conns, a, "user01@example.com", "user01-again"); r.StatusCode != http.StatusFound || !strings.HasPrefix(r.Header.Get("Location"), "/connections?connected=jira") {
		t.Fatalf("connect again: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira")
	if g == nil || g.AccessToken != "at-user01-again" || g.RefreshToken != "rt-user01-again" || g.State != grantConnectedState {
		t.Fatalf("grant %+v", g)
	}
}

// Codex MAJOR5: the OAuth state is bound to the session, email and person that started it: another sign-in of the same
// person cannot complete it, and a callback that finishes after the address was held/offboarded stores nothing.
func TestCallbackIsBoundToTheInitiatingSessionAndCurrentPerson(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	a := testAuthOnly()
	mux := http.NewServeMux()
	conns.register(mux, a)
	email := "user01@example.com"
	p := bindConnUser(t, conns, email)
	first := boundCookie(a, email, RoleViewer, p)
	second := boundCookie(a, email, RoleViewer, p)
	req := httptest.NewRequest("GET", "/connections/jira/connect", nil)
	req.AddCookie(first)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	state := loc.Query().Get("state")
	cb := func(ck *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/connections/callback?code=user01&state="+url.QueryEscape(state), nil)
		r.AddCookie(ck)
		for _, ck := range rec.Result().Cookies() {
			r.AddCookie(ck)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if w := cb(second); w.Code != http.StatusBadRequest || saas.issued != 0 {
		t.Fatalf("another session completed the flow: %d, tokens issued %d", w.Code, saas.issued)
	}
	if g, _ := conns.Store.GetAny(t.Context(), email, "jira"); g != nil {
		t.Fatalf("a grant was stored: %+v", g)
	}
	// the initiating session now finishes after the address was held: no grant is stored
	if _, err := conns.Keys.BindPerson(t.Context(), email, signIn1(srcAcme, "u-other"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("hold: %v", err)
	}
	// a fresh flow started before the hold: start it while the owner is not held is impossible now, so test the callback's
	// recheck directly by holding after start with a new fixture.
	saas2 := newFakeSaaS(t)
	conns2, _ := connFixture(t, saas2)
	a2 := testAuthOnly()
	mux2 := http.NewServeMux()
	conns2.register(mux2, a2)
	p2 := bindConnUser(t, conns2, email)
	ck2 := boundCookie(a2, email, RoleViewer, p2)
	req2 := httptest.NewRequest("GET", "/connections/jira/connect", nil)
	req2.AddCookie(ck2)
	rec2 := httptest.NewRecorder()
	mux2.ServeHTTP(rec2, req2)
	loc2, _ := url.Parse(rec2.Header().Get("Location"))
	if _, err := conns2.Keys.BindPerson(t.Context(), email, signIn1(srcAcme, "u-other"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("hold after start: %v", err)
	}
	r2 := httptest.NewRequest("GET", "/connections/callback?code=user01&state="+url.QueryEscape(loc2.Query().Get("state")), nil)
	r2.AddCookie(ck2)
	for _, ck := range rec2.Result().Cookies() {
		r2.AddCookie(ck)
	}
	w2 := httptest.NewRecorder()
	mux2.ServeHTTP(w2, r2)
	if w2.Code != http.StatusConflict {
		t.Fatalf("callback after hold: %d %s", w2.Code, w2.Body)
	}
	if g, _ := conns2.Store.GetAny(t.Context(), email, "jira"); g != nil {
		t.Fatalf("a grant was stored after the hold: %+v", g)
	}
	_ = c
}

// Codex round 2 MAJOR1: the callback waits for the key lock without holding the grant lock (same lock order as the
// migration: key lock, then grant lock).
func TestCallbackWaitsForKeyLockWithoutHoldingTheGrantLock(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	a := testAuthOnly()
	mux := http.NewServeMux()
	conns.register(mux, a)
	email := "user01@example.com"
	p := bindConnUser(t, conns, email)
	ck := boundCookie(a, email, RoleViewer, p)
	req := httptest.NewRequest("GET", "/connections/jira/connect", nil)
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	cb := httptest.NewRequest("GET", "/connections/callback?code=user01&state="+url.QueryEscape(loc.Query().Get("state")), nil)
	cb.AddCookie(ck)
	for _, c := range rec.Result().Cookies() {
		cb.AddCookie(c)
	}
	// Hold the key lock as a migration repair does before it takes the grant lock.
	conns.Keys.mu.Lock()
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, cb)
		done <- w.Code
	}()
	time.Sleep(50 * time.Millisecond)
	grantLock := make(chan struct{})
	go func() {
		conns.lockGrant(email, "jira")()
		close(grantLock)
	}()
	select {
	case <-grantLock:
	case <-time.After(2 * time.Second):
		conns.Keys.mu.Unlock()
		t.Fatal("the callback held the grant lock while waiting for the key lock (deadlock order)")
	}
	conns.Keys.mu.Unlock()
	if code := <-done; code != http.StatusFound || saas.issued != 1 {
		t.Fatalf("callback after the key lock was released: %d, tokens issued %d", code, saas.issued)
	}
	if g, _ := conns.Store.GetAny(t.Context(), email, "jira"); g == nil || g.Person != p {
		t.Fatalf("grant not stored with the bound person: %+v", g)
	}
}

// Codex round 2 MAJOR4: a transient Connection lookup failure while revoking keeps the grant (no local delete without
// provider revocation).
func TestRevokeKeepsGrantWhenConnectionLookupFails(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	connect(t, conns, testAuthOnly(), "user01@example.com", "user01")
	g, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira")
	if g == nil {
		t.Fatal("fixture grant missing")
	}
	conns.Client = &failingGet{Client: conns.Client}
	if revoked, err := conns.Revoke(t.Context(), g); err == nil || revoked {
		t.Fatalf("revoke with an unreadable connection: revoked=%v err=%v", revoked, err)
	}
	if got, _ := conns.Store.GetAny(t.Context(), "user01@example.com", "jira"); got == nil {
		t.Fatal("the grant was deleted locally without the provider lookup")
	}
}

// Codex round 2 MINOR3: disconnecting an eligible legacy grant works (grantMatches under the lock, stable revision).
func TestDisconnectRemovesAnEligibleLegacyGrant(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	email := "user01@example.com"
	p := bindConnUser(t, conns, email)
	grantWith(t, conns, email, "", "at-legacy")
	a := testAuthOnly()
	mux := http.NewServeMux()
	conns.register(mux, a)
	ck := boundCookie(a, email, RoleViewer, p)
	req := httptest.NewRequest("DELETE", "/api/connections/jira", nil)
	req.AddCookie(ck)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("disconnect legacy grant: %d %s", w.Code, w.Body)
	}
	if g, _ := conns.Store.GetAny(t.Context(), email, "jira"); g != nil {
		t.Fatalf("legacy grant survived the disconnect: %+v", g)
	}
}
