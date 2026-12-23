package console

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/craftsman-apps/ambit/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var (
	ErrKeysOff     = errors.New("keys are switched off")
	ErrNotLeader   = errors.New("this console is not the key writer; try again in a few seconds")
	ErrOffboarded  = errors.New("this person is offboarded")
	ErrTooMany     = errors.New("a person may have at most 20 keys")
	ErrTooFast     = errors.New("at most 10 keys per hour")
	ErrBadInput    = errors.New("invalid key request")
	ErrNotFound    = errors.New("no such key")
	ErrSignInAgain = errors.New("Sign in again to create keys") // the session predates sign-in times (before the upgrade)
	// ErrReserved: a person path met an address of the service account domain (guard 3).
	ErrReserved = fmt.Errorf("%w: this address is reserved for service accounts", ErrBadInput)
	// errKindChanged: the owner record is of the other kind (a person's record claims to be a service account, or
	// the reverse). Kind never changes once written, so nothing writes over it.
	errKindChanged = fmt.Errorf("%w: the owner record is of another kind", ErrBadInput)
)

const (
	maxKeysPerOwner = 20
	defaultPerHour  = 10
	consoleActor    = "ambit-console"
)

var keyIDPattern = regexp.MustCompile(`^[a-z2-7]{12}$`)

// termBackoff spaces the start-of-term repair retries (1 s → 30 s); tests shorten it.
var termBackoff = wait.Backoff{Duration: time.Second, Factor: 2, Cap: 30 * time.Second, Steps: math.MaxInt32}

// KeyService owns every change to personal keys, owner records and key events. Every write runs under mu and
// inside the current leadership term (opCtx), and re-reads what it depends on after taking the lock.
type KeyService struct {
	Client    client.Client
	Namespace string
	Settings  KeySettings
	Services  ServiceSettings
	Agents    AgentSettings
	// RevokeGrants is step S3 of a stop: it revokes the agent's OAuth grants. nil: none exist (before OAuth).
	RevokeGrants func(ctx context.Context, a Agent) error
	// Conns is the app connections feature (nil: off); Grants is its grant store (used by the migration to stamp and retire).
	Conns       *Connections
	Grants      *GrantStore
	stopWork    atomic.Bool // set when a stop was requested: the stop loop looks at once instead of in a minute
	afterRepair atomic.Pointer[func(context.Context) error]
	// RecordKey signs agent records (AgentRecordKey); without it no record is trusted.
	RecordKey []byte
	// PersonKey keys the hashes of identity provider account IDs (PersonIdentityKey).
	PersonKey []byte
	// Sessions is the console's session store: a hold ends the console sessions of the address. nil in tests of the keys alone.
	Sessions *SessionStore
	Now      func() time.Time
	PerHour  int // creations per person per hour; 0 means 10

	mu         sync.Mutex
	term       context.Context // live while this console holds the key Lease; read and written only under mu
	onLeader   func(context.Context)
	created    map[string][]time.Time
	testLimits testLimits // presses of the console test buttons (testkey.go)
	seq        uint64     // orders events recorded within the same second
	lastExact  time.Time  // strictly increasing hold times (exactNow), under mu
}

type RepairReport struct{ Deleted, Updated int }

func (s *KeyService) now() time.Time { return s.Now().UTC().Truncate(time.Second) }

// exactNow is a strictly increasing real instant (nanosecond precision when the clock has it) for a hold's time, so two
// holds of an address (including a hold that ended and came back) have different hold identifiers in the at field.
// Call it holding s.mu.
func (s *KeyService) exactNow() time.Time {
	t := time.Now().UTC()
	if s.Now != nil {
		t = s.Now().UTC()
	}
	if !t.After(s.lastExact) {
		t = s.lastExact.Add(time.Nanosecond)
	}
	s.lastExact = t
	return t
}

// StartTerm begins a leadership term: under the lock it repairs every key (retrying until the listings succeed
// or lead ends; once capped, retries repeat every 30 s) and only then, if lead is still live, records changed
// settings and accepts writes until lead ends. Errors on single objects are logged and left to the hourly repair.
func (s *KeyService) StartTerm(lead context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := lead.Err(); err != nil { // a stale start must not touch a newer term
		return err
	}
	if s.term != nil && s.term.Err() != nil {
		s.setTerm(nil)
	}
	var last error
	err := termBackoff.DelayFunc().Until(lead, true, false, func(ctx context.Context) (bool, error) {
		_, objErrs, err := s.repairLocked(ctx)
		if last = err; err != nil {
			slog.Warn("key repair at the start of a term failed; retrying", "err", err)
			return false, nil
		}
		if objErrs != nil {
			slog.Error("key repair at the start of a term left some objects unrepaired; the hourly repair retries them", "err", objErrs)
		}
		return true, nil
	})
	if err == nil {
		err = lead.Err()
	}
	if err != nil {
		return errors.Join(err, last)
	}
	s.recordSettings(lead)
	s.setTerm(lead)
	if s.onLeader != nil {
		go s.onLeader(lead)
	}
	return nil
}

// SetOnLeader sets the work that runs when this console holds the key Lease (every term); when the console already holds it,
// the work starts at once with the current term. The work stops when the term ends.
func (s *KeyService) SetOnLeader(fn func(context.Context)) {
	s.mu.Lock()
	s.onLeader = fn
	term := s.term
	s.mu.Unlock()
	if fn != nil && term != nil && term.Err() == nil {
		go fn(term)
	}
}

// recordSettings records a settings-changed event when the settings differ from the last recorded ones.
// Call it holding s.mu.
func (s *KeyService) recordSettings(ctx context.Context) {
	cur := fmt.Sprintf("enabled=%t inactivityDays=%d maxDays=%d serviceAccounts.enabled=%t serviceAccounts.maxDays=%d serviceAccounts.exposureDays=%d",
		s.Settings.Enabled, s.Settings.InactivityDays, s.Settings.MaxDays, s.Services.Enabled, s.Services.MaxDays, s.Services.ExposureDays)
	newest := "" // the newest settings-changed event, found by annotation without reading any event's data
	err := s.eachEventMeta(ctx, func(m *metav1.PartialObjectMetadata) {
		if m.Annotations[keyEventActionAnn] == "settings-changed" && m.Name > newest {
			newest = m.Name
		}
	})
	if err == nil && newest != "" {
		var cm corev1.ConfigMap
		if err = s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: newest}, &cm); err == nil && cm.Data["detail"] == cur {
			return
		}
	}
	if err != nil {
		slog.Error("key settings: events unreadable; recording the settings again", "err", err)
	}
	s.event(ctx, consoleActor, "settings-changed", "", "", cur)
}

