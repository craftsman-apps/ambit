package oauth

import (
	"context"
	"net/url"
	"slices"
	"testing"
	"time"
)

// callback runs a sign-in of the named test identity at the callback and returns the answer's status.
func callback(t *testing.T, e *env, code string) int {
	t.Helper()
	e.hydra.addLogin("A", goodRequestURL(""))
	b := e.browser()
	st := e.startLogin(t, b, "A")
	return b.do("GET", "/callback?code="+code+"|"+url.QueryEscape(st)+"&state="+url.QueryEscape(st), nil, nil).Code
}

// U7: the callback binds the address to the account that signed in (the issuer the ID token was verified against and its sub),
// and puts the person ID into the login context.
func TestCallbackBindsThePersonAndPutsItIntoTheLoginContext(t *testing.T) {
	e := newEnv(t)
	if w := callback(t, e, "alice"); w != 302 {
		t.Fatalf("status %d", w)
	}
	if len(e.be.persons) != 1 || e.be.persons[0] != [3]string{"alice@acme.test", idpIss, "s1"} {
		t.Fatalf("Person calls: %v", e.be.persons)
	}
	if !slices.Equal(e.be.personGroups[0], []string{"eng"}) { // the groups of the verified ID token
		t.Fatalf("Person groups: %v", e.be.personGroups)
	}
	ctx := e.hydra.accepted["A"]["context"].(map[string]any)
	if ctx["ambit_person"] != "p-alice" || ctx["idp_sub"] != nil {
		t.Fatalf("login context: %v", ctx)
	}
}

// M-1b: Microsoft Entra ID compares the object ID oid at the tenant's v2 issuer (with tid equal to that tenant), not the
// per-application sub: two registrations of one tenant with different subs are one account. A provider that is not Entra
// uses sub even if it sends oid and tid, and an Entra token whose tid is not the issuer's tenant is refused.
func TestCallbackUsesEntraObjectID(t *testing.T) {
	e := newEnv(t)
	const iss = "https://login.microsoftonline.com/tenant-1111/v2.0"
	e.srv.Cfg.IdPIssuer = iss
	e.idp.claims["entra-app1"] = IDClaims{Issuer: iss, Subject: "pairwise-app1", OID: "oid-1", TID: "tenant-1111", Email: "alice@acme.test", EmailVerified: true}
	e.idp.claims["entra-app2"] = IDClaims{Issuer: iss, Subject: "pairwise-app2", OID: "oid-1", TID: "tenant-1111", Email: "alice@acme.test", EmailVerified: true}
	if w := callback(t, e, "entra-app1"); w != 302 {
		t.Fatalf("app1: status %d", w)
	}
	e.hydra.addLogin("B", goodRequestURL(""))
	b := e.browser()
	st := e.startLogin(t, b, "B")
	if w := b.do("GET", "/callback?code=entra-app2|"+url.QueryEscape(st)+"&state="+url.QueryEscape(st), nil, nil).Code; w != 302 {
		t.Fatalf("app2: status %d", w)
	}
	if len(e.be.persons) != 2 || e.be.persons[0] != [3]string{"alice@acme.test", iss, "oid-1"} || e.be.persons[1] != [3]string{"alice@acme.test", iss, "oid-1"} {
		t.Fatalf("Person calls: %v", e.be.persons)
	}
	// A tid that does not match the tenant of the verified issuer is refused; a non-Entra provider with oid/tid uses sub.
	e.idp.claims["entra-bad"] = IDClaims{Issuer: iss, Subject: "s", OID: "oid-2", TID: "tenant-other", Email: "alice@acme.test", EmailVerified: true}
	e.hydra.addLogin("C", goodRequestURL(""))
	b = e.browser()
	st = e.startLogin(t, b, "C")
	if w := b.do("GET", "/callback?code=entra-bad|"+url.QueryEscape(st)+"&state="+url.QueryEscape(st), nil, nil).Code; w != 302 {
		t.Fatalf("mismatched tid: status %d", w)
	}
	if len(e.be.persons) != 2 || e.hydra.accepted["C"] != nil {
		t.Fatalf("a token whose tid is not the issuer tenant was bound: persons %v accepted %v", e.be.persons, e.hydra.accepted["C"])
	}
	e2 := newEnv(t)
	e2.idp.claims["claims"] = IDClaims{Issuer: idpIss, Subject: "sub-1", OID: "oid-1", TID: "tid-1", Email: "alice@acme.test", EmailVerified: true}
	if w := callback(t, e2, "claims"); w != 302 {
		t.Fatalf("non-Entra with extra claims: %d", w)
	}
	if len(e2.be.persons) != 1 || e2.be.persons[0] != [3]string{"alice@acme.test", idpIss, "sub-1"} {
		t.Fatalf("a non-Entra provider must use sub: %v", e2.be.persons)
	}
}

