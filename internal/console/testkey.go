package console

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/craftsman-apps/ambit/internal/controller"
	"github.com/craftsman-apps/ambit/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The console test key (docs/maintainers/console-test-key.md): a key the console makes for the signed-in person for one
// press of a test button. It has the person's own email and groups, reaches only the targets in its list, is deleted when
// the press ends, and the gateway stops it five minutes after creation in any case.

const (
	testKeyLife = 5 * time.Minute
	// testRepairAge: no press lasts longer than a minute, so a test key older than this is not from a press.
	testRepairAge = 2 * time.Minute

	testPerMinute, testPerHour, testConcurrent = 6, 60, 2
	// The whole installation: every press makes and deletes a Secret, and every gateway pod reloads its keys after each
	// change; a flood must not slow the loading of keys, and with it the speed of a revocation.
	testInstallationLive, testInstallationPerMinute = 20, 60
)

var (
	// ErrGatewayNotReady: the controller has not published that every policy carries the test-key clause (an upgrade or a
	// change is in progress, or an apply failed). Fail closed: no key is made.
	ErrGatewayNotReady      = errors.New("the gateway rules are being updated; try again in a minute")
	ErrTestTooFast          = errors.New("too many test calls; try again in a minute")
	ErrTestBusy             = errors.New("two test calls are running; wait until one ends")
	ErrTestInstallationBusy = errors.New("too many test calls are running for the whole installation; try again in a minute")
)

// TestKeySpec is what a press asks for. Targets are the entries of the gateway's scope clause; none is an error.
type TestKeySpec struct {
	Kind    string // "server" (scope MCP) or "model" (scope LLM)
	Object  string // the server's name
	Scope   Scope
	Targets []string
}

// testLimits holds the counters of presses; they are lost when the console restarts (the gateway's own budgets and rate
// limits still count the person: a test call is a normal call for them).
type testLimits struct {
	mu      sync.Mutex
	presses map[string][]time.Time // per person, within the last hour
	live    map[string]int         // per person: keys not yet closed
	liveAll int
	created []time.Time // whole installation, within the last minute
}

func within(l []time.Time, now time.Time, d time.Duration) []time.Time {
	keep := l[:0]
	for _, t := range l {
		if now.Sub(t) < d {
			keep = append(keep, t)
		}
	}
	return keep
}

// take counts one press, or says why not. A taken slot is returned by give.
func (l *testLimits) take(email string, now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.presses == nil {
		l.presses, l.live = map[string][]time.Time{}, map[string]int{}
	}
	p := within(l.presses[email], now, time.Hour)
	l.presses[email] = p
	l.created = within(l.created, now, time.Minute)
	switch {
	case len(within(append([]time.Time(nil), p...), now, time.Minute)) >= testPerMinute || len(p) >= testPerHour:
		return ErrTestTooFast
	case l.live[email] >= testConcurrent:
		return ErrTestBusy
	case l.liveAll >= testInstallationLive || len(l.created) >= testInstallationPerMinute:
		return ErrTestInstallationBusy
	}
	l.presses[email] = append(p, now)
	l.created = append(l.created, now)
	l.live[email]++
	l.liveAll++
	return nil
}

func (l *testLimits) give(email string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.live[email] > 0 {
		l.live[email]--
		l.liveAll--
	}
}

// gatewayReady reports whether the controller published, for the rules version now in force, that the gateway enforces the
// clause that limits a test key to its targets, and that no change is pending. Fail closed: any doubt is "not ready". An
// older controller never writes the mark, and never removes one, so the comparison with the current version is the check.
func (s *KeyService) gatewayReady(ctx context.Context, kind string) bool {
	if kind != "server" && kind != "model" {
		return false
	}
	var cm corev1.ConfigMap
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: controller.AccessModeConfigMap}, &cm); err != nil {
		return false
	}
	d := cm.Data
	mark := controller.ConsoleTestMCPKey
	if kind == "model" {
		mark = controller.ConsoleTestLLMKey // the model button needs the model side's mark; an MCP-only mark is no proof for it
	}
	return d[mark] != "" && d[mark] == d["rulesVersion"] && d["pending"] == ""
}

// TestKey is a live test key. The value is reachable only through reveal, for the one request to the gateway; the type
// prints as a fixed text in every format, so a log line or an error that holds it cannot show the value.
type TestKey struct {
	svc   *KeyService
	key   Key
	plain string
	once  sync.Once
	err   error // the result of the first Close
}

func (t *TestKey) Key() Key       { return t.key }
func (t *TestKey) reveal() string { return t.plain }

func (t *TestKey) Format(f fmt.State, _ rune) { fmt.Fprint(f, "[console test key]") }
func (t *TestKey) LogValue() slog.Value       { return slog.StringValue("[console test key]") }

