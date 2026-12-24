package console

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/craftsman-apps/ambit/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The 30-day migration (docs/upgrading.md, "0.9.0"): objects that 0.8.2 made belong to the address, not to a person. ConfigMap
// ambit-person-migration records when the first 0.9.0 console took the key Lease (start) and the end of the adoption window
// (windowEnd = start + 30 days, fixed). It holds no personal data. A later start never changes it; a fresh install creates it too.
const (
	MigrationConfigMap  = "ambit-person-migration"
	migrationStartKey   = "start"
	migrationWindowKey  = "windowEnd"
	migrationRetiredKey = "retiredAt"
	migrationWindow     = 30 * 24 * time.Hour
)

// PersonMigration is the state of ConfigMap ambit-person-migration.
type PersonMigration struct {
	Start     time.Time
	WindowEnd time.Time
	RetiredAt time.Time // zero until the retirement (M4) finished
}

func parseMigration(cm *corev1.ConfigMap) (PersonMigration, error) {
	var m PersonMigration
	parse := func(key string, required bool) (time.Time, error) {
		raw := cm.Data[key]
		if raw == "" {
			if required {
				return time.Time{}, fmt.Errorf("%s: data.%s is missing", MigrationConfigMap, key)
			}
			return time.Time{}, nil
		}
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return time.Time{}, fmt.Errorf("%s: data.%s is not an RFC 3339 time: %w", MigrationConfigMap, key, err)
		}
		return t, nil
	}
	var err error
	if m.Start, err = parse(migrationStartKey, true); err != nil {
		return m, err
	}
	if m.WindowEnd, err = parse(migrationWindowKey, true); err != nil {
		return m, err
	}
	if m.RetiredAt, err = parse(migrationRetiredKey, false); err != nil {
		return m, err
	}
	return m, nil
}

// ensureMigration creates ConfigMap ambit-person-migration once (M1) and returns it. An existing one is read and never changed,
// even when it has another window (an edited or older one). An unreadable one is an error (fail closed). Call it holding s.mu,
// as the key writer.
func (s *KeyService) ensureMigration(ctx context.Context) (PersonMigration, error) {
	for i := 0; i < 5; i++ {
		var cm corev1.ConfigMap
		err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: MigrationConfigMap}, &cm)
		if err == nil {
			return parseMigration(&cm)
		}
		if !apierrors.IsNotFound(err) {
			return PersonMigration{}, err
		}
		now := s.now()
		cm = corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: MigrationConfigMap, Namespace: s.Namespace,
			Labels: map[string]string{"app.kubernetes.io/managed-by": "ambit-console"}},
			Data: map[string]string{migrationStartKey: now.Format(time.RFC3339), migrationWindowKey: now.Add(migrationWindow).Format(time.RFC3339),
				migrationRetiredKey: ""}}
		err = s.Client.Create(ctx, &cm)
		if apierrors.IsAlreadyExists(err) {
			continue
		}
		if err != nil {
			return PersonMigration{}, err
		}
		return parseMigration(&cm)
	}
	return PersonMigration{}, fmt.Errorf("%s: could not create or read the migration record", MigrationConfigMap)
}

// migrationState reads ConfigMap ambit-person-migration without writing. Missing is exists=false (nothing is in a window yet,
// so nothing legacy matches, fails closed).
func (s *KeyService) migrationState(ctx context.Context) (PersonMigration, bool, error) {
	var cm corev1.ConfigMap
	err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: MigrationConfigMap}, &cm)
	if apierrors.IsNotFound(err) {
		return PersonMigration{}, false, nil
	}
	if err != nil {
		return PersonMigration{}, false, err
	}
	m, err := parseMigration(&cm)
	return m, err == nil, err
}

// migrationWindowOpen reports whether legacy objects may still count for a bound person: the window has not ended and the
// retirement has not run. A missing ConfigMap is closed; an unreadable one is an error (callers fail closed).
func (s *KeyService) migrationWindowOpen(ctx context.Context) (bool, error) {
	m, exists, err := s.migrationState(ctx)
	if err != nil || !exists {
		return false, err
	}
	return m.RetiredAt.IsZero() && s.now().Before(m.WindowEnd), nil
}

// windowOpenAt is migrationWindowOpen for a caller that already has a time (the repair evaluates the window once).
func windowOpenAt(m PersonMigration, now time.Time) bool {
	return m.RetiredAt.IsZero() && now.Before(m.WindowEnd)
}