// U7: an address that belonged to another account: the sign-in is refused with the reason address-reused and Hydra is not told to accept.
func TestCallbackRefusesAnAddressOfAnotherAccount(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	e.be.reused["alice@acme.test"] = true
	if w := callback(t, e, "alice"); w != 302 || e.hydra.rejected["A"] != "access_denied" || e.hydra.accepted["A"] != nil {
		t.Fatalf("status %d, rejected %q, accepted %v", w, e.hydra.rejected["A"], e.hydra.accepted["A"])
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-sign-in", "ambit.refusal": "address-reused", "ambit.actor": "alice@acme.test"})
}

// U7, U8: a held address is refused before the console is asked, with the reason address-held.
func TestCallbackRefusesAHeldAddressBeforeAskingTheConsole(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	e.deny.held["alice@acme.test"] = true
	if w := callback(t, e, "alice"); w != 302 || e.hydra.rejected["A"] != "access_denied" || e.hydra.accepted["A"] != nil {
		t.Fatalf("status %d, rejected %q", w, e.hydra.rejected["A"])
	}
	if len(e.be.persons) != 0 {
		t.Fatalf("the console was asked about a held address: %v", e.be.persons)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-sign-in", "ambit.refusal": "address-held", "ambit.actor": "alice@acme.test"})
}

// U7: the console does not answer: a 503 page, nothing accepted (fail closed).
func TestCallbackFailsClosedWhenTheConsoleCannotBind(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	e.be.personDown = true
	if w := callback(t, e, "alice"); w != 503 || e.hydra.accepted["A"] != nil || e.hydra.rejected["A"] != "" {
		t.Fatalf("status %d, accepted %v, rejected %q", w, e.hydra.accepted["A"], e.hydra.rejected["A"])
	}
	wantRecord(t, got, map[string]string{"ambit.refusal": "person-unavailable", "ambit.refusal.status": "503"})
}

// U7: a sign-in that any earlier check refuses never reaches the binding (a forged token must not hold an address).
func TestRefusedSignInsNeverReachThePersonBinding(t *testing.T) {
	for _, code := range []string{"other", "badnon", "carol", "svc", "noat", "bob", "fail"} {
		e := newEnv(t)
		callback(t, e, code)
		if len(e.be.persons) != 0 || e.hydra.accepted["A"] != nil {
			t.Errorf("%s: Person calls %v, accepted %v", code, e.be.persons, e.hydra.accepted["A"])
		}
	}
}

// U7: the consent gives the person to the agent and puts it into the access token next to the email.
func TestConsentPassesThePersonAndTheTokenCarriesIt(t *testing.T) {
	e := newEnv(t)
	e.hydra.addConsent("C1", "alice@acme.test", goodRequestURL(""))
	b := e.browser()
	f := consentForm(t, b, "C1")
	f.Set("action", "allow")
	if w := b.do("POST", "/consent", f, origin); w.Code != 302 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if len(e.be.created) != 1 || e.be.created[0].Person != "p-alice-test" {
		t.Fatalf("agent input: %+v", e.be.created)
	}
	claims := e.hydra.accepted["C1"]["session"].(map[string]any)["access_token"].(map[string]any)
	if claims["ambit_person"] != "p-alice-test" || claims["email"] != "alice@acme.test" {
		t.Fatalf("claims: %v", claims)
	}
}

// U7: a login that has no person (accepted by a 0.8.2 replica during the rolling upgrade) is refused at the page and at the form.
func TestConsentWithoutAPersonIsRefused(t *testing.T) {
	e := newEnv(t)
	e.hydra.addConsent("C1", "alice@acme.test", goodRequestURL(""))
	delete(e.hydra.consents["C1"].Context, "ambit_person")
	b := e.browser()
	e.bind(b, "C1")
	if w := b.do("GET", "/consent?consent_challenge=C1", nil, nil); w.Code != 400 {
		t.Fatalf("page: %d", w.Code)
	}
	f := url.Values{"challenge": {"C1"}, "csrf": {"x"}, "action": {"allow"}}
	if w := b.do("POST", "/consent", f, origin); w.Code == 302 || len(e.be.created) != 0 || e.hydra.accepted["C1"] != nil {
		t.Fatalf("form: %d, agents %v, accepted %v", w.Code, e.be.created, e.hydra.accepted["C1"])
	}
}

// U7: the token hook sends the token's person to the console, refuses a token whose person is not current, refuses a held
// address with the reason address-held, and lets a grant without a person refresh.
func TestTokenHookChecksThePerson(t *testing.T) {
	e := newEnv(t)
	got := e.records()
	grant := NewGrantID(e.now.Add(-time.Hour))
	sess := func(email, person string) map[string]any {
		x := map[string]any{"ambit_agent": "a1", "ambit_grant": grant, "email": email}
		if person != "" {
			x["ambit_person"] = person
		}
		return map[string]any{"subject": email, "extra": x}
	}
	if w := hook(e, sess("alice@acme.test", "p-now")); w.Code != 204 || e.be.activePersons[len(e.be.activePersons)-1] != "p-now" {
		t.Fatalf("a token of the current person: %d, persons sent %v", w.Code, e.be.activePersons)
	}
	e.be.stalePerson = "p-now"
	if w := hook(e, sess("alice@acme.test", "p-former")); w.Code != 403 {
		t.Errorf("a token of a former person: %d, want 403", w.Code)
	}
	if w := hook(e, sess("alice@acme.test", "")); w.Code != 204 {
		t.Errorf("a grant made before ambit_person existed: %d, want 204", w.Code)
	}
	e.deny.held["alice@acme.test"] = true
	if w := hook(e, sess("alice@acme.test", "p-now")); w.Code != 403 {
		t.Errorf("a held address: %d, want 403", w.Code)
	}
	wantRecord(t, got, map[string]string{"ambit.refusal.area": "oauth-token", "ambit.refusal": "address-held", "ambit.actor": "alice@acme.test"})
	e.deny.off["alice@acme.test"] = true // on both lists: told as offboarded
	hook(e, sess("alice@acme.test", "p-now"))
	wantRecord(t, got, map[string]string{"ambit.refusal": "offboarded"})
}

// U8: ConfigDeny reads key held: Offboarded is true for both lists, Held says which; an unreadable list fails closed.
func TestConfigDenyReadsTheHeldList(t *testing.T) {
	data := map[string]map[string]string{OffboardedConfigMap: {"emails": `["gone@acme.test"]`, "held": `["Held@Acme.test", "both@acme.test"]`}}
	data[OffboardedConfigMap]["emails"] = `["gone@acme.test", "both@acme.test"]`
	now := time.Now()
	d := &ConfigDeny{MaxAge: time.Minute, Now: func() time.Time { return now },
		Get: func(_ context.Context, n string) (map[string]string, error) { return data[n], nil }}
	if err := d.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	for email, want := range map[string][2]bool{"held@acme.test": {true, true}, "gone@acme.test": {true, false}, "both@acme.test": {true, false}, "alice@acme.test": {false, false}} {
		off, err1 := d.Offboarded(email)
		held, err2 := d.Held(email)
		if err1 != nil || err2 != nil || off != want[0] || held != want[1] {
			t.Errorf("%s: offboarded %v held %v (%v %v), want %v", email, off, held, err1, err2, want)
		}
	}
	data[OffboardedConfigMap]["held"] = `{"not":"a list"}`
	if err := d.Refresh(context.Background()); err == nil {
		t.Fatal("an unreadable held list must be an error")
	}
	now = now.Add(2 * time.Minute) // the good list goes stale: fail closed
	if _, err := d.Offboarded("held@acme.test"); err == nil {
		t.Fatal("a stale list must not answer")
	}
}