// Close deletes the key. It works when the press is over in the hard cases: the request context is not used (a client
// that left must not stop it), the delete names the Secret's UID only (a refresh or repair may have changed its version),
// and it needs no leadership term (a delete only reduces access). It is safe to call twice.
func (t *TestKey) Close(ctx context.Context) error {
	t.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		uid := typesUID(t.key.UID)
		for try := 0; try < 3; try++ {
			if err := t.svc.Client.Delete(ctx, t.key.Secret(t.svc.Namespace), client.Preconditions{UID: &uid}); err == nil || apierrors.IsNotFound(err) {
				t.err = nil
				t.svc.testLimits.give(t.key.Email)
				return
			} else {
				t.err = err
			}
			time.Sleep(100 * time.Millisecond)
		}
		// The key is still there. Its slot stays taken until the key ends by itself, so a failing delete cannot let the
		// installation hold more than the limit of live test keys.
		slog.Error("a console test key could not be deleted; it ends at its own end time and the repair deletes it", "key", t.key.ID, "err", t.err)
		time.AfterFunc(testKeyLife, func() { t.svc.testLimits.give(t.key.Email) })
	})
	return t.err
}

// CreateTest makes the test key of one press. The checks run in this order, and the first failure stops: keys on, a person
// with a sign-in, not offboarded, a console that holds the Lease, a gateway that is proven ready, the limits (counted only
// after the Lease check, so a console that is not the writer never uses up a person's limit), the owner record.
func (s *KeyService) CreateTest(ctx context.Context, sess Session, spec TestKeySpec) (*TestKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.Settings.Enabled {
		return nil, ErrKeysOff
	}
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()
	email, ok := identity.CanonicalEmail(sess.Email)
	if !ok {
		return nil, ErrBadInput
	}
	if identity.IsService(email) {
		return nil, ErrReserved
	}
	if len(spec.Targets) == 0 || spec.Object == "" || (spec.Kind == "server") != (spec.Scope == ScopeMCP) || (spec.Kind == "model") != (spec.Scope == ScopeLLM) {
		return nil, ErrBadInput // a key with no target is never made: the list is never empty
	}
	if sess.SignedIn == 0 {
		return nil, ErrSignInAgain
	}
	if blocked, err := s.blockedEmails(ctx); err != nil {
		return nil, err
	} else if blocked[email] {
		return nil, ErrOffboarded
	}
	if !s.gatewayReady(ctx, spec.Kind) {
		return nil, ErrGatewayNotReady
	}
	now := s.now()
	if err := s.testLimits.take(email, now); err != nil {
		return nil, err
	}
	taken := true
	defer func() {
		if taken {
			s.testLimits.give(email)
		}
	}()
	keys, err := s.list(ctx, email)
	if err != nil {
		return nil, err
	}
	o, err := s.syncOwner(ctx, email, sess, keys)
	if err != nil {
		return nil, err
	}
	plain, _, hash, err := NewSecretKey()
	if err != nil {
		return nil, err
	}
	id, err := newKeyID()
	if err != nil {
		return nil, err
	}
	end := now.Add(testKeyLife)
	k := Key{ID: id, Name: "console test: " + spec.Kind + " " + spec.Object, Prefix: "console-test", Email: email, Groups: o.Groups, Scope: spec.Scope,
		Created: now, Expires: end, SignedIn: o.SignedIn, Ceiling: end, Until: end, Hash: hash,
		Test: &KeyTest{Object: spec.Kind + "/" + spec.Object, Targets: spec.Targets}}
	sec := k.Secret(s.Namespace)
	if err := s.Client.Create(ctx, sec); err != nil {
		return nil, err
	}
	k.UID, k.ResourceVersion = string(sec.UID), sec.ResourceVersion
	taken = false // the key's Close gives the slot back
	return &TestKey{svc: s, key: k, plain: plain}, nil
}

// repairTestKeys deletes every Secret that carries the test label and is not a short test key from a press: older than
// testRepairAge by the API server's creation time (the console's own annotations can be rewritten by a holder of its
// token), or ending later than a test key may, or not marked as a test key. Each deletion is recorded. Call it holding s.mu.
func (s *KeyService) repairTestKeys(ctx context.Context, secs []corev1.Secret, rep *RepairReport) error {
	now := s.now()
	var errs []error
	for i := range secs {
		sec := &secs[i]
		k, err := KeyFromSecret(sec)
		// A test key is found by the mark in its data (the selector of the person's list and of the refresh) or by the label:
		// a key with only one of the two is not from a press and is deleted.
		if sec.Labels[keyTestLabel] != "true" && (err != nil || k.Test == nil) {
			continue
		}
		created := sec.CreationTimestamp.Time
		if err == nil && k.Test != nil && now.Sub(created) <= testRepairAge && !k.Until.After(created.Add(testKeyLife+time.Minute)) {
			continue
		}
		uid := sec.UID
		if err := s.Client.Delete(ctx, sec, client.Preconditions{UID: &uid}); err != nil {
			if !apierrors.IsNotFound(err) {
				errs = append(errs, err)
			}
			continue
		}
		rep.Deleted++
		s.event(ctx, consoleActor, "repair-delete", k.ID, k.Email, "console test key")
	}
	return errors.Join(errs...)
}