// Writable reports whether this console may change keys now. It takes the lock; never call it while holding it.
func (s *KeyService) Writable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.term != nil && s.term.Err() == nil
}

// EndTerm ends the current term; the leader calls it when the Lease is lost.
func (s *KeyService) EndTerm() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setTerm(nil)
}

// setTerm sets the term. Call it holding s.mu.
func (s *KeyService) setTerm(t context.Context) {
	s.term = t
}

// EndTermForTest ends the current term as if the Lease were lost.
func (s *KeyService) EndTermForTest() { s.EndTerm() }

// opCtx returns a context cancelled by either the request or the end of the term. Call it holding s.mu.
func (s *KeyService) opCtx(req context.Context) (context.Context, context.CancelFunc, error) {
	if s.term == nil || s.term.Err() != nil {
		return nil, nil, ErrNotLeader
	}
	ctx, cancel := context.WithCancel(req)
	stop := context.AfterFunc(s.term, cancel)
	return ctx, func() { stop(); cancel() }, nil
}

type createDetailKey struct{}

// withCreateDetail makes the history record of the key that Create makes carry detail (the device sign-in request that
// led to it).
func withCreateDetail(ctx context.Context, detail string) context.Context {
	return context.WithValue(ctx, createDetailKey{}, detail)
}

func createDetail(ctx context.Context) string {
	d, _ := ctx.Value(createDetailKey{}).(string)
	return d
}

func (s *KeyService) Create(ctx context.Context, sess Session, name string, scope Scope, days int) (string, Key, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.createLocked(ctx, sess, name, scope, days, nil)
}

// createLocked creates a person's key; with agent set, the key of that person-mode agent (MCP only, with the
// agent's metadata, read from its record now).
// Call it holding s.mu.
func (s *KeyService) createLocked(ctx context.Context, sess Session, name string, scope Scope, days int, agent *agentKeyRequest) (string, Key, error) {
	if !s.Settings.Enabled {
		return "", Key{}, ErrKeysOff
	}
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return "", Key{}, err
	}
	defer cancel()
	email, ok := identity.CanonicalEmail(sess.Email)
	if !ok {
		return "", Key{}, ErrBadInput
	}
	name, err = checkKeyRequest(name, scope, days, s.Settings.MaxDays)
	if err != nil {
		return "", Key{}, err
	}
	if sess.SignedIn == 0 {
		return "", Key{}, ErrSignInAgain
	}
	if blocked, err := s.blockedEmails(ctx); err != nil {
		return "", Key{}, err
	} else if blocked[email] {
		return "", Key{}, ErrOffboarded
	}
	// The key is made for the person who holds the address now. A session of another person (an earlier holder's) makes none, and a
	// session that no bind has seen (made before the upgrade) makes none once the address is bound: it signs in again. While no
	// one has bound the address, such a session and the record both have no person, and the key is stamped at the first bind.
	cur, err := s.owner(ctx, email)
	switch {
	case apierrors.IsNotFound(err):
		if sess.Person != "" {
			return "", Key{}, errPersonChanged
		}
	case err != nil && !errors.Is(err, errBadOwner):
		return "", Key{}, err
	case err == nil && (cur.Held != nil || cur.Person != sess.Person):
		return "", Key{}, errPersonChanged
	}
	var meta *KeyAgent
	if agent != nil {
		if scope != ScopeMCP || days > s.Agents.KeyMaxDays {
			return "", Key{}, ErrBadInput
		}
		if meta, err = s.agentKeyMeta(ctx, agent.name, ModePerson, email, sess.Person, ""); err != nil {
			return "", Key{}, err
		}
		meta.SourceRanges = agent.ranges
	}
	now := s.now()
	recent := s.recent(email, now)
	if len(recent) >= s.perHour() {
		return "", Key{}, ErrTooFast
	}
	keys, err := s.list(ctx, email)
	if err != nil {
		return "", Key{}, err
	}
	live := 0
	for _, k := range keys {
		if k.Test == nil && k.Until.After(now) { // console test keys are not the person's keys: they use no key limit
			live++
		}
	}
	if live >= maxKeysPerOwner {
		return "", Key{}, ErrTooMany
	}
	if meta != nil {
		if err := s.checkAgentKeyRoom(keys, meta.Name, now); err != nil {
			return "", Key{}, err
		}
	}
	o, err := s.syncOwner(ctx, email, sess, keys)
	if err != nil {
		return "", Key{}, err
	}
	plain, prefix, hash, err := NewSecretKey()
	if err != nil {
		return "", Key{}, err
	}
	id, err := newKeyID()
	if err != nil {
		return "", Key{}, err
	}
	ceiling := now.AddDate(0, 0, days)
	k := Key{ID: id, Name: name, Prefix: prefix, Email: email, Person: o.Person, Groups: o.Groups, Scope: scope, Created: now,
		Expires: ceiling, SignedIn: o.SignedIn, Ceiling: ceiling, Until: until(ceiling, o.SignedIn, s.Settings.InactivityDays), Hash: hash, Agent: meta}
	sec := k.Secret(s.Namespace)
	if err := s.Client.Create(ctx, sec); err != nil {
		return "", Key{}, err
	}
	k.UID, k.ResourceVersion = string(sec.UID), sec.ResourceVersion
	s.created[email] = append(recent, now)
	s.keyEvent(ctx, email, "create", k, email, createDetail(ctx))
	return plain, k, nil
}

