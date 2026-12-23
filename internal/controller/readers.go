package controller

import (
	"context"
	"errors"
	"slices"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// readerPoll is how often the console is asked about a server that waits for a tool reader, and readerTimeout how long
// one answer may take: the console waits up to 10 s for the server, and a call cut short starts again with the reader's
// account.
const (
	readerPoll    = 30 * time.Second
	readerTimeout = 20 * time.Second
)

func (r *Reconciler) setWaitingReader(servers []v1.Server) {
	r.waitingMu.Lock()
	defer r.waitingMu.Unlock()
	r.waitingReader = servers
}

// watchReaders starts a pass when an admin has chosen a reader for a server that had none. The choice is kept in a grant
// Secret of the console, which the controller may not read, so no watch reports it. Each question makes the console read
// from the API server (the grant Secrets among it), so it is not asked often; a whole pass on a timer would cost more.
func (r *Reconciler) watchReaders(out chan<- event.GenericEvent) manager.RunnableFunc {
	every := r.ReaderPoll
	if every == 0 {
		every = readerPoll
	}
	return func(ctx context.Context) error {
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-tick.C:
			}
			r.waitingMu.Lock()
			waiting := slices.Clone(r.waitingReader)
			r.waitingMu.Unlock()
			for _, s := range waiting {
				actx, cancel := context.WithTimeout(ctx, readerTimeout)
				_, err := r.ListTools(actx, s)
				cancel()
				var chosen *ReaderChosenError
				if err != nil && !errors.As(err, &chosen) {
					continue // still none, or the console cannot say
				}
				r.setWaitingReader(nil) // the pass lists again those that still wait
				select {
				case out <- event.GenericEvent{Object: &s}:
				default: // a pass is already asked for
				}
				break
			}
		}
	}
}
