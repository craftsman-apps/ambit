package console

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	gPersonA = "p-aaaaaaaaaaaaaaaaaaaaaaaa"
	gPersonB = "p-bbbbbbbbbbbbbbbbbbbbbbbb"
	gEmail   = "user01@example.com"
)

func grantWith(t *testing.T, conns *Connections, email, person, token string) *Grant {
	t.Helper()
	g := &Grant{Email: email, Person: person, Connection: "jira", AccessToken: token, RefreshToken: "rt-" + email,
		Expiry: time.Now().Add(time.Hour), State: grantConnectedState, ConnectedAt: time.Now(), CheckedAt: time.Now()}
	if err := conns.Store.Put(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	return g
}

func connectAsPerson(t *testing.T, conns *Connections, email, person, code string) *http.Response {
	t.Helper()
	a := testAuthOnly()
	mux := http.NewServeMux()
	conns.register(mux, a)
	sess := Session{ID: randomString(), Email: email, Person: person, Role: RoleViewer, Exp: time.Now().Add(time.Hour).Unix()}
	a.Sessions.AddSession(sess)
	ck := &http.Cookie{Name: SessionCookie, Value: a.codec.Encode(sess)}
	req := httptest.NewRequest("GET", "/connections/jira/connect", nil)
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	req = httptest.NewRequest("GET", "/connections/callback?code="+code+"&state="+loc.Query().Get("state"), nil)
	req.AddCookie(ck)
	for _, c := range rec.Result().Cookies() {
		req.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Result()
}

// U11: the connection callback stamps the session's person; Get and List hide another person's grant.
func TestGrantsCarryThePerson(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	ctx := context.Background()
	pA := mustBind(t, conns.Keys, gEmail, signIn1(srcAcme, "u-1"))
	if r := connectAsPerson(t, conns, gEmail, pA, "user01"); r.StatusCode != http.StatusFound {
		t.Fatalf("callback: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	g, err := conns.Store.GetAny(ctx, gEmail, "jira")
	if err != nil || g == nil || g.Person != pA {
		t.Fatalf("grant after callback: %+v %v", g, err)
	}
	if got, _ := conns.Store.Get(ctx, gEmail, "jira", pA, true); got == nil {
		t.Fatal("the grant of its own person is hidden")
	}
	if got, _ := conns.Store.Get(ctx, gEmail, "jira", gPersonB, true); got != nil {
		t.Fatalf("another person's grant is visible: %+v", got)
	}
	if l, _ := conns.Store.List(ctx, gEmail, gPersonB, true); len(l) != 0 {
		t.Fatalf("another person's list: %+v", l)
	}
	// a legacy grant (person "") counts for the bound person only while the window is open
	g2 := grantWith(t, conns, "legacy@example.com", "", "at-legacy")
	if got, _ := conns.Store.Get(ctx, "legacy@example.com", "jira", gPersonA, true); got == nil || got.AccessToken != g2.AccessToken {
		t.Fatalf("legacy grant in the window: %+v", got)
	}
	closeGrantWindow(t, conns)
	if got, _ := conns.Store.Get(ctx, "legacy@example.com", "jira", gPersonA, false); got != nil {
		t.Fatalf("legacy grant after the window: %+v", got)
	}
	if l, _ := conns.Store.List(ctx, "legacy@example.com", gPersonA, false); len(l) != 0 {
		t.Fatalf("legacy list after the window: %+v", l)
	}
}

func closeGrantWindow(t *testing.T, conns *Connections) {
	t.Helper()
	var cm corev1.ConfigMap
	if err := conns.Client.Get(t.Context(), client.ObjectKey{Namespace: conns.Namespace, Name: MigrationConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	cm.Data[migrationWindowKey] = "2026-01-02T00:00:00Z"
	if err := conns.Client.Update(t.Context(), &cm); err != nil {
		t.Fatal(err)
	}
}

// U11: the repair revokes and deletes a grant of another person, with a History event.
func TestRepairRevokesAndDeletesAGrantOfAnotherPerson(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	ctx := context.Background()
	keys := &KeyService{Client: c, Namespace: testNS, Now: time.Now, Settings: KeySettings{Enabled: true, InactivityDays: 30, MaxDays: 365},
		Services: ServiceSettings{Enabled: true, MaxDays: 90, ExposureDays: 7}}
	keys.PersonKey = testPersonKey
	if err := keys.StartTerm(ctx); err != nil {
		t.Fatal(err)
	}
	conns.Keys, keys.Conns, keys.Grants = keys, conns, conns.Store
	p := mustBind(t, keys, gEmail, signIn1(srcAcme, "u-1"))
	g := grantWith(t, conns, gEmail, gPersonB, "at-other-person") // a grant of another person
	_ = g
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := conns.Store.GetAny(ctx, gEmail, "jira"); got != nil {
		t.Fatalf("another person's grant was kept: %+v", got)
	}
	saas.mu.Lock()
	revoked := append([]string(nil), saas.revoked...)
	saas.mu.Unlock()
	if len(revoked) == 0 {
		t.Fatalf("not revoked at the provider: %v", revoked)
	}
	ev, _ := keyChanges(keys)
	var found bool
	for _, e := range ev {
		if e.Action == "grant-person-delete" && e.Email == gEmail && strings.Contains(e.Detail, "connection=jira") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no grant-person-delete event: %+v", ev)
	}
	// own grant kept
	grantWith(t, conns, gEmail, p, "at-own")
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := conns.Store.Get(ctx, gEmail, "jira", p, true); got == nil || got.AccessToken != "at-own" {
		t.Fatalf("own grant touched: %+v", got)
	}
}

func brokerAsk(t *testing.T, b *Broker, path, user, person, agent string) (token, why string) {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set(userHeader, user)
	if person != "none" {
		req.Header.Set(personHeader, person)
	}
	if agent != "none" {
		req.Header.Set(agentHeader, agent)
	}
	rec := httptest.NewRecorder()
	b.Handler().ServeHTTP(rec, req)
	return rec.Header().Get("Authorization"), rec.Header().Get("X-Ambit-Connect")
}

// U11: the broker gives a token only for the grant's person, refuses a missing header with the sentence, and gives legacy
// grants a token only inside the window.
func TestBrokerChecksThePerson(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	ctx := context.Background()
	pA := mustBind(t, conns.Keys, gEmail, signIn1(srcAcme, "u-1"))
	grantWith(t, conns, gEmail, pA, "at-person-a")
	b := &Broker{Conns: conns}
	const path = "/v1/connection/jira"
	if tok, why := brokerAsk(t, b, path, gEmail, pA, "-"); tok != "Bearer at-person-a" {
		t.Fatalf("same person: %q %q", tok, why)
	}
	if tok, _ := brokerAsk(t, b, path, gEmail, gPersonB, "-"); tok != "" {
		t.Fatalf("another person got a token: %q", tok)
	}
	if tok, why := brokerAsk(t, b, path, gEmail, "none", "-"); tok != "" || why != gatewayUpdatingText {
		t.Fatalf("missing header: %q %q", tok, why)
	}
	if tok, _ := brokerAsk(t, b, path, gEmail, "not a person id", "-"); tok != "" {
		t.Fatalf("invalid person got a token: %q", tok)
	}
	// legacy grant: a token only for the bound person eligible to adopt it inside the window; never for an empty or other person.
	pL := mustBind(t, conns.Keys, "legacy@example.com", signIn1(srcAcme, "u-legacy"))
	if err := conns.Store.Put(ctx, &Grant{Email: "legacy@example.com", Connection: "jira", AccessToken: "at-legacy", Expiry: time.Now().Add(time.Hour), State: grantConnectedState}); err != nil {
		t.Fatal(err)
	}
	if tok, _ := brokerAsk(t, b, path, "legacy@example.com", pL, "-"); tok != "Bearer at-legacy" {
		t.Fatalf("legacy grant in window: %q", tok)
	}
	if tok, _ := brokerAsk(t, b, path, "legacy@example.com", "", "-"); tok != "" {
		t.Fatalf("legacy grant with an empty person in window: %q", tok)
	}
	if tok, _ := brokerAsk(t, b, path, "legacy@example.com", pA, "-"); tok != "" {
		t.Fatalf("legacy grant for another person in window: %q", tok)
	}
	closeGrantWindow(t, conns)
	if tok, _ := brokerAsk(t, b, path, "legacy@example.com", pL, "-"); tok != "" {
		t.Fatalf("legacy grant after the window: %q", tok)
	}
}

// U11: "external" (a token of the customer's own identity provider) is looked up by email for the address's current
// person or a legacy grant, unless the address is held.
func TestBrokerExternalTokensAreByEmailUnlessHeld(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	ctx := context.Background()
	pA := mustBind(t, conns.Keys, gEmail, signIn1(srcAcme, "u-1"))
	grantWith(t, conns, gEmail, pA, "at-person-a")
	b := &Broker{Conns: conns}
	const path = "/v1/connection/jira"
	if tok, why := brokerAsk(t, b, path, gEmail, externalPerson, "-"); tok != "Bearer at-person-a" {
		t.Fatalf("external token: %q %q", tok, why)
	}
	// a legacy grant (person "") still counts
	legacyEmail := "legacy-external@example.com"
	grantWith(t, conns, legacyEmail, "", "at-legacy")
	if tok, why := brokerAsk(t, b, path, legacyEmail, externalPerson, "-"); tok != "Bearer at-legacy" {
		t.Fatalf("external token for a legacy grant: %q %q", tok, why)
	}
	// held address: no token
	if err := c.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS}, Data: map[string]string{"held": `["user01@example.com"]`}}); err != nil {
		t.Fatal(err)
	}
	if tok, _ := brokerAsk(t, b, path, gEmail, externalPerson, "-"); tok != "" {
		t.Fatalf("external token for a held address: %q", tok)
	}
	// an unreadable held list fails closed
	var cm corev1.ConfigMap
	if err := c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: OffboardedConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	cm.Data["held"] = `["user01@example.com"`
	if err := c.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}
	if tok, _ := brokerAsk(t, b, path, gEmail, externalPerson, "-"); tok != "" {
		t.Fatalf("external token with an unreadable held list: %q", tok)
	}
}

// Opus L-2: the broker's "external" branch gives no token from a former person's grant left in the store after a failed
// provider revocation: the record was released and bound to a new person.
func TestBrokerExternalRefusesFormerPersonsGrantAfterReleaseAndNewBind(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	ctx := context.Background()
	pFormer := mustBind(t, conns.Keys, gEmail, signIn1(srcAcme, "u-former"))
	grantWith(t, conns, gEmail, pFormer, "at-former")
	// release the record (as SCIM create active does), then bind a new person; the grant stays as the failed revocation left it
	if _, _, err := conns.Keys.changeOwner(ctx, gEmail, nil, func(o *Owner, _ bool) (bool, error) {
		o.Released = true
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	pNew, err := conns.Keys.BindPerson(ctx, gEmail, signIn1(srcAcme, "u-new"), ViaOAuth)
	if err != nil || pNew == pFormer {
		t.Fatalf("new bind after release: %q (%v)", pNew, err)
	}
	b := &Broker{Conns: conns}
	if tok, why := brokerAsk(t, b, "/v1/connection/jira", gEmail, externalPerson, "-"); tok != "" || why == "" {
		t.Fatalf("former person's grant given to the new holder by an external token: %q %q", tok, why)
	}
}

// Opus L-2b: on the external path a legacy grant counts only where the person-checked path accepts it: an eligible
// first bind or a never-bound address inside the window, never after a SCIM release and new bind or after the window.
func TestBrokerExternalLegacyGrantOnlyWherePersonCheckedPathAllows(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	ctx := context.Background()
	pFormer := mustBind(t, conns.Keys, gEmail, signIn1(srcAcme, "u-former"))
	grantWith(t, conns, gEmail, "", "at-legacy")
	b := &Broker{Conns: conns}
	const path = "/v1/connection/jira"
	// the eligible first bind inside the window gets its legacy grant
	if tok, why := brokerAsk(t, b, path, gEmail, externalPerson, "-"); tok != "Bearer at-legacy" {
		t.Fatalf("legacy grant for the eligible first bind: %q %q", tok, why)
	}
	if _, err := conns.Keys.OffboardKeys(ctx, gEmail, "scim PATCH active=false"); err != nil {
		t.Fatal(err)
	}
	released, err := conns.Keys.ReactivateForNewUser(ctx, gEmail)
	if err != nil || !released {
		t.Fatalf("SCIM release: %v %v", released, err)
	}
	if tok, _ := brokerAsk(t, b, path, gEmail, externalPerson, "-"); tok != "" {
		t.Fatalf("legacy grant after the release: %q", tok)
	}
	pNew, err := conns.Keys.BindPerson(ctx, gEmail, signIn1(srcAcme, "u-new"), ViaOAuth)
	if err != nil || pNew == pFormer {
		t.Fatalf("new bind after release: %q %v", pNew, err)
	}
	if tok, why := brokerAsk(t, b, path, gEmail, externalPerson, "-"); tok != "" || why == "" {
		t.Fatalf("legacy grant after release and new bind: %q %q", tok, why)
	}
	// a never-bound address keeps its legacy grant only while the window is open
	const other = "legacy-window@example.com"
	grantWith(t, conns, other, "", "at-legacy-window")
	if tok, why := brokerAsk(t, b, path, other, externalPerson, "-"); tok != "Bearer at-legacy-window" {
		t.Fatalf("legacy grant of a never-bound address in the window: %q %q", tok, why)
	}
	closeGrantWindow(t, conns)
	if tok, why := brokerAsk(t, b, path, other, externalPerson, "-"); tok != "" || why == "" {
		t.Fatalf("legacy grant after the window: %q %q", tok, why)
	}
}

// U11: the tool reader uses the person-checked grant; a held address counts as offboarded.
func TestToolReaderChecksThePerson(t *testing.T) {
	tr, c, used := readerFixture(t)
	ctx := context.Background()
	// Bind a person for the admin's address and make the grant theirs.
	keys := tr.keys()
	keys.PersonKey = testPersonKey
	pA := bindConnUser(t, tr.Conns, "admin@example.com")
	keys.Conns, keys.Grants = tr.Conns, tr.Conns.Store
	g, err := tr.Conns.Store.GetAny(ctx, "admin@example.com", "jira")
	if g == nil || err != nil {
		t.Fatal("fixture grant missing")
	}
	g.Person = pA
	if err := tr.Conns.Store.Put(ctx, g); err != nil {
		t.Fatal(err)
	}
	if err := tr.SetReader(ctx, Session{Email: "admin@example.com", Person: pA}, "jira-mcp"); err != nil {
		t.Fatal(err)
	}
	if res, err := tr.Tools(ctx, "jira-mcp"); err != nil || res.Reader != "admin@example.com" {
		t.Fatalf("tools for the person: %+v %v", res, err)
	}
	// A session of another person cannot set the reader on this grant.
	if err := tr.SetReader(ctx, Session{Email: "admin@example.com", Person: gPersonB}, "jira-mcp"); err == nil {
		t.Fatal("another person set the reader")
	}
	// The address now belongs to another person: the grant of the former person is no reader.
	if _, _, err := keys.changeOwner(ctx, "admin@example.com", nil, func(o *Owner, _ bool) (bool, error) {
		o.Person = gPersonB
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := tr.Reader(ctx, "jira-mcp"); err != nil || ok {
		t.Fatalf("former person's grant still a reader: %v %v", ok, err)
	}
	if _, err := tr.Tools(ctx, "jira-mcp"); err == nil {
		t.Fatalf("tools read with the former person's grant: %v (%v)", err, *used)
	}
	// Put it back to pA and hold the address: a held address counts as offboarded.
	if _, _, err := keys.changeOwner(ctx, "admin@example.com", nil, func(o *Owner, _ bool) (bool, error) {
		o.Person = pA
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := tr.Reader(ctx, "jira-mcp"); err != nil || !ok {
		t.Fatalf("reader back for pA: %v %v", ok, err)
	}
	var cm corev1.ConfigMap
	err = c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: OffboardedConfigMap}, &cm)
	if err == nil {
		cm.Data["held"] = `["admin@example.com"]`
		if err := c.Update(ctx, &cm); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := c.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS}, Data: map[string]string{"held": `["admin@example.com"]`}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, err := tr.Reader(ctx, "jira-mcp"); err != nil || ok {
		t.Fatalf("held address still a reader: %v %v", ok, err)
	}
	// and an unreadable held list fails closed
	cm = corev1.ConfigMap{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: OffboardedConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	cm.Data["held"] = `["admin@example.com"`
	if err := c.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tr.Reader(ctx, "jira-mcp"); err == nil {
		t.Fatal("an unreadable held list was ignored")
	}
}

// Codex MAJOR4: a hold committed in the owner record is refused by the broker for an external token even before the held
// list ConfigMap has the address (and with no held list at all).
func TestBrokerExternalTokenRefusedByOwnerHoldWithoutList(t *testing.T) {
	saas := newFakeSaaS(t)
	conns, _ := connFixture(t, saas)
	ctx := context.Background()
	grantWith(t, conns, gEmail, gPersonA, "at-person-a")
	if _, _, err := conns.Keys.changeOwner(ctx, gEmail, nil, func(o *Owner, _ bool) (bool, error) {
		o.Person = gPersonA
		o.Held = &PersonHeld{Source: srcAcme, Subject: "u-2", SubjectHash: "h", At: time.Now(), Via: ViaConsole}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	b := &Broker{Conns: conns}
	if tok, why := brokerAsk(t, b, "/v1/connection/jira", gEmail, externalPerson, "-"); tok != "" || why == "" {
		t.Fatalf("external token for an address held in the owner record: %q %q", tok, why)
	}
}