// legacyAllowed reports whether a legacy object (no person ID) of email counts for person: the migration window is open,
// the address is bound to person, and that binding was eligible to adopt legacy objects at its first bind (M2). A legacy
// object never matches a replacement person or a sign-in after the window. An unreadable record fails closed with an error.
func (s *KeyService) legacyAllowed(ctx context.Context, email, person string) (bool, error) {
	if person == "" {
		return false, nil
	}
	open, err := s.migrationWindowOpen(ctx)
	if err != nil || !open {
		return false, err
	}
	o, err := s.owner(ctx, email)
	switch {
	case apierrors.IsNotFound(err):
		return false, nil
	case errors.Is(err, errBadOwner), errors.Is(err, errOwnerUnlabelled):
		return false, nil
	case err != nil:
		return false, err
	}
	return adoptsLegacy(o, person), nil
}

// adoptsLegacy is legacyAllowed for a record that is already read, while the migration window is open.
func adoptsLegacy(o Owner, person string) bool {
	return person != "" && o.Kind == "" && o.Person == person && o.AdoptPerson == person && !o.Released && !o.Offboarded && o.Held == nil
}

// eventExists reports whether a History event with this action, email and detail prefix is already recorded.
func (s *KeyService) eventExists(ctx context.Context, action, email, detailPrefix string) (bool, error) {
	var l corev1.ConfigMapList
	if err := s.Client.List(ctx, &l, client.InNamespace(s.Namespace), client.MatchingLabels{keyEventLabel: "true"}); err != nil {
		return false, err
	}
	for i := range l.Items {
		d := l.Items[i].Data
		if d["action"] == action && d["email"] == email && strings.HasPrefix(d["detail"], detailPrefix) {
			return true, nil
		}
	}
	return false, nil
}

// emitPersonBound writes the person-bound event for person once (a crash between the event and its recorded flag is safe).
func (s *KeyService) emitPersonBound(ctx context.Context, email, person string, keys, agents, grants int) error {
	prefix := "person=" + person + " "
	if ok, err := s.eventExists(ctx, "person-bound", email, prefix); err != nil {
		return err
	} else if ok {
		return nil
	}
	return s.event(ctx, consoleActor, "person-bound", "", email, fmt.Sprintf("person=%s keys=%d agents=%d grants=%d", person, keys, agents, grants))
}

// recordStamp persists M2/M3 counts on the owner record and writes the one person-bound event when the stamping is complete
// (allOK: no failed stamp this time). A later M3 run finishes an interrupted stamp and uses the persisted totals.
func (s *KeyService) recordStamp(ctx context.Context, email, person string, dk, da, dg int, allOK bool) error {
	var totals LegacyStampState
	completed := false
	_, _, err := s.changeOwner(ctx, email, nil, func(o *Owner, exists bool) (bool, error) {
		if !exists || o.Kind != "" || o.Person != person || o.AdoptPerson != person || o.Released || o.Offboarded {
			return false, nil
		}
		if o.LegacyStamp == nil || o.LegacyStamp.Person != person {
			o.LegacyStamp = &LegacyStampState{Person: person}
		}
		if dk != 0 || da != 0 || dg != 0 {
			o.LegacyStamp.Keys += dk
			o.LegacyStamp.Agents += da
			o.LegacyStamp.Grants += dg
		}
		totals = *o.LegacyStamp
		completed = allOK && !totals.Event
		if dk == 0 && da == 0 && dg == 0 && !completed {
			return false, nil
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	if !completed {
		return nil
	}
	if err := s.emitPersonBound(ctx, email, person, totals.Keys, totals.Agents, totals.Grants); err != nil {
		return err // the event is not stored: the next repair retries it and writes it once
	}
	_, _, err = s.changeOwner(ctx, email, nil, func(o *Owner, exists bool) (bool, error) {
		if !exists || o.Kind != "" || o.Person != person || o.AdoptPerson != person || o.Released || o.Offboarded || o.LegacyStamp == nil || o.LegacyStamp.Person != person || o.LegacyStamp.Event {
			return false, nil
		}
		o.LegacyStamp.Event = true
		return true, nil
	})
	return err
}

// EndPersonMigration moves windowEnd to now (the test hook POST /api/test/people/window-end; only with console.testHooks).
func (s *KeyService) EndPersonMigration(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	now := s.now()
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var cm corev1.ConfigMap
		if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: MigrationConfigMap}, &cm); err != nil {
			return err
		}
		m, err := parseMigration(&cm)
		if err != nil {
			return err
		}
		if !now.Before(m.WindowEnd) {
			return nil
		}
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		cm.Data[migrationWindowKey] = now.Format(time.RFC3339)
		return s.Client.Update(ctx, &cm)
	})
}

