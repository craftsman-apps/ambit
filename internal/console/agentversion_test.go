package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// agentVersionFixture has the person-mode agent of ana, as ana's form reads it.
func agentVersionFixture(t *testing.T) (f *keysFixture, sink *otlpSink, ana *http.Cookie, a agentView) {
	t.Helper()
	f, _ = saFixture(t, nil)
	f.keys.Agents, f.keys.RecordKey = defaultAgents, testRecordKey
	if err := f.keys.Client.Create(context.Background(), scopeReady()); err != nil {
		t.Fatal(err)
	}
	sink = sinkFor(t, f.cat)
	ana = f.cookie("ana@acme.com", RoleViewer)
	r := f.call(t, "POST", "/api/agents", ana, map[string]any{"displayName": "Grok Bot", "platform": "grok", "scope": []string{"crm/read", "wiki"}})
	if r.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	return f, sink, ana, f.read(t, ana, decodeAs[agentView](t, r.Body.String()).Name)
}

func (f *keysFixture) read(t *testing.T, ck *http.Cookie, name string) agentView {
	t.Helper()
	r := f.call(t, "GET", "/api/agents/"+name, ck, nil)
	if r.Code != http.StatusOK {
		t.Fatalf("read: %d %s", r.Code, r.Body)
	}
	return decodeAs[agentView](t, r.Body.String())
}

// The edit form saves what it read: the version of the record is in the view, and the save with it works.
func TestAgentEditWithTheVersionIsSaved(t *testing.T) {
	f, _, ana, a := agentVersionFixture(t)
	if a.Version == "" || a.Version == "." {
		t.Fatalf("the view has no version: %+v", a)
	}
	if again := f.read(t, ana, a.Name); again.Version != a.Version {
		t.Fatalf("a read changed the version: %q then %q", a.Version, again.Version)
	}
	r := f.call(t, "PATCH", "/api/agents/"+a.Name, ana, map[string]any{"displayName": "Grok Bot for support", "version": a.Version})
	if r.Code != http.StatusOK || decodeAs[agentView](t, r.Body.String()).DisplayName != "Grok Bot for support" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if now := f.read(t, ana, a.Name); now.Version == a.Version {
		t.Fatalf("a saved change kept the version %q", now.Version)
	}
}

// A request without the version is refused (400), recorded with the person, and changes nothing. A script reads the agent first.
func TestAgentEditWithoutAVersionIsRefused(t *testing.T) {
	f, sink, ana, a := agentVersionFixture(t)
	for name, body := range map[string]map[string]any{
		"no version":    {"scope": []string{}},
		"empty version": {"scope": []string{}, "version": ""},
		"consent only":  {"connectionConsent": []string{"saas"}},
	} {
		r := f.call(t, "PATCH", "/api/agents/"+a.Name, ana, body)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "Reload the page") {
			t.Fatalf("%s: %d %s", name, r.Code, r.Body)
		}
		wantRefusal(t, sink, map[string]string{"ambit.refusal.area": "console-api", "ambit.refusal": "version-missing", "ambit.refusal.status": "400", "ambit.actor": "ana@acme.com"})
	}
	if now := f.read(t, ana, a.Name); now.Version != a.Version || len(now.Scope) != 2 || len(now.ConnectionConsent) != 0 {
		t.Fatalf("a request without a version changed the agent: %+v", now)
	}
}

// The agent changes after the form was opened: a rename (which leaves rev as it is), a scope change, a consent change.
// The old form is refused (409), recorded, and changes nothing, in particular no key is narrowed.
func TestStaleAgentEditIsRefused(t *testing.T) {
	for name, other := range map[string]map[string]any{
		"a rename":        {"displayName": "Renamed elsewhere"},
		"a scope change":  {"scope": []string{"wiki"}},
		"a consent claim": {"connectionConsent": []string{"slack"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, sink, ana, a := agentVersionFixture(t)
			f.call(t, "POST", "/api/agents/"+a.Name+"/keys", ana, map[string]any{"name": "connector", "days": 30})
			other["version"] = a.Version
			if r := f.call(t, "PATCH", "/api/agents/"+a.Name, ana, other); r.Code != http.StatusOK { // the other session saves first
				t.Fatalf("the other session: %d %s", r.Code, r.Body)
			}
			elsewhere := f.read(t, ana, a.Name)
			// the form that was opened before sends its own version and a scope that takes tools away
			r := f.call(t, "PATCH", "/api/agents/"+a.Name, ana, map[string]any{"displayName": "From the old form", "scope": []string{}, "version": a.Version})
			if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "Reload the page") {
				t.Fatalf("%d %s", r.Code, r.Body)
			}
			wantRefusal(t, sink, map[string]string{"ambit.refusal.area": "console-api", "ambit.refusal": "stale-form", "ambit.refusal.status": "409", "ambit.actor": "ana@acme.com"})
			// a change without a scope has no key to narrow: the write itself checks the version
			if r := f.call(t, "PATCH", "/api/agents/"+a.Name, ana, map[string]any{"displayName": "From the old form", "version": a.Version}); r.Code != http.StatusConflict {
				t.Fatalf("a rename from the old form: %d %s", r.Code, r.Body)
			}
			now := f.read(t, ana, a.Name)
			if now.Version != elsewhere.Version || now.DisplayName != elsewhere.DisplayName || strings.Join(now.Scope, ",") != strings.Join(elsewhere.Scope, ",") {
				t.Fatalf("the refused form changed the agent: %+v, was %+v", now, elsewhere)
			}
			// the person reloads and saves again from the new version: that works
			if r := f.call(t, "PATCH", "/api/agents/"+a.Name, ana, map[string]any{"displayName": "From the new form", "version": elsewhere.Version}); r.Code != http.StatusOK {
				t.Fatalf("a save from the new version: %d %s", r.Code, r.Body)
			}
			keys, err := f.keys.AgentKeys(t.Context(), a.Name)
			if err != nil || len(keys) != 1 || keys[0].Agent == nil || keys[0].Agent.Rev != f.read(t, ana, a.Name).Rev {
				t.Fatalf("the refused form touched the keys: %+v %v", keys, err)
			}
		})
	}
}

