package console

import (
	"strings"
	"sync"
	"time"
)

// SessionStore holds the sessions the console has issued. A cookie is valid only while its
// session ID is here, so sign-out and offboarding end a session even if the cookie was copied.
// ponytail: in memory, one console replica; a restart signs everyone out. Move to a shared
// store (PostgreSQL arrives in step 4) before running more than one replica.
type SessionStore struct {
	mu   sync.Mutex
	byID map[string]storedSession
}

type storedSession struct {
	email     string
	exp       int64
	bootstrap bool
	// signedIn is the unix second the session was issued at (the cookie's signedIn); it is compared with the
	// offboarding void mark, including for sessions of people who are idle.
	signedIn int64
	// fresh is the unix time of the last sign-in that the console accepts as fresh (a sign-in, or a step-up, with the identity
	// provider; capture_stepup.go). pwAt is the time of the last password step of the bootstrap admin. grant is the end of the 15-minute
	// content grant. All three live here, not in the cookie: a sign-out, a revocation or a restart ends them, and a copy of the cookie
	// cannot carry them. 0 means never.
	fresh, pwAt, grant int64
}

func NewSessionStore() *SessionStore { return &SessionStore{byID: map[string]storedSession{}} }

func (s *SessionStore) Add(id, email string, exp int64) {
	s.add(id, storedSession{email: email, exp: exp})
}

// AddSession stores a session with its sign-in time and bootstrap flag, for the offboarding check of idle sessions.
func (s *SessionStore) AddSession(sess Session) {
	s.add(sess.ID, storedSession{email: sess.Email, exp: sess.Exp, signedIn: sess.SignedIn, bootstrap: sess.Bootstrap})
}

func (s *SessionStore) add(id string, v storedSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	for k, old := range s.byID { // drop expired entries so the map cannot grow without bound
		if old.exp < now {
			delete(s.byID, k)
		}
	}
	s.byID[id] = v
}

// SessionProof is what a session has proved: see storedSession.
type SessionProof struct{ Fresh, Password, Grant time.Time }

// Proof returns the proofs of a live session; ok is false for a session that is not here or has expired.
func (s *SessionStore) Proof(id string) (p SessionProof, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.byID[id]
	if !ok || v.exp < time.Now().Unix() {
		return SessionProof{}, false
	}
	at := func(u int64) time.Time {
		if u == 0 {
			return time.Time{}
		}
		return time.Unix(u, 0)
	}
	return SessionProof{Fresh: at(v.fresh), Password: at(v.pwAt), Grant: at(v.grant)}, true
}

// update changes one live session under the lock; it reports false when the session is gone.
func (s *SessionStore) update(id string, f func(*storedSession)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.byID[id]
	if !ok || v.exp < time.Now().Unix() {
		return false
	}
	f(&v)
	s.byID[id] = v
	return true
}

// SetFresh records a fresh sign-in at t (never moves the time back).
func (s *SessionStore) SetFresh(id string, t time.Time) bool {
	return s.update(id, func(v *storedSession) { v.fresh = max(v.fresh, t.Unix()) })
}

// SetPassword records the bootstrap admin's password step at t.
func (s *SessionStore) SetPassword(id string, t time.Time) bool {
	return s.update(id, func(v *storedSession) { v.pwAt = max(v.pwAt, t.Unix()) })
}

// SetGrant records the end of the content grant of the session.
func (s *SessionStore) SetGrant(id string, until time.Time) bool {
	return s.update(id, func(v *storedSession) { v.grant = until.Unix() })
}

func (s *SessionStore) Valid(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.byID[id]
	return ok && v.exp >= time.Now().Unix()
}

func (s *SessionStore) Remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byID, id)
}

// EndWhere removes every stored session whose person and sign-in time match blocked. The offboarding check calls it
// with each readable snapshot, so a person added to the list by hand also ends their idle sessions without a request.
func (s *SessionStore) EndWhere(blocked func(email string, signedIn int64) bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for k, v := range s.byID {
		if v.bootstrap {
			continue // the bootstrap admin is not a person of the identity provider: it is exempt, as at sign-in
		}
		if blocked(v.email, v.signedIn) {
			delete(s.byID, k)
			n++
		}
	}
	return n
}

// RevokeUser ends every session of one person; offboarding (step 6) calls this. Email addresses are compared without regard to case:
// the identity provider may send capitals, offboarding sends the canonical lower-case address.
func (s *SessionStore) RevokeUser(email string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for k, v := range s.byID {
		if strings.EqualFold(v.email, email) {
			delete(s.byID, k)
			n++
		}
	}
	return n
}

func (s *SessionStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	n := 0
	for _, v := range s.byID {
		if v.exp >= now {
			n++
		}
	}
	return n
}
