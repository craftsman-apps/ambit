package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// M-1c: issuer strings are normalised (trailing slash) on both sides: they are one source.
func TestIssuerTrailingSlashIsOneSource(t *testing.T) {
	s, _ := personSvc(t)
	ctx := context.Background()
	p := mustBind(t, s, userEmail, signIn1("https://login.acme.test/", "u-1"))
	if o := ownerOf(t, s, userEmail); o.Identities[0].Source != "https://login.acme.test" {
		t.Fatalf("source not normalised: %q", o.Identities[0].Source)
	}
	if got := mustBind(t, s, userEmail, signIn1("https://login.acme.test///", "u-1")); got != p {
		t.Fatalf("same account with a trailing slash: %q, want %q", got, p)
	}
	if _, err := s.BindPerson(ctx, userEmail, signIn1("https://login.acme.test", "u-2"), ViaOAuth); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("another account of the same source (no slash): %v", err)
	}
	// the console's connector map normalises too
	if got, _ := signInIdentity(map[string]string{"okta": "https://acme.okta.test/"}, "okta", "u"); got.Source != "https://acme.okta.test" {
		t.Fatalf("signInIdentity source %q", got.Source)
	}
}

// M-1b: Microsoft Entra ID compares the object ID oid (the issuer carries the tenant), not the per-application sub; two
// applications of one tenant with different subs are the same account and a different object ID holds.
func TestEntraComparesOIDWithTenant(t *testing.T) {
	s, _ := personSvc(t)
	ctx := context.Background()
	const issuer = "https://login.microsoftonline.com/tenant-1111/v2.0"
	p := mustBind(t, s, userEmail, signIn1(issuer, "oid-0001"))
	if got := mustBind(t, s, userEmail, signIn1(issuer+"/", "oid-0001")); got != p {
		t.Fatalf("same object ID: %q, want %q", got, p)
	}
	if _, err := s.BindPerson(ctx, userEmail, signIn1(issuer, "oid-0002"), ViaOAuth); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("another object ID of the tenant: %v", err)
	}
}

// M-2: not-this-account ends the hold, keeps the person and its identities, records the refused account's keyed hash, and
// does not hold the address again or end the person's sessions again on the next sign-in of the refused account.
func TestNotThisAccountRefusesTheAccountForGood(t *testing.T) {
	s, _ := personSvc(t)
	ctx := context.Background()
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	if _, err := s.BindPerson(ctx, userEmail, signIn1(srcAcme, "u-2"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatal(err)
	}
	// the hold ended the sessions; the person signs in again after the decision
	s.Sessions.Add("keep-me", userEmail, time.Now().Add(time.Hour).Unix())
	got, err := s.ResolveNotThisAccount(ctx, userEmail, "admin@acme.com", time.Time{})
	if err != nil || got != p {
		t.Fatalf("not-this-account: %q %v", got, err)
	}
	o := ownerOf(t, s, userEmail)
	if o.Held != nil || o.Person != p || len(o.Identities) != 1 || o.Identities[0].Subject != "u-1" || len(o.Refused) != 1 ||
		o.Refused[0].SubjectHash != s.subjectHash(srcAcme, "u-2") || o.Refused[0].Source != srcAcme || o.Generation != 1 {
		t.Fatalf("owner after not-this-account: %+v", o)
	}
	if l := heldList(t, s); len(l) != 0 {
		t.Fatalf("held list %v", l)
	}
	if !s.Sessions.Valid("keep-me") {
		t.Fatal("the decision ended the person's sessions again")
	}
	ev := personEvents(t, s, "person-resolved")
	if len(ev) != 1 || !strings.Contains(ev[0].Detail, "decision=not-this-account") || !strings.Contains(ev[0].Detail, "person="+p) {
		t.Fatalf("events %+v", ev)
	}
	// the refused account's next sign-in is refused without a new hold and without ending the session again
	if _, err := s.BindPerson(ctx, userEmail, signIn1(srcAcme, "u-2"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("refused account again: %v", err)
	}
	o2 := ownerOf(t, s, userEmail)
	if o2.Held != nil {
		t.Fatalf("the refused account held the address again: %+v", o2.Held)
	}
	if l := heldList(t, s); len(l) != 0 {
		t.Fatalf("held list after the refused sign-in: %v", l)
	}
	if !s.Sessions.Valid("keep-me") {
		t.Fatal("the refused sign-in ended the current person's sessions")
	}
	// the current account still signs in
	if got := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1")); got != p {
		t.Fatalf("current account: %q", got)
	}
	if _, err := s.ResolveNotThisAccount(ctx, userEmail, "admin@acme.com", time.Time{}); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("repeat: %v", err)
	}
}

