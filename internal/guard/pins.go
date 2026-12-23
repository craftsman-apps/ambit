package guard

import (
	"context"
	"log/slog"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/controller"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// KubePins reads pins from Server objects (a cached client, so each check costs no API call).
type KubePins struct {
	Client    client.Reader
	Namespace string
}

func (k KubePins) Pins(ctx context.Context, server string) (approved, current map[string]string, pinned bool) {
	var s v1.Server
	if server == "" {
		return nil, nil, false
	}
	if err := k.Client.Get(ctx, client.ObjectKey{Namespace: k.Namespace, Name: server}, &s); err != nil {
		// Unknown pins are not "no pins": nothing is approved, so every tool is hidden and every call refused (issue 300).
		slog.Error("guard: cannot read the Server; its tools are refused", "server", server, "err", err)
		return map[string]string{}, map[string]string{}, true
	}
	if controller.PerPersonUnpinned(s) {
		// A per-person server that no reader has read: usable without pinning (issue 300, option C). The controller's
		// ToolsPinned=False (NotPinned) condition and the Servers page show it. Once a reader has read it, it is pinned.
		return nil, nil, false
	}
	if len(s.Status.ApprovedTools) == 0 {
		// A server with nothing approved (shared and not read yet, or read and left without approvals): its tools are
		// hidden and refused until the controller reads (and so pins) them or an admin approves them.
		return map[string]string{}, map[string]string{}, true
	}
	approved, current = map[string]string{}, map[string]string{}
	for _, p := range s.Status.ApprovedTools {
		approved[p.Name] = p.Fingerprint
	}
	clash := controller.ClashingNames(s.Status.Tools)
	for _, name := range s.Status.ClashingTools {
		clash[name] = true
	}
	for name := range clash {
		current[name] = "" // two definitions: no pin matches, the calls are refused (#675)
	}
	for _, t := range s.Status.Tools {
		if _, clash := current[t.Name]; !clash {
			current[t.Name] = t.Fingerprint
		}
	}
	return approved, current, true
}

// PerPerson is true for a server with a connection, and for one that cannot be read.
func (k KubePins) PerPerson(ctx context.Context, server string) bool {
	var s v1.Server
	if err := k.Client.Get(ctx, client.ObjectKey{Namespace: k.Namespace, Name: server}, &s); err != nil {
		return true
	}
	return s.Spec.Connection != ""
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
