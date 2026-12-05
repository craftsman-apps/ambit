package console

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	keyEventLabel     = "ambitproject.dev/key-event"
	keyEventAtAnn     = "ambitproject.dev/key-event-at"
	keyEventActionAnn = "ambitproject.dev/key-event-action"
	eventRetention    = 400 * 24 * time.Hour
)

var (
	eventPage  int64 = 500 // key events are listed this many at a time
	historyMax       = 500 // the History shows at most this many newest events
)

type KeyEvent struct {
	At     time.Time `json:"at"`
	Actor  string    `json:"actor"`
	Action string    `json:"action"`
	KeyID  string    `json:"keyId"`
	Email  string    `json:"email"`
	Detail string    `json:"detail"`
	// KeyName and KeyPrefix say which key an event is about, so the History can name a key that is deleted since.
	// Events written before 0.7.0 have neither.
	KeyName   string `json:"keyName,omitempty"`
	KeyPrefix string `json:"keyPrefix,omitempty"`
}

func eventFrom(at time.Time, d map[string]string) KeyEvent {
	return KeyEvent{At: at, Actor: d["actor"], Action: d["action"], KeyID: d["keyId"], Email: d["email"], Detail: d["detail"], KeyName: d["keyName"], KeyPrefix: d["keyPrefix"]}
}

// event records one key change as its own ConfigMap, never holding the key or its hash. Failure to record is
// logged, not fatal: the change already happened. Call it holding s.mu.
func (s *KeyService) event(ctx context.Context, actor, action, keyID, email, detail string) {
	s.eventData(ctx, map[string]string{"actor": actor, "action": action, "keyId": keyID, "email": email, "detail": detail})
}

// keyEvent is event for a change of key k: it also records the key's name and display prefix (never the key or its hash).
func (s *KeyService) keyEvent(ctx context.Context, actor, action string, k Key, email, detail string) {
	s.eventData(ctx, map[string]string{"actor": actor, "action": action, "keyId": k.ID, "email": email, "detail": detail, "keyName": k.Name, "keyPrefix": k.Prefix})
}

func (s *KeyService) eventData(ctx context.Context, data map[string]string) {
	actor, action, keyID, email, detail := data["actor"], data["action"], data["keyId"], data["email"], data["detail"]
	at := s.now()
	s.seq++
	suffix, _ := newKeyID()
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: fmt.Sprintf("ambit-key-event-%010d-%06d-%s", at.Unix(), s.seq%1000000, suffix), Namespace: s.Namespace,
		Labels:      map[string]string{keyEventLabel: "true"},
		Annotations: map[string]string{keyEventAtAnn: at.Format(time.RFC3339), keyEventActionAnn: action}},
		Data: data}
	if err := s.Client.Create(ctx, cm); err != nil {
		slog.Error("key event not recorded", "action", action, "key", keyID, "err", err)
	}
	slog.Info("key event", "action", action, "key", keyID, "email", email, "actor", actor, "detail", detail)
}

// eventListOpts selects key events in the namespace, one page at a time.
func (s *KeyService) eventListOpts(cont string) []client.ListOption {
	return []client.ListOption{client.InNamespace(s.Namespace), client.MatchingLabels{keyEventLabel: "true"},
		client.Limit(eventPage), client.Continue(cont)}
}

// eachEventMeta calls fn with every key event's metadata (no data), a page at a time.
func (s *KeyService) eachEventMeta(ctx context.Context, fn func(m *metav1.PartialObjectMetadata)) error {
	for cont := ""; ; {
		var l metav1.PartialObjectMetadataList
		l.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("ConfigMapList"))
		if err := s.Client.List(ctx, &l, s.eventListOpts(cont)...); err != nil {
			return err
		}
		for i := range l.Items {
			fn(&l.Items[i])
		}
		if cont = l.Continue; cont == "" {
			return nil
		}
	}
}

// Record keeps one event that is not a key change (an evidence export) in the same history, with its retention.
func (s *KeyService) Record(ctx context.Context, actor, action, detail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.event(ctx, actor, action, "", "", detail)
}

// Events returns the newest recorded key events (at most historyMax), newest first. Pages are read one at a
// time and only the newest historyMax are kept, so memory stays bounded however many events exist. Evidence exports
// share the history but are not key events: Settings → Evidence lists them.
func (s *KeyService) Events(ctx context.Context) ([]KeyEvent, error) {
	return s.eventsWhere(ctx, func(action string) bool { return action != evidenceAction })
}