// M-2 and L-5: a hold by a former person's account is shown as formerPerson, same-person is refused for it, the bulk decision
// skips and reports it, and not-this-account ends it; the hold time (at) ties a decision to the hold the admin saw.
func TestFormerPersonHoldAndHoldTime(t *testing.T) {
	f := newPeopleFix(t)
	ctx := context.Background()
	_, _ = f.hold()
	admin := f.cookie("admin@example.com", RoleAdmin, true)
	path := "/api/people/" + heldEmail + "/resolve"
	if r := f.do("POST", path, admin, map[string]any{"decision": "new-person", "rulesChecked": true}); r.Code != 200 {
		t.Fatalf("new-person: %d %s", r.Code, r.Body)
	}
	// the former person's account signs in: it is held again (previous[].accounts), shown as formerPerson
	if _, err := f.keys.BindPerson(ctx, heldEmail, signIn1(srcAcme, "u-1"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("former account: %v", err)
	}
	r := f.do("GET", "/api/people/held", admin, nil)
	var list struct{ Held []HeldView }
	_ = json.Unmarshal(r.Body.Bytes(), &list)
	if r.Code != 200 || len(list.Held) != 1 || !list.Held[0].FormerPerson || list.Held[0].Subject != "u-1" || list.Held[0].KnownSubject != "u-2" {
		t.Fatalf("held view: %d %s", r.Code, r.Body)
	}
	heldAt := list.Held[0].At
	// same-person is refused for it (409)
	if r := f.do("POST", path, admin, map[string]any{"decision": "same-person", "at": heldAt}); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "former person") {
		t.Fatalf("same-person on a former account: %d %s", r.Code, r.Body)
	}
	// bulk same-person-all-of-source skips and reports it
	r = f.do("POST", path, admin, map[string]any{"decision": "same-person-all-of-source", "confirm": srcAcme})
	var res ResolveResult
	_ = json.Unmarshal(r.Body.Bytes(), &res)
	if r.Code != 200 || res.Count != 0 || len(res.Skipped) != 1 || res.Skipped[0] != heldEmail {
		t.Fatalf("bulk on a former account: %d %s", r.Code, r.Body)
	}
	if o := ownerOf(t, f.keys, heldEmail); o.Held == nil {
		t.Fatal("the skipped hold was decided")
	}
	// a decision with another hold time is refused 409 (the hold may have ended and come back)
	wrong := heldAt.Add(-time.Minute)
	if r := f.do("POST", path, admin, map[string]any{"decision": "not-this-account", "at": wrong}); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "held again") {
		t.Fatalf("wrong hold time: %d %s", r.Code, r.Body)
	}
	if o := ownerOf(t, f.keys, heldEmail); o.Held == nil {
		t.Fatal("a decision with the wrong hold time changed the record")
	}
	// keep a session across the not-this-account decision
	keep := Session{ID: "keep-session", Email: heldEmail, Role: RoleViewer, Exp: time.Now().Add(time.Hour).Unix()}
	f.keys.Sessions.AddSession(keep)
	r = f.do("POST", path, admin, map[string]any{"decision": "not-this-account", "at": heldAt})
	_ = json.Unmarshal(r.Body.Bytes(), &res)
	if r.Code != 200 || !res.Done || res.Person == "" {
		t.Fatalf("not-this-account: %d %s", r.Code, r.Body)
	}
	o := ownerOf(t, f.keys, heldEmail)
	if o.Held != nil || o.Person != res.Person || !f.keys.Sessions.Valid("keep-session") {
		t.Fatalf("after not-this-account: %+v valid=%v", o, f.keys.Sessions.Valid("keep-session"))
	}
	// the former account is now refused without a hold or a new session end
	if _, err := f.keys.BindPerson(ctx, heldEmail, signIn1(srcAcme, "u-1"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("former account after not-this-account: %v", err)
	}
	if o := ownerOf(t, f.keys, heldEmail); o.Held != nil || len(heldList(t, f.keys)) != 0 || !f.keys.Sessions.Valid("keep-session") {
		t.Fatalf("refused account held the address or ended sessions: %+v", o.Held)
	}
}

