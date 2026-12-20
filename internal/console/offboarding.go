package console

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/craftsman-apps/ambit/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The offboarding list (ConfigMap ambit-offboarded, namespace ambit-system) is what Ambit can see of a person's loss of
// access without an identity-provider group feed: SCIM deactivation or deletion, and the list edited by an admin.
// data.emails is the JSON list of canonical emails (also read by the gateway, the controller and the sign-in service).
// data.sessionsBefore is a JSON map of canonical email to unix seconds, written by SCIM when it offboards someone: a
// console session of that person signed in at or before that time is void, also after a reactivation. A session issued
// after the mark works. A person on the list has every open session ended; the mark keeps a cookie from before
// offboarding void after the person is reactivated.
//
// The console has no informer cache, so Auth reads one in-memory snapshot of the ConfigMap, refreshed at most once per
// second (one Kubernetes GET per second per console process at most, and one mutex read per request: no API call per
// request). A missing ConfigMap blocks nobody. A list that cannot be parsed fails closed at once. A transient read
// error (a timeout, a 5xx or an unreachable API server) keeps the last readable snapshot for at most 60 seconds after
// its last successful read, then fails closed; a failure is logged at most once per minute. Failing closed refuses
// every session except the bootstrap admin, as the sign-in callback does for a person on an unreadable list.
const (
	offboardedEmailsKey         = "emails"
	offboardedSessionsBeforeKey = "sessionsBefore"
	offboardingRefreshEvery     = time.Second
	offboardingReadGrace        = 60 * time.Second
	offboardingLogEvery         = time.Minute
	offboardingReadTimeout      = 5 * time.Second
)

type offboardingList struct {
	emails map[string]bool
	// held are the addresses that wait for an admin's decision (key held, written by BindPerson): their open console sessions end,
	// as an offboarded person's do. A sign-in is told apart from an offboarded one (BindPerson refuses it with its own sentence).
	held   map[string]bool
	before map[string]int64
}

func emptyOffboardingList() offboardingList {
	return offboardingList{emails: map[string]bool{}, held: map[string]bool{}, before: map[string]int64{}}
}

// decodeSessionsBefore parses data.sessionsBefore (a JSON map of email to unix seconds). A null entry, a null map
// or a value that is not a whole number is an error: a malformed mark fails closed instead of becoming 0. Duplicate
// spellings of one canonical email keep the later mark.
func decodeSessionsBefore(raw string) (map[string]int64, error) {
	out := map[string]int64{}
	if raw == "" {
		return out, nil
	}
	var entries map[string]*int64
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, fmt.Errorf("data.sessionsBefore: %w", err)
	}
	if entries == nil {
		return nil, fmt.Errorf("data.sessionsBefore: null is not a map of times")
	}
	for e, p := range entries {
		if p == nil {
			return nil, fmt.Errorf("data.sessionsBefore: %s is null", e)
		}
		if c, ok := identity.CanonicalEmail(e); ok {
			if cur, ok := out[c]; !ok || *p > cur {
				out[c] = *p
			}
		}
	}
	return out, nil
}

// parseOffboardingList reads both entries of the offboarding ConfigMap. An entry that is present and not valid JSON,
// or has the wrong shape, is an error (the list cannot be parsed and the caller fails closed). A missing entry holds
// nothing.
func parseOffboardingList(cm *corev1.ConfigMap) (offboardingList, error) {
	out := emptyOffboardingList()
	if raw := cm.Data[offboardedEmailsKey]; raw != "" {
		var emails []string
		if err := json.Unmarshal([]byte(raw), &emails); err != nil {
			return out, fmt.Errorf("data.emails: %w", err)
		}
		for _, e := range emails {
			if c, ok := identity.CanonicalEmail(e); ok {
				out.emails[c] = true
			}
		}
	}
	held, err := readHeldList(cm)
	if err != nil {
		return out, err
	}
	for _, e := range held {
		out.held[e] = true
	}
	if raw := cm.Data[offboardedSessionsBeforeKey]; raw != "" {
		before, err := decodeSessionsBefore(raw)
		if err != nil {
			return out, err
		}
		out.before = before
	}
	return out, nil
}

// readOffboardingList reads and parses the ConfigMap now. Sign-in uses it before issuing a cookie; the session check
// reads through its cache. A missing ConfigMap blocks nobody.
func readOffboardingList(ctx context.Context, c client.Reader, namespace string) (offboardingList, error) {
	var cm corev1.ConfigMap
	err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: OffboardedConfigMap}, &cm)
	if apierrors.IsNotFound(err) {
		return emptyOffboardingList(), nil
	}
	if err != nil {
		return offboardingList{}, err
	}
	return parseOffboardingList(&cm)
}

// blocks reports whether this list ends a session signed in at signedIn (unix seconds): the person is on the list, or
// the session is at or before their void mark.
func (l offboardingList) blocks(email string, signedIn int64) bool {
	canonical, ok := identity.CanonicalEmail(email)
	if !ok {
		return false
	}
	if l.emails[canonical] || l.held[canonical] {
		return true
	}
	at, ok := l.before[canonical]
	return ok && signedIn <= at
}

