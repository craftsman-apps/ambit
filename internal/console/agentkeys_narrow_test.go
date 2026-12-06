package console

import (
	"context"
	"errors"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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

// What a key keeps is what both scopes allow, on both sides: a tool of a server that the other list names whole stays.
func TestKeptScopeIsWhatBothAllow(t *testing.T) {
	for _, c := range []struct{ key, scope, want []string }{
		{[]string{"wiki/tool"}, []string{"wiki"}, []string{"wiki/tool"}},
		{[]string{"wiki"}, []string{"wiki/tool", "crm"}, []string{"wiki/tool"}},
		{[]string{"crm/read", "wiki"}, []string{"wiki"}, []string{"wiki"}},
		{[]string{"a"}, []string{}, []string{}},
		{[]string{"a", "a"}, []string{"a"}, []string{"a"}},
	} {
		if got := keptScope(c.key, c.scope); !slices.Equal(got, c.want) {
			t.Errorf("keptScope(%v, %v) = %v, want %v", c.key, c.scope, got, c.want)
		}
	}
}

// A key that holds more than the new scope allows, and has a higher revision than the save will have, is narrowed and keeps its revision:
// the write path does not lower it.
func TestNarrowingAKeyWithAHigherRevisionKeepsTheRevision(t *testing.T) {
	s, _ := newAgentSvc(t)
	ctx := context.Background()
	by := user01("eng")
	a := mustAgent(t, s, by, AgentInput{DisplayName: "bot", Scope: []string{"crm/read", "wiki"}})
	if _, _, err := s.CreateAgentKey(ctx, by, a.Name, "k", 30, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.setKeyScope(ctx, a.Name, []string{"crm/read", "wiki"}, 9); err != nil {
		t.Fatal(err)
	}
	if err := s.narrowKeyScope(ctx, a.Name, []string{"wiki"}, 2); err != nil {
		t.Fatal(err)
	}
	keys, _ := s.AgentKeys(ctx, a.Name)
	if k := keys[0]; !slices.Equal(k.Agent.Scope, []string{"wiki"}) || k.Agent.Rev != 9 {
		t.Errorf("%v rev %d", k.Agent.Scope, k.Agent.Rev)
	}
}

// The final sync writes the record as it is when the sync runs, not as the caller saved it: a key that another writer narrowed in the
// meantime is not widened again.
func TestSyncAgentKeysUsesTheRecordAsItIsNow(t *testing.T) {
	s, _ := newAgentSvc(t)
	ctx := context.Background()
	by := user01("eng")
	a := mustAgent(t, s, by, AgentInput{DisplayName: "bot", Scope: []string{"crm/read", "wiki"}})
	if _, _, err := s.CreateAgentKey(ctx, by, a.Name, "k", 30, nil); err != nil {
		t.Fatal(err)
	}
	older, err := s.changeAgent(ctx, a.Name, func(x *Agent) (bool, error) { x.Scope, x.Rev = []string{"wiki"}, x.Rev+1; return true, nil }) // saved by the first writer
	if err != nil {
		t.Fatal(err)
	}
	newer, err := s.changeAgent(ctx, a.Name, func(x *Agent) (bool, error) { x.Scope, x.Rev = []string{}, x.Rev+1; return true, nil }) // then by a second one
	if err != nil {
		t.Fatal(err)
	}
	if err := s.syncAgentKeys(ctx, newer); err != nil { // the second writer's sync
		t.Fatal(err)
	}
	if err := s.syncAgentKeys(ctx, older); err != nil { // the first writer's sync runs late, with the record that it saved
		t.Fatal(err)
	}
	keys, _ := s.AgentKeys(ctx, a.Name)
	if k := keys[0]; len(k.Agent.Scope) != 0 || k.Agent.Rev != newer.Rev {
		t.Errorf("the key was written back to an older scope: %v rev %d", k.Agent.Scope, k.Agent.Rev)
	}
}

// An update with no version (an internal call) that adds to the scope still takes away what a key got in the meantime: the keys are
// narrowed to the new scope before the record is saved, also when the record that was read loses nothing.
func TestNarrowingAlsoWhenTheReadRecordLosesNothing(t *testing.T) {
	var s *KeyService
	var other func()
	fired := false
	s, _ = newAgentSvcWith(t, interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, l client.ObjectList, opts ...client.ListOption) error {
		if _, ok := l.(*corev1.SecretList); ok && other != nil && !fired {
			fired = true
			other()
		}
		return c.List(ctx, l, opts...)
	}})
	ctx := context.Background()
	by := user01("eng")
	a := mustAgent(t, s, by, AgentInput{DisplayName: "bot", Scope: []string{"wiki"}})
	if _, _, err := s.CreateAgentKey(ctx, by, a.Name, "k", 30, nil); err != nil {
		t.Fatal(err)
	}
	other = func() { // another writer adds crm to the record and to the key
		saved, err := s.changeAgent(ctx, a.Name, func(x *Agent) (bool, error) { x.Scope, x.Rev = []string{"wiki", "crm"}, x.Rev+1; return true, nil })
		if err == nil {
			err = s.setKeyScope(ctx, a.Name, saved.Scope, saved.Rev)
		}
		if err != nil {
			t.Error(err)
		}
	}
	widen := []string{"wiki", "mail"}
	if _, err := s.UpdateAgent(ctx, by, a.Name, AgentPatch{Scope: &widen}); err != nil && !errors.Is(err, ErrStaleForm) {
		t.Fatal(err)
	}
	rec, _ := s.GetAgent(ctx, a.Name)
	keys, _ := s.AgentKeys(ctx, a.Name)
	for _, e := range keys[0].Agent.Scope {
		if !scopeCovers(rec.Scope, e) {
			t.Errorf("the key allows %s, the record %v", e, rec.Scope)
		}
	}
}

