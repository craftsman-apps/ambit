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
func (s *KeyService) stampAgents(ctx context.Context, email, person string) (int, error) {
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
		_, err := s.changeAgent(ctx, a.Name, func(cur *Agent) (bool, error) {
			if cur.Owner != email || cur.OwnerPerson != "" {
				return false, nil
			}
			cur.OwnerPerson = person
			return true, nil
		})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// stampGrants writes person into the person of every legacy app connection of email. Call it holding s.mu.
func (s *KeyService) stampGrants(ctx context.Context, email, person string) (int, error) {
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
	}
	return n, errors.Join(errs...)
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
			if o.Person == "" {
				continue
			}
			if _, err := s.stampAgents(ctx, o.Email, o.Person); err != nil {
				errs = append(errs, err)
			}
			if _, err := s.stampGrants(ctx, o.Email, o.Person); err != nil {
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

// retireLegacyLocked is M4: retire the legacy objects of addresses that are not bound, one History event legacy-retired per
// address with the counts, then write retiredAt. Service accounts, their keys, group agents and owner records are not touched.
// Idempotent: an object that is gone is not retired again, and a second run changes nothing. Call it holding s.mu.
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
	st := s.grantStore()
	var allGrants []*Grant
	if st != nil {
		if allGrants, err = st.ListAny(ctx, ""); err != nil {
			return err
		}
		for _, g := range allGrants {
			if g.Person == "" && !identity.IsService(g.Email) {
				candidates[g.Email] = true
			}
		}
	}
	emails := make([]string, 0, len(candidates))
	for e := range candidates {
		emails = append(emails, e)
	}
	sort.Strings(emails)
	var errs []error
	for _, email := range emails {
		o, err := s.owner(ctx, email)
		switch {
		case apierrors.IsNotFound(err), errors.Is(err, errBadOwner), errors.Is(err, errOwnerUnlabelled):
			// No usable record: the address is not bound; retry nothing and retire its legacy objects (fail closed).
			o = Owner{}
		case err != nil:
			errs = append(errs, err)
			continue
		}
		if o.service() || o.Person != "" {
			continue // service accounts and bound addresses are not touched
		}
		var emailErrs []error
		nk, na, ng := 0, 0, 0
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
				nk++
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
				if a.State != StateActive && a.State != StateStopping {
					continue
				}
				if _, err := s.stopLocked(ctx, consoleActor, a); err != nil {
					emailErrs = append(emailErrs, err)
					continue
				}
				na++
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
				na++
			}
		}
		for _, g := range allGrants {
			if g.Email != email || g.Person != "" {
				continue
			}
			if s.Conns != nil {
				if _, err := s.Conns.Revoke(ctx, g); err != nil {
					emailErrs = append(emailErrs, err)
					continue
				}
			} else if st != nil {
				if err := st.Delete(ctx, g.Email, g.Connection); err != nil {
					emailErrs = append(emailErrs, err)
					continue
				}
			} else {
				continue
			}
			ng++
		}
		if len(emailErrs) > 0 {
			errs = append(errs, errors.Join(emailErrs...))
		}
		if nk+na+ng > 0 {
			s.event(ctx, consoleActor, "legacy-retired", "", email, fmt.Sprintf("keys=%d agents=%d grants=%d", nk, na, ng))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if err := s.markMigrationRetired(ctx, now); err != nil {
		return err
	}
	slog.Info("person migration: legacy objects retired", "at", now)
	return nil
}
