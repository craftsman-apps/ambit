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

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// migrationFix is the console with its key service (term started), agents and app connections (fake provider).
type migrationFix struct {
	keys  *KeyService
	conns *Connections
	c     client.Client
	saas  *fakeSaaS
}

func newMigrationFix(t *testing.T) *migrationFix {
	t.Helper()
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	keys := conns.Keys
	keys.Conns, keys.Grants, keys.Agents, keys.RecordKey = conns, conns.Store, defaultAgents, testRecordKey
	return &migrationFix{keys: keys, conns: conns, c: c, saas: saas}
}

func (f *migrationFix) migration(t *testing.T) corev1.ConfigMap {
	t.Helper()
	var cm corev1.ConfigMap
	if err := f.c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: MigrationConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	return cm
}

// U15 M1: ambit-person-migration is created once at the first start as Lease holder; a later start never changes it;
// a fresh install creates it too (every newMigrationFix is one).
func TestMigrationConfigMapWrittenOnceAndNotChangedByARestart(t *testing.T) {
	f := newMigrationFix(t)
	cm := f.migration(t)
	start, err := time.Parse(time.RFC3339, cm.Data["start"])
	if err != nil {
		t.Fatal(err)
	}
	end, err := time.Parse(time.RFC3339, cm.Data["windowEnd"])
	if err != nil || !end.Equal(start.Add(30*24*time.Hour)) {
		t.Fatalf("windowEnd %q is not start + 30 days", cm.Data["windowEnd"])
	}
	if cm.Data["retiredAt"] != "" {
		t.Fatalf("retiredAt %q", cm.Data["retiredAt"])
	}
	if len(cm.Data) != 3 {
		t.Fatalf("the migration record holds no personal data and nothing else: %v", cm.Data)
	}
	// A later start (a restarted console holding the Lease again, or another pod) reads it and never changes it.
	keys2 := &KeyService{Client: f.c, Namespace: testNS, Now: func() time.Time { return start.Add(10 * 24 * time.Hour) },
		Settings: KeySettings{Enabled: true, InactivityDays: 30, MaxDays: 365}, Services: ServiceSettings{Enabled: true, MaxDays: 90, ExposureDays: 7}}
	if err := keys2.StartTerm(t.Context()); err != nil {
		t.Fatal(err)
	}
	if again := f.migration(t); again.Data["start"] != cm.Data["start"] || again.Data["windowEnd"] != cm.Data["windowEnd"] || again.Data["retiredAt"] != "" {
		t.Fatalf("a later start changed the migration record: %v", again.Data)
	}
}

// U15 M2: the first bind inside the window stamps keys, agents and app connections and records the three counts in person-bound.
func TestBindStampsLegacyObjectsInsideTheWindow(t *testing.T) {
	f := newMigrationFix(t)
	ctx := context.Background()
	keys := f.keys
	const email = "alice@example.com"
	_, k, err := keys.Create(ctx, Session{Email: email, SignedIn: time.Now().Unix()}, "laptop", ScopeLLM, 90)
	if err != nil || k.Person != "" {
		t.Fatalf("legacy key: %+v %v", k, err)
	}
	agent := Agent{Name: "legacy-agent", DisplayName: "legacy", Owner: email, Mode: ModePerson, Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: time.Now()}
	if err := f.c.Create(ctx, keys.record(agent)); err != nil {
		t.Fatal(err)
	}
	g := &Grant{Email: email, Connection: "jira", AccessToken: "at-alice", Expiry: time.Now().Add(time.Hour), State: grantConnectedState}
	if err := f.conns.Store.Put(ctx, g); err != nil {
		t.Fatal(err)
	}
	p := mustBind(t, keys, email, signIn1(srcAcme, "u-1"))
	got, err := keys.getKey(ctx, k.ID)
	if err != nil || got.Person != p {
		t.Fatalf("key not stamped: %+v %v", got, err)
	}
	ag, err := keys.GetAgent(ctx, agent.Name)
	if err != nil || ag.OwnerPerson != p {
		t.Fatalf("agent not stamped: %+v %v", ag, err)
	}
	g2, err := f.conns.Store.GetAny(ctx, email, "jira")
	if err != nil || g2 == nil || g2.Person != p {
		t.Fatalf("grant not stamped: %+v %v", g2, err)
	}
	ev := personEvents(t, keys, "person-bound")
	if len(ev) != 1 || !strings.Contains(ev[0].Detail, "person="+p+" keys=1 agents=1 grants=1") {
		t.Fatalf("person-bound counts: %+v", ev)
	}
}

// U15 M2: after windowEnd a bind stamps nothing (no adoption).
func TestBindAfterWindowStampsNothing(t *testing.T) {
	f := newMigrationFix(t)
	ctx := context.Background()
	keys := f.keys
	cm := f.migration(t)
	cm.Data[migrationWindowKey] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	if err := f.c.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}
	const email = "late@example.com"
	_, k, err := keys.Create(ctx, Session{Email: email, SignedIn: time.Now().Unix()}, "laptop", ScopeLLM, 90)
	if err != nil {
		t.Fatal(err)
	}
	agent := Agent{Name: "late-agent", DisplayName: "late", Owner: email, Mode: ModePerson, Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: time.Now()}
	if err := f.c.Create(ctx, keys.record(agent)); err != nil {
		t.Fatal(err)
	}
	if err := f.conns.Store.Put(ctx, &Grant{Email: email, Connection: "jira", AccessToken: "at-late", Expiry: time.Now().Add(time.Hour), State: grantConnectedState}); err != nil {
		t.Fatal(err)
	}
	p := mustBind(t, keys, email, signIn1(srcAcme, "u-late"))
	if p == "" {
		t.Fatal("no bind")
	}
	got, _ := keys.getKey(ctx, k.ID)
	ag, _ := keys.GetAgent(ctx, agent.Name)
	g2, _ := f.conns.Store.GetAny(ctx, email, "jira")
	if got.Person != "" || ag.OwnerPerson != "" || g2.Person != "" {
		t.Fatalf("adopted after the window: key=%q agent=%q grant=%q", got.Person, ag.OwnerPerson, g2.Person)
	}
	ev := personEvents(t, keys, "person-bound")
	if len(ev) != 1 || !strings.Contains(ev[0].Detail, "keys=0 agents=0 grants=0") {
		t.Fatalf("person-bound counts: %+v", ev)
	}
}