// The helpers below are used by tests only.

// removesFrom: old allows something that next does not.
func removesFrom(old, next []string) bool {
	return slices.ContainsFunc(old, func(e string) bool { return !scopeCovers(next, e) })
}

// setKeyScope sets the scope and revision of every key of the agent. Call it holding s.mu.
func (s *KeyService) setKeyScope(ctx context.Context, name string, scope []string, rev int) error {
	keys, err := s.AgentKeys(ctx, name)
	if err != nil {
		return err
	}
	var errs []error
	for _, k := range keys {
		if _, err := s.changeKey(ctx, k.ID, func(cur *Key) (keyOp, error) {
			if cur.Agent == nil || (slices.Equal(cur.Agent.Scope, scope) && cur.Agent.Rev == rev) {
				return keyKeep, nil
			}
			cur.Agent.Scope, cur.Agent.Rev = scope, rev
			return keyUpdate, nil
		}, "", consoleActor); err != nil && !apierrors.IsNotFound(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// narrowKeyScope is the first step of a scope change that takes something away, before the record is saved (#670): each key keeps only
// the part of scope that it already allows, so it is never widened, and its revision is never lowered. Another writer may have narrowed
// the keys since the record was read; this step then leaves what that writer did, where setKeyScope would write the older scope back.
// The save that follows is refused (409) when the record changed, and the keys are then narrower than the record, which fails closed:
// the person reloads and saves again, or the hourly repair, makes them equal. Call it holding s.mu.
func (s *KeyService) narrowKeyScope(ctx context.Context, name string, scope []string, rev int) error {
	keys, err := s.AgentKeys(ctx, name)
	if err != nil {
		return err
	}
	var errs []error
	for _, k := range keys {
		if _, err := s.changeKey(ctx, k.ID, func(cur *Key) (keyOp, error) {
			if cur.Agent == nil {
				return keyKeep, nil
			}
			kept := keptScope(cur.Agent.Scope, scope)
			if slices.Equal(cur.Agent.Scope, kept) {
				return keyKeep, nil // nothing to take away: the revision follows when the record is saved
			}
			cur.Agent.Scope, cur.Agent.Rev = kept, max(cur.Agent.Rev, rev)
			return keyUpdate, nil
		}, "", consoleActor); err != nil && !apierrors.IsNotFound(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