// L-4: offboarding stops before a step when the decision run no longer holds the address.
func TestOffboardStopsWhenTheDecisionRunLostTheAddress(t *testing.T) {
	_, s, saas, _ := scimFixture(t)
	ctx := context.Background()
	newKey(t, s, "user02@example.com")
	before, _ := s.Keys.List(ctx, "user02@example.com")
	if len(before) != 1 || s.Sessions.Len() == 0 {
		t.Fatalf("fixture: %d keys, %d sessions", len(before), s.Sessions.Len())
	}
	var steps []string
	rec := s.offboard(ctx, "user02@example.com", "test", false, func(step string) bool {
		steps = append(steps, step)
		return len(steps) <= 2 // live for the grants checks; lost before sessions
	})
	if rec.CompleteSuccess || len(steps) < 3 || steps[len(steps)-1] != "sessions" {
		t.Fatalf("offboard steps %v rec %+v", steps, rec)
	}
	if s.Sessions.Len() == 0 {
		t.Fatal("the stalled run ended sessions after it lost the address")
	}
	if keys, _ := s.Keys.List(ctx, "user02@example.com"); len(keys) != 1 {
		t.Fatalf("the stalled run changed keys: %d", len(keys))
	}
	saas.mu.Lock()
	revoked := len(saas.revoked)
	saas.mu.Unlock()
	if revoked == 0 {
		t.Fatal("the grants step before the loss did not run")
	}
	// without a live check (an ordinary SCIM offboarding) it runs to the end
	rec = s.Offboard(ctx, "user02@example.com", "test")
	if !rec.CompleteSuccess || s.Sessions.Len() != 0 {
		t.Fatalf("ordinary offboarding: %+v sessions %d", rec, s.Sessions.Len())
	}
}

// L-3: the hold retries the key held write for a few seconds; and the fast loop (AdvanceStops) finishes a missing entry.
func TestHoldRetriesTheHeldListAndTheFastLoopRepairsIt(t *testing.T) {
	oldWindow, oldStep := holdListRetryWindow, holdListRetryStep
	holdListRetryWindow, holdListRetryStep = 2*time.Second, time.Millisecond
	defer func() { holdListRetryWindow, holdListRetryStep = oldWindow, oldStep }()
	failures := 2
	s, _ := newKeySvcWith(t, interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if cm, ok := obj.(*corev1.ConfigMap); ok && cm.Name == OffboardedConfigMap && failures > 0 {
			failures--
			return errors.New("api server down")
		}
		return c.Create(ctx, obj, opts...)
	}})
	s.PersonKey, s.Sessions = testPersonKey, NewSessionStore()
	ctx := context.Background()
	mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	if _, err := s.BindPerson(ctx, userEmail, signIn1(srcAcme, "u-2"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("hold: %v", err)
	}
	if l := heldList(t, s); len(l) != 1 || l[0] != userEmail {
		t.Fatalf("the retry did not write the held list: %v (failures left %d)", l, failures)
	}
	// a missing entry (lost after a decision or an edit) is repaired by the fast loop, not only the hourly repair
	if err := s.setHeldListed(ctx, userEmail, false); err != nil {
		t.Fatal(err)
	}
	if l := heldList(t, s); len(l) != 0 {
		t.Fatalf("test setup: %v", l)
	}
	if _, err := s.AdvanceStops(ctx); err != nil {
		t.Fatal(err)
	}
	if l := heldList(t, s); len(l) != 1 || l[0] != userEmail {
		t.Fatalf("AdvanceStops did not repair the held list: %v", l)
	}
}