// syncOwner writes the session's sign-in to the person's owner record when it is newer (a newer sign-in also refreshes the
// person's other keys), and returns the record: its groups, never the session's own, are what a key carries. Call it
// holding s.mu, inside a term.
func (s *KeyService) syncOwner(ctx context.Context, email string, sess Session, keys []Key) (Owner, error) {
	signed := time.Unix(sess.SignedIn, 0).UTC()
	// owner record first; a planted (unlabelled) record is overwritten, never trusted
	changed := false
	o, wrote, err := s.changeOwner(ctx, email, errOwnerUnlabelled, func(o *Owner, exists bool) (bool, error) {
		if o.Offboarded {
			return false, ErrOffboarded
		}
		if o.Person != sess.Person { // another person's session never changes the record's sign-in or groups
			return false, errPersonChanged
		}
		if !exists || signed.After(o.SignedIn) {
			changed = exists && !slices.Equal(o.Groups, sess.Groups)
			o.Groups, o.SignedIn = sess.Groups, signed
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return Owner{}, err
	}
	if wrote && len(keys) > 0 { // a newer sign-in is a refresh of the person's other keys too
		n, _, err := s.applyOwner(ctx, o, keys, true)
		if err != nil { // the owner record is written: the hourly repair completes the refresh
			slog.Error("key refresh at creation left some keys unchanged; the hourly repair retries them", "email", email, "err", err)
		}
		if changed {
			s.event(ctx, email, "refresh", "", email, "keys="+strconv.Itoa(n))
		}
	}
	return o, nil
}

func (s *KeyService) perHour() int {
	if s.PerHour > 0 {
		return s.PerHour
	}
	return defaultPerHour
}

// recent returns the person's creation times within the last hour. Call it holding s.mu.
func (s *KeyService) recent(email string, now time.Time) []time.Time {
	if s.created == nil {
		s.created = map[string][]time.Time{}
	}
	keep := s.created[email][:0]
	for _, t := range s.created[email] {
		if now.Sub(t) < time.Hour {
			keep = append(keep, t)
		}
	}
	s.created[email] = keep
	return keep
}

// List returns one person's keys, oldest first.
// Reads take no lock: they only query the API server and must not wait behind a repair.
// It leaves out console test keys (admins see them in ListAll).
func (s *KeyService) List(ctx context.Context, email string) ([]Key, error) {
	email, ok := identity.CanonicalEmail(email)
	if !ok {
		return nil, ErrBadInput
	}
	keys, err := s.list(ctx, email)
	return slices.DeleteFunc(keys, func(k Key) bool { return k.Test != nil }), err
}

// ListFor returns the keys of the session's own person: the keys of its address whose person is the session's, and the keys
// that no bind has stamped yet (left only after a failed stamp; the repair stamps them). The keys of an earlier holder of the
// address are not listed. A session with no person (made before the upgrade) sees none that carry one.
func (s *KeyService) ListFor(ctx context.Context, sess Session) ([]Key, error) {
	keys, err := s.List(ctx, sess.Email)
	return slices.DeleteFunc(keys, func(k Key) bool { return k.Person != "" && k.Person != sess.Person }), err
}

// ListAll returns every readable key, oldest first.
func (s *KeyService) ListAll(ctx context.Context) ([]Key, error) {
	secs, err := s.keySecrets(ctx, client.MatchingLabels{keyLabel: "true"})
	if err != nil {
		return nil, err
	}
	return decodeKeys(secs, ""), nil
}

func (s *KeyService) list(ctx context.Context, email string) ([]Key, error) {
	secs, err := s.keySecrets(ctx, client.MatchingLabels{keyLabel: "true", keyOwnerLabel: ownerHash(email)})
	if err != nil {
		return nil, err
	}
	return decodeKeys(secs, email), nil
}

// keySecrets is the only Secret List in this file; every caller passes a selector with keyLabel.
func (s *KeyService) keySecrets(ctx context.Context, sel client.MatchingLabels) ([]corev1.Secret, error) {
	var l corev1.SecretList
	if err := s.Client.List(ctx, &l, client.InNamespace(s.Namespace), sel); err != nil {
		return nil, err
	}
	return l.Items, nil
}

// decodeKeys skips unreadable Secrets (the repair deletes them) and, when email is set, keys of anyone else.
func decodeKeys(secs []corev1.Secret, email string) []Key {
	var keys []Key
	for i := range secs {
		k, err := KeyFromSecret(&secs[i])
		if err != nil || (email != "" && k.Email != email) {
			continue
		}
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b Key) int {
		if c := a.Created.Compare(b.Created); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return keys
}

func (s *KeyService) owner(ctx context.Context, email string) (Owner, error) {
	var sec corev1.Secret
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: "ambit-key-owner-" + ownerHash(email)}, &sec); err != nil {
		return Owner{}, err
	}
	bad := func(err error) (Owner, error) { // the version is kept so OffboardKeys can overwrite the record
		return Owner{Email: email, UID: string(sec.UID), ResourceVersion: sec.ResourceVersion}, fmt.Errorf("%w: %w", errBadOwner, err)
	}
	// Admission protects only labelled records: an unlabelled one may have been planted by anything that can
	// create Secrets, so its groups and sign-in time are never trusted.
	if sec.Labels[ownerRecordLabel] != "true" {
		return bad(errOwnerUnlabelled)
	}
	o, err := OwnerFromSecret(&sec)
	if err != nil {
		return bad(err)
	}
	if o.Email != email {
		return bad(fmt.Errorf("owner record %s is for another email", sec.Name))
	}
	return o, nil
}

var (
	errBadOwner        = errors.New("owner record unreadable")
	errOwnerUnlabelled = errors.New("owner record has no owner-record label")
)

// changeOwner re-reads the owner record, lets rule change it (exists is false when there is none yet) and writes
// it when rule says so, version-checked, retrying on conflict. A bad record that matches replace (errBadOwner for
// any, errOwnerUnlabelled for planted ones, nil for none) is handed to rule as a fresh record that overwrites it;
// otherwise it is an error.
func (s *KeyService) changeOwner(ctx context.Context, email string, replace error, rule func(o *Owner, exists bool) (bool, error)) (Owner, bool, error) {
	return s.changeOwnerKind(ctx, "", email, replace, rule)
}

// changeOwnerKind is changeOwner for one kind of owner ("" a person, KindServiceAccount). It is the one check every
// owner record write passes (guard 3): a person's email never in the service account domain and a service
// account's always in it; a record of the other kind (live or tombstone) is refused before anything is written.
func (s *KeyService) changeOwnerKind(ctx context.Context, kind, email string, replace error, rule func(o *Owner, exists bool) (bool, error)) (Owner, bool, error) {
	if svc := identity.IsService(email); svc != (kind == KindServiceAccount) {
		if svc {
			return Owner{}, false, ErrReserved
		}
		return Owner{}, false, errKindChanged
	}
	var out Owner
	var wrote bool
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		o, err := s.owner(ctx, email)
		exists := err == nil
		if exists && o.Kind != kind {
			return errKindChanged
		}
		if apierrors.IsNotFound(err) {
			o = Owner{Email: email}
		} else if replace != nil && errors.Is(err, replace) {
			exists = true // o is {email} with the bad record's version
		} else if err != nil {
			return err
		}
		if err := checkDecisionFence(ctx); err != nil {
			return err
		}
		write, err := rule(&o, exists)
		if err == nil && write && o.Released { // a released record adopts nothing (SCIM release)
			o.AdoptPerson, o.LegacyStamp = "", nil
		}
		out, wrote = o, false
		if err != nil || !write {
			return err
		}
		sec := o.Secret(s.Namespace)
		if exists {
			err = s.Client.Update(ctx, sec)
		} else {
			sec.UID, sec.ResourceVersion = "", ""
			err = s.Client.Create(ctx, sec)
		}
		if err == nil {
			out.UID, out.ResourceVersion, wrote = string(sec.UID), sec.ResourceVersion, true
		}
		return err
	})
	return out, wrote, err
}