// The version holds the UID, so a record that was deleted and made again is another version even when its resource version
// matches. (The API cannot make the same name twice today: person names are random, and an itself-mode name is never reused.)
func TestAgentVersionHasTheUIDAndTheResourceVersion(t *testing.T) {
	a := Agent{UID: "u1", ResourceVersion: "7"}
	if agentVersion(a) != "u1.7" || agentVersion(Agent{UID: "u2", ResourceVersion: "7"}) == agentVersion(a) || agentVersion(Agent{UID: "u1", ResourceVersion: "8"}) == agentVersion(a) {
		t.Fatalf("%q", agentVersion(a))
	}
}

// Only the owner is told anything: a person who does not manage the agent gets 404 for a stale version too.
func TestStaleAgentEditByAnotherPersonIsNotFound(t *testing.T) {
	f, _, _, a := agentVersionFixture(t)
	bob := f.cookie("bob@acme.com", RoleViewer)
	r := f.call(t, "PATCH", "/api/agents/"+a.Name, bob, map[string]any{"displayName": "x", "version": "u.1"})
	if r.Code != http.StatusNotFound {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	var e map[string]string
	_ = json.Unmarshal(r.Body.Bytes(), &e)
	if strings.Contains(e["error"], "version") {
		t.Fatalf("the answer tells another person about the record: %s", r.Body)
	}
}

// The record was saved and a key could not follow (503): the same request sent again, with the same old version, finishes the
// keys. It is not refused as stale, because it changes nothing now. A different change from the old version is refused.
func TestSameRequestAfterAKeysBehindAnswerFinishesTheKeys(t *testing.T) {
	failKeyUpdate := false
	s, _ := newAgentSvcWith(t, interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if sec, ok := obj.(*corev1.Secret); ok && failKeyUpdate && sec.Labels[agentLabel] != "" {
			return errors.New("api server unavailable")
		}
		return c.Update(ctx, obj, opts...)
	}})
	ctx := context.Background()
	a := mustAgent(t, s, user01("eng"), AgentInput{DisplayName: "bot", Scope: []string{"wiki"}})
	_, k, _ := s.CreateAgentKey(ctx, user01(), a.Name, "k", 30, nil)
	read, _ := s.GetAgent(ctx, a.Name)
	wide := []string{"crm", "wiki"} // widening: the record is saved first, then the keys follow
	failKeyUpdate = true
	if _, err := s.UpdateAgent(ctx, user01(), a.Name, AgentPatch{Scope: &wide, Version: agentVersion(read)}); !errors.Is(err, ErrKeysBehind) {
		t.Fatalf("want ErrKeysBehind, got %v", err)
	}
	failKeyUpdate = false
	other := []string{"time"}
	if _, err := s.UpdateAgent(ctx, user01(), a.Name, AgentPatch{Scope: &other, Version: agentVersion(read)}); !errors.Is(err, ErrStaleForm) {
		t.Fatalf("another change from the old version: want ErrStaleForm, got %v", err)
	}
	if _, err := s.UpdateAgent(ctx, user01(), a.Name, AgentPatch{Scope: &wide, Version: agentVersion(read)}); err != nil { // the same request
		t.Fatalf("the same request again: %v", err)
	}
	if m := metadataOf(t, s, k.ID); fmt.Sprint(m["agentScope"]) != "[crm wiki]" {
		t.Errorf("the repeat did not finish the keys: %v", m["agentScope"])
	}
}

// Another writer changes the record between the read and the write of the save (the write then gets Conflict from Kubernetes):
// the write reads again, sees the new version, and refuses; the other writer's change stays.
func TestRecordChangedBetweenTheCheckAndTheWriteIsRefused(t *testing.T) {
	var s *KeyService
	var name string
	armed, inside := false, false
	s, _ = newAgentSvcWith(t, interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if _, ok := obj.(*corev1.ConfigMap); ok && armed && !inside {
			armed, inside = false, true
			// the other writer saves first; the write of this request then holds an old resource version and conflicts
			_, err := s.changeAgent(ctx, name, func(a *Agent) (bool, error) { a.DisplayName = "Renamed by the other writer"; return true, nil })
			inside = false
			if err != nil {
				t.Errorf("the other writer: %v", err)
			}
		}
		return c.Update(ctx, obj, opts...)
	}})
	ctx := context.Background()
	a := mustAgent(t, s, user01("eng"), AgentInput{DisplayName: "bot", Scope: []string{"wiki"}})
	name = a.Name
	read, _ := s.GetAgent(ctx, a.Name)
	armed = true
	mine := "From the form"
	if _, err := s.UpdateAgent(ctx, user01(), a.Name, AgentPatch{DisplayName: &mine, Version: agentVersion(read)}); !errors.Is(err, ErrStaleForm) {
		t.Fatalf("want ErrStaleForm, got %v", err)
	}
	if now, _ := s.GetAgent(ctx, a.Name); now.DisplayName != "Renamed by the other writer" {
		t.Fatalf("the other writer's change was lost: %q", now.DisplayName)
	}
}
