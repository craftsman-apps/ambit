package console

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// U6: agents belong to a person: AgentsOf, canManage, agentKeyMeta and the agent use answer match only the session's person.
func TestAgentsAreCheckedByPerson(t *testing.T) {
	s, _ := newAgentSvc(t)
	s.PersonKey = testPersonKey
	ctx := context.Background()
	const alice = "alice@acme.com"
	pA := mustBind(t, s, alice, signIn1(srcAcme, "u-a"))
	pB := mustBind(t, s, "bob@acme.com", signIn1(srcAcme, "u-b"))
	aliceSess := Session{Email: alice, Person: pA, SignedIn: t0.Unix(), Role: RoleViewer}

	a := mustAgent(t, s, aliceSess, AgentInput{DisplayName: "Ana Bot", Platform: "grok", Scope: []string{"crm/read"}})
	if a.OwnerPerson != pA || a.Owner != alice {
		t.Fatalf("person-mode agent must record the session's person: %+v", a)
	}
	// An itself-mode agent of a person records the owner's person (the admin's own person when the owner is the admin).
	admin := Session{Email: "admin@acme.com", Role: RoleAdmin, SignedIn: t0.Unix(), Person: mustBind(t, s, "admin@acme.com", signIn1(srcAcme, "u-admin"))}
	own := mustAgent(t, s, admin, AgentInput{DisplayName: "own", Mode: ModeItself, Name: "own-ci", Group: "ops"})
	if own.OwnerPerson != admin.Person {
		t.Fatalf("itself agent of the admin: %+v", own)
	}
	byAlice := mustAgent(t, s, admin, AgentInput{DisplayName: "alice-ci", Mode: ModeItself, Name: "alice-ci", Group: "ops", Owner: alice})
	if byAlice.OwnerPerson != pA {
		t.Fatalf("itself agent owned by alice must carry alice's person: %+v", byAlice)
	}
	groupOwned := mustAgent(t, s, admin, AgentInput{DisplayName: "group-ci", Mode: ModeItself, Name: "group-ci", Group: "ops", Owner: "group:platform"})
	if groupOwned.OwnerPerson != "" {
		t.Fatalf("a group owner has no person: %+v", groupOwned)
	}

	// A session of another person with the same email gets nothing and cannot manage or issue a key for the agent.
	other := Session{Email: alice, Person: pB, SignedIn: t0.Unix(), Role: RoleViewer}
	if got, err := s.AgentsOf(ctx, alice, pB); err != nil || len(got) != 0 {
		t.Fatalf("another person's list: %+v %v", got, err)
	}
	if got, err := s.AgentsOf(ctx, alice, pA); err != nil || len(got) != 2 {
		t.Fatalf("the person's list: %d %v", len(got), err)
	}
	if err := s.canManage(ctx, other, a, alice); !errors.Is(err, ErrNoAgent) {
		t.Fatalf("canManage for another person: %v", err)
	}
	if err := s.canManage(ctx, aliceSess, a, alice); err != nil {
		t.Fatalf("canManage for the person: %v", err)
	}
	newName := "x"
	if _, err := s.UpdateAgent(ctx, other, a.Name, AgentPatch{DisplayName: &newName}); !errors.Is(err, ErrNoAgent) {
		t.Fatalf("update by another person: %v", err)
	}
	if _, _, err := s.CreateAgentKey(ctx, other, a.Name, "k", 30, nil); !errors.Is(err, ErrNoAgent) {
		t.Fatalf("key by another person: %v", err)
	}
	if _, err := s.agentKeyMeta(ctx, a.Name, ModePerson, alice, pB, ""); !errors.Is(err, ErrNoAgent) {
		t.Fatalf("agentKeyMeta for another person: %v", err)
	}
	if meta, err := s.agentKeyMeta(ctx, a.Name, ModePerson, alice, pA, ""); err != nil || meta.Name != a.Name {
		t.Fatalf("agentKeyMeta for the person: %+v %v", meta, err)
	}
	// The agent use answer: ?agent= of another person is 404 (not confirmed); the owner's answers.
	// Use the catalog handler directly (no audit trail: the owner's answer is available=false, the other person's is 404).
	cat := &Catalog{Keys: s}
	for name, tc := range map[string]struct {
		sess Session
		code int
	}{
		"owner":    {aliceSess, 200},
		"other":    {other, 404},
		"admin":    {admin, 200},
		"stranger": {Session{Email: "x@acme.com", Person: pB, SignedIn: t0.Unix(), Role: RoleViewer}, 404},
	} {
		req := httptest.NewRequest("GET", "/api/usage/agents?agent="+a.Name, nil)
		rec := httptest.NewRecorder()
		cat.agentUseAnswer(rec, req, tc.sess)
		if rec.Code != tc.code {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
}

// U6: ownerPerson is inside the signed agent record: changing it outside the console fails agentFromRecord.
func TestAgentOwnerPersonIsSigned(t *testing.T) {
	s, _ := newAgentSvc(t)
	s.PersonKey = testPersonKey
	ctx := context.Background()
	pA := mustBind(t, s, "alice@acme.com", signIn1(srcAcme, "u-a"))
	a := mustAgent(t, s, Session{Email: "alice@acme.com", Person: pA, SignedIn: t0.Unix()}, AgentInput{DisplayName: "bot"})
	var cm corev1.ConfigMap
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: agentRecordPrefix + a.Name}, &cm); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cm.Data["agent.json"], `"ownerPerson":"`+pA+`"`) {
		t.Fatalf("record %s", cm.Data["agent.json"])
	}
	// changed by another writer: the signature no longer matches
	cm.Data["agent.json"] = strings.Replace(cm.Data["agent.json"], pA, "p-bbbbbbbbbbbbbbbbbbbbbbbb", 1)
	if _, err := s.agentFromRecord(&cm); err == nil || !strings.Contains(err.Error(), "was not written by the console") {
		t.Fatalf("tampered record accepted: %v", err)
	}
	// the repair deletes it (and its keys are then deleted as keys of no active agent)
	tampered := cm
	tampered.ResourceVersion = ""
	if err := s.Client.Delete(ctx, &cm); err != nil {
		t.Fatal(err)
	}
	if err := s.Client.Create(ctx, &tampered); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: agentRecordPrefix + a.Name}, &corev1.ConfigMap{}); !apierrors.IsNotFound(err) {
		t.Fatalf("tampered record not deleted by the repair: %v", err)
	}
}

