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

// event records one key change as its own ConfigMap, never holding the key or its hash. A failure is logged and
// returned; callers whose invariant depends on the event (the migration) must not mark it done. Call it holding s.mu.
func (s *KeyService) event(ctx context.Context, actor, action, keyID, email, detail string) error {
	return s.eventData(ctx, map[string]string{"actor": actor, "action": action, "keyId": keyID, "email": email, "detail": detail})
}

// keyEvent is event for a change of key k: it also records the key's name and display prefix (never the key or its hash).
func (s *KeyService) keyEvent(ctx context.Context, actor, action string, k Key, email, detail string) error {
	return s.eventData(ctx, map[string]string{"actor": actor, "action": action, "keyId": k.ID, "email": email, "detail": detail, "keyName": k.Name, "keyPrefix": k.Prefix})
}

// newEventName returns a fresh name for one key-history event, in the order format the history sorts by. Call it
// holding s.mu.
func (s *KeyService) newEventName() string {
	at := s.now()
	s.seq++
	suffix, _ := newKeyID()
	return fmt.Sprintf("ambit-key-event-%010d-%06d-%s", at.Unix(), s.seq%1000000, suffix)
}

func (s *KeyService) eventData(ctx context.Context, data map[string]string) error {
	return s.writeEvent(ctx, s.newEventName(), data)
}

// writeEvent creates one key-history ConfigMap under name. AlreadyExists means the event was written already (for
// example a retry after a reply was lost), so it counts as success. Call it holding s.mu.
func (s *KeyService) writeEvent(ctx context.Context, name string, data map[string]string) error {
	actor, action, keyID, email, detail := data["actor"], data["action"], data["keyId"], data["email"], data["detail"]
	at := s.now()
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: name, Namespace: s.Namespace,
		Labels:      map[string]string{keyEventLabel: "true"},
		Annotations: map[string]string{keyEventAtAnn: at.Format(time.RFC3339), keyEventActionAnn: action}},
		Data: data}
	if err := s.Client.Create(ctx, cm); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil
		}
		slog.Error("key event not recorded", "action", action, "key", keyID, "err", err)
		return err
	}
	slog.Info("key event", "action", action, "key", keyID, "email", email, "actor", actor, "detail", detail)
	return nil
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
// It returns the error of writing the event, so a caller whose record must end with a result can retry or report it.
func (s *KeyService) Record(ctx context.Context, actor, action, detail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.event(ctx, actor, action, "", "", detail)
}

// RecordFor is Record for an event about a person: the email is kept in its own field, so that the History finds it by owner.
func (s *KeyService) RecordFor(ctx context.Context, actor, action, email, detail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.event(ctx, actor, action, "", email, detail)
}

// RecordName returns a fresh name for one event. RecordNamed writes the event under that name, so a retry with the
// same name is one event (AlreadyExists counts as success).
func (s *KeyService) RecordName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.newEventName()
}

// RecordNamed keeps one event under name; AlreadyExists counts as success.
func (s *KeyService) RecordNamed(ctx context.Context, name, actor, action, detail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeEvent(ctx, name, map[string]string{"actor": actor, "action": action, "keyId": "", "email": "", "detail": detail})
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

// DeletedKey is one key that an agent stop deleted: the agent it belonged to and the time of the stop.
type DeletedKey struct {
	Agent string
	At    time.Time
}

// KeyAgentWindow is how long after a stop a call with a key of that prefix is still named after the agent: the key may still
// be used by a client that does not know it was deleted. A longer match is more likely a key of someone else with the same
// first 10 characters (4 random characters follow "ambit_").
const KeyAgentWindow = 30 * 24 * time.Hour

// AgentKeyPrefixes lists, by displayed prefix, the keys that an agent stop deleted (event agent-stop-key, which keeps the
// prefix since 0.7.0), for the kept history. The prefix is only the first 10 characters of a key, and the record of a call has
// no more, so the match is a hint (NameKeyAgent), not a proof (docs/audit.md).
func (s *KeyService) AgentKeyPrefixes(ctx context.Context) (map[string][]DeletedKey, error) {
	now := s.now()
	events, err := s.EventsBetween(ctx, now.Add(-eventRetention), now.Add(time.Hour), "agent-stop-key")
	if err != nil {
		return nil, err
	}
	out := map[string][]DeletedKey{}
	for _, e := range events {
		agent := strings.TrimPrefix(e.Detail, "agent=")
		if e.KeyPrefix == "" || agent == e.Detail || agent == "" {
			continue
		}
		out[e.KeyPrefix] = append(out[e.KeyPrefix], DeletedKey{Agent: agent, At: e.At})
	}
	return out, nil
}

// NameKeyAgent is the agent whose deleted key a call probably used: a key of that prefix was deleted by a stop before the call
// and no more than KeyAgentWindow earlier. When the keys of two agents fit, it names neither.
func NameKeyAgent(keys []DeletedKey, at time.Time) string {
	agent := ""
	for _, k := range keys {
		if at.Before(k.At) || at.After(k.At.Add(KeyAgentWindow)) {
			continue
		}
		if agent != "" && agent != k.Agent {
			return ""
		}
		agent = k.Agent
	}
	return agent
}
