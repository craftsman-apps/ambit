package console

import (
	"context"
	"encoding/json"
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