// U6: MoveAgent to an unbound person is refused with the sentence; to a bound person stamped; to group: allowed.
func TestMoveAgentPersonRules(t *testing.T) {
	s, _ := newAgentSvc(t)
	s.PersonKey = testPersonKey
	ctx := context.Background()
	admin := Session{Email: "admin@acme.com", Role: RoleAdmin, SignedIn: t0.Unix()}
	a := mustAgent(t, s, admin, AgentInput{DisplayName: "ci", Mode: ModeItself, Name: "ci", Group: "ops", Owner: "group:platform"})
	if _, err := s.MoveAgent(ctx, admin, a.Name, "new@acme.com"); !errors.Is(err, ErrBadInput) || !strings.Contains(err.Error(), "This person has not signed in to Ambit since the upgrade. They must sign in once first.") {
		t.Fatalf("unbound person: %v", err)
	}
	if got, _ := s.GetAgent(ctx, a.Name); got.Owner != "group:platform" || got.OwnerPerson != "" {
		t.Fatalf("a refused move changed the agent: %+v", got)
	}
	p := mustBind(t, s, "new@acme.com", signIn1(srcAcme, "u-new"))
	moved, err := s.MoveAgent(ctx, admin, a.Name, "new@acme.com")
	if err != nil || moved.Owner != "new@acme.com" || moved.OwnerPerson != p {
		t.Fatalf("bound person: %+v %v", moved, err)
	}
	back, err := s.MoveAgent(ctx, admin, a.Name, "group:eng")
	if err != nil || back.Owner != "group:eng" || back.OwnerPerson != "" {
		t.Fatalf("group: %+v %v", back, err)
	}
}