// putOwner stores o as the owner record (create or update).
func (s *KeyService) putOwner(ctx context.Context, o Owner) error {
	_, _, err := s.changeOwner(ctx, o.Email, nil, func(cur *Owner, _ bool) (bool, error) {
		uid, rv := cur.UID, cur.ResourceVersion
		*cur = o
		cur.UID, cur.ResourceVersion = uid, rv
		return true, nil
	})
	return err
}

// putKey stores k (create or update over the current version).
func (s *KeyService) putKey(ctx context.Context, k Key) error {
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var cur corev1.Secret
		err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: "ambit-key-" + k.ID}, &cur)
		sec := k.Secret(s.Namespace)
		if apierrors.IsNotFound(err) {
			sec.UID, sec.ResourceVersion = "", ""
			return s.Client.Create(ctx, sec)
		} else if err != nil {
			return err
		}
		sec.UID, sec.ResourceVersion = cur.UID, cur.ResourceVersion
		return s.Client.Update(ctx, sec)
	})
}

func (s *KeyService) getKey(ctx context.Context, id string) (Key, error) {
	var sec corev1.Secret
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: "ambit-key-" + id}, &sec); err != nil {
		return Key{}, err
	}
	if sec.Labels[keyLabel] != "true" {
		return Key{}, ErrNotFound
	}
	k, err := KeyFromSecret(&sec)
	if err != nil {
		slog.Warn("unreadable key Secret", "key", id, "err", err) // the repair deletes it; callers see no such key
		return Key{}, ErrNotFound
	}
	return k, nil
}

// deleteKey deletes k only if it is still the version that was read, then records the event.
func (s *KeyService) deleteKey(ctx context.Context, k Key, action, actor string) error {
	uid, rv := typesUID(k.UID), k.ResourceVersion
	if err := s.Client.Delete(ctx, k.Secret(s.Namespace), client.Preconditions{UID: &uid, ResourceVersion: &rv}); err != nil {
		return err
	}
	detail := ""
	if action == "repair-delete-person" { // the key's person is not the address's current person
		detail = "reason=person-changed"
	}
	if action == "cleanup-delete" { // the History says why the console deleted the key
		detail = "because=end-date"
		if k.Until.Before(k.Ceiling) {
			detail = "because=inactivity"
		}
	}
	s.keyEvent(ctx, actor, action, k, k.Email, detail)
	return nil
}

type keyOp int

const (
	keyKeep keyOp = iota
	keyUpdate
	keyDelete
)

// changeKey re-reads key id, lets rule decide (keep, update in place, or delete as delAction) and writes with
// version checks, retrying on conflict. A key that is gone returns a NotFound error.
func (s *KeyService) changeKey(ctx context.Context, id string, rule func(k *Key) (keyOp, error), delAction, actor string) (keyOp, error) {
	var op keyOp
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		op = keyKeep
		k, err := s.getKey(ctx, id)
		if err != nil {
			return err
		}
		if op, err = rule(&k); err != nil {
			return err
		}
		if err := checkDecisionFence(ctx); err != nil {
			return err
		}
		switch op {
		case keyUpdate:
			return s.Client.Update(ctx, k.Secret(s.Namespace))
		case keyDelete:
			return s.deleteKey(ctx, k, delAction, actor)
		}
		return nil
	})
	return op, err
}

// applyOwner brings keys (all of o's) in line with the owner record and the settings: keys past until are
// deleted, ceilings above maxDays lowered, groups and sign-in copied. A refresh — or a repair of a key older than
// the owner record (an interrupted refresh) — recomputes until; otherwise until is never extended.
func (s *KeyService) applyOwner(ctx context.Context, o Owner, keys []Key, refresh bool) (updated, deleted int, err error) {
	now := s.now()
	var errs []error
	for _, k := range keys {
		op, err := s.changeKey(ctx, k.ID, func(k *Key) (keyOp, error) {
			if !k.Until.After(now) {
				return keyDelete, nil
			}
			if k.Test != nil { // a console test key is never refreshed or repaired: it ends at its own until
				return keyKeep, nil
			}
			return s.recompute(k, o, refresh), nil
		}, "cleanup-delete", consoleActor)
		if apierrors.IsNotFound(err) {
			continue
		} else if err != nil {
			errs = append(errs, err)
			continue
		}
		switch op {
		case keyDelete:
			deleted++
		case keyUpdate:
			updated++
			if !refresh {
				s.keyEvent(ctx, consoleActor, "repair", k, o.Email, "")
			}
		}
	}
	return updated, deleted, errors.Join(errs...)
}

