package console

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/console/notify"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// NeedsYou is what waits for an admin, from the facts of the server. The Overview's "Needs you" list is built in the browser
// (web/src/lib/attention.ts) from the same facts; this is the server's own reading of the two kinds that notifications send:
// MCP server requests that have no decision, and MCP servers whose tools changed since their approval (changedTools, the
// function the Servers API uses). The keys only tell one item from another between two looks; they are never sent.
type NeedsYou struct {
	Requests     []string // names of the requests with no decision
	ChangedTools []string // "<server>:<changed tools>" for each server with changed tools
	Held         []string // addresses held for an admin's decision (key held of ambit-offboarded)
}

func needsYou(requests []v1.ServerRequest, servers []v1.Server, held []string) NeedsYou {
	var n NeedsYou
	n.Held = slices.Sorted(slices.Values(held))
	for _, q := range requests {
		if q.Status.Decision == "" {
			n.Requests = append(n.Requests, q.Name)
		}
	}
	for _, s := range servers {
		if changed := changedTools(s); len(changed) > 0 {
			slices.Sort(changed)
			n.ChangedTools = append(n.ChangedTools, s.Name+":"+strings.Join(changed, ","))
		}
	}
	return n
}

// NeedsYouWatcher looks at the cluster every few seconds and sends one trigger for each item that is new since the last look.
// Changes made by the controller (changed tools) and by any console path are seen the same way, with no hook in each path.
// The first look only learns what is already there: after a restart, items that wait already are not announced again.
type NeedsYouWatcher struct {
	Client    client.Client
	Namespace string
	Notify    *notify.Notifier // nil: nothing is sent

	seen   map[string]bool
	primed bool
}

// Poll makes one look. A list that cannot be read keeps the last look, so a short outage does not announce everything again.
func (w *NeedsYouWatcher) Poll(ctx context.Context) error {
	var qs v1.ServerRequestList
	if err := w.Client.List(ctx, &qs, client.InNamespace(w.Namespace)); err != nil {
		return err
	}
	var ss v1.ServerList
	if err := w.Client.List(ctx, &ss, client.InNamespace(w.Namespace)); err != nil {
		return err
	}
	var cm corev1.ConfigMap
	err := w.Client.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: OffboardedConfigMap}, &cm)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	var held []string
	if err == nil {
		if held, err = readHeldList(&cm); err != nil {
			return err // an unreadable list keeps the last look: it does not announce everything again
		}
	}
	now := needsYou(qs.Items, ss.Items, held)
	current := map[string]notify.Event{}
	for _, k := range now.Requests {
		current["request:"+k] = notify.ServerRequestWaiting
	}
	for _, k := range now.ChangedTools {
		current["tools:"+k] = notify.ServerToolsChanged
	}
	for _, k := range now.Held {
		current["held:"+k] = notify.AddressHeld
	}
	for k, ev := range current {
		if w.primed && !w.seen[k] {
			w.Notify.Trigger(ev)
		}
	}
	w.seen, w.primed = map[string]bool{}, true
	for k := range current {
		w.seen[k] = true
	}
	return nil
}

// Run looks every interval until ctx ends.
func (w *NeedsYouWatcher) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := w.Poll(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("notifications: cannot read what waits for an admin", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