type sessionVerdict int

const (
	sessionAllowed     sessionVerdict = iota
	sessionBlocked                    // the person is on the list, or signed in at or before their void mark
	sessionUnavailable                // the list is unknown and everyone except the bootstrap admin is refused
)

// OffboardingCache is Auth's cached view of the offboarding list. Client may be nil only in tests that do not check
// sessions. Now defaults to time.Now; tests replace it.
type OffboardingCache struct {
	Client    client.Reader
	Namespace string
	Now       func() time.Time
	logf      func(string, ...any) // tests replace it; nil logs with slog.Error
	// onSnapshot, when set by Auth, ends the idle stored sessions of people on the list or before their void mark as
	// soon as a readable snapshot is read (an admin may edit the list by hand; nobody has to make a request).
	onSnapshot func(offboardingList)

	refreshMu sync.Mutex
	mu        sync.RWMutex
	lastTry   time.Time
	goodAt    time.Time
	good      bool
	snap      offboardingList
	lastLog   time.Time
}

func NewOffboardingCache(c client.Reader, namespace string) *OffboardingCache {
	return &OffboardingCache{Client: c, Namespace: namespace}
}

func (c *OffboardingCache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Check reports whether a session (signed in at signedIn, unix seconds) of email is still allowed. The bootstrap
// admin is never refused (it is not a person of the identity provider).
func (c *OffboardingCache) Check(ctx context.Context, email string, signedIn int64, bootstrap bool) sessionVerdict {
	if c == nil || bootstrap {
		return sessionAllowed
	}
	c.refresh(ctx, c.now())
	after := c.now() // the time that counts for the 60-second test, after a read that may have taken a while
	c.mu.RLock()
	good, goodAt, snap := c.good, c.goodAt, c.snap
	c.mu.RUnlock()
	if !good || goodAt.IsZero() || after.Sub(goodAt) >= offboardingReadGrace {
		return sessionUnavailable
	}
	if snap.blocks(email, signedIn) {
		return sessionBlocked
	}
	return sessionAllowed
}

// refresh reads the ConfigMap when the last try is at least one second old. Only one request tries at a time; the
// lastTry time is set before the read, so parallel requests reuse the snapshot instead of making more API calls.
// Once a readable snapshot exists, a request that finds another request's read in progress answers from the snapshot
// instead of waiting for that GET. Only when there is no snapshot yet does it wait for the lock, bounded by the read
// timeout of the request that holds it. The GET runs on its own context with a timeout, so a canceled request does
// not cancel the shared read or count as a failed one.
func (c *OffboardingCache) refresh(ctx context.Context, now time.Time) {
	c.mu.RLock()
	tried := c.lastTry
	hasSnapshot := !c.goodAt.IsZero()
	c.mu.RUnlock()
	if !tried.IsZero() && now.Sub(tried) < offboardingRefreshEvery {
		return
	}
	if !c.refreshMu.TryLock() {
		if hasSnapshot {
			return
		}
		c.refreshMu.Lock()
	}
	defer c.refreshMu.Unlock()
	c.mu.RLock()
	tried = c.lastTry
	c.mu.RUnlock()
	if !tried.IsZero() && now.Sub(tried) < offboardingRefreshEvery {
		return
	}
	c.mu.Lock()
	c.lastTry = now
	c.mu.Unlock()

	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), offboardingReadTimeout)
	defer cancel()
	var cm corev1.ConfigMap
	err := c.Client.Get(rctx, client.ObjectKey{Namespace: c.Namespace, Name: OffboardedConfigMap}, &cm)
	switch {
	case apierrors.IsNotFound(err): // a missing list blocks nobody
		c.store(now, emptyOffboardingList())
	case err != nil:
		c.logFailure(now, "console session check: the offboarding list is not readable", err)
	default:
		list, perr := parseOffboardingList(&cm)
		if perr != nil {
			c.mu.Lock()
			c.good = false // unparsable: fails closed at once, not after the read grace
			c.mu.Unlock()
			c.logFailure(now, "console session check: the offboarding list is not parsable", perr)
			return
		}
		c.store(now, list)
	}
}

func (c *OffboardingCache) store(now time.Time, list offboardingList) {
	c.mu.Lock()
	c.snap, c.goodAt, c.good = list, now, true
	cb := c.onSnapshot
	c.mu.Unlock()
	if cb != nil {
		cb(list)
	}
}

// logFailure logs at most once per minute. A read that keeps failing is one ongoing failure, not one line per
// request.
func (c *OffboardingCache) logFailure(now time.Time, msg string, err error) {
	c.mu.Lock()
	if !c.lastLog.IsZero() && now.Sub(c.lastLog) < offboardingLogEvery {
		c.mu.Unlock()
		return
	}
	c.lastLog = now
	c.mu.Unlock()
	if c.logf != nil {
		c.logf(msg+": %v", err)
		return
	}
	slog.Error(msg, "err", err)
}
