package console

import (
	"context"
	"errors"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// #670: a scope change that takes something away narrows the keys before it saves the record. Another writer of the record can act in
// between (today the console is the only writer and holds the lock; a second writer would not). Then the narrowing must not give a key back
// what that writer took away, and the stale save is refused.
func TestNarrowingKeysDoesNotRestoreWhatAnotherWriterRemoved(t *testing.T) {
	var s *KeyService
	var other func()
	fired := false
	s, _ = newAgentSvcWith(t, interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, l client.ObjectList, opts ...client.ListOption) error {
		// the first listing of the agent's keys after the version check: the other writer saves its change and narrows the keys
		if _, ok := l.(*corev1.SecretList); ok && other != nil && !fired {
			fired = true
			other()
		}
		return c.List(ctx, l, opts...)
	}})
	ctx := context.Background()
	by := user01("eng")
	a := mustAgent(t, s, by, AgentInput{DisplayName: "bot", Scope: []string{"crm/read", "wiki"}})
	if _, _, err := s.CreateAgentKey(ctx, by, a.Name, "k", 30, nil); err != nil {
		t.Fatal(err)
	}
	form := agentVersion(a)
	other = func() { // an offboarding job takes all tools away, in the record and in the keys
		cur, err := s.GetAgent(ctx, a.Name)
		if err != nil {
			t.Error(err)
			return
		}
		saved, err := s.changeAgent(ctx, a.Name, func(x *Agent) (bool, error) { x.Scope, x.Rev = []string{}, cur.Rev+1; return true, nil })
		if err != nil {
			t.Error(err)
			return
		}
		if err := s.setKeyScope(ctx, a.Name, saved.Scope, saved.Rev); err != nil {
			t.Error(err)
		}
	}
	// the admin's form (opened before) removes crm/read: the keys keep wiki
	narrow := []string{"wiki"}
	_, err := s.UpdateAgent(ctx, by, a.Name, AgentPatch{Scope: &narrow, Version: form})
	if !errors.Is(err, ErrStaleForm) {
		t.Fatalf("the stale form: %v", err)
	}
	rec, err := s.GetAgent(ctx, a.Name)
	if err != nil || len(rec.Scope) != 0 {
		t.Fatalf("record %+v %v", rec, err)
	}
	keys, err := s.AgentKeys(ctx, a.Name)
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys %+v %v", keys, err)
	}
	if k := keys[0]; len(k.Agent.Scope) != 0 || k.Agent.Rev != rec.Rev {
		t.Errorf("the key has scope %v rev %d; the record has %v rev %d", k.Agent.Scope, k.Agent.Rev, rec.Scope, rec.Rev)
	}
}

// Narrowing never widens a key, and never lowers its revision: a key that is already narrower than what the save will keep stays as it is.
func TestSetKeyScopeNarrowOnlyNarrows(t *testing.T) {
	s, _ := newAgentSvc(t)
	ctx := context.Background()
	by := user01("eng")
	a := mustAgent(t, s, by, AgentInput{DisplayName: "bot", Scope: []string{"crm/read", "wiki", "mail"}})
	if _, _, err := s.CreateAgentKey(ctx, by, a.Name, "k", 30, nil); err != nil {
		t.Fatal(err)
	}
	// the key is already at [wiki], rev 5 (another writer); a narrowing to [crm/read, wiki] at rev 2 leaves it so
	if err := s.setKeyScope(ctx, a.Name, []string{"wiki"}, 5); err != nil {
		t.Fatal(err)
	}
	if err := s.narrowKeyScope(ctx, a.Name, []string{"crm/read", "wiki"}, 2); err != nil {
		t.Fatal(err)
	}
	keys, _ := s.AgentKeys(ctx, a.Name)
	if k := keys[0]; !slices.Equal(k.Agent.Scope, []string{"wiki"}) || k.Agent.Rev != 5 {
		t.Errorf("a narrowing widened the key or lowered its revision: %v rev %d", k.Agent.Scope, k.Agent.Rev)
	}
	// a key that holds more is narrowed to the part that the new scope allows, at the new revision
	if err := s.setKeyScope(ctx, a.Name, []string{"crm/read", "wiki", "mail"}, 3); err != nil {
		t.Fatal(err)
	}
	if err := s.narrowKeyScope(ctx, a.Name, []string{"crm/read", "wiki"}, 4); err != nil {
		t.Fatal(err)
	}
	keys, _ = s.AgentKeys(ctx, a.Name)
	if k := keys[0]; !slices.Equal(k.Agent.Scope, []string{"crm/read", "wiki"}) || k.Agent.Rev != 4 {
		t.Errorf("narrowed key: %v rev %d", k.Agent.Scope, k.Agent.Rev)
	}
}