// L-7 capture: an unreadable offboarding/held list keeps the last good list and stops the windows of its admins.
func TestCaptureUnreadableHeldListUsesTheLastGoodList(t *testing.T) {
	c, k := captureFixture(t, nil)
	ctx := context.Background()
	req1 := goodRequest()
	req1.Admin = "good@corp.example"
	w1, err := c.Start(ctx, req1)
	if err != nil {
		t.Fatal(err)
	}
	heldCM := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS},
		Data: map[string]string{"held": `["held.admin@corp.example"]`}}
	if err := k.Create(ctx, heldCM); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if st := stateOf(t, k, w1.Name); st.State != "Active" {
		t.Fatalf("a good list stopped an unrelated window: %+v", st)
	}
	// a window of the admin in the last good held list, started while the list is not yet looked at
	req2 := goodRequest()
	req2.Admin = "held.admin@corp.example"
	w2, err := c.Start(ctx, req2)
	if err != nil {
		t.Fatal(err)
	}
	// the list becomes unreadable: the last good list stays in force
	heldCM.Data["held"] = `["held.admin@corp.example"`
	if err := k.Update(ctx, heldCM); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if st := stateOf(t, k, w2.Name); st.State != v1.CaptureStopped || !strings.Contains(st.Stopped.Why, "held") {
		t.Fatalf("an unreadable held list did not stop the window of its admin: %+v", st)
	}
}

// L-8: waitAgentsStopped waits until the former person's person-mode agent is stopped before ending the hold, and its
// timeout leaves the address held and resolving for the repair.
func TestNewPersonWaitForAgentStopAndTimeoutLeavesTheAddressHeld(t *testing.T) {
	oldWait, oldStep := agentStopWait, agentStopStep
	agentStopWait, agentStopStep = time.Second, 2*time.Millisecond
	defer func() { agentStopWait, agentStopStep = oldWait, oldStep }()
	f := newPeopleFix(t)
	ctx := context.Background()
	f.keys.Agents, f.keys.RecordKey = defaultAgents, testRecordKey
	p, _ := f.hold()
	a := Agent{Name: "former-person-agent", DisplayName: "fp", Owner: heldEmail, OwnerPerson: p, Mode: ModePerson, Platform: "other",
		Scope: []string{}, ConnectionConsent: []string{}, State: StateStopping, Rev: 1, Created: time.Now()}
	if err := f.c.Create(ctx, f.keys.record(a)); err != nil {
		t.Fatal(err)
	}
	// the wait sees the agent become stopped while it waits
	go func() {
		time.Sleep(10 * time.Millisecond)
		f.keys.mu.Lock()
		_, _ = f.keys.changeAgent(ctx, a.Name, func(cur *Agent) (bool, error) {
			cur.State = StateStopped
			return true, nil
		})
		f.keys.mu.Unlock()
	}()
	start := time.Now()
	if err := f.people.waitAgentsStopped(ctx, heldEmail); err != nil {
		t.Fatalf("wait did not see the stop: %v", err)
	}
	if time.Since(start) < 5*time.Millisecond {
		t.Fatal("wait returned before the agent was stopped")
	}
	// make the agent active again: a real decision waits, times out, and leaves the address held for the repair
	f.keys.mu.Lock()
	_, _ = f.keys.changeAgent(ctx, a.Name, func(cur *Agent) (bool, error) {
		cur.State = StateActive
		return true, nil
	})
	f.keys.mu.Unlock()
	agentStopWait = 30 * time.Millisecond
	admin := f.cookie("admin@example.com", RoleAdmin, true)
	r := f.do("POST", "/api/people/"+heldEmail+"/resolve", admin, map[string]any{"decision": "new-person", "rulesChecked": true})
	var res ResolveResult
	_ = json.Unmarshal(r.Body.Bytes(), &res)
	o := ownerOf(t, f.keys, heldEmail)
	if r.Code != http.StatusAccepted || res.Done || o.Held == nil || o.Resolving == nil {
		t.Fatalf("timeout must leave the address held and resolving: %d %s owner %+v", r.Code, r.Body, o)
	}
	if got, _ := f.keys.GetAgent(ctx, a.Name); got.State != StateStopping {
		t.Fatalf("agent state after stop request: %s", got.State)
	}
	// once the stop is confirmed (the gateways acknowledged), the repair finishes the decision
	f.keys.mu.Lock()
	_, _ = f.keys.changeAgent(ctx, a.Name, func(cur *Agent) (bool, error) {
		cur.State = StateStopped
		return true, nil
	})
	f.keys.mu.Unlock()
	base := time.Now()
	f.keys.Now = func() time.Time { return base.Add(resolveWindow + time.Minute) }
	if err := f.people.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	o = ownerOf(t, f.keys, heldEmail)
	if o.Held != nil || o.Resolving != nil || o.Generation != 2 {
		t.Fatalf("the repair did not finish the decision after the stop: %+v", o)
	}
}