func (s *KeyService) recompute(k *Key, o Owner, full bool) keyOp {
	before := *k
	maxDays := s.Settings.MaxDays
	if o.service() {
		maxDays = s.Services.MaxDays
	}
	if c := k.Created.AddDate(0, 0, maxDays); c.Before(k.Ceiling) {
		k.Ceiling = c // lowered for good: a later raise of maxDays never raises it back
	}
	if o.service() { // nobody signs in for a service account: until is the ceiling, never extended
		k.Groups = o.Groups
		if k.Ceiling.Before(k.Until) {
			k.Until = k.Ceiling
		}
		if slices.Equal(before.Groups, k.Groups) && before.Ceiling.Equal(k.Ceiling) && before.Until.Equal(k.Until) {
			return keyKeep
		}
		return keyUpdate
	}
	if k.Person != o.Person { // a legacy key of a bound address, or a key of another person: never refreshed by this sign-in
		return keyKeep
	}
	full = full || o.SignedIn.After(k.SignedIn)
	if !o.SignedIn.Before(k.SignedIn) {
		k.Groups, k.SignedIn = o.Groups, o.SignedIn
	}
	u := until(k.Ceiling, k.SignedIn, s.Settings.InactivityDays)
	if !full && u.After(k.Until) {
		u = k.Until
	}
	k.Until = u
	if slices.Equal(before.Groups, k.Groups) && before.SignedIn.Equal(k.SignedIn) && before.Ceiling.Equal(k.Ceiling) && before.Until.Equal(k.Until) {
		return keyKeep
	}
	return keyUpdate
}

// Refresh copies a verified sign-in's groups onto the owner record, then onto the owner's keys. An older
// sign-in never overwrites a newer one; keys already past until are deleted, never extended; offboarded people
// are left alone.
func (s *KeyService) Refresh(ctx context.Context, sess Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	email, ok := identity.CanonicalEmail(sess.Email)
	if !ok {
		return nil
	}
	if blocked, err := s.blockedEmails(ctx); err != nil {
		return err
	} else if blocked[email] {
		return nil
	}
	signed := time.Unix(sess.SignedIn, 0).UTC()
	changed := false
	o, wrote, err := s.changeOwner(ctx, email, nil, func(o *Owner, exists bool) (bool, error) {
		if !exists || o.Offboarded || o.Held != nil || o.Person != sess.Person || !signed.After(o.SignedIn) {
			// no record yet, offboarded or held, a sign-in of another person than the record's current one (it never touches the
			// keys of the address), or not newer: nothing to refresh
			return false, nil
		}
		changed = !slices.Equal(o.Groups, sess.Groups)
		o.Groups, o.SignedIn = sess.Groups, signed
		return true, nil
	})
	if err != nil || !wrote {
		return err
	}
	keys, err := s.list(ctx, email)
	if err != nil {
		return err
	}
	n, _, err := s.applyOwner(ctx, o, keys, true)
	if changed { // only access changes are kept in the History; every refresh is logged (ruling F-a)
		s.event(ctx, email, "refresh", "", email, "keys="+strconv.Itoa(n))
	} else {
		slog.Info("key event", "action", "refresh", "key", "", "email", email, "actor", email, "detail", "keys="+strconv.Itoa(n)+" groups unchanged")
	}
	return err
}

// refreshWait covers the Lease gap after a console restart (about 15 s); refreshStep spaces the attempts.
var refreshWait, refreshStep = 60 * time.Second, 2 * time.Second

// RefreshAtSignIn is Refresh for the sign-in hook: while no console holds the key Lease it retries for up to
// refreshWait, so a sign-in during a restart still refreshes the person's keys. It then returns ErrNotLeader.
func (s *KeyService) RefreshAtSignIn(ctx context.Context, sess Session) error {
	deadline := time.Now().Add(refreshWait)
	for {
		err := s.Refresh(ctx, sess)
		if !errors.Is(err, ErrNotLeader) || !time.Now().Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(refreshStep):
		}
	}
}

// OffboardKeys marks the owner record offboarded (creating it if needed), then deletes every key the person has.
// It is idempotent; the identity provider retries it until it succeeds.
func (s *KeyService) OffboardKeys(ctx context.Context, email, trigger string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return 0, err
	}
	defer cancel()
	if err := checkDecisionFence(ctx); err != nil {
		return 0, err
	}
	email, ok := identity.CanonicalEmail(email)
	if !ok {
		return 0, ErrBadInput
	}
	owner, wrote, err := s.changeOwner(ctx, email, errBadOwner, func(o *Owner, exists bool) (bool, error) {
		if exists && o.Offboarded {
			return false, nil
		}
		o.Offboarded, o.OAuthGroups, o.OAuthSignedIn = true, nil, time.Time{}
		return true, nil
	})
	if err != nil {
		return 0, err
	}
	if wrote {
		detail := ""
		if owner.Person != "" {
			detail = "person=" + owner.Person
		}
		s.event(ctx, trigger, "offboard", "", email, detail)
	}
	keys, err := s.list(ctx, email)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, k := range keys {
		_, err := s.changeKey(ctx, k.ID, func(*Key) (keyOp, error) { return keyDelete, nil }, "offboard-delete", trigger)
		if err == nil {
			n++
		} else if !apierrors.IsNotFound(err) {
			errs = append(errs, err)
		}
	}
	return n, errors.Join(errs...)
}

// personStillCurrentLocked is PersonStillCurrent under s.mu.
func (s *KeyService) personStillCurrentLocked(ctx context.Context, email, person string) (bool, error) {
	email, ok := identity.CanonicalEmail(email)
	if !ok || person == "" || identity.IsService(email) {
		return false, nil
	}
	o, err := s.owner(ctx, email)
	switch {
	case apierrors.IsNotFound(err), errors.Is(err, errBadOwner), errors.Is(err, errOwnerUnlabelled):
		return false, nil
	case err != nil:
		return false, err
	}
	if o.Kind != "" || o.Person != person || o.Held != nil || o.Offboarded || o.Released {
		return false, nil
	}
	if blocked, err := s.blockedEmails(ctx); err != nil {
		return false, err
	} else if blocked[email] {
		return false, nil
	}
	return true, nil
}

