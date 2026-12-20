package console

import (
	"testing"
	"time"
)

// bindTestPerson binds email to a test identity provider account if it is not bound yet and returns the person ID.
func bindTestPerson(t *testing.T, s *KeyService, email string) string {
	t.Helper()
	if p, _, err := s.CurrentPerson(t.Context(), email); err == nil && p != "" {
		return p
	}
	p, err := s.BindPerson(t.Context(), email, signIn1(srcAcme, "test-"+email), ViaConsole)
	if err != nil {
		t.Fatalf("bind %s: %v", email, err)
	}
	return p
}

// boundSession is a session of email carrying its current person ID (as a 0.9.0 sign-in does).
func boundSession(t *testing.T, s *KeyService, email, role string) Session {
	t.Helper()
	return Session{Email: email, Role: role, SignedIn: t0.Unix(), Person: bindTestPerson(t, s, email)}
}

func boundAdmin(t *testing.T, s *KeyService) Session {
	t.Helper()
	return boundSession(t, s, "admin@example.com", RoleAdmin)
}

// mustPersonRecord writes the bound owner record of email directly (for fixtures whose KeyService has no Lease term).
func mustPersonRecord(t *testing.T, s *KeyService, email string) string {
	t.Helper()
	p := gPersonA
	if _, _, err := s.changeOwner(t.Context(), email, nil, func(o *Owner, _ bool) (bool, error) {
		o.Person, o.AdoptPerson, o.BoundAt = p, p, time.Now()
		return true, nil
	}); err != nil {
		t.Fatalf("owner record %s: %v", email, err)
	}
	return p
}