// eventsWhere is Events for the events whose action keep accepts.
func (s *KeyService) eventsWhere(ctx context.Context, keep func(action string) bool) ([]KeyEvent, error) {
	var kept []corev1.ConfigMap
	newestFirst := func(a, b corev1.ConfigMap) int { return strings.Compare(b.Name, a.Name) } // name encodes time and order
	for cont := ""; ; {
		var l corev1.ConfigMapList
		if err := s.Client.List(ctx, &l, s.eventListOpts(cont)...); err != nil {
			return nil, err
		}
		for _, cm := range l.Items {
			if keep(cm.Data["action"]) {
				kept = append(kept, cm)
			}
		}
		slices.SortFunc(kept, newestFirst)
		kept = kept[:min(len(kept), historyMax)]
		if cont = l.Continue; cont == "" {
			break
		}
	}
	out := make([]KeyEvent, 0, len(kept))
	for _, cm := range kept {
		at, _ := time.Parse(time.RFC3339, cm.Annotations[keyEventAtAnn])
		out = append(out, eventFrom(at, cm.Data))
	}
	return out, nil
}

// EventsBetween returns every event in [from, to) whose action is in actions, oldest first, with no limit on their
// number (evidence exports). Pages are read one at a time.
func (s *KeyService) EventsBetween(ctx context.Context, from, to time.Time, actions ...string) ([]KeyEvent, error) {
	out := []KeyEvent{}
	for cont := ""; ; {
		var l corev1.ConfigMapList
		if err := s.Client.List(ctx, &l, s.eventListOpts(cont)...); err != nil {
			return nil, err
		}
		for _, cm := range l.Items {
			at, err := time.Parse(time.RFC3339, cm.Annotations[keyEventAtAnn])
			if d := cm.Data; err == nil && !at.Before(from) && at.Before(to) && slices.Contains(actions, d["action"]) {
				out = append(out, eventFrom(at, d))
			}
		}
		if cont = l.Continue; cont == "" {
			break
		}
	}
	slices.SortStableFunc(out, func(a, b KeyEvent) int { return a.At.Compare(b.At) })
	return out, nil
}

// OldestEvent is the time of the oldest kept event (zero when there is none).
func (s *KeyService) OldestEvent(ctx context.Context) (time.Time, error) {
	var oldest time.Time
	err := s.eachEventMeta(ctx, func(m *metav1.PartialObjectMetadata) {
		if at, err := time.Parse(time.RFC3339, m.Annotations[keyEventAtAnn]); err == nil && (oldest.IsZero() || at.Before(oldest)) {
			oldest = at
		}
	})
	return oldest, err
}

// cleanupEvents deletes events older than the retention period. Call it holding s.mu.
func (s *KeyService) cleanupEvents(ctx context.Context) error {
	cutoff := s.now().Add(-eventRetention)
	var old []string
	if err := s.eachEventMeta(ctx, func(m *metav1.PartialObjectMetadata) {
		if at, err := time.Parse(time.RFC3339, m.Annotations[keyEventAtAnn]); err == nil && at.Before(cutoff) {
			old = append(old, m.Name)
		}
	}); err != nil {
		return err
	}
	var errs []error
	for _, name := range old {
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: s.Namespace}}
		if err := s.Client.Delete(ctx, cm); err != nil && !apierrors.IsNotFound(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// AgentKeyPrefixes maps the displayed prefix of each key that an agent stop deleted (event agent-stop-key, which keeps the
// prefix since 0.7.0) to the agent's name, for the kept history. A prefix that two agents' keys share (4 random characters
// follow "ambit_") maps to "": the call is then not named after either. Audit uses it to name the agent of a call made with
// such a key after the stop (docs/agents.md).
func (s *KeyService) AgentKeyPrefixes(ctx context.Context) (map[string]string, error) {
	now := s.now()
	events, err := s.EventsBetween(ctx, now.Add(-eventRetention), now.Add(time.Hour), "agent-stop-key")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range events {
		agent := strings.TrimPrefix(e.Detail, "agent=")
		if e.KeyPrefix == "" || agent == e.Detail || agent == "" {
			continue
		}
		if prev, ok := out[e.KeyPrefix]; ok && prev != agent {
			agent = ""
		}
		out[e.KeyPrefix] = agent
	}
	return out, nil
}