// PersonStillCurrent reports, under the key lock, whether email is still bound to person, not held, not offboarded and
// not released and the address is not on the offboarded list.
func (s *KeyService) PersonStillCurrent(ctx context.Context, email, person string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.personStillCurrentLocked(ctx, email, person)
}

// withKeyLock runs fn while holding the key lock. SCIM offboarding re-lists grants under it after OffboardKeys, so a
// callback that stored a grant before OffboardKeys cannot be missed.
func (s *KeyService) withKeyLock(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fn()
}

// WithPersonStillCurrent runs fn while holding the key lock, after checking that email is still bound to the current,
// usable person. The connection callback uses it to take the grant lock and store a grant in the same order as the
// migration (key lock, then grant lock), without a hold or offboarding slipping in between the check and the save.
func (s *KeyService) WithPersonStillCurrent(ctx context.Context, email, person string, fn func() error) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	still, err := s.personStillCurrentLocked(ctx, email, person)
	if err != nil || !still {
		return still, err
	}
	return true, fn()
}

// Reactivate clears the owner record's offboarded flag so the person may create keys again.
func (s *KeyService) Reactivate(ctx context.Context, email string) error {
	_, err := s.reactivate(ctx, email, false)
	return err
}

// ReactivateForNewUser is Reactivate for a new SCIM user with an offboarded address: it clears the offboarded flag and sets
// released, so the next sign-in binds a new person and adopts nothing of the former person (FX8c). It reports whether
// the address is released: false for a record bound after an earlier release, which changes nothing.
func (s *KeyService) ReactivateForNewUser(ctx context.Context, email string) (bool, error) {
	return s.reactivate(ctx, email, true)
}

func (s *KeyService) reactivate(ctx context.Context, email string, release bool) (bool, error) {
	// Fast path without the lock (the identity provider sends active=true for every user on every sync): no
	// owner record, or a readable one that is not offboarded, leaves nothing to undo. It writes nothing, so it
	// needs no term: right after a console restart the new pod waits about 15 s for the Lease.
	if c, ok := identity.CanonicalEmail(email); ok {
		if o, err := s.owner(ctx, c); apierrors.IsNotFound(err) || (err == nil && !o.Offboarded && !release) {
			return false, nil
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return false, err
	}
	defer cancel()
	if err := checkDecisionFence(ctx); err != nil {
		return false, err
	}
	email, ok := identity.CanonicalEmail(email)
	if !ok {
		return false, ErrBadInput
	}
	_, oerr := s.owner(ctx, email)
	bad := errors.Is(oerr, errBadOwner) // an unreadable record is replaced, or reactivation would fail forever
	releaseList := false
	owner, wrote, err := s.changeOwner(ctx, email, errBadOwner, func(o *Owner, exists bool) (bool, error) {
		if !exists {
			return false, nil
		}
		if release && o.Resolving != nil {
			return false, ErrResolving // a decision is running: the identity provider retries after it finishes
		}
		changed := false
		offboarded := o.Offboarded || bad
		if offboarded {
			o.Offboarded = false
			changed = true
		}
		if release && (offboarded || o.Released) {
			// A release applies to an offboarded record, or completes an earlier release whose held-list removal
			// failed. A record that is neither is a person bound after the release: leave it and any hold unchanged.
			releaseList = true
			if !o.Released {
				o.Released = true
				changed = true
			}
			if o.Held != nil || o.Resolving != nil {
				// A new SCIM user starts a new person: a hold or decision of the former person must not refuse its first sign-in.
				o.Held, o.Resolving = nil, nil
				changed = true
			}
		}
		return changed, nil
	})
	if wrote {
		detail := ""
		if owner.Person != "" {
			detail = "person=" + owner.Person
		}
		s.event(ctx, consoleActor, "reactivate", "", email, detail)
	}
	if err == nil && releaseList {
		// Only now clear the held-address entry: a failure before or here leaves the address listed (refused) and the
		// next retry takes this path again.
		if lerr := s.setHeldListed(ctx, email, false); lerr != nil {
			return false, fmt.Errorf("remove the address from the held list: %w", lerr)
		}
	}
	return releaseList, err
}

// Revoke deletes a key. Without admin, only the key's owner may; anyone else gets ErrNotFound.
func (s *KeyService) Revoke(ctx context.Context, by Session, id string, admin bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	if !keyIDPattern.MatchString(id) {
		return ErrNotFound
	}
	actor, ok := identity.CanonicalEmail(by.Email)
	if !ok {
		if !admin {
			return ErrNotFound
		}
		actor = by.Email
	}
	_, err = s.changeKey(ctx, id, func(k *Key) (keyOp, error) {
		if !admin && (k.Email != actor || (k.Person != "" && k.Person != by.Person)) { // a key of an earlier holder of the address is not theirs
			return keyKeep, ErrNotFound
		}
		return keyDelete, nil
	}, "revoke", actor)
	if apierrors.IsNotFound(err) {
		return ErrNotFound
	}
	return err
}

// RevokeSelf deletes the key whose plain text is bearer: the key revokes itself (D13). It needs no session and
// takes no key ID, so a key can delete only itself. An unknown key, or one the repair already deleted, is
// ErrNotFound. The History records the action revoke-self with the owner as actor.
func (s *KeyService) RevokeSelf(ctx context.Context, bearer string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	sum := sha256.Sum256([]byte(bearer))
	hash := []byte("sha256:" + hex.EncodeToString(sum[:]))
	same := func(k Key) bool { return subtle.ConstantTimeCompare([]byte(k.Hash), hash) == 1 }
	secs, err := s.keySecrets(ctx, client.MatchingLabels{keyLabel: "true"})
	if err != nil {
		return err
	}
	for _, k := range decodeKeys(secs, "") {
		if !same(k) {
			continue
		}
		_, err := s.changeKey(ctx, k.ID, func(cur *Key) (keyOp, error) {
			if !same(*cur) {
				return keyKeep, ErrNotFound
			}
			return keyDelete, nil
		}, "revoke-self", k.Email)
		if apierrors.IsNotFound(err) {
			return ErrNotFound
		}
		return err
	}
	return ErrNotFound
}

// ResetLimitsForTest forgets the hourly creation counts. Only the acceptance-test hook calls it.
func (s *KeyService) ResetLimitsForTest() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.created = nil
}

