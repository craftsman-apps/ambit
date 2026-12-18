package console

import (
	"context"
	"errors"
)

// A "new person" run may be superseded by a later run (after resolveWindow) or the hold may end. Every mutation it makes
// checks this fence under the lock it takes to commit, so a superseded run cannot act after another run took the address.
type decisionFenceKey struct{}

type decisionFence func() error

var errDecisionLost = errors.New("the decision no longer holds this address")

func withDecisionFence(ctx context.Context, check func() error) context.Context {
	return context.WithValue(ctx, decisionFenceKey{}, decisionFence(check))
}

func checkDecisionFence(ctx context.Context) error {
	if check, ok := ctx.Value(decisionFenceKey{}).(decisionFence); ok {
		return check()
	}
	return nil
}

// WithDecisionFence runs fn while holding the key lock and after the decision fence passes. A takeover of the address
// takes the same lock, so a superseded run cannot commit a mutation after another run took the address over.
// With no fence on ctx it simply runs fn.
func (s *KeyService) WithDecisionFence(ctx context.Context, fn func() error) error {
	if _, ok := ctx.Value(decisionFenceKey{}).(decisionFence); !ok {
		return fn()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkDecisionFence(ctx); err != nil {
		return err
	}
	return fn()
}