// U6: a legacy agent (ownerPerson "") matches by email only while the migration window is open.
func TestLegacyAgentMatchesOnlyInWindow(t *testing.T) {
	s, _ := newAgentSvc(t)
	s.PersonKey = testPersonKey
	ctx := context.Background()
	const alice = "alice@acme.com"
	pA := mustBind(t, s, alice, signIn1(srcAcme, "u-a"))
	a := mustAgent(t, s, Session{Email: alice, Person: pA, SignedIn: t0.Unix()}, AgentInput{DisplayName: "bot"})
	// turn it into a legacy record (as one made by 0.8.2): write the signed record with ownerPerson ""
	a, err := s.changeAgent(ctx, a.Name, func(cur *Agent) (bool, error) {
		cur.OwnerPerson = ""
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sess := Session{Email: alice, Person: pA, SignedIn: t0.Unix()}
	if got, err := s.AgentsOf(ctx, alice, pA); err != nil || len(got) != 1 {
		t.Fatalf("legacy agent in the window: %d %v", len(got), err)
	}
	if err := s.canManage(ctx, sess, a, alice); err != nil {
		t.Fatalf("legacy canManage in window: %v", err)
	}
	if _, err := s.agentKeyMeta(ctx, a.Name, ModePerson, alice, pA, ""); err != nil {
		t.Fatalf("legacy agentKeyMeta in window: %v", err)
	}
	// end the window without running M4 (just the clock): legacy agents no longer match.
	var cm corev1.ConfigMap
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: MigrationConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	cm.Data[migrationWindowKey] = t0.Add(-time.Hour).Format(time.RFC3339)
	if err := s.Client.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}
	if got, err := s.AgentsOf(ctx, alice, pA); err != nil || len(got) != 0 {
		t.Fatalf("legacy agent after the window: %d %v", len(got), err)
	}
	if err := s.canManage(ctx, sess, a, alice); !errors.Is(err, ErrNoAgent) {
		t.Fatalf("legacy canManage after the window: %v", err)
	}
	if _, err := s.agentKeyMeta(ctx, a.Name, ModePerson, alice, pA, ""); !errors.Is(err, ErrNoAgent) {
		t.Fatalf("legacy agentKeyMeta after the window: %v", err)
	}
}

// U6: the hourly repair stops a person-mode agent of another person and orphans an itself-mode one, with the person IDs in History.
func TestRepairStopsOrOrphansAgentsOfAnotherPerson(t *testing.T) {
	s, _ := newAgentSvc(t)
	s.PersonKey = testPersonKey
	ctx := context.Background()
	const alice = "alice@acme.com"
	pA := mustBind(t, s, alice, signIn1(srcAcme, "u-a"))
	pB := mustBind(t, s, "bob@acme.com", signIn1(srcAcme, "u-b"))
	sess := Session{Email: alice, Person: pA, SignedIn: t0.Unix()}
	pa := mustAgent(t, s, sess, AgentInput{DisplayName: "person agent"})
	ia := mustAgent(t, s, Session{Email: "admin@acme.com", Role: RoleAdmin, SignedIn: t0.Unix()}, AgentInput{DisplayName: "itself", Mode: ModeItself, Name: "itself-ci", Group: "ops", Owner: alice})
	if pa.OwnerPerson != pA || ia.OwnerPerson != pA {
		t.Fatalf("fixture: %+v %+v", pa, ia)
	}
	// the address now belongs to another person (the agents were not stamped with the new person)
	if _, _, err := s.changeOwner(ctx, alice, nil, func(o *Owner, _ bool) (bool, error) {
		o.Person = pB
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetAgent(ctx, pa.Name); got.State != StateStopping && got.State != StateStopped {
		t.Fatalf("person-mode agent of another person still %s", got.State)
	}
	if got, _ := s.GetAgent(ctx, ia.Name); got.OrphanedAt == nil {
		t.Fatalf("itself-mode agent of another person not orphaned: %+v", got)
	}
	var stopEv, orphanEv *KeyEvent
	ev, _ := keyChanges(s)
	for i := range ev {
		if ev[i].Action == "agent-person-stop" {
			stopEv = &ev[i]
		}
		if ev[i].Action == "agent-orphaned" && strings.Contains(ev[i].Detail, "ownerPerson="+pA) {
			orphanEv = &ev[i]
		}
	}
	if stopEv == nil || !strings.Contains(stopEv.Detail, "ownerPerson="+pA) || !strings.Contains(stopEv.Detail, "currentPerson="+pB) {
		t.Fatalf("no stop event with the person IDs: %+v", stopEv)
	}
	if orphanEv == nil || !strings.Contains(orphanEv.Detail, "currentPerson="+pB) {
		t.Fatalf("no orphan event with the person IDs: %+v", orphanEv)
	}
}

// U6: OAuth active is false for an agent of another person (the agent's ownerPerson is not the address's current person).
func TestOAuthActiveRefusesAgentOfAnotherPerson(t *testing.T) {
	s, _ := newAgentSvc(t)
	s.PersonKey = testPersonKey
	ctx := context.Background()
	const alice = "alice@acme.com"
	pA := mustBind(t, s, alice, signIn1(srcAcme, "u-a"))
	sess := Session{Email: alice, Person: pA, SignedIn: t0.Unix()}
	ag := mustAgent(t, s, sess, AgentInput{DisplayName: "bot", Scope: []string{}, Grant: "g-abc123-AbCdEfGhIj"})
	pB := mustBind(t, s, "bob@acme.com", signIn1(srcAcme, "u-b"))
	if _, _, err := s.changeOwner(ctx, alice, nil, func(o *Owner, _ bool) (bool, error) {
		o.Person = pB
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	a := &OAuthAPI{Keys: s, Now: func() time.Time { return t0 }}
	call := func(person string) bool {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/internal/oauth/v1/active", strings.NewReader(`{"agent":"`+ag.Name+`","grant":"g-abc123-AbCdEfGhIj","scope":[],"person":"`+person+`"}`))
		a.active(rec, req)
		return strings.Contains(rec.Body.String(), `"active":true`)
	}
	if call(pA) {
		t.Fatal("active for the agent's former person")
	}
	if call(pB) {
		t.Fatal("active for the address's new person while the agent is of another person")
	}
	if call("") {
		t.Fatal("active for a legacy grant after the agent belongs to another person")
	}
}

// Opus L-1/M-1: a released or offboarded owner record has no current person for OAuth active, and the next repair
// stops the former person's person-mode agent; a held record still has none for OAuth active, but the repair keeps its
// agents until the decision.
func TestHeldReleasedOrOffboardedRecordHasNoCurrentPersonForAgents(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func(*Owner)
		stopped bool
	}{
		{"released", func(o *Owner) { o.Released = true }, true},
		{"offboarded", func(o *Owner) { o.Offboarded = true }, true},
		{"held", func(o *Owner) {
			o.Held = &PersonHeld{Source: srcAcme, Subject: "u-other", SubjectHash: "h", At: time.Now().UTC(), Via: ViaConsole}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newAgentSvc(t)
			s.PersonKey = testPersonKey
			ctx := context.Background()
			const alice = "alice@acme.com"
			pA := mustBind(t, s, alice, signIn1(srcAcme, "u-a"))
			sess := Session{Email: alice, Person: pA, SignedIn: t0.Unix()}
			ag := mustAgent(t, s, sess, AgentInput{DisplayName: "bot", Scope: []string{}, Grant: "g-abc123-AbCdEfGhIj"})
			if _, _, err := s.changeOwner(ctx, alice, nil, func(o *Owner, _ bool) (bool, error) {
				tc.mutate(o)
				return true, nil
			}); err != nil {
				t.Fatal(err)
			}
			a := &OAuthAPI{Keys: s, Now: func() time.Time { return t0 }}
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("POST", "/internal/oauth/v1/active", strings.NewReader(`{"agent":"`+ag.Name+`","grant":"g-abc123-AbCdEfGhIj","scope":[],"person":"`+pA+`"}`))
			a.active(rec, req)
			if strings.Contains(rec.Body.String(), `"active":true`) {
				t.Fatalf("active for the former person's agent on a %s record: %s", tc.name, rec.Body)
			}
			if _, err := s.Repair(ctx); err != nil {
				t.Fatal(err)
			}
			got, err := s.GetAgent(ctx, ag.Name)
			if err != nil {
				t.Fatal(err)
			}
			if tc.stopped {
				if got.State != StateStopping && got.State != StateStopped {
					t.Fatalf("repair left the agent of a %s record: %+v", tc.name, got)
				}
			} else if got.State != StateActive {
				t.Fatalf("repair changed the agent of a held record: %+v", got)
			}
		})
	}
}

// Opus M-1: the repair of a held address keeps its agents, keys and grants; "the same person" and "not this account"
// then leave both agents active with no orphan clock and the person's OAuth refresh active.
func TestHeldAddressAgentsSurviveRepairUntilDecision(t *testing.T) {
	for _, decision := range []string{"same-person", "not-this-account"} {
		t.Run(decision, func(t *testing.T) {
			f := newPeopleFix(t)
			f.keys.Agents, f.keys.RecordKey = defaultAgents, testRecordKey
			ctx := context.Background()
			p, k := f.hold()
			pm := Agent{Name: "held-person-agent", DisplayName: "hp", Owner: heldEmail, OwnerPerson: p, Mode: ModePerson, Platform: "other",
				Scope: []string{}, Grants: []string{"g-abc123-AbCdEfGhIj"}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: time.Now()}
			im := Agent{Name: "held-itself-agent", DisplayName: "hi", Owner: heldEmail, OwnerPerson: p, Mode: ModeItself, Group: "ops", Platform: "other",
				Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: time.Now()}
			for _, ag := range []Agent{pm, im} {
				if err := f.c.Create(ctx, f.keys.record(ag)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.keys.Repair(ctx); err != nil {
				t.Fatal(err)
			}
			if got, _ := f.keys.GetAgent(ctx, pm.Name); got.State != StateActive {
				t.Fatalf("the repair stopped a person-mode agent of a held address: %+v", got)
			}
			if got, _ := f.keys.GetAgent(ctx, im.Name); got.State != StateActive || got.OrphanedAt != nil {
				t.Fatalf("the repair started the orphan clock of an itself-mode agent of a held address: %+v", got)
			}
			if _, err := f.keys.getKey(ctx, k.ID); err != nil {
				t.Fatalf("the repair deleted the key of a held address: %v", err)
			}
			if grants, _ := f.scim.Conns.Store.ListAny(ctx, heldEmail); len(grants) != 1 {
				t.Fatalf("the repair removed the grant of a held address: %d", len(grants))
			}
			admin := f.cookie("admin@example.com", RoleAdmin, true)
			r := f.do("POST", "/api/people/"+heldEmail+"/resolve", admin, map[string]any{"decision": decision})
			if r.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", decision, r.Code, r.Body)
			}
			o := ownerOf(t, f.keys, heldEmail)
			if o.Held != nil || o.Resolving != nil || o.Person != p {
				t.Fatalf("owner after %s: %+v", decision, o)
			}
			if got, _ := f.keys.GetAgent(ctx, pm.Name); got.State != StateActive {
				t.Fatalf("the person-mode agent after %s: %+v", decision, got)
			}
			if got, _ := f.keys.GetAgent(ctx, im.Name); got.State != StateActive || got.OrphanedAt != nil {
				t.Fatalf("the itself-mode agent after %s: %+v", decision, got)
			}
			if _, err := f.keys.getKey(ctx, k.ID); err != nil {
				t.Fatalf("the key after %s: %v", decision, err)
			}
			if grants, _ := f.scim.Conns.Store.ListAny(ctx, heldEmail); len(grants) != 1 {
				t.Fatalf("the grant after %s: %d", decision, len(grants))
			}
			api := &OAuthAPI{Keys: f.keys, Now: time.Now}
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("POST", "/internal/oauth/v1/active", strings.NewReader(`{"agent":"`+pm.Name+`","grant":"g-abc123-AbCdEfGhIj","scope":[],"person":"`+p+`"}`))
			api.active(rec, req)
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"active":true`) {
				t.Fatalf("OAuth active after %s: %d %s", decision, rec.Code, rec.Body)
			}
			if _, err := f.keys.Repair(ctx); err != nil {
				t.Fatal(err)
			}
			if got, _ := f.keys.GetAgent(ctx, pm.Name); got.State != StateActive {
				t.Fatalf("the repair after %s stopped the person-mode agent: %+v", decision, got)
			}
			if got, _ := f.keys.GetAgent(ctx, im.Name); got.State != StateActive || got.OrphanedAt != nil {
				t.Fatalf("the repair after %s touched the itself-mode agent: %+v", decision, got)
			}
		})
	}
}

// Opus delta: a service-account agent and a group-owned agent stay active through OAuth active and the repair loop: only
// a held, released or offboarded person record loses its current person.
func TestServiceAccountAndGroupOwnedAgentsStayActive(t *testing.T) {
	t.Run("service-account agent", func(t *testing.T) {
		s, _ := newAgentSvc(t)
		s.PersonKey = testPersonKey
		ctx := context.Background()
		const email = "ci@svc.ambit.internal"
		sa := Owner{Email: email, Kind: KindServiceAccount}
		if err := s.Client.Create(ctx, sa.Secret(s.Namespace)); err != nil {
			t.Fatal(err)
		}
		ag := Agent{Name: "sa-agent", DisplayName: "sa", Owner: email, Mode: ModePerson, Platform: "other", Scope: []string{},
			Grants: []string{"g-abc123-AbCdEfGhIj"}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: t0}
		if err := s.Client.Create(ctx, s.record(ag)); err != nil {
			t.Fatal(err)
		}
		a := &OAuthAPI{Keys: s, Now: func() time.Time { return t0 }}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/internal/oauth/v1/active", strings.NewReader(`{"agent":"`+ag.Name+`","grant":"g-abc123-AbCdEfGhIj","scope":[],"person":""}`))
		a.active(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"active":true`) {
			t.Fatalf("service-account agent OAuth active: %d %s", rec.Code, rec.Body)
		}
		if _, err := s.Repair(ctx); err != nil {
			t.Fatal(err)
		}
		if got, err := s.GetAgent(ctx, ag.Name); err != nil || got.State != StateActive {
			t.Fatalf("repair touched the service-account agent: %+v %v", got, err)
		}
	})
	t.Run("group-owned agent", func(t *testing.T) {
		s, _ := newAgentSvc(t)
		ctx := context.Background()
		admin := boundAdmin(t, s)
		ag := mustAgent(t, s, admin, AgentInput{DisplayName: "group agent", Mode: ModeItself, Name: "group-ag", Group: "ops", Owner: "group:platform"})
		gp := Agent{Name: "group-person", DisplayName: "gp", Owner: "group:platform", Mode: ModePerson, Platform: "other", Scope: []string{},
			Grants: []string{"g-abc123-AbCdEfGhIj"}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: t0}
		if err := s.Client.Create(ctx, s.record(gp)); err != nil {
			t.Fatal(err)
		}
		a := &OAuthAPI{Keys: s, Now: func() time.Time { return t0 }}
		for name, want := range map[string]bool{ag.Name: false, gp.Name: true} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("POST", "/internal/oauth/v1/active", strings.NewReader(`{"agent":"`+name+`","grant":"g-abc123-AbCdEfGhIj","scope":[],"person":""}`))
			a.active(rec, req)
			wantBody := `"active":false`
			if want {
				wantBody = `"active":true`
			}
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), wantBody) {
				t.Fatalf("%s OAuth active: %d %s, want %s", name, rec.Code, rec.Body, wantBody)
			}
		}
		if _, err := s.Repair(ctx); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{ag.Name, gp.Name} {
			if got, err := s.GetAgent(ctx, name); err != nil || got.State != StateActive {
				t.Fatalf("repair touched %s: %+v %v", name, got, err)
			}
		}
	})
}

// Codex MINOR2: creating an itself-mode agent for an email owner that is not bound (or a session without a person for itself)
// is refused; a new agent never becomes a legacy record after the upgrade.
func TestCreateItselfAgentRequiresBoundOwner(t *testing.T) {
	s, _ := newAgentSvc(t)
	ctx := context.Background()
	admin := boundAdmin(t, s)
	if _, err := s.CreateAgent(ctx, admin, AgentInput{DisplayName: "ci", Mode: ModeItself, Name: "ci", Group: "ops", Owner: "unbound@acme.com"}); !errors.Is(err, ErrBadInput) || !strings.Contains(err.Error(), UnboundPersonText) {
		t.Fatalf("an unbound owner: %v", err)
	}
	if _, err := s.CreateAgent(ctx, adminA, AgentInput{DisplayName: "mine", Mode: ModeItself, Name: "mine", Group: "ops"}); !errors.Is(err, ErrBadInput) || !strings.Contains(err.Error(), UnboundPersonText) {
		t.Fatalf("a session without a person for its own email: %v", err)
	}
	p := bindTestPerson(t, s, "bound@acme.com")
	a, err := s.CreateAgent(ctx, admin, AgentInput{DisplayName: "bound", Mode: ModeItself, Name: "bound", Group: "ops", Owner: "bound@acme.com"})
	if err != nil || a.OwnerPerson != p {
		t.Fatalf("a bound owner: %+v %v", a, err)
	}
}