// ExpireForTest sets a key's until (raising its ceiling if needed). Only the acceptance-test hook calls it.
func (s *KeyService) ExpireForTest(ctx context.Context, id string, u time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	if !keyIDPattern.MatchString(id) {
		return ErrNotFound
	}
	u = u.UTC().Truncate(time.Second)
	_, err = s.changeKey(ctx, id, func(k *Key) (keyOp, error) {
		k.Until = u
		if u.After(k.Ceiling) {
			k.Ceiling = u
		}
		return keyUpdate, nil
	}, "", consoleActor)
	if apierrors.IsNotFound(err) {
		return ErrNotFound
	}
	return err
}

// Repair re-applies the current rules to every key (the hourly run), and then finishes the decisions on held addresses that did not
// finish (SetAfterRepair).
func (s *KeyService) Repair(ctx context.Context) (RepairReport, error) {
	rep, err := s.repairOnce(ctx)
	if f := s.afterRepair.Load(); f != nil && !errors.Is(err, ErrNotLeader) {
		err = errors.Join(err, (*f)(ctx)) // outside the lock: the decisions take it themselves
	}
	return rep, err
}

// SetAfterRepair sets the work that runs after every repair when this console holds the key Lease (the decisions "a new person" that did
// not finish: People.Resume).
func (s *KeyService) SetAfterRepair(fn func(context.Context) error) { s.afterRepair.Store(&fn) }

func (s *KeyService) repairOnce(ctx context.Context) (RepairReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return RepairReport{}, err
	}
	defer cancel()
	rep, objErrs, err := s.repairLocked(ctx)
	return rep, errors.Join(err, objErrs)
}

// repairLocked deletes unreadable keys, keys without an owner record, keys of offboarded people and keys past
// until; brings the rest in line with their owner records; and deletes events past retention. err reports a
// failed listing (nothing was checked); objErrs the objects that could not be repaired. Call it holding s.mu.
func (s *KeyService) repairLocked(ctx context.Context) (rep RepairReport, objErrs, err error) {
	mig, err := s.ensureMigration(ctx) // M1: created once at the first start as Lease holder
	if err != nil {
		return rep, nil, err
	}
	now := s.now()
	windowOpen := windowOpenAt(mig, now)
	retired := !mig.RetiredAt.IsZero()
	blocked, _, err := s.blockLists(ctx) // held addresses keep their keys: they are refused, not deleted, until an admin decides
	if err != nil {
		return rep, nil, err
	}
	if err := s.repairMigrationLocked(ctx, mig, now); err != nil { // M3 or M4; M4 runs before the key loop so its counts are its own
		objErrs = errors.Join(objErrs, err)
	}
	secs, err := s.keySecrets(ctx, client.MatchingLabels{keyLabel: "true"})
	if err != nil {
		return rep, nil, err
	}
	var errs []error
	if err := s.repairTestKeys(ctx, secs, &rep); err != nil {
		errs = append(errs, err)
	}
	byOwner := map[string][]Key{}
	for i := range secs {
		k, err := KeyFromSecret(&secs[i])
		if err == nil {
			byOwner[k.Email] = append(byOwner[k.Email], k)
			continue
		}
		if gone, err := s.deleteUnreadable(ctx, secs[i].Name); err != nil {
			errs = append(errs, err)
		} else if gone {
			rep.Deleted++
		}
	}
	emails := make([]string, 0, len(byOwner))
	for e := range byOwner {
		emails = append(emails, e)
	}
	slices.Sort(emails)
	for _, email := range emails {
		keys := byOwner[email]
		o, err := s.owner(ctx, email)
		if err != nil && !apierrors.IsNotFound(err) && !errors.Is(err, errBadOwner) {
			errs = append(errs, err)
			continue
		}
		// A service account's record must be of its kind and live; the block list never holds its domain (SCIM refuses it).
		live := err == nil && o.service() == identity.IsService(email) && !o.Offboarded && !o.Deleted && (o.service() || !blocked[email])
		if live {
			keys, d := s.repairPersons(ctx, o, keys, windowOpen, retired, &errs)
			rep.Deleted += d
			u, d, err := s.applyOwner(ctx, o, keys, false)
			rep.Updated += u
			rep.Deleted += d
			if err != nil {
				errs = append(errs, err)
			}
			continue
		}
		for _, k := range keys { // no readable owner record, offboarded, a deleted service account, another kind: fail closed
			_, err := s.changeKey(ctx, k.ID, func(*Key) (keyOp, error) { return keyDelete, nil }, "repair-delete", consoleActor)
			if err == nil {
				rep.Deleted++
			} else if !apierrors.IsNotFound(err) {
				errs = append(errs, err)
			}
		}
	}
	if err := s.repairHeld(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := s.repairAgentRecords(ctx); err != nil { // before the keys: a finished delete removes its keys too
		errs = append(errs, err)
	}
	if err := s.repairAgentPersonsLocked(ctx); err != nil { // owners' person changed: stop or orphan an agent of an earlier person
		errs = append(errs, err)
	}
	if err := s.repairGrantsLocked(ctx, windowOpen, retired); err != nil { // app connections of another person: revoke and delete
		errs = append(errs, err)
	}
	if err := s.repairAgentKeys(ctx, secs, &rep); err != nil {
		errs = append(errs, err)
	}
	if err := s.cleanupEvents(ctx); err != nil {
		errs = append(errs, err)
	}
	return rep, errors.Join(errs...), nil
}

// repairPersons deletes the keys of an owner record whose person is not the record's current person (the address went to a new
// person, or an interrupted decision left them), and stamps the keys that have none when the record is bound (it finishes an
// interrupted stamp). The keys of a record that is not bound stay as they are. It returns the keys that are left and how many it
// deleted. Call it holding s.mu.
func (s *KeyService) repairPersons(ctx context.Context, o Owner, keys []Key, windowOpen, retired bool, errs *[]error) (left []Key, deleted int) {
	if o.service() || o.Kind != "" || o.Person == "" {
		return keys, 0
	}
	adopt := o.AdoptPerson == o.Person && !o.Released && !o.Offboarded
	for _, k := range keys {
		switch {
		case k.Person != "" && k.Person != o.Person:
			_, err := s.changeKey(ctx, k.ID, func(cur *Key) (keyOp, error) {
				if cur.Person == "" || cur.Person == o.Person {
					return keyKeep, nil
				}
				return keyDelete, nil
			}, "repair-delete-person", consoleActor)
			if err == nil {
				deleted++
			} else if !apierrors.IsNotFound(err) {
				*errs = append(*errs, err)
				left = append(left, k)
			}
		case k.Person == "" && windowOpen && adopt:
			if _, err := s.changeKey(ctx, k.ID, func(cur *Key) (keyOp, error) {
				if cur.Person != "" {
					return keyKeep, nil
				}
				cur.Person = o.Person
				return keyUpdate, nil
			}, "", consoleActor); err != nil && !apierrors.IsNotFound(err) {
				*errs = append(*errs, err)
			}
			k.Person = o.Person
			left = append(left, k)
		case k.Person == "":
			if !windowOpen && !retired {
				left = append(left, k) // M4 owns the legacy key of this address until retirement finishes
				continue
			}
			// A legacy key never goes to a replacement person; after retirement it fails closed too.
			_, err := s.changeKey(ctx, k.ID, func(cur *Key) (keyOp, error) {
				if cur.Person != "" {
					return keyKeep, nil
				}
				return keyDelete, nil
			}, "legacy-retire", consoleActor)
			if err == nil {
				deleted++
			} else if !apierrors.IsNotFound(err) {
				*errs = append(*errs, err)
				left = append(left, k)
			}
		default:
			left = append(left, k)
		}
	}
	return left, deleted
}

// deleteUnreadable deletes a key-labelled Secret that still cannot be decoded after a re-read.
func (s *KeyService) deleteUnreadable(ctx context.Context, name string) (bool, error) {
	gone := false
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var cur corev1.Secret
		if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: name}, &cur); err != nil {
			return client.IgnoreNotFound(err)
		}
		if _, err := KeyFromSecret(&cur); err == nil || cur.Labels[keyLabel] != "true" {
			return nil // repaired or relabelled meanwhile
		}
		uid, rv := cur.UID, cur.ResourceVersion
		if err := s.Client.Delete(ctx, &cur, client.Preconditions{UID: &uid, ResourceVersion: &rv}); err != nil {
			return err
		}
		gone = true
		return nil
	})
	if gone {
		s.event(ctx, consoleActor, "repair-delete", strings.TrimPrefix(name, "ambit-key-"), "", "unreadable")
	}
	return gone, err
}

