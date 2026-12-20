package console

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/craftsman-apps/ambit/internal/refusal"
)

// The fresh sign-in of capture (owner decision 4 and 2026-12-10, binding; there is no setting that turns it off).
//
// Starting a window, erasing a person, and the first view or download of captured content need a sign-in of at most StepUpWindow ago.
// Dex v2.45 ignores max_age and sends no auth_time, so the console measures the time itself:
//
//   - The step-up (GET /auth/login?stepup=1) starts a new sign-in flow (with max_age=300 and prompt=login, which an identity provider
//     that supports them honours). The callback must come back within StepUpWindow of the start with the same state and nonce, and for
//     the same person (same sub and email as the live session).
//   - A token that has auth_time must have it within StepUpWindow. A token without it is accepted only when the identity provider is this
//     install's own Dex (AuthConfig.TokenMayLackAuthTime); its fresh time is then the start of the step-up, not the time of the callback.
//   - A stolen console cookie alone does not pass: the thief has no identity-provider session. An identity provider session that is
//     still active in the admin's browser may sign them in again without typing a password (Dex's local password login asks every time).
//
// The proof is kept with the session in memory (SessionStore): a sign-out, a revocation or a restart ends it.
const (
	StepUpWindow  = 5 * time.Minute  // a sign-in older than this is not fresh
	GrantDuration = 15 * time.Minute // the content grant after a fresh sign-in
)

// FreshError says why a session is not fresh. Code tells the page what to offer: fresh-sign-in (a new sign-in) or password-step (the
// bootstrap admin types its password again).
type FreshError struct{ Code, Msg string }

func (e *FreshError) Error() string { return e.Msg }

// Fresh returns the time of the session's last proof of its person, or why there is none within StepUpWindow. The bootstrap admin has no
// identity provider: its proof is the password step.
func (a *Auth) Fresh(s Session) (time.Time, *FreshError) {
	p, ok := a.Sessions.Proof(s.ID)
	if !ok {
		return time.Time{}, &FreshError{"fresh-sign-in", "Your session ended. Sign in again."}
	}
	now := a.clock()
	if s.Bootstrap {
		if p.Password.IsZero() || now.Sub(p.Password) > StepUpWindow {
			return time.Time{}, &FreshError{"password-step", "Type the password of the local admin again. The last time was more than 5 minutes ago."}
		}
		return p.Password, nil
	}
	if p.Fresh.IsZero() || now.Sub(p.Fresh) > StepUpWindow {
		return time.Time{}, &FreshError{"fresh-sign-in", "Sign in again. Your last sign-in was more than 5 minutes ago."}
	}
	return p.Fresh, nil
}

// StepUpURL is where a page sends the admin to sign in again, and back to return (a path of this console).
func StepUpURL(returnTo string) string {
	return "/auth/login?stepup=1&return=" + url.QueryEscape(returnTo)
}

// safeReturn keeps a path of this console: it starts with one slash and holds no scheme, host, backslash or control character.
// 1024 bytes holds the longest email address (254 bytes) fully percent-encoded in the Offboarding held-address return path.
func safeReturn(p string) string {
	if p == "" || len(p) > 1024 || p[0] != '/' || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\\r\n\t") {
		return "/settings/capture"
	}
	return p
}

// signInTime is the time a sign-in counts from: now, or the auth_time of the token when it names an earlier time (a silent sign-in).
func signInTime(now time.Time, authTime int64) time.Time {
	if authTime == 0 || authTime > now.Unix() {
		return now
	}
	return time.Unix(authTime, 0)
}

// finishStepUp ends a step-up flow: the person who came back must be the person of the live session.
func (a *Auth) finishStepUp(w http.ResponseWriter, r *http.Request, tx loginTx, sub, email, role string, authTime int64) {
	refuse := func(code int, reason, msg string) {
		if a.onRefused != nil {
			a.onRefused(r, refusal.Event{Area: refusal.ConsoleSignIn, Reason: reason, Status: code})
		}
		http.Error(w, "Sign-in refused: "+msg, code)
	}
	cur, ok := a.Current(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	if cur.ID != tx.Session {
		refuse(http.StatusForbidden, "step-up-other-session", "this sign-in was asked by another session. Start it again from the page.")
		return
	}
	if cur.Role != role {
		refuse(http.StatusForbidden, "step-up-role-changed", "your role is not the role of the session that is signed in. Sign out and sign in again.")
		return
	}
	if cur.Sub != sub || !strings.EqualFold(cur.Email, email) {
		refuse(http.StatusForbidden, "step-up-other-account", "the new sign-in is for another account than the one that is signed in. Sign in again as the same account.")
		return
	}
	now := a.clock()
	fresh := now
	switch {
	case authTime == 0 && !a.authTimeOptional:
		refuse(http.StatusForbidden, "step-up-no-auth-time", "your identity provider did not say when you signed in, so the console cannot tell that this sign-in is fresh.")
		return
	case authTime != 0 && (now.Sub(time.Unix(authTime, 0)) > StepUpWindow || time.Unix(authTime, 0).Sub(now) > time.Minute):
		refuse(http.StatusForbidden, "step-up-stale", "your identity provider says you signed in more than 5 minutes ago. Sign in again and type your credentials.")
		return
	case authTime != 0:
		fresh = signInTime(now, authTime)
	case tx.At > 0 && tx.At <= now.Unix():
		// No auth_time: the person signed in at some time between the start of this flow and now, and the console cannot tell when. It counts
		// from the start, the earliest possible time, so a slow sign-in does not make the proof younger than it may be.
		fresh = time.Unix(tx.At, 0)
	}
	a.Sessions.SetFresh(cur.ID, fresh)
	http.Redirect(w, r, tx.Return, http.StatusFound)
}

// PasswordStep checks the local bootstrap admin's password again (owner decision c). The password is compared by Check (the console
// checks it against the bootstrap credential at the moment of the request); it is never logged, never kept and never put in a record.
// Wrong attempts are limited: after MaxFailures in Within, every attempt is refused until the oldest wrong one is Within old.
type PasswordStep struct {
	Check       func(ctx context.Context, password string) (bool, error)
	MaxFailures int           // 0: 5
	Within      time.Duration // 0: 5 minutes
	Now         func() time.Time

	mu    sync.Mutex
	fails []time.Time
}

func (p *PasswordStep) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// Verify returns ok when the password is right. When too many wrong ones came lately, retry is how long to wait and ok is false.
func (p *PasswordStep) Verify(ctx context.Context, password string) (ok bool, retry time.Duration, err error) {
	max, within := p.MaxFailures, p.Within
	if max == 0 {
		max = 5
	}
	if within == 0 {
		within = 5 * time.Minute
	}
	p.mu.Lock() // held while the password is checked: parallel attempts cannot get past the limit together
	defer p.mu.Unlock()
	now := p.now()
	for len(p.fails) > 0 && now.Sub(p.fails[0]) >= within {
		p.fails = p.fails[1:]
	}
	if len(p.fails) >= max {
		return false, within - now.Sub(p.fails[0]), nil
	}
	if len(password) > 256 {
		return false, 0, nil
	}
	ok, err = p.Check(ctx, password)
	if err != nil {
		return false, 0, err
	}
	if !ok {
		p.fails = append(p.fails, now)
	}
	return ok, 0, nil
}