// Opus L-1: a SCIM create active during a running "new person" decision answers retryable (503) and changes nothing: the
// decision keeps the address and finishes with a new person once the former person's agent is confirmed stopped.
func TestNewPersonDecisionRefusesSCIMReleaseWhileResolving(t *testing.T) {
	oldWait, oldStep := agentStopWait, agentStopStep
	agentStopWait, agentStopStep = 10*time.Second, 2*time.Millisecond
	defer func() { agentStopWait, agentStopStep = oldWait, oldStep }()
	f := newPeopleFix(t)
	f.scim.Windows = f.win
	ctx := context.Background()
	f.keys.Agents, f.keys.RecordKey = defaultAgents, testRecordKey
	p, _ := f.hold()
	a := Agent{Name: "former-agent", DisplayName: "fp", Owner: heldEmail, OwnerPerson: p, Mode: ModePerson, Platform: "other",
		Scope: []string{}, Grants: []string{"g-abc123-AbCdEfGhIj"}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: time.Now()}
	if err := f.c.Create(ctx, f.keys.record(a)); err != nil {
		t.Fatal(err)
	}
	admin := f.cookie("admin@example.com", RoleAdmin, true)
	type result struct {
		code int
		body string
	}
	done := make(chan result, 1)
	go func() {
		r := f.do("POST", "/api/people/"+heldEmail+"/resolve", admin, map[string]any{"decision": "new-person", "rulesChecked": true})
		done <- result{r.Code, r.Body.String()}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		o := ownerOf(t, f.keys, heldEmail)
		ag, _ := f.keys.GetAgent(ctx, a.Name)
		if o.Resolving != nil && o.Offboarded && ag.State == StateStopping {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the decision did not reach the agent stop wait: owner %+v agent %+v", o, ag)
		}
		time.Sleep(2 * time.Millisecond)
	}
	// The identity provider creates an active SCIM user while the decision waits for the stop confirmation.
	mux := http.NewServeMux()
	f.scim.register(mux)
	scimBody := map[string]any{"schemas": []string{scimUserSchema}, "userName": heldEmail,
		"active": true, "emails": []any{map[string]any{"value": heldEmail, "primary": true}}}
	r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, scimBody)
	if r.Code != http.StatusServiceUnavailable {
		t.Fatalf("SCIM create during the decision: %d %s, want 503", r.Code, r.Body)
	}
	o := ownerOf(t, f.keys, heldEmail)
	if o.Held == nil || o.Resolving == nil || o.Released || !o.Offboarded {
		t.Fatalf("the SCIM create changed the running decision's record: %+v", o)
	}
	api := &OAuthAPI{Keys: f.keys, Now: time.Now}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/internal/oauth/v1/active", strings.NewReader(`{"agent":"`+a.Name+`","grant":"g-abc123-AbCdEfGhIj","scope":[],"person":"`+p+`"}`))
	api.active(rec, req)
	if strings.Contains(rec.Body.String(), `"active":true`) {
		t.Fatalf("active for the former person's agent during the decision: %s", rec.Body)
	}
	// The gateways confirm the stop; the decision finishes with a new person.
	f.keys.mu.Lock()
	_, err := f.keys.changeAgent(ctx, a.Name, func(cur *Agent) (bool, error) {
		cur.State = StateStopped
		return true, nil
	})
	f.keys.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		if res.code != http.StatusOK {
			t.Fatalf("decision after the agent stopped: %d %s", res.code, res.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the decision did not finish after the agent stopped")
	}
	o = ownerOf(t, f.keys, heldEmail)
	if o.Resolving != nil || o.Held != nil || o.Person == p || o.Offboarded || o.Generation != 2 {
		t.Fatalf("decision record after finishing: %+v", o)
	}
	// The identity provider retries the SCIM create now that the decision is finished.
	r = scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, scimBody)
	if r.Code != http.StatusCreated {
		t.Fatalf("retried SCIM create after the decision: %d %s", r.Code, r.Body)
	}
}