// blockedEmails reads the addresses that may make no key or agent: the offboarding records (key emails) and the held addresses
// (key held). A missing ConfigMap blocks nobody.
func (s *KeyService) blockedEmails(ctx context.Context) (map[string]bool, error) {
	off, held, err := s.blockLists(ctx)
	if err != nil {
		return nil, err
	}
	for e := range held {
		if off == nil {
			off = map[string]bool{}
		}
		off[e] = true
	}
	return off, nil
}

// blockLists reads the two lists of ambit-offboarded separately: the offboarded addresses (their keys are deleted) and the held
// ones (their keys stay, refused, until an admin decides).
func (s *KeyService) blockLists(ctx context.Context) (off, held map[string]bool, err error) {
	var cm corev1.ConfigMap
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: OffboardedConfigMap}, &cm); apierrors.IsNotFound(err) {
		return nil, nil, nil
	} else if err != nil {
		return nil, nil, err
	}
	var emails []string
	if raw := cm.Data["emails"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &emails); err != nil {
			return nil, nil, err // fail closed: an unreadable block list must not let blocked people create keys
		}
	}
	off, held = map[string]bool{}, map[string]bool{}
	for _, e := range emails {
		if c, ok := identity.CanonicalEmail(e); ok {
			off[c] = true
		}
	}
	list, err := readHeldList(&cm)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range list {
		held[e] = true
	}
	return off, held, nil
}

// repairAgentKeys deletes agent keys whose agent has no readable record or is not active, and copies the record's
// scope, platform and revision to keys that differ (an interrupted scope change). A failed listing of the records
// changes nothing. Call it holding s.mu.
func (s *KeyService) repairAgentKeys(ctx context.Context, secs []corev1.Secret, rep *RepairReport) error {
	agents, err := s.agentRecords(ctx, client.MatchingLabels{agentLabel: "true"})
	if err != nil {
		return err
	}
	byName := make(map[string]Agent, len(agents))
	for _, a := range agents {
		byName[a.Name] = a
	}
	var errs []error
	for _, k := range decodeKeys(secs, "") {
		if k.Agent == nil {
			continue
		}
		a, ok := byName[k.Agent.Name]
		op, err := s.changeKey(ctx, k.ID, func(cur *Key) (keyOp, error) {
			switch {
			case cur.Agent == nil:
				return keyKeep, nil
			case !ok || a.State != StateActive || cur.Agent.Mode != a.Mode:
				return keyDelete, nil // fail closed: no record, a stopped agent, or a record of another kind
			case keyBehind(*cur, a):
				cur.Agent.Scope, cur.Agent.Platform, cur.Agent.Rev = a.Scope, a.Platform, a.Rev
				return keyUpdate, nil
			}
			return keyKeep, nil
		}, "agent-repair-delete", consoleActor)
		switch {
		case apierrors.IsNotFound(err):
		case err != nil:
			errs = append(errs, err)
		case op == keyDelete:
			rep.Deleted++
		case op == keyUpdate:
			rep.Updated++
			s.keyEvent(ctx, consoleActor, "repair", k, k.Email, "agent="+k.Agent.Name)
		}
	}
	return errors.Join(errs...)
}