// U15 M2: a bind after released stamps nothing: the stopped agents of an offboarded address are not adopted by the next holder.
func TestBindAfterReleasedStampsNothing(t *testing.T) {
	f := newMigrationFix(t)
	ctx := context.Background()
	keys := f.keys
	const email = "returning@example.com"
	p1 := mustBind(t, keys, email, signIn1(srcAcme, "u-old"))
	// SCIM released the offboarded address: the next bind is a new person; its legacy objects are not adopted.
	if _, _, err := keys.changeOwner(ctx, email, nil, func(o *Owner, _ bool) (bool, error) {
		o.Offboarded, o.Released = false, true
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	agent := Agent{Name: "stopped-legacy", DisplayName: "stopped", Owner: email, Mode: ModePerson, Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateStopped, Rev: 1, Created: time.Now()}
	if err := f.c.Create(ctx, keys.record(agent)); err != nil {
		t.Fatal(err)
	}
	if err := f.conns.Store.Put(ctx, &Grant{Email: email, Connection: "jira", AccessToken: "at-old", Expiry: time.Now().Add(time.Hour), State: grantConnectedState}); err != nil {
		t.Fatal(err)
	}
	p2 := mustBind(t, keys, email, signIn1(srcAcme, "u-new"))
	if p2 == p1 {
		t.Fatal("released address kept the former person")
	}
	ag, _ := keys.GetAgent(ctx, agent.Name)
	g2, _ := f.conns.Store.GetAny(ctx, email, "jira")
	if ag.OwnerPerson != "" || g2.Person != "" {
		t.Fatalf("the next holder adopted the former objects: agent=%q grant=%q", ag.OwnerPerson, g2.Person)
	}
	ev := personEvents(t, keys, "person-bound")
	last := ev[len(ev)-1]
	if !strings.Contains(last.Detail, "keys=0 agents=0 grants=0") {
		t.Fatalf("person-bound counts: %+v", ev)
	}
}

// U15 M3: the hourly repair inside the window finishes an interrupted stamp of keys, agents and app connections.
func TestRepairFinishesAnInterruptedStamp(t *testing.T) {
	f := newMigrationFix(t)
	ctx := context.Background()
	keys := f.keys
	const email = "interrupted@example.com"
	p := mustBind(t, keys, email, signIn1(srcAcme, "u-1"))
	// a legacy key Secret of the bound address (an interrupted M2 or a key created by 0.8.2)
	now := time.Now().UTC().Truncate(time.Second)
	k := Key{ID: "abcdefghijkl", Name: "old key", Prefix: "ambit_abcdefgh", Email: email, Scope: ScopeLLM, Created: now,
		Expires: now.AddDate(0, 0, 90), SignedIn: now, Ceiling: now.AddDate(0, 0, 90), Until: now.AddDate(0, 0, 90), Hash: "sha256:00"}
	if err := f.c.Create(ctx, k.Secret(testNS)); err != nil {
		t.Fatal(err)
	}
	agent := Agent{Name: "interrupted-agent", DisplayName: "x", Owner: email, Mode: ModePerson, Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: now}
	if err := f.c.Create(ctx, keys.record(agent)); err != nil {
		t.Fatal(err)
	}
	if err := f.conns.Store.Put(ctx, &Grant{Email: email, Connection: "jira", AccessToken: "at-x", Expiry: now.Add(time.Hour), State: grantConnectedState}); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := keys.getKey(ctx, k.ID)
	ag, _ := keys.GetAgent(ctx, agent.Name)
	g2, _ := f.conns.Store.GetAny(ctx, email, "jira")
	if got.Person != p || ag.OwnerPerson != p || g2.Person != p {
		t.Fatalf("not finished: key=%q agent=%q grant=%q (want %q)", got.Person, ag.OwnerPerson, g2.Person, p)
	}
}

// U15 M4: the first repair after windowEnd retires legacy objects of unbound addresses once, with one legacy-retired event
// per address and retiredAt; a second run changes nothing; service accounts, their keys and group: agents are untouched.
func TestRetireLegacyObjectsAtWindowEnd(t *testing.T) {
	f := newMigrationFix(t)
	ctx := context.Background()
	keys := f.keys
	now := time.Now().UTC().Truncate(time.Second)
	const bob = "bob@example.com"
	// Bob never signs in after the upgrade: legacy key, person-mode agent, itself-mode agent, app connection.
	_, k, err := keys.Create(ctx, Session{Email: bob, SignedIn: now.Unix()}, "bob laptop", ScopeLLM, 90)
	if err != nil || k.Person != "" {
		t.Fatalf("bob's legacy key: %+v %v", k, err)
	}
	pa := Agent{Name: "bob-person-agent", DisplayName: "bob person", Owner: bob, Mode: ModePerson, Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: now}
	ia := Agent{Name: "bob-itself-agent", DisplayName: "bob itself", Owner: bob, Mode: ModeItself, Group: "ops", Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: now}
	for _, a := range []Agent{pa, ia} {
		if err := f.c.Create(ctx, keys.record(a)); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.conns.Store.Put(ctx, &Grant{Email: bob, Connection: "jira", AccessToken: "at-bob", RefreshToken: "rt-bob", Expiry: now.Add(time.Hour), State: grantConnectedState}); err != nil {
		t.Fatal(err)
	}
	// A service account and its key (never a person; never touched by retirement).
	sa := Owner{Email: "ci@svc.ambit.internal", Kind: KindServiceAccount, Groups: []string{"eng"}}
	if err := f.c.Create(ctx, sa.Secret(testNS)); err != nil {
		t.Fatal(err)
	}
	saKey := Key{ID: "serviceaccnt", Name: "ci key", Prefix: "ambit_service", Email: sa.Email, Groups: []string{"eng"}, Scope: ScopeLLM, Created: now,
		Expires: now.AddDate(0, 0, 90), SignedIn: now, Ceiling: now.AddDate(0, 0, 90), Until: now.AddDate(0, 0, 90), Hash: "sha256:01"}
	if err := f.c.Create(ctx, saKey.Secret(testNS)); err != nil {
		t.Fatal(err)
	}
	// A group-owned agent (no person owner).
	ga := Agent{Name: "group-agent", DisplayName: "group", Owner: "group:platform", Mode: ModeItself, Group: "ops", Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: now}
	if err := f.c.Create(ctx, keys.record(ga)); err != nil {
		t.Fatal(err)
	}
	// Carol was offboarded: her record's offboarded flag stays.
	const carol = "carol@example.com"
	if _, _, err := keys.changeOwner(ctx, carol, nil, func(o *Owner, _ bool) (bool, error) {
		o.Offboarded = true
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	// End the window now (the test hook does the same).
	if err := keys.EndPersonMigration(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	// Bob: key deleted, person agents stopped with the state machine, itself agent on the orphan clock, grant revoked and deleted.
	if _, err := keys.getKey(ctx, k.ID); !apierrors.IsNotFound(err) {
		t.Fatalf("bob's key survived: %v", err)
	}
	if got, _ := keys.GetAgent(ctx, pa.Name); got.State != StateStopping && got.State != StateStopped {
		t.Fatalf("bob's person-mode agent not stopped: %+v", got)
	}
	if got, _ := keys.GetAgent(ctx, ia.Name); got.OrphanedAt == nil {
		t.Fatalf("bob's itself-mode agent: no orphan clock: %+v", got)
	}
	if got, _ := f.conns.Store.GetAny(ctx, bob, "jira"); got != nil {
		t.Fatalf("bob's grant survived: %+v", got)
	}
	f.saas.mu.Lock()
	revoked := len(f.saas.revoked)
	f.saas.mu.Unlock()
	if revoked == 0 {
		t.Fatal("bob's grant was not revoked at the provider")
	}
	// Events: exactly one legacy-retired for bob with the three counts; retiredAt written.
	var retired []KeyEvent
	ev, _ := keyChanges(keys)
	for _, e := range ev {
		if e.Action == "legacy-retired" {
			retired = append(retired, e)
		}
	}
	if len(retired) != 1 || retired[0].Email != bob || !strings.Contains(retired[0].Detail, "keys=1 agents=2 grants=1") {
		t.Fatalf("legacy-retired events %+v", retired)
	}
	cm := f.migration(t)
	if cm.Data["retiredAt"] == "" {
		t.Fatal("retiredAt not written")
	}
	// Untouched: service account record and key, group agent, Carol's offboarded flag.
	if got, _ := keys.owner(ctx, sa.Email); !got.service() {
		t.Fatalf("service account record changed: %+v", got)
	}
	if _, err := keys.getKey(ctx, saKey.ID); err != nil {
		t.Fatalf("service account key touched: %v", err)
	}
	if got, _ := keys.GetAgent(ctx, ga.Name); got.State != StateActive || got.OrphanedAt != nil {
		t.Fatalf("group agent touched: %+v", got)
	}
	if o := ownerOf(t, keys, carol); !o.Offboarded {
		t.Fatal("carol's offboarded flag was cleared")
	}
	// A second run changes nothing: no new events, no retired object again.
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	ev2, _ := keyChanges(keys)
	nRetired := 0
	for _, e := range ev2 {
		if e.Action == "legacy-retired" {
			nRetired++
		}
	}
	if nRetired != 1 || f.migration(t).Data["retiredAt"] != cm.Data["retiredAt"] {
		t.Fatalf("second M4 changed something: retired events %d, retiredAt %q", nRetired, f.migration(t).Data["retiredAt"])
	}
}

// U15: the test hook POST /api/test/people/window-end exists only with AMBIT_TEST_HOOKS=true and is admin only.
func TestWindowEndHookExistsOnlyWithTestHooks(t *testing.T) {
	f := newKeysFixture(t)
	admin := f.cookie("admin@example.com", RoleAdmin)
	if r := f.call(t, "POST", "/api/test/people/window-end", admin, nil); r.Code != http.StatusNotFound {
		t.Fatalf("without the hook: %d %s", r.Code, r.Body)
	}
	t.Setenv("AMBIT_TEST_HOOKS", "true")
	f2 := newKeysFixture(t)
	admin2 := f2.cookie("admin@example.com", RoleAdmin)
	if r := f2.call(t, "POST", "/api/test/people/window-end", f2.cookie("viewer@example.com", RoleViewer), nil); r.Code != http.StatusForbidden {
		t.Fatalf("non-admin: %d", r.Code)
	}
	if r := f2.call(t, "POST", "/api/test/people/window-end", admin2, map[string]any{}); r.Code != http.StatusNoContent {
		t.Fatalf("with the hook: %d %s", r.Code, r.Body)
	}
	var cm corev1.ConfigMap
	if err := f2.k8s.Get(t.Context(), client.ObjectKey{Namespace: f2.keys.Namespace, Name: MigrationConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	if cm.Data[migrationWindowKey] != t0.Format(time.RFC3339) || cm.Data[migrationRetiredKey] == "" {
		t.Fatalf("window end not moved and repair not run: %v", cm.Data)
	}
}

// O3 unit part: a legacy OAuth grant (no ambit_person) refreshes while the window is open and not after it.
func TestOAuthActiveLegacyGrantOnlyInWindow(t *testing.T) {
	f := newMigrationFix(t)
	ctx := context.Background()
	keys := f.keys
	const email = "alice@example.com"
	p := mustBind(t, keys, email, signIn1(srcAcme, "u-1"))
	ag := mustAgent(t, keys, Session{Email: email, Person: p, SignedIn: time.Now().Unix()}, AgentInput{DisplayName: "bot", Grant: "g-abc123-AbCdEfGhIj", Scope: []string{}})
	a := &OAuthAPI{Keys: keys, Now: time.Now}
	active := func(person string) bool {
		rec := httptest.NewRecorder()
		body, _ := json.Marshal(map[string]any{"agent": ag.Name, "grant": "g-abc123-AbCdEfGhIj", "scope": []string{}, "person": person})
		req := httptest.NewRequest("POST", "/internal/oauth/v1/active", strings.NewReader(string(body)))
		a.active(rec, req)
		return strings.Contains(rec.Body.String(), `"active":true`)
	}
	if !active("") {
		t.Fatal("a legacy grant is not active inside the window")
	}
	if active("p-bbbbbbbbbbbbbbbbbbbbbbbb") {
		t.Fatal("a legacy grant active with another person's token")
	}
	_ = ctx
	if err := keys.EndPersonMigration(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Repair(ctx); err != nil { // M4 stops the legacy agent; the grant's refresh ends
		t.Fatal(err)
	}
	if active("") {
		t.Fatal("a legacy grant still active after the window")
	}
}

// Codex MAJOR2: a first bind after windowEnd stamps nothing; a later sign-in refresh must not extend that legacy key, and M4
// retires the key, the agent and the grant once with its event and retiredAt.
func TestLateBindDoesNotRefreshAndM4RetiresLegacyObjects(t *testing.T) {
	f := newMigrationFix(t)
	ctx := context.Background()
	keys := f.keys
	base := time.Now().UTC().Truncate(time.Second)
	keys.Now = func() time.Time { return base }
	const email = "late-retire@example.com"
	_, k, err := keys.Create(ctx, Session{Email: email, SignedIn: base.Unix()}, "laptop", ScopeLLM, 90)
	if err != nil || k.Person != "" {
		t.Fatalf("legacy key: %+v %v", k, err)
	}
	agent := Agent{Name: "late-retire-agent", DisplayName: "late", Owner: email, Mode: ModePerson, Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: base}
	if err := f.c.Create(ctx, keys.record(agent)); err != nil {
		t.Fatal(err)
	}
	if err := f.conns.Store.Put(ctx, &Grant{Email: email, Connection: "jira", AccessToken: "at-late", Expiry: base.Add(time.Hour), State: grantConnectedState}); err != nil {
		t.Fatal(err)
	}
	var cm corev1.ConfigMap
	if err := f.c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: MigrationConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	cm.Data[migrationWindowKey] = base.Add(-time.Hour).Format(time.RFC3339)
	if err := f.c.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}
	p := mustBind(t, keys, email, signIn1(srcAcme, "u-late"))
	if got, _ := keys.getKey(ctx, k.ID); got.Person != "" {
		t.Fatalf("a late bind stamped the key: %+v", got)
	}
	keys.Now = func() time.Time { return base.Add(24 * time.Hour) }
	if err := keys.Refresh(ctx, Session{Email: email, Person: p, Groups: []string{"new-group"}, SignedIn: base.Add(24 * time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	got, _ := keys.getKey(ctx, k.ID)
	if got.Person != "" || !got.Until.Equal(k.Until) || !got.SignedIn.Equal(k.SignedIn) {
		t.Fatalf("the sign-in refreshed a legacy key of a late bind: before until=%v signed=%v, after %+v", k.Until, k.SignedIn, got)
	}
	keys.Now = func() time.Time { return base.Add(25 * time.Hour) }
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.getKey(ctx, k.ID); !apierrors.IsNotFound(err) {
		t.Fatalf("the legacy key survived M4: %v", err)
	}
	if ag, _ := keys.GetAgent(ctx, agent.Name); ag.State != StateStopping && ag.State != StateStopped {
		t.Fatalf("the legacy agent was not stopped: %+v", ag)
	}
	if g, _ := f.conns.Store.GetAny(ctx, email, "jira"); g != nil {
		t.Fatalf("the legacy grant survived M4: %+v", g)
	}
	ev := personEvents(t, keys, "legacy-retired")
	if len(ev) != 1 || !strings.Contains(ev[0].Detail, "keys=1 agents=1 grants=1") {
		t.Fatalf("legacy-retired events %+v", ev)
	}
	if cm := f.migration(t); cm.Data[migrationRetiredKey] == "" {
		t.Fatal("retiredAt not written")
	}
}

// Codex MAJOR1: after a replacement person takes the address, unstamped legacy objects of an earlier holder are neither stamped
// nor usable for the replacement, and the repair retires them (M4 finishes the agent).
func TestReplacementPersonDoesNotAdoptLegacyObjects(t *testing.T) {
	f := newMigrationFix(t)
	ctx := context.Background()
	keys := f.keys
	base := time.Now().UTC().Truncate(time.Second)
	keys.Now = func() time.Time { return base }
	const email = "replaced@example.com"
	pOld := mustBind(t, keys, email, signIn1(srcAcme, "u-old"))
	const pNew = "p-cccccccccccccccccccccccc"
	if _, _, err := keys.changeOwner(ctx, email, nil, func(o *Owner, _ bool) (bool, error) {
		o.Person, o.Generation = pNew, o.Generation+1
		o.AdoptPerson = pOld // the old first-bind eligibility stays with the former person
		o.Identities = []PersonIdentity{{Source: srcAcme, Subject: "u-new", SubjectHash: keys.subjectHash(srcAcme, "u-new"), First: base, Last: base}}
		o.Held = nil
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	k := Key{ID: "replacedkey1", Name: "old key", Prefix: "ambit_replaced", Email: email, Scope: ScopeLLM, Created: base,
		Expires: base.AddDate(0, 0, 90), SignedIn: base, Ceiling: base.AddDate(0, 0, 90), Until: base.AddDate(0, 0, 90), Hash: "sha256:00"}
	if err := f.c.Create(ctx, k.Secret(testNS)); err != nil {
		t.Fatal(err)
	}
	ag := Agent{Name: "replaced-agent", DisplayName: "x", Owner: email, Mode: ModePerson, Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: base}
	if err := f.c.Create(ctx, keys.record(ag)); err != nil {
		t.Fatal(err)
	}
	if err := f.conns.Store.Put(ctx, &Grant{Email: email, Connection: "jira", AccessToken: "at-replaced", Expiry: base.Add(time.Hour), State: grantConnectedState}); err != nil {
		t.Fatal(err)
	}
	if ok, err := keys.legacyAllowed(ctx, email, pNew); err != nil || ok {
		t.Fatalf("legacy objects allowed for the replacement person: %v %v", ok, err)
	}
	if as, err := keys.AgentsOf(ctx, email, pNew); err != nil || len(as) != 0 {
		t.Fatalf("AgentsOf the replacement person: %+v %v", as, err)
	}
	if tok, _, err := f.conns.Token(ctx, email, "jira", pNew); err != nil || tok != "" {
		t.Fatalf("Connections.Token for the replacement person: %q %v", tok, err)
	}
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.getKey(ctx, k.ID); !apierrors.IsNotFound(err) {
		t.Fatalf("the old key survived the repair: %v", err)
	}
	if got, _ := keys.GetAgent(ctx, ag.Name); got.OwnerPerson != "" {
		t.Fatalf("the replacement person adopted the old agent: %+v", got)
	}
	// the legacy grant is not stamped or used for the replacement and is left for M4 (which owns legacy grants until retirement)
	if g, _ := f.conns.Store.GetAny(ctx, email, "jira"); g == nil || g.Person != "" {
		t.Fatalf("the old grant was changed before M4: %+v", g)
	}
	if tok, _, err := f.conns.Token(ctx, email, "jira", pNew); err != nil || tok != "" {
		t.Fatalf("Connections.Token for the replacement person after repair: %q %v", tok, err)
	}
	var cm corev1.ConfigMap
	if err := f.c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: MigrationConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	cm.Data[migrationWindowKey] = base.Add(-time.Hour).Format(time.RFC3339)
	if err := f.c.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}
	keys.Now = func() time.Time { return base.Add(25 * time.Hour) }
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if g, _ := f.conns.Store.GetAny(ctx, email, "jira"); g != nil {
		t.Fatalf("the old grant survived M4: %+v", g)
	}
	if got, _ := keys.GetAgent(ctx, ag.Name); got.State != StateStopping && got.State != StateStopped {
		t.Fatalf("the old agent was not stopped by M4: %+v", got)
	}
}

// Codex MINOR1: persisted M2/M3 progress is used for the one person-bound event; a repair that finds an already-stamped key
// does not lose it or write the event twice.
func TestPartialStampWritesOnePersonBoundEventWithTotals(t *testing.T) {
	f := newMigrationFix(t)
	ctx := context.Background()
	keys := f.keys
	base := time.Now().UTC().Truncate(time.Second)
	keys.Now = func() time.Time { return base }
	const email = "partial@example.com"
	const p = "p-dddddddddddddddddddddddd"
	if _, _, err := keys.changeOwner(ctx, email, nil, func(o *Owner, _ bool) (bool, error) {
		o.Person, o.Generation, o.BoundAt = p, 1, base
		o.AdoptPerson = p
		o.LegacyStamp = &LegacyStampState{Person: p, Keys: 1} // one key was stamped before a crash; no event yet
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	k := Key{ID: "partialkey01", Name: "old key", Prefix: "ambit_partial", Email: email, Person: p, Scope: ScopeLLM, Created: base,
		Expires: base.AddDate(0, 0, 90), SignedIn: base, Ceiling: base.AddDate(0, 0, 90), Until: base.AddDate(0, 0, 90), Hash: "sha256:00"}
	if err := f.c.Create(ctx, k.Secret(testNS)); err != nil {
		t.Fatal(err)
	}
	ag := Agent{Name: "partial-agent", DisplayName: "x", Owner: email, Mode: ModePerson, Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: base}
	if err := f.c.Create(ctx, keys.record(ag)); err != nil {
		t.Fatal(err)
	}
	if err := f.conns.Store.Put(ctx, &Grant{Email: email, Connection: "jira", AccessToken: "at-partial", Expiry: base.Add(time.Hour), State: grantConnectedState}); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	ev := personEvents(t, keys, "person-bound")
	if len(ev) != 1 || !strings.Contains(ev[0].Detail, "person="+p+" keys=1 agents=1 grants=1") {
		t.Fatalf("person-bound events %+v", ev)
	}
	if got, _ := keys.GetAgent(ctx, ag.Name); got.OwnerPerson != p {
		t.Fatalf("M3 did not finish the agent stamp: %+v", got)
	}
	if g, _ := f.conns.Store.GetAny(ctx, email, "jira"); g == nil || g.Person != p {
		t.Fatalf("M3 did not finish the grant stamp: %+v", g)
	}
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if ev2 := personEvents(t, keys, "person-bound"); len(ev2) != 1 {
		t.Fatalf("a second repair wrote another person-bound event: %+v", ev2)
	}
}

// Opus L-3: with no grant store (the chart default), M4 retires keys and agents, writes the legacy-retired event with
// grants=0 and writes retiredAt; a later start with the grant store revokes the leftover legacy grant as legacy-window-ended
// and writes no second legacy-retired event.
func TestM4WithoutGrantStoreWritesLegacyRetiredAndFinishesGrantsLater(t *testing.T) {
	f := newMigrationFix(t)
	ctx := context.Background()
	keys := f.keys
	base := time.Now().UTC().Truncate(time.Second)
	keys.Now = func() time.Time { return base }
	const email = "pending@example.com"
	_, k, err := keys.Create(ctx, Session{Email: email, SignedIn: base.Unix()}, "laptop", ScopeLLM, 90)
	if err != nil || k.Person != "" {
		t.Fatalf("legacy key: %+v %v", k, err)
	}
	ag := Agent{Name: "pending-agent", DisplayName: "x", Owner: email, Mode: ModePerson, Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: base}
	if err := f.c.Create(ctx, keys.record(ag)); err != nil {
		t.Fatal(err)
	}
	if err := f.conns.Store.Put(ctx, &Grant{Email: email, Connection: "jira", AccessToken: "at-pending", RefreshToken: "rt-pending", Expiry: base.Add(time.Hour), State: grantConnectedState}); err != nil {
		t.Fatal(err)
	}
	var cm corev1.ConfigMap
	if err := f.c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: MigrationConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	cm.Data[migrationWindowKey] = base.Add(-time.Hour).Format(time.RFC3339)
	if err := f.c.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}
	keys.Now = func() time.Time { return base.Add(time.Hour) }
	savedConns, savedGrants := keys.Conns, keys.Grants
	keys.Conns, keys.Grants = nil, nil
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.getKey(ctx, k.ID); !apierrors.IsNotFound(err) {
		t.Fatalf("the key was not retired without the grant store: %v", err)
	}
	if g, _ := f.conns.Store.GetAny(ctx, email, "jira"); g == nil {
		t.Fatal("the grant was deleted without a grant store")
	}
	if f.migration(t).Data[migrationRetiredKey] == "" {
		t.Fatal("retiredAt not written without the grant store")
	}
	ev := personEvents(t, keys, "legacy-retired")
	if len(ev) != 1 || ev[0].Email != email || ev[0].Detail != "keys=1 agents=1 grants=0" {
		t.Fatalf("legacy-retired events %+v", ev)
	}
	keys.Conns, keys.Grants = savedConns, savedGrants
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if g, _ := f.conns.Store.GetAny(ctx, email, "jira"); g != nil {
		t.Fatalf("the leftover grant survived the next repair: %+v", g)
	}
	if ev2 := personEvents(t, keys, "legacy-retired"); len(ev2) != 1 || ev2[0].Detail != "keys=1 agents=1 grants=0" {
		t.Fatalf("the completed grant changed the legacy-retired event: %+v", ev2)
	}
	if del := personEvents(t, keys, "grant-person-delete"); len(del) != 1 || !strings.Contains(del[0].Detail, "reason=legacy-window-ended") {
		t.Fatalf("leftover legacy grant events %+v", del)
	}
}

// Opus L-3: no grant store, window ended, one legacy key: one legacy-retired event with grants=0 and retiredAt.
func TestM4WithoutGrantStoreRetiresOneLegacyKey(t *testing.T) {
	f := newMigrationFix(t)
	ctx := context.Background()
	keys := f.keys
	base := time.Now().UTC().Truncate(time.Second)
	keys.Now = func() time.Time { return base }
	const email = "no-grants-retire@example.com"
	_, k, err := keys.Create(ctx, Session{Email: email, SignedIn: base.Unix()}, "laptop", ScopeLLM, 90)
	if err != nil || k.Person != "" {
		t.Fatalf("legacy key: %+v %v", k, err)
	}
	var cm corev1.ConfigMap
	if err := f.c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: MigrationConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	cm.Data[migrationWindowKey] = base.Add(-time.Hour).Format(time.RFC3339)
	if err := f.c.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}
	keys.Now = func() time.Time { return base.Add(time.Hour) }
	keys.Conns, keys.Grants = nil, nil
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.getKey(ctx, k.ID); !apierrors.IsNotFound(err) {
		t.Fatalf("the key was not retired without the grant store: %v", err)
	}
	ev := personEvents(t, keys, "legacy-retired")
	if len(ev) != 1 || ev[0].Email != email || ev[0].Detail != "keys=1 agents=0 grants=0" {
		t.Fatalf("legacy-retired events %+v", ev)
	}
	if f.migration(t).Data[migrationRetiredKey] == "" {
		t.Fatal("retiredAt not written without the grant store")
	}
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if ev2 := personEvents(t, keys, "legacy-retired"); len(ev2) != 1 {
		t.Fatalf("a second repair wrote another legacy-retired event: %+v", ev2)
	}
}

// Codex round 2 MAJOR4: a failed grant listing at the cutoff retires keys and agents but leaves retiredAt and the
// legacy-retired event pending; when the grant store is readable again M4 finishes the grant and writes one complete event.
func TestM4ContinuesRetiringKeysAndAgentsWhenGrantListingFails(t *testing.T) {
	f := newMigrationFix(t)
	ctx := context.Background()
	keys := f.keys
	base := time.Now().UTC().Truncate(time.Second)
	keys.Now = func() time.Time { return base }
	const email = "grant-list-fail@example.com"
	_, k, err := keys.Create(ctx, Session{Email: email, SignedIn: base.Unix()}, "laptop", ScopeLLM, 90)
	if err != nil {
		t.Fatal(err)
	}
	ag := Agent{Name: "grant-list-fail-agent", DisplayName: "x", Owner: email, Mode: ModePerson, Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: base}
	if err := f.c.Create(ctx, keys.record(ag)); err != nil {
		t.Fatal(err)
	}
	if err := f.conns.Store.Put(ctx, &Grant{Email: email, Connection: "jira", AccessToken: "at-x", Expiry: base.Add(time.Hour), State: grantConnectedState}); err != nil {
		t.Fatal(err)
	}
	var cm corev1.ConfigMap
	if err := f.c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: MigrationConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	cm.Data[migrationWindowKey] = base.Add(-time.Hour).Format(time.RFC3339)
	if err := f.c.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}
	keys.Now = func() time.Time { return base.Add(time.Hour) }
	oldClient := f.conns.Store.Client
	f.conns.Store.Client = failGrantStoreList{Client: oldClient}
	if _, err := keys.Repair(ctx); err == nil || !strings.Contains(err.Error(), "grant listing unavailable") {
		t.Fatalf("repair with a failed grant listing: %v", err)
	}
	if _, err := keys.getKey(ctx, k.ID); !apierrors.IsNotFound(err) {
		t.Fatalf("the key was not retired while the grant listing failed: %v", err)
	}
	if got, _ := keys.GetAgent(ctx, ag.Name); got.State != StateStopping && got.State != StateStopped {
		t.Fatalf("the agent was not stopped while the grant listing failed: %+v", got)
	}
	if g, _ := f.conns.Store.GetAny(ctx, email, "jira"); g == nil {
		t.Fatal("the grant was touched while its store could not be listed")
	}
	if f.migration(t).Data[migrationRetiredKey] != "" {
		t.Fatal("retiredAt written although the grant listing failed")
	}
	if ev := personEvents(t, keys, "legacy-retired"); len(ev) != 0 {
		t.Fatalf("a legacy-retired event was written while the grant listing failed: %+v", ev)
	}
	f.conns.Store.Client = oldClient
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if g, _ := f.conns.Store.GetAny(ctx, email, "jira"); g != nil {
		t.Fatalf("the grant survived the completed M4: %+v", g)
	}
	ev := personEvents(t, keys, "legacy-retired")
	if len(ev) != 1 || !strings.Contains(ev[0].Detail, "keys=1 agents=1 grants=1") {
		t.Fatalf("legacy-retired events %+v", ev)
	}
	if f.migration(t).Data[migrationRetiredKey] == "" {
		t.Fatal("retiredAt not written after the grant listing recovered")
	}
}

type failGrantStoreList struct {
	client.Client
}

func (f failGrantStoreList) List(ctx context.Context, l client.ObjectList, opts ...client.ListOption) error {
	o := (&client.ListOptions{}).ApplyOptions(opts)
	if o.Namespace == "ambit-grants" {
		return errors.New("grant listing unavailable")
	}
	return f.Client.List(ctx, l, opts...)
}

// Security review M-1/U15: with the chart default (app connections off, Conns and Grants nil), M2 and M3 still stamp keys
// and agents and write person-bound with grants=0; a missing grant store is not an error.
func TestDefaultInstallWithoutGrantStoreWritesPersonBoundForM2AndM3(t *testing.T) {
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Second)
	t.Run("M2", func(t *testing.T) {
		f := newMigrationFix(t)
		keys := f.keys
		keys.Conns, keys.Grants = nil, nil
		keys.Now = func() time.Time { return base }
		const email = "no-grants-m2@example.com"
		_, k, err := keys.Create(ctx, Session{Email: email, SignedIn: base.Unix()}, "laptop", ScopeLLM, 90)
		if err != nil || k.Person != "" {
			t.Fatalf("legacy key: %+v %v", k, err)
		}
		ag := Agent{Name: "no-grants-m2-agent", DisplayName: "x", Owner: email, Mode: ModePerson, Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: base}
		if err := f.c.Create(ctx, keys.record(ag)); err != nil {
			t.Fatal(err)
		}
		p := mustBind(t, keys, email, signIn1(srcAcme, "u-1"))
		if got, _ := keys.getKey(ctx, k.ID); got.Person != p {
			t.Fatalf("key not stamped without a grant store: %+v", got)
		}
		if got, _ := keys.GetAgent(ctx, ag.Name); got.OwnerPerson != p {
			t.Fatalf("agent not stamped without a grant store: %+v", got)
		}
		ev := personEvents(t, keys, "person-bound")
		if len(ev) != 1 || !strings.Contains(ev[0].Detail, "person="+p+" keys=1 agents=1 grants=0") {
			t.Fatalf("person-bound events without a grant store: %+v", ev)
		}
	})
	t.Run("M3", func(t *testing.T) {
		f := newMigrationFix(t)
		keys := f.keys
		keys.Conns, keys.Grants = nil, nil
		keys.Now = func() time.Time { return base }
		const email = "no-grants-m3@example.com"
		const p = "p-eeeeeeeeeeeeeeeeeeeeeeee"
		if _, _, err := keys.changeOwner(ctx, email, nil, func(o *Owner, _ bool) (bool, error) {
			o.Person, o.Generation, o.BoundAt, o.AdoptPerson = p, 1, base, p
			o.LegacyStamp = &LegacyStampState{Person: p}
			return true, nil
		}); err != nil {
			t.Fatal(err)
		}
		k := Key{ID: "nograntsm3k", Name: "old key", Prefix: "ambit_nogrants", Email: email, Scope: ScopeLLM, Created: base,
			Expires: base.AddDate(0, 0, 90), SignedIn: base, Ceiling: base.AddDate(0, 0, 90), Until: base.AddDate(0, 0, 90), Hash: "sha256:00"}
		if err := f.c.Create(ctx, k.Secret(testNS)); err != nil {
			t.Fatal(err)
		}
		ag := Agent{Name: "no-grants-m3-agent", DisplayName: "x", Owner: email, Mode: ModePerson, Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: base}
		if err := f.c.Create(ctx, keys.record(ag)); err != nil {
			t.Fatal(err)
		}
		if _, err := keys.Repair(ctx); err != nil {
			t.Fatal(err)
		}
		if got, _ := keys.getKey(ctx, k.ID); got.Person != p {
			t.Fatalf("M3 did not stamp the key without a grant store: %+v", got)
		}
		if got, _ := keys.GetAgent(ctx, ag.Name); got.OwnerPerson != p {
			t.Fatalf("M3 did not stamp the agent without a grant store: %+v", got)
		}
		ev := personEvents(t, keys, "person-bound")
		if len(ev) != 1 || !strings.Contains(ev[0].Detail, "person="+p+" keys=1 agents=1 grants=0") {
			t.Fatalf("M3 person-bound events without a grant store: %+v", ev)
		}
	})
}

// Security review L-1: a Released (or offboarded) record is not eligible for adoption by M3/repair; a release clears
// AdoptPerson and LegacyStamp, the repair does not stamp its legacy objects, and the next bind adopts nothing.
func TestReleasedRecordIsNotAdoptedByRepairOrNextBind(t *testing.T) {
	f := newMigrationFix(t)
	ctx := context.Background()
	keys := f.keys
	base := time.Now().UTC().Truncate(time.Second)
	keys.Now = func() time.Time { return base }
	const email = "released-before-bind@example.com"
	p := mustBind(t, keys, email, signIn1(srcAcme, "u-1"))
	// legacy objects of the address (an interrupted M2/partial stamp)
	k := Key{ID: "releasedkey1", Name: "old key", Prefix: "ambit_released", Email: email, Scope: ScopeLLM, Created: base,
		Expires: base.AddDate(0, 0, 90), SignedIn: base, Ceiling: base.AddDate(0, 0, 90), Until: base.AddDate(0, 0, 90), Hash: "sha256:00"}
	if err := f.c.Create(ctx, k.Secret(testNS)); err != nil {
		t.Fatal(err)
	}
	ag := Agent{Name: "released-agent", DisplayName: "x", Owner: email, Mode: ModePerson, Platform: "other", Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: base}
	if err := f.c.Create(ctx, keys.record(ag)); err != nil {
		t.Fatal(err)
	}
	if err := f.conns.Store.Put(ctx, &Grant{Email: email, Connection: "jira", AccessToken: "at-released", Expiry: base.Add(time.Hour), State: grantConnectedState}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := keys.changeOwner(ctx, email, nil, func(o *Owner, _ bool) (bool, error) {
		o.Released = true // SCIM release
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	o, err := keys.owner(ctx, email)
	if err != nil || !o.Released || o.AdoptPerson != "" || o.LegacyStamp != nil {
		t.Fatalf("release did not clear adoption eligibility: %+v %v", o, err)
	}
	if ok, err := keys.legacyAllowed(ctx, email, p); err != nil || ok {
		t.Fatalf("legacyAllowed for a released record: %v %v", ok, err)
	}
	if _, err := keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := keys.getKey(ctx, k.ID); err == nil && got.Person == p {
		t.Fatalf("the repair stamped a legacy key of a released record: %+v", got)
	}
	if got, _ := keys.GetAgent(ctx, ag.Name); got.OwnerPerson == p {
		t.Fatalf("the repair stamped a legacy agent of a released record: %+v", got)
	}
	if g, _ := f.conns.Store.GetAny(ctx, email, "jira"); g != nil && g.Person == p {
		t.Fatalf("the repair stamped a legacy grant of a released record: %+v", g)
	}
	// the next sign-in binds a new person and adopts nothing
	p2 := mustBind(t, keys, email, signIn1(srcAcme, "u-2"))
	if p2 == p {
		t.Fatal("released address kept the former person")
	}
	if got, _ := keys.GetAgent(ctx, ag.Name); got.OwnerPerson == p2 {
		t.Fatalf("the next bind stamped a legacy agent of a released record: %+v", got)
	}
	if g, _ := f.conns.Store.GetAny(ctx, email, "jira"); g != nil && g.Person == p2 {
		t.Fatalf("the next bind stamped a legacy grant of a released record: %+v", g)
	}
}