// Codex MINOR4: the decision fence is checked at commit under the mutation's own lock: a superseded run changes nothing.
func TestDecisionFenceStopsMutationsAtCommit(t *testing.T) {
	f := newPeopleFix(t)
	ctx := context.Background()
	_, key := f.hold()
	f.keys.Agents, f.keys.RecordKey = defaultAgents, testRecordKey
	ag := Agent{Name: "fenced-agent", DisplayName: "x", Owner: heldEmail, OwnerPerson: ownerOf(t, f.keys, heldEmail).Person, Mode: ModePerson,
		Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: time.Now()}
	if err := f.c.Create(ctx, f.keys.record(ag)); err != nil {
		t.Fatal(err)
	}
	g, err := f.people.Conns.Store.GetAny(ctx, heldEmail, "jira")
	if err != nil || g == nil {
		t.Fatalf("fixture grant: %+v %v", g, err)
	}
	lost := func() error { return errDecisionLost }
	fenced := withDecisionFence(ctx, lost)
	if _, err := f.keys.OffboardKeys(fenced, heldEmail, "test"); !errors.Is(err, errDecisionLost) {
		t.Fatalf("OffboardKeys: %v", err)
	}
	if _, err := f.keys.getKey(ctx, key.ID); err != nil {
		t.Fatalf("fenced OffboardKeys deleted a key: %v", err)
	}
	if _, _, _, err := f.keys.OffboardAgents(fenced, heldEmail, "test"); !errors.Is(err, errDecisionLost) {
		t.Fatalf("OffboardAgents: %v", err)
	}
	if got, _ := f.keys.GetAgent(ctx, ag.Name); got.State != StateActive {
		t.Fatalf("fenced OffboardAgents changed the agent: %+v", got)
	}
	if _, err := f.people.Conns.Revoke(fenced, g); !errors.Is(err, errDecisionLost) {
		t.Fatalf("Revoke: %v", err)
	}
	if got, _ := f.people.Conns.Store.GetAny(ctx, heldEmail, "jira"); got == nil {
		t.Fatal("fenced Revoke deleted the grant")
	}
	if _, _, err := f.keys.changeOwner(ctx, heldEmail, nil, func(o *Owner, _ bool) (bool, error) {
		o.Offboarded = true
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.keys.Reactivate(fenced, heldEmail); !errors.Is(err, errDecisionLost) {
		t.Fatalf("Reactivate: %v", err)
	}
	if _, err := f.keys.ExposeIssuedBy(fenced, heldEmail, "test"); !errors.Is(err, errDecisionLost) {
		t.Fatalf("ExposeIssuedBy: %v", err)
	}
}

// Codex MINOR4: hold times are unique identifiers even with a fixed clock: two holds of an address get different at values.
func TestHoldTimesAreDistinctWithAFixedClock(t *testing.T) {
	s, _ := personSvc(t)
	ctx := context.Background()
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	if _, err := s.BindPerson(ctx, userEmail, signIn1(srcAcme, "u-2"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatal(err)
	}
	at1 := ownerOf(t, s, userEmail).Held.At
	if _, err := s.ResolveNotThisAccount(ctx, userEmail, "admin@acme.com", at1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindPerson(ctx, userEmail, signIn1(srcAcme, "u-3"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatal(err)
	}
	o := ownerOf(t, s, userEmail)
	if o.Held == nil || !o.Held.At.After(at1) || o.Held.At.Equal(at1) || o.Person != p {
		t.Fatalf("the second hold did not get a new at: first %v, owner %+v", at1, o)
	}
}

// Codex LOW2: an explicit held:null is an unreadable list in the shared parser, capture and broker (fail closed).
func TestHeldNullIsUnreadableEverywhere(t *testing.T) {
	if _, err := readHeldList(&corev1.ConfigMap{Data: map[string]string{"held": "null"}}); err == nil {
		t.Fatal("readHeldList accepted null")
	}
	c, k := captureFixture(t, nil)
	ctx := context.Background()
	req := goodRequest()
	req.Admin = "held.admin@corp.example"
	w, err := c.Start(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS}, Data: map[string]string{"held": `["held.admin@corp.example"]`}}
	if err := k.Create(ctx, cm); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	// another window of the admin in the last good list, then the list becomes null: the last good list stays in force
	req2 := goodRequest()
	req2.Admin = "held.admin@corp.example"
	w2, err := c.Start(ctx, req2)
	if err != nil {
		t.Fatal(err)
	}
	cm.Data["held"] = "null"
	if err := k.Update(ctx, cm); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if st := stateOf(t, k, w2.Name); st.State != v1.CaptureStopped || !strings.Contains(st.Stopped.Why, "held") {
		t.Fatalf("capture accepted null and stopped using the last good held list: %+v", st)
	}
	_ = w
	// broker: an external token is refused when the held list is null
	saas := newFakeSaaS(t)
	conns, cc := connFixture(t, saas)
	if err := cc.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS}, Data: map[string]string{"held": "null"}}); err != nil {
		t.Fatal(err)
	}
	grantWith(t, conns, gEmail, gPersonA, "at-person-a")
	b := &Broker{Conns: conns}
	if tok, _ := brokerAsk(t, b, "/v1/connection/jira", gEmail, externalPerson, "-"); tok != "" {
		t.Fatalf("the broker gave an external token with held:null: %q", tok)
	}
}

// Codex MAJOR6: an Entra issuer is one source regardless of the case of the tenant GUID and a trailing slash.
func TestEntraIssuerCaseIsOneSource(t *testing.T) {
	s, _ := personSvc(t)
	ctx := context.Background()
	const upper = "https://LOGIN.MICROSOFTONLINE.COM/AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE/v2.0"
	const lower = "https://login.microsoftonline.com/aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee/v2.0"
	p := mustBind(t, s, userEmail, signIn1(upper, "oid-1"))
	if o := ownerOf(t, s, userEmail); o.Identities[0].Source != lower {
		t.Fatalf("source not canonicalised: %q", o.Identities[0].Source)
	}
	if got := mustBind(t, s, userEmail, signIn1(lower+"/", "oid-1")); got != p {
		t.Fatalf("same object ID at the same tenant in another case: %q, want %q", got, p)
	}
	if _, err := s.BindPerson(ctx, userEmail, signIn1(lower, "oid-2"), ViaOAuth); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("another object ID: %v", err)
	}
}
