package controller

import (
	"context"
	"crypto/sha256"
	"encoding/json"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// applied is what the last apply of one object sent, and the object the API server answered with.
type applied struct {
	sent    [sha256.Size]byte
	uid     types.UID
	version string
	object  map[string]any
}

// apply is a server-side apply of desired that is left out when it would say nothing new: desired is what the last apply
// sent, and current (the object as read now) is still the one that apply returned. Any change by anybody else gives the
// object another resourceVersion, and a deleted object has none, so both are applied again. desired holds the object of
// the API server afterwards, as after a Patch.
//
// Comparing with what was sent, not with the live fields, matters: the API server drops an empty list such as the
// `ingress: []` of a stdio server's network policy, so that apply is a write every time (issue 1198).
func (r *Reconciler) apply(ctx context.Context, current client.Object, desired *unstructured.Unstructured) error {
	body, err := json.Marshal(desired.Object)
	if err != nil {
		return err
	}
	sent := sha256.Sum256(body)
	key := desired.GetAPIVersion() + "/" + desired.GetKind() + "/" + desired.GetName()
	if last, ok := r.applied[key]; ok && last.sent == sent && last.uid == current.GetUID() && last.version == current.GetResourceVersion() {
		desired.Object = (&unstructured.Unstructured{Object: last.object}).DeepCopy().Object
		return nil
	}
	if err := r.Patch(ctx, desired, client.Apply, fieldOwner, client.ForceOwnership); err != nil {
		return err
	}
	if r.applied == nil {
		r.applied = map[string]applied{}
	}
	r.applied[key] = applied{sent: sent, uid: desired.GetUID(), version: desired.GetResourceVersion(), object: desired.DeepCopy().Object}
	return nil
}