func (s *KeyService) markMigrationRetired(ctx context.Context, now time.Time) error {
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var cm corev1.ConfigMap
		if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: MigrationConfigMap}, &cm); err != nil {
			return err
		}
		m, err := parseMigration(&cm)
		if err != nil {
			return err
		}
		if !m.RetiredAt.IsZero() {
			return nil
		}
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		cm.Data[migrationRetiredKey] = now.Format(time.RFC3339)
		return s.Client.Update(ctx, &cm)
	})
}

func (s *KeyService) grantStore() *GrantStore {
	if s.Grants != nil {
		return s.Grants
	}
	if s.Conns != nil {
		return s.Conns.Store
	}
	return nil
}

// stampAgents writes person into the ownerPerson of every legacy agent owned by email (both modes; a group owner has no
// person). Call it holding s.mu.
func (s *KeyService) stampAgents(ctx context.Context, email, person string, stamped func() error) (int, error) {
	agents, err := s.AllAgents(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, a := range agents {
		if a.Owner != email || a.OwnerPerson != "" {
			continue
		}
		wrote := false
		_, err := s.changeAgent(ctx, a.Name, func(cur *Agent) (bool, error) {
			wrote = false
			if cur.Owner != email || cur.OwnerPerson != "" {
				return false, nil
			}
			cur.OwnerPerson = person
			wrote = true
			return true, nil
		})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !wrote {
			continue
		}
		n++
		if stamped != nil {
			if err := stamped(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return n, errors.Join(errs...)
}

// stampGrants writes person into the person of every legacy app connection of email. Call it holding s.mu.
func (s *KeyService) stampGrants(ctx context.Context, email, person string, stamped func() error) (int, error) {
	st := s.grantStore()
	if st == nil {
		return 0, nil
	}
	grants, err := st.ListAny(ctx, email)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, g := range grants {
		if g.Person != "" {
			continue
		}
		if s.Conns != nil {
			unlock := s.Conns.lockGrant(g.Email, g.Connection)
			cur, err := st.GetAny(ctx, g.Email, g.Connection)
			if err != nil {
				unlock()
				errs = append(errs, err)
				continue
			}
			if cur == nil || cur.Person != "" {
				unlock()
				continue
			}
			cur.Person = person
			err = st.Put(ctx, cur)
			unlock()
			if err != nil {
				errs = append(errs, err)
				continue
			}
		} else {
			g.Person = person
			if err := st.Put(ctx, g); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		n++
		if stamped != nil {
			if err := stamped(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return n, errors.Join(errs...)
}

// stampAll stamps the legacy keys, agents and app connections of an adopted binding and persists the progress after each
// stamped object, so an interrupted M2/M3 does not lose or double a count. When every pass succeeded, one person-bound event
// with the completed totals is written (recordStamp). Call it holding s.mu.
func (s *KeyService) stampAll(ctx context.Context, email, person string) error {
	record := func(dk, da, dg int) func() error {
		return func() error { return s.recordStamp(ctx, email, person, dk, da, dg, false) }
	}
	var errs []error
	if _, err := s.stampKeys(ctx, email, person, record(1, 0, 0)); err != nil {
		errs = append(errs, err)
	}
	if _, err := s.stampAgents(ctx, email, person, record(0, 1, 0)); err != nil {
		errs = append(errs, err)
	}
	// With app connections off (the chart default) there is no grant store: a missing store means zero grants, not a
	// failure, so the person-bound event is still written with grants=0. Real key and agent errors stay fatal.
	if s.grantStore() != nil {
		if _, err := s.stampGrants(ctx, email, person, record(0, 0, 1)); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		if err := s.recordStamp(ctx, email, person, 0, 0, 0, true); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// repairMigrationLocked finishes the hourly work of the window (M3 while it is open, M4 once after it ends). Call it holding
// s.mu, as the key writer. It returns the retirement errors (M4 did not finish and retiredAt is not written).
func (s *KeyService) repairMigrationLocked(ctx context.Context, m PersonMigration, now time.Time) error {
	if now.Before(m.WindowEnd) {
		if !m.RetiredAt.IsZero() {
			return nil
		}
		owners, err := s.ownerRecords(ctx)
		if err != nil {
			return err
		}
		var errs []error
		for _, o := range owners {
			if o.Kind != "" || o.Person == "" || o.AdoptPerson != o.Person || o.Released || o.Offboarded {
				continue // only an eligible first bind inside the window (this person) may adopt legacy objects
			}
			if err := s.stampAll(ctx, o.Email, o.Person); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
	if !m.RetiredAt.IsZero() {
		return nil // M4 already finished
	}
	return s.retireLegacyLocked(ctx, now)
}

// retireLegacyLocked is M4: finish M3 stamping for adopted persons, retire the legacy objects of addresses whose binding is
// not eligible (unbound, late, or a replacement person), one History event legacy-retired per address with the completed
// counts, then write retiredAt. Service accounts, their keys and group agents are not touched; owner records keep their
// offboarded flag (only migration progress fields are written). Idempotent: progress is persisted per object, an object that
// is gone is not retired again, and a second run changes nothing. Call it holding s.mu.
func (s *KeyService) retireLegacyLocked(ctx context.Context, now time.Time) error {
	secs, err := s.keySecrets(ctx, client.MatchingLabels{keyLabel: "true"})
	if err != nil {
		return err
	}
	keysByEmail := map[string][]Key{}
	candidates := map[string]bool{}
	for i := range secs {
		k, err := KeyFromSecret(&secs[i])
		if err != nil {
			continue // the normal repair deletes unreadable keys
		}
		keysByEmail[k.Email] = append(keysByEmail[k.Email], k)
		if k.Person == "" && !identity.IsService(k.Email) {
			candidates[k.Email] = true
		}
	}
	agents, err := s.AllAgents(ctx)
	if err != nil {
		return err
	}
	for _, a := range agents {
		if a.OwnerPerson == "" && a.Owner != "" && !strings.HasPrefix(a.Owner, "group:") && !identity.IsService(a.Owner) {
			candidates[a.Owner] = true
		}
	}
	st := s.grantStore() // nil: no grant store is configured (the chart default), so there are no grants to retire
	var pendingGrants bool
	var grantErr error
	var allGrants []*Grant
	if st != nil {
		if allGrants, grantErr = st.ListAny(ctx, ""); grantErr != nil {
			// A failed listing is pending grant work: still retire keys and agents; M4 keeps retiredAt unwritten and retries.
			pendingGrants = true
			allGrants = nil
		} else {
			for _, g := range allGrants {
				if g.Person == "" && !identity.IsService(g.Email) {
					candidates[g.Email] = true
				}
			}
		}
	}
	// An address whose last legacy object was retired before a crash, but whose event was not written, has persisted progress
	// on its owner record: it is a candidate still so the event is written with the completed totals.
	owners, err := s.ownerRecords(ctx)
	if err != nil {
		return err
	}
	for _, o := range owners {
		if o.LegacyRetire != nil && !o.LegacyRetire.Event && o.LegacyRetire.Keys+o.LegacyRetire.Agents+o.LegacyRetire.Grants > 0 && !identity.IsService(o.Email) {
			candidates[o.Email] = true
		}
	}
	emails := make([]string, 0, len(candidates))
	for e := range candidates {
		emails = append(emails, e)
	}
	sort.Strings(emails)
	var errs []error
	for _, email := range emails {
		o, oerr := s.owner(ctx, email)
		exists := true
		switch {
		case apierrors.IsNotFound(oerr), errors.Is(oerr, errBadOwner), errors.Is(oerr, errOwnerUnlabelled):
			// No usable record: the address is not bound; retire its legacy objects (fail closed).
			o, exists = Owner{}, false
		case oerr != nil:
			errs = append(errs, oerr)
			continue
		}
		if exists && o.service() {
			continue // service accounts are never touched
		}
		if exists && o.Kind == "" && o.Person != "" && o.AdoptPerson == o.Person && !o.Released && !o.Offboarded {
			// An eligible adopted first bind inside the window: finish the interrupted M3 stamping; its objects are not retired.
			if err := s.stampAll(ctx, email, o.Person); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		var progress LegacyRetireState
		if exists && o.LegacyRetire != nil {
			progress = *o.LegacyRetire
		}
		addProgress := func(dk, da, dg int) error {
			if !exists {
				return nil
			}
			_, _, err := s.changeOwner(ctx, email, nil, func(cur *Owner, ok bool) (bool, error) {
				if !ok || cur.service() {
					return false, nil
				}
				if cur.LegacyRetire == nil {
					cur.LegacyRetire = &LegacyRetireState{}
				}
				cur.LegacyRetire.Keys += dk
				cur.LegacyRetire.Agents += da
				cur.LegacyRetire.Grants += dg
				return true, nil
			})
			return err
		}
		var emailErrs []error
		for _, k := range keysByEmail[email] {
			if k.Person != "" {
				continue
			}
			_, err := s.changeKey(ctx, k.ID, func(cur *Key) (keyOp, error) {
				if cur.Person != "" {
					return keyKeep, nil
				}
				return keyDelete, nil
			}, "legacy-retire", consoleActor)
			switch {
			case err == nil:
				progress.Keys++
				if err := addProgress(1, 0, 0); err != nil {
					emailErrs = append(emailErrs, err)
				}
			case apierrors.IsNotFound(err):
			default:
				emailErrs = append(emailErrs, err)
			}
		}
		for _, a := range agents {
			if a.Owner != email || a.OwnerPerson != "" {
				continue
			}
			switch a.Mode {
			case ModePerson:
				if a.State != StateActive { // an agent already stopping was requested and counted by an earlier M4 run
					continue
				}
				if _, err := s.stopLocked(ctx, consoleActor, a); err != nil {
					emailErrs = append(emailErrs, err)
					continue
				}
				progress.Agents++
				if err := addProgress(0, 1, 0); err != nil {
					emailErrs = append(emailErrs, err)
				}
			case ModeItself:
				if a.OrphanedAt != nil || a.State == StateDeleting || a.State == StateStopped {
					continue
				}
				_, err := s.changeAgent(ctx, a.Name, func(cur *Agent) (bool, error) {
					if cur.OwnerPerson != "" || cur.OrphanedAt != nil || cur.State == StateDeleting || cur.State == StateStopped {
						return false, nil
					}
					t := now
					cur.OrphanedAt = &t
					return true, nil
				})
				if err != nil {
					emailErrs = append(emailErrs, err)
					continue
				}
				progress.Agents++
				if err := addProgress(0, 1, 0); err != nil {
					emailErrs = append(emailErrs, err)
				}
			}
		}
		for _, g := range allGrants {
			if g.Email != email || g.Person != "" {
				continue
			}
			if s.Conns != nil {
				_, deleted, err := s.Conns.revokeMatching(ctx, g, func(curG *Grant) bool {
					return curG.Email == email && curG.Person == ""
				})
				if err != nil {
					emailErrs = append(emailErrs, err)
					continue
				}
				if !deleted {
					continue // changed or gone meanwhile: the next run sees what is left
				}
			} else if st != nil {
				if err := st.Delete(ctx, g.Email, g.Connection); err != nil {
					emailErrs = append(emailErrs, err)
					continue
				}
			} else {
				continue
			}
			progress.Grants++
			if err := addProgress(0, 0, 1); err != nil {
				emailErrs = append(emailErrs, err)
			}
		}
		if len(emailErrs) > 0 {
			errs = append(errs, errors.Join(emailErrs...))
			continue
		}
		if !pendingGrants && progress.Keys+progress.Agents+progress.Grants > 0 && !progress.Event {
			ok, err := s.eventExists(ctx, "legacy-retired", email, "")
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if !ok {
				detail := fmt.Sprintf("keys=%d agents=%d grants=%d", progress.Keys, progress.Agents, progress.Grants)
				if exists && o.Person != "" {
					detail += " person=" + o.Person
				}
				if err := s.event(ctx, consoleActor, "legacy-retired", "", email, detail); err != nil {
					errs = append(errs, err)
					continue // no retiredAt without the event: the next repair retries with the persisted counts
				}
			}
			if exists {
				_, _, err := s.changeOwner(ctx, email, nil, func(cur *Owner, ok bool) (bool, error) {
					if !ok || cur.service() || cur.LegacyRetire == nil || cur.LegacyRetire.Event {
						return false, nil
					}
					cur.LegacyRetire.Event = true
					return true, nil
				})
				if err != nil {
					errs = append(errs, err)
				}
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if pendingGrants {
		return grantErr // keys/agents were retired; the grant listing is retried on the next repair
	}
	if err := s.markMigrationRetired(ctx, now); err != nil {
		return err
	}
	slog.Info("person migration: legacy objects retired", "at", now)
	return nil
}
