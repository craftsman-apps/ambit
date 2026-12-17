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
