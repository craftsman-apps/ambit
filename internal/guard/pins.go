package guard

import (
	"context"
	"log/slog"
	"maps"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/controller"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// KubePins reads pins from Server objects (a cached client, so each check costs no API call).
type KubePins struct {
	Client    client.Reader
	Namespace string
}

func (k KubePins) Pins(ctx context.Context, server string) ServerPins {
	var s v1.Server
	if server == "" {
		return ServerPins{}
	}
	if err := k.Client.Get(ctx, client.ObjectKey{Namespace: k.Namespace, Name: server}, &s); err != nil {
		// Unknown pins are not "no pins": nothing is approved, so every tool is hidden and every call refused (issue 300).
		slog.Error("guard: cannot read the Server; its tools are refused", "server", server, "err", err)
		return ServerPins{Approved: map[string]string{}, Current: map[string]string{}, Pinned: true}
	}
	return serverPins(s)
}

func serverPins(s v1.Server) ServerPins {
	p := ServerPins{UID: s.UID, Connection: s.Spec.Connection, Generation: s.Generation, Approved: approvedPins(s), Current: map[string]string{}, Pinned: true}
	if s.Status.ToolsReadAt != nil {
		p.ReadAt = s.Status.ToolsReadAt.Time
	}
	if controller.PerPersonUnpinned(s) {
		// A per-person server that no reader has read: usable without pinning (issue 300, option C). The controller's
		// ToolsPinned=False (NotPinned) condition and the Servers page show it. Once a reader has read it, it is pinned.
		p.Pinned = false
		return p
	}
	if len(p.Approved) == 0 {
		// A server with nothing approved (shared and not read yet, or read and left without approvals): its tools are
		// hidden and refused until the controller reads (and so pins) them or an admin approves them.
		return p
	}
	clash := controller.ClashingNames(s.Status.Tools)
	for _, name := range s.Status.ClashingTools {
		clash[name] = true
	}
	for name := range clash {
		p.Current[name] = "" // two definitions: no pin matches, the calls are refused (#675)
	}
	for _, t := range s.Status.Tools {
		if _, clash := p.Current[t.Name]; !clash {
			p.Current[t.Name] = t.Fingerprint
		}
	}
	return p
}

func approvedPins(s v1.Server) map[string]string {
	approved := map[string]string{}
	for _, p := range s.Status.ApprovedTools {
		approved[p.Name] = p.Fingerprint
	}
	return approved
}

// ServerEvents keeps what the guard remembers of tool lists in step with the Server objects of the namespace.
func (g *Guard) ServerEvents(namespace string) toolscache.ResourceEventHandlerFuncs {
	return toolscache.ResourceEventHandlerFuncs{
		UpdateFunc: func(before, after any) {
			b, okb := before.(*v1.Server)
			a, oka := after.(*v1.Server)
			if !okb || !oka || a.Namespace != namespace {
				return
			}
			if b.UID != a.UID { // deleted and made again while the watch was down
				g.seen.forget(b.UID, seenServer{})
				return
			}
			was, now := serverPins(*b), serverPins(*a)
			if was.Connection != now.Connection {
				g.seen.forget(a.UID, key(now))
			}
			if !maps.Equal(was.Approved, now.Approved) || was.Generation != now.Generation || !was.ReadAt.Equal(now.ReadAt) {
				g.seen.serverChanged(now, was.Approved, was.Generation != now.Generation)
			}
		},
		DeleteFunc: func(o any) {
			if d, ok := o.(toolscache.DeletedFinalStateUnknown); ok {
				o = d.Obj
			}
			if s, ok := o.(*v1.Server); ok && s.Namespace == namespace {
				g.seen.forget(s.UID, seenServer{})
			}
		},
	}
}

// KubeCompression reads the result compression setting from Server objects (a cached client, no API call).
type KubeCompression struct {
	Client    client.Reader
	Namespace string
}

func (k KubeCompression) Compression(ctx context.Context, server string) CompressionConfig {
	var s v1.Server
	if server == "" || k.Client.Get(ctx, client.ObjectKey{Namespace: k.Namespace, Name: server}, &s) != nil || s.Spec.ResultCompression == nil {
		return CompressionConfig{Mode: ModeOff}
	}
	c := s.Spec.ResultCompression
	if c.MinBytes == 0 {
		return CompressionConfig{Mode: c.Mode, MinBytes: DefaultMinBytes} // the API server defaults it; this guards an old object
	}
	return CompressionConfig{Mode: c.Mode, MinBytes: int(c.MinBytes)}
}
