package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/refusal"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

var testPersonKey = PersonIdentityKey([]byte("0123456789abcdef0123456789abcdef"))

// personSvc is a key service with the identity key and a session store, as main wires them.
func personSvc(t *testing.T, objs ...client.Object) (*KeyService, *syncClock) {
	t.Helper()
	s, clk := newKeySvc(t, objs...)
	s.PersonKey, s.Sessions = testPersonKey, NewSessionStore()
	return s, clk
}

func signIn1(src, sub string) SignInIdentity { return SignInIdentity{Source: src, Subject: sub} }

const (
	srcAcme   = "https://login.acme.test"
	srcOther  = "https://other.acme.test"
	userEmail = "user01@acme.com"
)

func mustBind(t *testing.T, s *KeyService, email string, id SignInIdentity) string {
	t.Helper()
	p, err := s.BindPerson(context.Background(), email, id, ViaConsole)
	if err != nil {
		t.Fatalf("bind %v: %v", id, err)
	}
	return p
}

func ownerOf(t *testing.T, s *KeyService, email string) Owner {
	t.Helper()
	o, err := s.owner(context.Background(), email)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func personEvents(t *testing.T, s *KeyService, action string) []KeyEvent {
	t.Helper()
	ev, err := keyChanges(s)
	if err != nil {
		t.Fatal(err)
	}
	var out []KeyEvent
	for _, e := range ev {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

func heldList(t *testing.T, s *KeyService) []string {
	t.Helper()
	var cm corev1.ConfigMap
	if err := s.Client.Get(context.Background(), client.ObjectKey{Namespace: s.Namespace, Name: OffboardedConfigMap}, &cm); err != nil {
		return nil
	}
	l, err := readHeldList(&cm)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestSubjectHashIsKeyedAndSeparatesSources(t *testing.T) {
	a := SubjectHash(testPersonKey, "s", "u")
	if a == SubjectHash(testPersonKey, "s", "v") || a == SubjectHash(testPersonKey, "t", "u") || a == SubjectHash(PersonIdentityKey([]byte("another session key 0123456789ab")), "s", "u") {
		t.Fatal("hash does not separate source, subject and key")
	}
	if SubjectHash(testPersonKey, "ab", "c") == SubjectHash(testPersonKey, "a", "bc") {
		t.Fatal("source and subject run together")
	}
	if len(a) != 64 {
		t.Fatalf("hash %q", a)
	}
}

// U2: the first sign-in binds a new person ID and stamps the keys of 0.8.2.
func TestBindFirstSignInStampsLegacyKeys(t *testing.T) {
	s, _ := personSvc(t)
	_, k, err := s.Create(context.Background(), user01("eng"), "laptop", ScopeBoth, 90) // a key of 0.8.2: no person
	if err != nil || k.Person != "" {
		t.Fatalf("key %+v %v", k, err)
	}
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	if !personIDPattern.MatchString(p) {
		t.Fatalf("person %q", p)
	}
	o := ownerOf(t, s, userEmail)
	if o.Person != p || o.Generation != 1 || len(o.Identities) != 1 || o.Identities[0].SubjectHash != s.subjectHash(srcAcme, "u-1") || o.Identities[0].Subject != "u-1" || o.BoundAt.IsZero() {
		t.Fatalf("owner %+v", o)
	}
	keys, _ := s.List(context.Background(), userEmail)
	if len(keys) != 1 || keys[0].Person != p {
		t.Fatalf("keys %+v", keys)
	}
	if ev := personEvents(t, s, "person-bound"); len(ev) != 1 || !strings.Contains(ev[0].Detail, p) {
		t.Fatalf("events %+v", ev)
	}
}

// U2: the same account again writes nothing, except the time once per UTC day.
func TestBindSameAccountWritesOncePerDay(t *testing.T) {
	s, clk := personSvc(t)
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	rv := func() string { return ownerSecretVersion(t, s, userEmail) }
	v0 := rv()
	clk.Set(clk.Now().Add(time.Minute))
	if got := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1")); got != p || rv() != v0 {
		t.Fatalf("same day: person %q, record changed", got)
	}
	clk.Set(clk.Now().Add(24 * time.Hour))
	if got := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1")); got != p || rv() == v0 {
		t.Fatalf("next day: person %q, record not touched", got)
	}
	if o := ownerOf(t, s, userEmail); !o.Identities[0].Last.After(o.Identities[0].First) || o.Person != p || o.Generation != 1 {
		t.Fatalf("owner %+v", o)
	}
	if len(personEvents(t, s, "person-bound")) != 1 {
		t.Fatal("a repeat sign-in wrote a bind event")
	}
}

func ownerSecretVersion(t *testing.T, s *KeyService, email string) string {
	t.Helper()
	var sec corev1.Secret
	if err := s.Client.Get(context.Background(), client.ObjectKey{Namespace: s.Namespace, Name: "ambit-key-owner-" + ownerHash(email)}, &sec); err != nil {
		t.Fatal(err)
	}
	return sec.ResourceVersion
}

// U2: a source the person has not used yet is linked; the person stays.
func TestBindLinksANewSource(t *testing.T) {
	s, _ := personSvc(t)
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	if got := mustBind(t, s, userEmail, signIn1(srcOther, "x-9")); got != p {
		t.Fatalf("person %q, want %q", got, p)
	}
	o := ownerOf(t, s, userEmail)
	if len(o.Identities) != 2 || o.Held != nil {
		t.Fatalf("owner %+v", o)
	}
	if len(personEvents(t, s, "person-linked")) != 1 {
		t.Fatal("no person-linked event")
	}
	// each source is now compared on its own
	if _, err := s.BindPerson(context.Background(), userEmail, signIn1(srcOther, "x-10"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("err %v", err)
	}
}

// U2: another account of a known source holds the address: list, sessions, event; the same text again.
func TestBindAnotherAccountHoldsTheAddress(t *testing.T) {
	s, _ := personSvc(t)
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	s.Sessions.Add("sid-1", userEmail, time.Now().Add(time.Hour).Unix())
	s.Sessions.Add("sid-2", "other@acme.com", time.Now().Add(time.Hour).Unix())

	_, err := s.BindPerson(context.Background(), userEmail, signIn1(srcAcme, "u-2"), ViaOAuth)
	if !errors.Is(err, ErrAddressReused) {
		t.Fatalf("err %v", err)
	}
	o := ownerOf(t, s, userEmail)
	if o.Held == nil || o.Held.SubjectHash != s.subjectHash(srcAcme, "u-2") || o.Held.Via != ViaOAuth || o.Person != p {
		t.Fatalf("owner %+v", o)
	}
	if l := heldList(t, s); len(l) != 1 || l[0] != userEmail {
		t.Fatalf("held list %v", l)
	}
	if s.Sessions.Valid("sid-1") || !s.Sessions.Valid("sid-2") {
		t.Fatal("sessions of the address must end, others stay")
	}
	if ev := personEvents(t, s, "address-held"); len(ev) != 1 {
		t.Fatalf("events %+v", ev)
	}
	// held: the known account is refused too, with the same sentence
	for _, id := range []SignInIdentity{signIn1(srcAcme, "u-1"), signIn1(srcAcme, "u-2"), signIn1(srcOther, "z")} {
		if _, err := s.BindPerson(context.Background(), userEmail, id, ViaConsole); !errors.Is(err, ErrAddressHeld) {
			t.Fatalf("%v: err %v", id, err)
		}
	}
	if AddressReusedText != "Sign-in refused: this email address belonged to another account before. An admin of Ambit must confirm that it now belongs to you." {
		t.Fatalf("text %q", AddressReusedText)
	}
	if len(personEvents(t, s, "address-held")) != 1 {
		t.Fatal("a refused sign-in of a held address wrote another event")
	}
}

// U2: a record released by SCIM binds the next account as a new person (generation + 1) and stamps nothing.
func TestBindAfterReleaseMakesANewPerson(t *testing.T) {
	s, _ := personSvc(t)
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	_, k, err := s.Create(context.Background(), Session{Email: userEmail, Person: p, SignedIn: t0.Unix()}, "laptop", ScopeBoth, 90)
	if err != nil {
		t.Fatal(err)
	}
	if k.Person != p {
		t.Fatalf("key %+v", k)
	}
	if _, _, err := s.changeOwner(context.Background(), userEmail, nil, func(o *Owner, _ bool) (bool, error) { o.Released = true; return true, nil }); err != nil {
		t.Fatal(err)
	}
	p2 := mustBind(t, s, userEmail, signIn1(srcAcme, "u-2"))
	o := ownerOf(t, s, userEmail)
	if p2 == p || o.Generation != 2 || len(o.Identities) != 1 || o.Released || len(o.Previous) != 1 || o.Previous[0].Person != p {
		t.Fatalf("owner %+v", o)
	}
	keys, _ := s.List(context.Background(), userEmail)
	for _, k := range keys {
		if k.Person == p2 {
			t.Fatal("a key of the earlier person was stamped for the new one")
		}
	}
}

// U2: the bootstrap admin binds like everyone and is never held, even with a new userID.
func TestBootstrapAdminIsNeverHeld(t *testing.T) {
	s, _ := personSvc(t)
	p := mustBind(t, s, BootstrapEmail, signIn1("dex:local", "id-1"))
	if got := mustBind(t, s, BootstrapEmail, signIn1("dex:local", "id-2")); got != p {
		t.Fatalf("person %q, want %q", got, p)
	}
	o := ownerOf(t, s, BootstrapEmail)
	if o.Held != nil || len(o.Identities) != 1 || o.Identities[0].SubjectHash != s.subjectHash("dex:local", "id-2") {
		t.Fatalf("owner %+v", o)
	}
	if l := heldList(t, s); len(l) != 0 {
		t.Fatalf("held list %v", l)
	}
}

// U2: without the key Lease a first bind answers ErrNotLeader; a bound account needs only a read.
func TestBindWithoutLeaseNeedsAWriteOnlyToBind(t *testing.T) {
	s, _ := personSvc(t)
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	s.mu.Lock()
	s.term = nil
	s.mu.Unlock()
	if got, err := s.BindPerson(context.Background(), userEmail, signIn1(srcAcme, "u-1"), ViaConsole); err != nil || got != p {
		t.Fatalf("bound account without lease: %q %v", got, err)
	}
	if _, err := s.BindPerson(context.Background(), "new@acme.com", signIn1(srcAcme, "n-1"), ViaConsole); !errors.Is(err, ErrNotLeader) {
		t.Fatalf("first bind without lease: %v", err)
	}
	if _, err := s.BindPerson(context.Background(), userEmail, signIn1(srcAcme, "u-2"), ViaConsole); !errors.Is(err, ErrNotLeader) {
		t.Fatalf("hold without lease: %v", err)
	}
}

// U2: two first sign-ins of different accounts at once: one binds, the other is held.
func TestBindTwoFirstSignInsAtOnce(t *testing.T) {
	s, _ := personSvc(t)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = s.BindPerson(context.Background(), userEmail, signIn1(srcAcme, fmt.Sprintf("u-%d", i)), ViaConsole)
		}()
	}
	wg.Wait()
	bound, held := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			bound++
		case errors.Is(err, ErrAddressReused):
			held++
		default:
			t.Fatal(err)
		}
	}
	if bound != 1 || held != 1 || ownerOf(t, s, userEmail).Held == nil {
		t.Fatalf("bound %d held %d", bound, held)
	}
}

// U2: a record whose raw subject was erased still compares by hash.
func TestBindComparesByHashAfterAnErase(t *testing.T) {
	s, _ := personSvc(t)
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	if _, _, err := s.changeOwner(context.Background(), userEmail, nil, func(o *Owner, _ bool) (bool, error) {
		o.Identities[0].Subject = ""
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1")); got != p {
		t.Fatalf("person %q", got)
	}
	if _, err := s.BindPerson(context.Background(), userEmail, signIn1(srcAcme, "u-2"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("err %v", err)
	}
}

func TestBindRefusesWhatCannotBeCompared(t *testing.T) {
	s, _ := personSvc(t)
	for _, id := range []SignInIdentity{{}, {Source: srcAcme}, {Subject: "u"}} {
		if _, err := s.BindPerson(context.Background(), userEmail, id, ViaConsole); !errors.Is(err, ErrBadInput) {
			t.Fatalf("%v: %v", id, err)
		}
	}
	if _, err := s.BindPerson(context.Background(), "svc@svc.ambit.internal", signIn1(srcAcme, "u"), ViaConsole); err == nil {
		t.Fatal("a service address bound")
	}
}

// U2: no raw subject appears in the History or the log.
func TestBindWritesNoRawSubjectToHistoryOrLog(t *testing.T) {
	logs := captureLogs(t)
	s, _ := personSvc(t)
	mustBind(t, s, userEmail, signIn1(srcAcme, "subject-secret-1"))
	mustBind(t, s, userEmail, signIn1(srcOther, "subject-secret-2"))
	s.BindPerson(context.Background(), userEmail, signIn1(srcAcme, "subject-secret-3"), ViaOAuth) //nolint:errcheck
	ev, _ := keyChanges(s)
	for _, e := range ev {
		if strings.Contains(e.Detail+e.Actor+e.Email+e.KeyName, "subject-secret") {
			t.Fatalf("event %+v", e)
		}
	}
	if strings.Contains(logs.String(), "subject-secret") {
		t.Fatalf("log %s", logs.String())
	}
}

// U4: a sign-in of another account does not extend the keys of the address (the 0.8.2 refresh fault).
func TestSignInOfAnotherAccountDoesNotExtendKeys(t *testing.T) {
	s, clk := personSvc(t)
	ctx := context.Background()
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	old := Session{Email: userEmail, Person: p, Groups: []string{"eng"}, SignedIn: t0.Unix()}
	_, k, err := s.Create(ctx, old, "laptop", ScopeBoth, 90)
	if err != nil {
		t.Fatal(err)
	}
	clk.Set(clk.Now().Add(10 * 24 * time.Hour))

	// a session with another person ID (a sign-in that was not refused, e.g. after a new-person decision elsewhere)
	other := Session{Email: userEmail, Person: "p-aaaaaaaaaaaaaaaaaaaaaaaa", Groups: []string{"eng", "ops"}, SignedIn: clk.Now().Unix()}
	if err := s.Refresh(ctx, other); err != nil {
		t.Fatal(err)
	}
	after, _ := s.List(ctx, userEmail)
	if len(after) != 1 || !after[0].Until.Equal(k.Until) {
		t.Fatalf("keys extended: before %v after %+v", k.Until, after)
	}
	if after[0].Groups == nil || len(after[0].Groups) != 1 || after[0].Groups[0] != "eng" {
		t.Fatalf("another person's sign-in changed the key's groups: %+v", after[0].Groups)
	}
	if o := ownerOf(t, s, userEmail); len(o.Groups) != 1 || o.Groups[0] != "eng" {
		t.Fatalf("another person's sign-in changed the owner's groups: %+v", o.Groups)
	}
	if o := ownerOf(t, s, userEmail); !o.SignedIn.Before(clk.Now().Add(-time.Hour)) {
		t.Fatalf("owner sign-in time moved: %v", o.SignedIn)
	}
	// the right person still refreshes
	mine := old
	mine.SignedIn = clk.Now().Unix()
	if err := s.Refresh(ctx, mine); err != nil {
		t.Fatal(err)
	}
	after, _ = s.List(ctx, userEmail)
	if len(after) != 1 || !after[0].Until.After(k.Until) {
		t.Fatalf("keys of the current person not extended: %+v", after)
	}
	// and a held address refreshes nobody
	if _, err := s.BindPerson(ctx, userEmail, signIn1(srcAcme, "u-2"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatal(err)
	}
	clk.Set(clk.Now().Add(10 * 24 * time.Hour))
	mine.SignedIn = clk.Now().Unix()
	before := after[0].Until
	if err := s.Refresh(ctx, mine); err != nil {
		t.Fatal(err)
	}
	after, _ = s.List(ctx, userEmail)
	if len(after) != 1 || !after[0].Until.Equal(before) {
		t.Fatalf("a held address was refreshed: %+v", after)
	}
}

func sessionOf(email, person string) Session {
	return Session{Email: email, Person: person, SignedIn: t0.Unix(), Groups: []string{"eng"}}
}

// U5: a key carries the person of its session; a session of another person, or a held address, makes none.
func TestKeysCarryThePersonAndRefuseOthers(t *testing.T) {
	s, _ := personSvc(t)
	ctx := context.Background()
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	_, k, err := s.Create(ctx, sessionOf(userEmail, p), "laptop", ScopeBoth, 90)
	if err != nil || k.Person != p {
		t.Fatalf("key %+v %v", k, err)
	}
	if _, _, err := s.Create(ctx, sessionOf(userEmail, "p-bbbbbbbbbbbbbbbbbbbbbbbb"), "x", ScopeBoth, 90); !errors.Is(err, ErrBadInput) || !strings.Contains(err.Error(), "Sign in again") {
		t.Fatalf("another person: %v", err)
	}
	if _, _, err := s.Create(ctx, sessionOf(userEmail, ""), "x", ScopeBoth, 90); !errors.Is(err, ErrBadInput) {
		t.Fatalf("a session that no bind has seen, on a bound address: %v", err)
	}
	if _, err := s.BindPerson(ctx, userEmail, signIn1(srcAcme, "u-2"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatal(err)
	}
	if _, _, err := s.Create(ctx, sessionOf(userEmail, p), "y", ScopeBoth, 90); !errors.Is(err, ErrOffboarded) {
		t.Fatalf("held address: %v", err)
	}
	if keys, _ := s.List(ctx, userEmail); len(keys) != 1 {
		t.Fatalf("keys %+v", keys)
	}
}

// U5: an address nobody has bound keeps working with a session without a person (the keys are stamped at the first bind).
func TestUnboundAddressStillMakesKeys(t *testing.T) {
	s, _ := personSvc(t)
	_, k, err := s.Create(context.Background(), sessionOf(userEmail, ""), "laptop", ScopeBoth, 90)
	if err != nil || k.Person != "" {
		t.Fatalf("key %+v %v", k, err)
	}
	if _, _, err := s.Create(context.Background(), sessionOf("new@acme.com", "p-bbbbbbbbbbbbbbbbbbbbbbbb"), "x", ScopeBoth, 90); !errors.Is(err, ErrBadInput) {
		t.Fatalf("a person that does not exist: %v", err)
	}
}

func setKeyPerson(t *testing.T, s *KeyService, id, person string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.changeKey(context.Background(), id, func(k *Key) (keyOp, error) { k.Person = person; return keyUpdate, nil }, "", consoleActor); err != nil {
		t.Fatal(err)
	}
}

// U5: List and Revoke per person; the keys of an earlier person are not shown and cannot be revoked by the new one.
func TestListAndRevokeWorkPerPerson(t *testing.T) {
	s, _ := personSvc(t)
	ctx := context.Background()
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	me := sessionOf(userEmail, p)
	_, mine, _ := s.Create(ctx, me, "mine", ScopeBoth, 90)
	_, old, _ := s.Create(ctx, me, "old", ScopeBoth, 90)
	setKeyPerson(t, s, old.ID, "p-bbbbbbbbbbbbbbbbbbbbbbbb")

	if keys, err := s.ListFor(ctx, me); err != nil || len(keys) != 1 || keys[0].ID != mine.ID {
		t.Fatalf("ListFor %+v %v", keys, err)
	}
	if err := s.Revoke(ctx, me, old.ID, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke of an earlier person's key: %v", err)
	}
	if err := s.Revoke(ctx, Session{Email: "admin@acme.com", Role: RoleAdmin}, old.ID, true); err != nil {
		t.Fatalf("admin revoke: %v", err)
	}
	if err := s.Revoke(ctx, me, mine.ID, false); err != nil {
		t.Fatal(err)
	}
}

// U5: the hourly repair deletes the keys of another person, stamps a key with no person on a bound record, and leaves an
// unbound record alone.
func TestRepairKeysOfAnotherPerson(t *testing.T) {
	s, _ := personSvc(t)
	ctx := context.Background()
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	me := sessionOf(userEmail, p)
	_, keep, _ := s.Create(ctx, me, "keep", ScopeBoth, 90)
	_, gone, _ := s.Create(ctx, me, "gone", ScopeBoth, 90)
	_, bare, _ := s.Create(ctx, me, "bare", ScopeBoth, 90)
	setKeyPerson(t, s, gone.ID, "p-bbbbbbbbbbbbbbbbbbbbbbbb")
	setKeyPerson(t, s, bare.ID, "")

	// an unbound address with an unstamped key
	_, legacy, err := s.Create(ctx, sessionOf("legacy@acme.com", ""), "legacy", ScopeBoth, 90)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	all, _ := s.ListAll(ctx)
	for _, k := range all {
		got[k.ID] = k.Person
	}
	if got[keep.ID] != p || got[bare.ID] != p {
		t.Fatalf("keys %v", got)
	}
	if _, ok := got[gone.ID]; ok {
		t.Fatal("the key of another person stayed")
	}
	if person, ok := got[legacy.ID]; !ok || person != "" {
		t.Fatalf("the key of an unbound address: %q %v", person, ok)
	}
	ev := personEvents(t, s, "repair-delete-person")
	if len(ev) != 1 || ev[0].KeyID != gone.ID || !strings.Contains(ev[0].Detail, "person-changed") {
		t.Fatalf("events %+v", ev)
	}
}

// U3: what a hold stops in the key service: the blocked set, key creation, refresh; capture windows skip a held address.
func TestHeldAddressIsBlocked(t *testing.T) {
	s, _ := personSvc(t)
	ctx := context.Background()
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	if b, err := s.blockedEmails(ctx); err != nil || b[userEmail] {
		t.Fatalf("blocked before the hold: %v %v", b, err)
	}
	if _, err := s.BindPerson(ctx, userEmail, signIn1(srcAcme, "u-2"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatal(err)
	}
	if b, err := s.blockedEmails(ctx); err != nil || !b[userEmail] {
		t.Fatalf("blocked after the hold: %v %v", b, err)
	}
	if cur, held, err := s.CurrentPerson(ctx, userEmail); err != nil || cur != p || !held {
		t.Fatalf("current %q held %v %v", cur, held, err)
	}
	if _, _, err := s.Create(ctx, sessionOf(userEmail, p), "x", ScopeBoth, 90); err == nil {
		t.Fatal("a held address made a key")
	}
}

func TestCaptureWindowOfAHeldAddressStops(t *testing.T) {
	c, k := captureFixture(t, nil)
	req := goodRequest()
	req.Admin = "held.admin@corp.example"
	w, err := c.Start(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	off := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: testNS}, Data: map[string]string{"held": `["held.admin@corp.example"]`}}
	if err := k.Create(t.Context(), off); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st := stateOf(t, k, w.Name); st.State != v1.CaptureStopped || !strings.Contains(st.Stopped.Why, "held") {
		t.Fatalf("%+v", st)
	}
	// a window that names a held address is ended by the decision "a new person"
	w2, err := c.Start(t.Context(), goodRequest())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := c.EndNaming(t.Context(), "dev.042@corp.example", "admin@corp.example", "the address was given to a new person"); err != nil || n != 1 {
		t.Fatalf("EndNaming %d %v", n, err)
	}
	if st := stateOf(t, k, w2.Name); st.State != v1.CaptureStopped {
		t.Fatalf("%+v", st)
	}
}

// U3: the OAuth API: the person endpoint binds and holds; a held address is offered no servers, its agents are inactive, and no
// new agent is made for it; the token of an earlier person ends at its refresh.
func TestOAuthAPIPersonAndHeldAddress(t *testing.T) {
	a, keys, _ := newOAuthAPI(t, oaServer("crm", true, ""), oaRule("everyone", v1.AccessRuleSpec{AllSignedIn: true, Servers: []v1.ServerAccess{{Name: "crm"}}}))
	keys.PersonKey = testPersonKey
	person := func(sub string) (int, string) {
		w := call(a, "/internal/oauth/v1/person", "auth-token", `{"email":"Alice@Acme.com","issuer":"https://login.acme.test","sub":"`+sub+`"}`)
		var out struct{ Person, Error string }
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out.Person + out.Error
	}
	if w := call(a, "/internal/oauth/v1/person", "", `{}`); w.Code != 401 {
		t.Fatalf("no token: %d", w.Code)
	}
	for _, body := range []string{`{"email":"alice@acme.com","issuer":"","sub":"u"}`, `{"email":"alice@acme.com","issuer":"i","sub":""}`, `{"email":"nobody","issuer":"i","sub":"u"}`, `{"email":"a@svc.ambit.internal","issuer":"i","sub":"u"}`} {
		if w := call(a, "/internal/oauth/v1/person", "auth-token", body); w.Code != 400 {
			t.Fatalf("%s: %d", body, w.Code)
		}
	}
	code, p := person("u-1")
	if code != 200 || !personIDPattern.MatchString(p) {
		t.Fatalf("bind: %d %q", code, p)
	}
	if code, again := person("u-1"); code != 200 || again != p {
		t.Fatalf("same account: %d %q", code, again)
	}

	grant := "g-abc123-AbCdEfGhIj"
	w := call(a, "/internal/oauth/v1/agents", "auth-token", `{"owner":"alice@acme.com","person":"`+p+`","platform":"chatgpt","displayName":"ChatGPT","scope":["crm"],"connections":[],"grantID":"`+grant+`"}`)
	if w.Code != 200 {
		t.Fatalf("agent: %d %s", w.Code, w.Body.String())
	}
	var ag struct{ Name string }
	_ = json.Unmarshal(w.Body.Bytes(), &ag)
	active := func(person string) bool {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"agent": ag.Name, "grant": grant, "scope": []string{"crm"}, "person": person})
		w := call(a, "/internal/oauth/v1/active", "auth-token", string(b))
		if w.Code != 200 {
			t.Fatalf("active: %d %s", w.Code, w.Body.String())
		}
		var o struct{ Active bool }
		_ = json.Unmarshal(w.Body.Bytes(), &o)
		return o.Active
	}
	if !active(p) || !active("") || active("p-bbbbbbbbbbbbbbbbbbbbbbbb") {
		t.Fatal("the token of the current person (and of a grant without a person) is active; another person's is not")
	}
	if got := serversOf(t, a, "alice@acme.com"); len(got) != 1 {
		t.Fatalf("servers %v", got)
	}

	// another account: refused, and the address is held
	if code, e := person("u-2"); code != 409 || e != "address-reused" {
		t.Fatalf("hold: %d %q", code, e)
	}
	if code, e := person("u-1"); code != 409 || e != "address-reused" { // held: the known account is refused too
		t.Fatalf("held: %d %q", code, e)
	}
	if got := serversOf(t, a, "alice@acme.com"); len(got) != 0 {
		t.Fatalf("a held address is offered %v", got)
	}
	if active(p) || active("") {
		t.Fatal("the agent of a held address is active")
	}
	if w := call(a, "/internal/oauth/v1/agents", "auth-token", `{"owner":"alice@acme.com","person":"`+p+`","platform":"chatgpt","displayName":"Again","scope":["crm"],"connections":[],"grantID":"g-def456-AbCdEfGhIj"}`); w.Code == 200 {
		t.Fatal("an agent was made for a held address")
	}
}

// U9 fixture: the resolution API on top of the SCIM fixture (one address with a key, an app connection, a session and an agent).
type peopleFix struct {
	t      *testing.T
	srv    http.Handler
	auth   *Auth
	scim   *SCIM
	keys   *KeyService
	c      client.Client
	people *People
	saas   *fakeSaaS
	win    *CaptureWindows
}

const heldEmail = "user02@example.com"

func newPeopleFix(t *testing.T) *peopleFix {
	t.Helper()
	_, s, saas, c := scimFixture(t)
	s.Keys.PersonKey, s.Keys.Sessions = testPersonKey, s.Sessions
	win, _ := captureFixture(t, nil)
	win.Namespace = testNS
	p := &People{Keys: s.Keys, SCIM: s, Windows: win, Conns: s.Conns, Client: c, Namespace: testNS}
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: s.Sessions}
	return &peopleFix{t: t, srv: NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS, People: p}), auth: auth, scim: s, keys: s.Keys, c: c, people: p, saas: saas, win: win}
}

func (f *peopleFix) cookie(email, role string, fresh bool) *http.Cookie {
	s := Session{ID: randomString(), Sub: "sub-" + email, Email: email, Role: role, Exp: time.Now().Add(time.Hour).Unix()}
	f.auth.Sessions.Add(s.ID, s.Email, s.Exp)
	if fresh {
		f.auth.Sessions.SetFresh(s.ID, time.Now())
	}
	return &http.Cookie{Name: SessionCookie, Value: f.auth.codec.Encode(s)}
}

func (f *peopleFix) do(method, path string, ck *http.Cookie, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	return do(f.t, f.srv, method, path, ck, body)
}

// hold binds alice's first account, gives her a key, and holds the address with a second account.
func (f *peopleFix) hold() (person string, key Key) {
	f.t.Helper()
	ctx := context.Background()
	p := mustBind(f.t, f.keys, heldEmail, signIn1(srcAcme, "u-1"))
	_, k, err := f.keys.Create(ctx, Session{Email: heldEmail, Person: p, SignedIn: time.Now().Unix()}, "laptop", ScopeLLM, 90)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.keys.BindPerson(ctx, heldEmail, signIn1(srcAcme, "u-2"), ViaOAuth); !errors.Is(err, ErrAddressReused) {
		f.t.Fatal(err)
	}
	return p, k
}

// U9: the list of held addresses shows what each owns, and only to an admin.
func TestHeldListShowsWhatTheAddressOwns(t *testing.T) {
	f := newPeopleFix(t)
	f.hold()
	if r := f.do("GET", "/api/people/held", f.cookie("viewer@example.com", RoleViewer, true), nil); r.Code != http.StatusForbidden {
		t.Fatalf("non-admin: %d", r.Code)
	}
	r := f.do("GET", "/api/people/held", f.cookie("admin@example.com", RoleAdmin, false), nil)
	if r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	var out struct{ Held []HeldView }
	_ = json.Unmarshal(r.Body.Bytes(), &out)
	if len(out.Held) != 1 {
		t.Fatalf("%s", r.Body)
	}
	h := out.Held[0]
	if h.Email != heldEmail || h.Source != srcAcme || h.Subject != "u-2" || h.KnownSubject != "u-1" || h.Via != ViaOAuth || h.Keys != 1 || h.Connections != 1 || h.Deciding {
		t.Fatalf("%+v", h)
	}
}

// U9: who may decide.
func TestResolveNeedsAnAdminWithAFreshSignIn(t *testing.T) {
	f := newPeopleFix(t)
	f.hold()
	body := map[string]any{"decision": "same-person"}
	path := "/api/people/" + heldEmail + "/resolve"
	if r := f.do("POST", path, f.cookie("viewer@example.com", RoleViewer, true), body); r.Code != http.StatusForbidden {
		t.Fatalf("non-admin: %d", r.Code)
	}
	r := f.do("POST", path, f.cookie("admin@example.com", RoleAdmin, false), body)
	var e map[string]string
	_ = json.Unmarshal(r.Body.Bytes(), &e)
	if r.Code != http.StatusForbidden || e["code"] != "fresh-sign-in" || e["stepUp"] == "" {
		t.Fatalf("no fresh sign-in: %d %s", r.Code, r.Body)
	}
	if o := ownerOf(t, f.keys, heldEmail); o.Held == nil {
		t.Fatal("a refused request decided")
	}
	admin := f.cookie("admin@example.com", RoleAdmin, true)
	if r := f.do("POST", "/api/people/user01@example.com/resolve", admin, body); r.Code != http.StatusNotFound { // not held
		t.Fatalf("not held: %d %s", r.Code, r.Body)
	}
	if r := f.do("POST", path, admin, map[string]any{"decision": "nonsense"}); r.Code != http.StatusBadRequest {
		t.Fatalf("unknown decision: %d", r.Code)
	}
}

// U9: "the same person": the new account replaces the old one; the person ID, keys and connections stay.
func TestResolveSamePerson(t *testing.T) {
	f := newPeopleFix(t)
	p, k := f.hold()
	admin := f.cookie("admin@example.com", RoleAdmin, true)
	r := f.do("POST", "/api/people/"+heldEmail+"/resolve", admin, map[string]any{"decision": "same-person"})
	if r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	o := ownerOf(t, f.keys, heldEmail)
	if o.Held != nil || o.Person != p || o.Generation != 1 || len(o.Identities) != 1 || o.Identities[0].SubjectHash != f.keys.subjectHash(srcAcme, "u-2") {
		t.Fatalf("owner %+v", o)
	}
	if l := heldList(t, f.keys); len(l) != 0 {
		t.Fatalf("held list %v", l)
	}
	if keys, _ := f.keys.List(context.Background(), heldEmail); len(keys) != 1 || keys[0].ID != k.ID {
		t.Fatalf("keys %+v", keys)
	}
	// the new account signs in; the old one is now another account
	if got := mustBind(t, f.keys, heldEmail, signIn1(srcAcme, "u-2")); got != p {
		t.Fatalf("person %q", got)
	}
	if ev := personEvents(t, f.keys, "person-resolved"); len(ev) != 1 || !strings.Contains(ev[0].Detail, "same-person") || ev[0].Actor != "admin@example.com" {
		t.Fatalf("events %+v", ev)
	}
	if r := f.do("POST", "/api/people/"+heldEmail+"/resolve", admin, map[string]any{"decision": "same-person"}); r.Code != http.StatusNotFound { // decided
		t.Fatalf("again: %d", r.Code)
	}
}

// U9: "a new person" offboards the former holder first.
func TestResolveNewPerson(t *testing.T) {
	f := newPeopleFix(t)
	ctx := context.Background()
	f.keys.Agents, f.keys.RecordKey = defaultAgents, testRecordKey
	p, k := f.hold()
	admin := f.cookie("admin@example.com", RoleAdmin, true)
	path := "/api/people/" + heldEmail + "/resolve"
	if r := f.do("POST", path, admin, map[string]any{"decision": "new-person"}); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "Check the access rules that name this address first.") {
		t.Fatalf("rules not checked: %d %s", r.Code, r.Body)
	}
	if o := ownerOf(t, f.keys, heldEmail); o.Held == nil || o.Resolving != nil {
		t.Fatalf("a refused request changed the record: %+v", o)
	}
	if grants, _ := f.scim.Conns.Store.ListAny(ctx, heldEmail); len(grants) != 1 {
		t.Fatal("no app connection to start with")
	}
	// L-8: the former person's session, its itself-mode agent, a capture window naming the address, and a service account key it
	// issued (the exposure rule ends that key within serviceAccounts.exposureDays).
	keep := Session{ID: "former-session", Email: heldEmail, Role: RoleViewer, Exp: time.Now().Add(time.Hour).Unix()}
	f.keys.Sessions.AddSession(keep)
	itself := Agent{Name: "former-itself", DisplayName: "former", Owner: heldEmail, OwnerPerson: p, Mode: ModeItself, Group: "ops", Platform: "other",
		Scope: []string{}, ConnectionConsent: []string{}, State: StateActive, Rev: 1, Created: time.Now()}
	if err := f.c.Create(ctx, f.keys.record(itself)); err != nil {
		t.Fatal(err)
	}
	winReq := StartRequest{Scope: v1.CaptureScope{People: []string{heldEmail}}, Start: cwNow, End: cwNow.Add(2 * time.Hour), Reason: "case", Admin: "admin@example.com"}
	win, err := f.win.Start(ctx, winReq)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	sa := Owner{Email: "ci@svc.ambit.internal", Kind: KindServiceAccount}
	if err := f.c.Create(ctx, sa.Secret(testNS)); err != nil {
		t.Fatal(err)
	}
	saKey := Key{ID: "expose000001", Name: "sa key", Prefix: "ambit_expose", Email: sa.Email, Scope: ScopeLLM, Created: now,
		Expires: now.AddDate(0, 0, 90), SignedIn: now, Ceiling: now.AddDate(0, 0, 90), Until: now.AddDate(0, 0, 90), Hash: "sha256:aa", IssuedBy: heldEmail}
	if err := f.c.Create(ctx, saKey.Secret(testNS)); err != nil {
		t.Fatal(err)
	}

	r := f.do("POST", path, admin, map[string]any{"decision": "new-person", "rulesChecked": true})
	if r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	var res ResolveResult
	_ = json.Unmarshal(r.Body.Bytes(), &res)
	o := ownerOf(t, f.keys, heldEmail)
	if !res.Done || res.Person != o.Person || o.Person == p || !personIDPattern.MatchString(o.Person) {
		t.Fatalf("result %+v owner %+v", res, o)
	}
	if o.Held != nil || o.Resolving != nil || o.Offboarded || o.Generation != 2 || len(o.Previous) != 1 || o.Previous[0].Person != p || o.Previous[0].Decision != "new-person" || o.Previous[0].By != "admin@example.com" {
		t.Fatalf("owner %+v", o)
	}
	if len(o.Identities) != 1 || o.Identities[0].SubjectHash != f.keys.subjectHash(srcAcme, "u-2") {
		t.Fatalf("identities %+v", o.Identities)
	}
	if keys, _ := f.keys.List(ctx, heldEmail); len(keys) != 0 {
		t.Fatalf("the former person's keys stayed: %+v (%s)", keys, k.ID)
	}
	if grants, _ := f.scim.Conns.Store.ListAny(ctx, heldEmail); len(grants) != 0 {
		t.Fatalf("app connections stayed: %d", len(grants))
	}
	if l := heldList(t, f.keys); len(l) != 0 {
		t.Fatalf("held list %v", l)
	}
	// L-8 assertions: session ended, itself-mode agent on the orphan clock, capture window stopped, issued service account key exposed.
	if f.keys.Sessions.Valid("former-session") {
		t.Fatal("the former person's session survived")
	}
	if got, _ := f.keys.GetAgent(ctx, itself.Name); got.OrphanedAt == nil {
		t.Fatalf("the former person's itself-mode agent got no orphan clock: %+v", got)
	}
	var cw v1.CaptureWindow
	if err := f.win.Client.Get(ctx, client.ObjectKey{Namespace: testNS, Name: win.Name}, &cw); err != nil {
		t.Fatal(err)
	}
	if cw.Status.State == v1.CaptureActive || cw.Status.State == "" {
		t.Fatalf("the capture window naming the address was not ended: %+v", cw.Status)
	}
	exposed, err := f.keys.getKey(ctx, saKey.ID)
	if err != nil || exposed.Exposed.IsZero() || exposed.Until.After(now.AddDate(0, 0, 7)) {
		t.Fatalf("the exposure rule did not run: %+v %v", exposed, err)
	}
	if blocked(t, f.c) != "" && strings.Contains(blocked(t, f.c), heldEmail) {
		t.Fatalf("the address was left in the gateway block list: %s", blocked(t, f.c))
	}
	recs, _ := f.scim.Records(ctx)
	var found bool
	for _, rec := range recs {
		if rec.Email == heldEmail && rec.Trigger == "address given to a new person" && rec.CompleteSuccess && !rec.GatewayBlocked {
			found = true
		}
	}
	if !found {
		t.Fatalf("no offboarding record: %+v", recs)
	}
	// the new person signs in and makes keys; the first account of the former person is another account now
	if got := mustBind(t, f.keys, heldEmail, signIn1(srcAcme, "u-2")); got != o.Person {
		t.Fatalf("person %q", got)
	}
	if _, _, err := f.keys.Create(ctx, Session{Email: heldEmail, Person: o.Person, SignedIn: time.Now().Unix()}, "new", ScopeLLM, 90); err != nil {
		t.Fatal(err)
	}
	if ev := personEvents(t, f.keys, "person-resolved"); len(ev) != 1 || !strings.Contains(ev[0].Detail, "new-person") {
		t.Fatalf("events %+v", ev)
	}
	// repeated: nothing is held any more
	if r := f.do("POST", path, admin, map[string]any{"decision": "new-person", "rulesChecked": true}); r.Code != http.StatusNotFound {
		t.Fatalf("again: %d", r.Code)
	}
}

// U9: a step that fails leaves the address held; the repair finishes the decision, and a running decision answers 409.
func TestResolveNewPersonResumesAfterAFailedStep(t *testing.T) {
	f := newPeopleFix(t)
	ctx := context.Background()
	f.hold()
	admin := f.cookie("admin@example.com", RoleAdmin, true)
	path := "/api/people/" + heldEmail + "/resolve"
	var failing atomic.Bool
	failing.Store(true) // the keys cannot be deleted: step 1 does not complete
	f.keys.Client = interceptor.NewClient(f.c.(client.WithWatch), interceptor.Funcs{Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
		if failing.Load() && isKeySecret(obj) {
			return errors.New("api server down")
		}
		return c.Delete(ctx, obj, opts...)
	}})
	r := f.do("POST", path, admin, map[string]any{"decision": "new-person", "rulesChecked": true})
	failing.Store(false)
	if r.Code != http.StatusAccepted {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	o := ownerOf(t, f.keys, heldEmail)
	if o.Held == nil || o.Resolving == nil {
		t.Fatalf("a failed step must leave the address held and deciding: %+v", o)
	}
	if r := f.do("POST", path, admin, map[string]any{"decision": "new-person", "rulesChecked": true}); r.Code != http.StatusConflict {
		t.Fatalf("a running decision: %d %s", r.Code, r.Body)
	}
	if stale, _ := f.keys.StaleResolving(ctx); len(stale) != 0 {
		t.Fatal("a fresh decision is not stale")
	}
	clk := time.Now().Add(resolveWindow + time.Minute)
	f.keys.Now = func() time.Time { return clk }
	if err := f.people.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	o = ownerOf(t, f.keys, heldEmail)
	if o.Held != nil || o.Resolving != nil || o.Generation != 2 {
		t.Fatalf("the repair did not finish the decision: %+v", o)
	}
	if err := f.people.Resume(ctx); err != nil { // idempotent
		t.Fatal(err)
	}
}

// U9: "same-person-all-of-source" needs the source typed exactly and decides every held address of that source.
func TestResolveAllOfASource(t *testing.T) {
	f := newPeopleFix(t)
	ctx := context.Background()
	f.hold()
	for _, email := range []string{"b@example.com", "c@example.com"} {
		mustBind(t, f.keys, email, signIn1(srcOther, "old-"+email))
		if _, err := f.keys.BindPerson(ctx, email, signIn1(srcOther, "new-"+email), ViaConsole); !errors.Is(err, ErrAddressReused) {
			t.Fatal(err)
		}
	}
	admin := f.cookie("admin@example.com", RoleAdmin, true)
	path := "/api/people/" + heldEmail + "/resolve"
	if r := f.do("POST", path, admin, map[string]any{"decision": "same-person-all-of-source", "confirm": srcOther}); r.Code != http.StatusBadRequest {
		t.Fatalf("a wrong confirmation: %d %s", r.Code, r.Body)
	}
	if r := f.do("POST", path, admin, map[string]any{"decision": "same-person-all-of-source"}); r.Code != http.StatusBadRequest {
		t.Fatalf("no confirmation: %d", r.Code)
	}
	heldOwners, _ := f.keys.HeldOwners(ctx)
	if len(heldOwners) != 3 {
		t.Fatalf("held %d", len(heldOwners))
	}
	var anchor time.Time
	for _, o := range heldOwners {
		if o.Email == heldEmail {
			anchor = o.Held.At
		}
	}
	if anchor.IsZero() {
		t.Fatal("no anchor hold")
	}
	if r := f.do("POST", path, admin, map[string]any{"decision": "same-person-all-of-source", "confirm": srcAcme, "at": anchor.Add(time.Second)}); r.Code != http.StatusConflict {
		t.Fatalf("a replaced anchor hold: %d %s", r.Code, r.Body)
	}
	r := f.do("POST", path, admin, map[string]any{"decision": "same-person-all-of-source", "confirm": srcAcme, "at": anchor})
	var res ResolveResult
	_ = json.Unmarshal(r.Body.Bytes(), &res)
	if r.Code != 200 || res.Count != 1 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	held, _ := f.keys.HeldOwners(ctx)
	if len(held) != 2 || held[0].Held.Source != srcOther {
		t.Fatalf("only the held addresses of the source are decided: %+v", held)
	}
}

// U9: no raw account ID in the History or the log.
func TestResolveWritesNoRawSubject(t *testing.T) {
	logs := captureLogs(t)
	f := newPeopleFix(t)
	f.hold()
	admin := f.cookie("admin@example.com", RoleAdmin, true)
	f.do("POST", "/api/people/"+heldEmail+"/resolve", admin, map[string]any{"decision": "new-person", "rulesChecked": true})
	ev, _ := keyChanges(f.keys)
	for _, e := range ev {
		if strings.Contains(e.Detail+e.Actor+e.KeyName, "u-1") || strings.Contains(e.Detail+e.Actor+e.KeyName, "u-2") {
			t.Fatalf("event %+v", e)
		}
	}
	if s := logs.String(); strings.Contains(s, "u-1\"") || strings.Contains(s, "subject=u-") || strings.Contains(s, "u-2\"") {
		t.Fatalf("log has an account ID:\n%s", s)
	}
}

// U1: the account of a console sign-in.
func TestSignInIdentity(t *testing.T) {
	issuers := map[string]string{"okta": "https://acme.okta.test", "empty": ""}
	for name, tc := range map[string]struct {
		connector, user string
		want            SignInIdentity
		ok              bool
	}{
		"a connector of the map":        {"okta", "00u1", SignInIdentity{Source: "https://acme.okta.test", Subject: "00u1"}, true},
		"a connector that is not in it": {"github", "4711", SignInIdentity{Source: "dex:github", Subject: "4711"}, true},
		"an empty issuer is no issuer":  {"empty", "x", SignInIdentity{Source: "dex:empty", Subject: "x"}, true},
		"the local connector":           {"local", "id-1", SignInIdentity{Source: "dex:local", Subject: "id-1"}, true},
		"no connector":                  {"", "u", SignInIdentity{}, false},
		"no user":                       {"okta", "", SignInIdentity{}, false},
	} {
		got, ok := signInIdentity(issuers, tc.connector, tc.user)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%s: %+v %v, want %+v %v", name, got, ok, tc.want, tc.ok)
		}
	}
	if got, _ := signInIdentity(nil, "okta", "u"); got.Source != "dex:okta" {
		t.Errorf("no map: %+v", got)
	}
}

type bindCall struct {
	email string
	id    SignInIdentity
	via   string
}

// U1: the callback binds the account after every other check, with the source of the connector, and the session carries the person.
func TestCallbackBindsTheAccount(t *testing.T) {
	f := newFakeIssuer(t)
	f.connector, f.email = "okta", "alice@acme.test"
	f.claims = map[string]any{"federated_claims": map[string]string{"connector_id": "okta", "user_id": "00u1"}}
	ts, c := newTestServer(t, f)
	var calls []bindCall
	var answer error
	testAuth.connectorIssuers = map[string]string{"okta": "https://acme.okta.test"}
	testAuth.bind = func(_ context.Context, email string, id SignInIdentity, via string) (string, error) {
		calls = append(calls, bindCall{email, id, via})
		return "p-aaaaaaaaaaaaaaaaaaaaaaaa", answer
	}
	var refused []refusal.Event
	testAuth.onRefused = func(_ *http.Request, e refusal.Event) { refused = append(refused, e) }

	if r := signIn(t, ts, c, f, false); r.StatusCode != http.StatusFound {
		t.Fatalf("sign-in: %d", r.StatusCode)
	}
	if len(calls) != 1 || calls[0] != (bindCall{"alice@acme.test", SignInIdentity{Source: "https://acme.okta.test", Subject: "00u1"}, ViaConsole}) {
		t.Fatalf("calls %+v", calls)
	}
	u, _ := url.Parse(ts.URL)
	var sess Session
	for _, ck := range c.Jar.Cookies(u) {
		if ck.Name == SessionCookie {
			if err := testAuth.codec.Decode(ck.Value, &sess); err != nil {
				t.Fatal(err)
			}
		}
	}
	if sess.Person != "p-aaaaaaaaaaaaaaaaaaaaaaaa" || sess.Email != "alice@acme.test" {
		t.Fatalf("session %+v", sess)
	}

	// a refused address: the login page with the sentence (303 to /login?error=...), a refusal record, no session
	for name, tc := range map[string]struct {
		err    error
		status int
		reason string
		login  bool
	}{
		"another account": {ErrAddressReused, 303, "address-reused", true},
		"held before":     {ErrAddressHeld, 303, "address-held", true},
		"no Lease":        {ErrNotLeader, 503, "person-unavailable", false},
	} {
		t.Run(name, func(t *testing.T) {
			ts2, c2 := newTestServer(t, f)
			testAuth.connectorIssuers = map[string]string{"okta": "https://acme.okta.test"}
			testAuth.bind = func(context.Context, string, SignInIdentity, string) (string, error) { return "", tc.err }
			refused = nil
			testAuth.onRefused = func(_ *http.Request, e refusal.Event) { refused = append(refused, e) }
			resp := signIn(t, ts2, c2, f, false)
			if resp.StatusCode != tc.status {
				t.Fatalf("status %d, want %d", resp.StatusCode, tc.status)
			}
			if tc.login {
				if loc := resp.Header.Get("Location"); loc != "/login?error="+tc.reason {
					t.Fatalf("Location %q, want the login page with the reason", loc)
				}
			}
			if len(refused) != 1 || refused[0].Reason != tc.reason || refused[0].Area != refusal.ConsoleSignIn {
				t.Fatalf("refusals %+v", refused)
			}
			if n := testAuth.Sessions.Len(); n != 0 {
				t.Fatalf("%d sessions", n)
			}
		})
	}
}

// U1: a sign-in that another check refuses never reaches the bind; a token without the federated claims is refused.
func TestCallbackDoesNotBindWhatIsRefusedEarlier(t *testing.T) {
	for name, claims := range map[string]map[string]any{
		"an unverified address":   {"email_verified": false},
		"a service address":       {"email": "svc@svc.ambit.internal"},
		"no federated claims":     {"federated_claims": nil},
		"no account in the claim": {"federated_claims": map[string]string{"connector_id": "okta"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeIssuer(t)
			f.connector, f.email, f.claims = "okta", "alice@acme.test", claims
			ts, c := newTestServer(t, f)
			bound := 0
			testAuth.bind = func(context.Context, string, SignInIdentity, string) (string, error) { bound++; return "p-a", nil }
			if r := signIn(t, ts, c, f, false); r.StatusCode < 400 {
				t.Fatalf("status %d", r.StatusCode)
			}
			if bound != 0 && name != "no account in the claim" {
				t.Fatalf("bind called %d times", bound)
			}
			if bound != 0 && name == "no account in the claim" {
				t.Fatal("a token without an account ID reached the bind")
			}
			if testAuth.Sessions.Len() != 0 {
				t.Fatal("a session was made")
			}
		})
	}
}

// U1: an offboarded address is refused before the bind (so it never holds an address).
func TestCallbackOffboardedAddressDoesNotBind(t *testing.T) {
	f := newFakeIssuer(t)
	f.connector, f.email = "okta", "alice@acme.test"
	ts, c := newTestServer(t, f)
	bound := 0
	testAuth.offboarded = func(context.Context, string) (bool, error) { return true, nil }
	testAuth.bind = func(context.Context, string, SignInIdentity, string) (string, error) { bound++; return "p-a", nil }
	if r := signIn(t, ts, c, f, false); r.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", r.StatusCode)
	}
	if bound != 0 {
		t.Fatal("an offboarded address reached the bind")
	}
}

// U9: the local admin has no sign-in at an identity provider: it types its password again to decide (as for capture).
func TestBootstrapAdminTypesThePasswordToDecide(t *testing.T) {
	f := newPeopleFix(t)
	f.people.Password = &PasswordStep{Check: func(_ context.Context, pw string) (bool, error) { return pw == "right-password", nil }}
	f.hold()
	s := Session{ID: randomString(), Sub: "boot", Email: BootstrapEmail, Role: RoleAdmin, Bootstrap: true, Exp: time.Now().Add(time.Hour).Unix()}
	f.auth.Sessions.Add(s.ID, s.Email, s.Exp)
	ck := &http.Cookie{Name: SessionCookie, Value: f.auth.codec.Encode(s)}
	path := "/api/people/" + heldEmail + "/resolve"
	body := map[string]any{"decision": "same-person"}
	var e map[string]string
	r := f.do("POST", path, ck, body)
	_ = json.Unmarshal(r.Body.Bytes(), &e)
	if r.Code != http.StatusForbidden || e["code"] != "password-step" {
		t.Fatalf("before the password: %d %s", r.Code, r.Body)
	}
	if r := f.do("POST", "/api/people/password", ck, map[string]string{"password": "wrong"}); r.Code != http.StatusForbidden {
		t.Fatalf("wrong password: %d", r.Code)
	}
	if r := f.do("POST", "/api/people/password", f.cookie("viewer@example.com", RoleViewer, true), map[string]string{"password": "right-password"}); r.Code != http.StatusForbidden {
		t.Fatalf("non-admin: %d", r.Code)
	}
	if r := f.do("POST", "/api/people/password", f.cookie("admin@example.com", RoleAdmin, true), map[string]string{"password": "right-password"}); r.Code != http.StatusBadRequest {
		t.Fatalf("an admin of an identity provider has no password to type: %d", r.Code)
	}
	if r := f.do("POST", "/api/people/password", ck, map[string]string{"password": "right-password"}); r.Code != http.StatusOK {
		t.Fatalf("right password: %d %s", r.Code, r.Body)
	}
	if r := f.do("POST", path, ck, body); r.Code != http.StatusOK {
		t.Fatalf("after the password: %d %s", r.Code, r.Body)
	}
}

// U5: the route GET /api/keys lists the keys of the session's own person; a session with no person (made before the upgrade) sees the
// keys that carry none, and not the keys of a person.
func TestKeysRouteListsOnlyTheKeysOfThePerson(t *testing.T) {
	f := newKeysFixture(t)
	ctx := context.Background()
	const mine, other = "p-aaaaaaaaaaaaaaaaaaaaaaaa", "p-bbbbbbbbbbbbbbbbbbbbbbbb"
	var ids = map[string]string{}
	for _, name := range []string{"mine", "theirs", "bare"} {
		_, k, err := f.keys.Create(ctx, sessionOf(userEmail, ""), name, ScopeBoth, 90)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = k.ID
	}
	setKeyPerson(t, f.keys, ids["mine"], mine)
	setKeyPerson(t, f.keys, ids["theirs"], other)
	setKeyPerson(t, f.keys, ids["bare"], "")

	cookie := func(person string) *http.Cookie {
		s := Session{ID: randomString(), Email: userEmail, Role: RoleViewer, Person: person, Exp: time.Now().Add(time.Hour).Unix(), SignedIn: t0.Unix()}
		f.auth.Sessions.AddSession(s)
		return &http.Cookie{Name: SessionCookie, Value: f.auth.codec.Encode(s)}
	}
	names := func(person string) []string {
		r := f.call(t, "GET", "/api/keys?lastUsed=false", cookie(person), nil)
		if r.Code != 200 {
			t.Fatalf("GET /api/keys: %d %s", r.Code, r.Body.String())
		}
		var body struct {
			Keys []struct{ Name string } `json:"keys"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, k := range body.Keys {
			out = append(out, k.Name)
		}
		slices.Sort(out)
		return out
	}
	if got := names(mine); !slices.Equal(got, []string{"bare", "mine"}) {
		t.Fatalf("the person's keys: %v", got)
	}
	if got := names(""); !slices.Equal(got, []string{"bare"}) {
		t.Fatalf("a session with no person: %v", got)
	}
}

// U9: the account of the former person does not link to the new person's record through another source: after "a new person" its
// source and account are in `previous`, and its sign-in holds the address again.
func TestFormerAccountDoesNotLinkToTheNewPerson(t *testing.T) {
	s, _ := personSvc(t)
	ctx := context.Background()
	mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	mustBind(t, s, userEmail, signIn1(srcOther, "z-1")) // a second source of the same person: linked
	if _, err := s.BindPerson(ctx, userEmail, signIn1(srcAcme, "u-2"), ViaOAuth); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("hold: %v", err)
	}
	id, err := s.BeginNewPerson(ctx, userEmail, "admin@acme.com", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, p2, err := s.FinishNewPerson(ctx, userEmail, id); err != nil || p2 == "" {
		t.Fatalf("finish: %q %v", p2, err)
	}
	o := ownerOf(t, s, userEmail)
	if len(o.Identities) != 1 || len(o.Previous) != 1 || len(o.Previous[0].Accounts) != 2 {
		t.Fatalf("owner %+v", o)
	}
	// the former person's account on the other source is not linked to the new person: the address is held
	if _, err := s.BindPerson(ctx, userEmail, signIn1(srcOther, "z-1"), ViaOAuth); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("a former account links to the new person: %v", err)
	}
}

// U9: a "new person" run that another run has taken over does nothing more, and the groups of the former person are cleared.
func TestNewPersonRunsAreTiedToTheirMark(t *testing.T) {
	s, clk := personSvc(t)
	ctx := context.Background()
	mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	if _, _, err := s.changeOwner(ctx, userEmail, nil, func(o *Owner, _ bool) (bool, error) {
		o.Groups, o.SignedIn = []string{"eng"}, s.now()
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindPerson(ctx, userEmail, signIn1(srcAcme, "u-2"), ViaOAuth); !errors.Is(err, ErrAddressReused) {
		t.Fatal(err)
	}
	if err := s.DecisionLive(ctx, userEmail, "x"); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("no run yet: %v", err)
	}
	first, err := s.BeginNewPerson(ctx, userEmail, "admin@acme.com", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginNewPerson(ctx, userEmail, "other@acme.com", time.Time{}); !errors.Is(err, ErrResolving) {
		t.Fatalf("a second run within the window: %v", err)
	}
	clk.Set(clk.Now().Add(resolveWindow + time.Minute)) // the mark is old: another run takes over
	second, err := s.BeginNewPerson(ctx, userEmail, "other@acme.com", time.Time{})
	if err != nil || second == first {
		t.Fatalf("takeover: %q %v", second, err)
	}
	if err := s.DecisionLive(ctx, userEmail, first); !errors.Is(err, ErrResolving) {
		t.Fatalf("the first run is live: %v", err)
	}
	if _, _, err := s.FinishNewPerson(ctx, userEmail, first); !errors.Is(err, ErrResolving) {
		t.Fatalf("the first run finished: %v", err)
	}
	if err := s.DecisionLive(ctx, userEmail, second); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.FinishNewPerson(ctx, userEmail, second); err != nil {
		t.Fatal(err)
	}
	if o := ownerOf(t, s, userEmail); len(o.Groups) != 0 || !o.SignedIn.IsZero() || o.Held != nil {
		t.Fatalf("owner %+v", o)
	}
}

// U5: a key whose person is not the address's person, found when the address is bound for the first time (the earlier binding was
// lost, for example by an erase), is adopted by the new binding.
// Codex round 2: a first bind adopts only legacy keys (no person). A key that already names another person is never
// reassigned to the first binder; the repair deletes that key of another person instead.
func TestFirstBindDoesNotReassignAKeyOfAnotherPerson(t *testing.T) {
	s, _ := personSvc(t)
	ctx := context.Background()
	_, k, err := s.Create(ctx, sessionOf(userEmail, ""), "laptop", ScopeBoth, 90)
	if err != nil {
		t.Fatal(err)
	}
	setKeyPerson(t, s, k.ID, "p-bbbbbbbbbbbbbbbbbbbbbbbb")
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	got, err := s.getKey(ctx, k.ID)
	if err != nil || got.Person != "p-bbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("the key of another person was reassigned at the first bind: %+v %v", got, err)
	}
	// L-2: a sign-in refresh before the repair does not extend that key or give it the current person's groups.
	if err := s.Refresh(ctx, Session{Email: userEmail, Person: p, Groups: []string{"new-group"}, SignedIn: t0.Add(24 * time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	after, err := s.getKey(ctx, k.ID)
	if err != nil || after.Person != got.Person || !after.Until.Equal(got.Until) || !after.SignedIn.Equal(got.SignedIn) || !slices.Equal(after.Groups, got.Groups) {
		t.Fatalf("the refresh changed a key of another person: before %+v, after %+v, %v", got, after, err)
	}
	if _, err := s.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.getKey(ctx, k.ID); !apierrors.IsNotFound(err) {
		t.Fatalf("the key of another person survived the repair: %v", err)
	}
	_ = p
}

// U3: the OAuth API reads the owner record, not the list of held addresses: with the list entry missing (not yet written, or lost),
// a held address is still offered no server, and its agents are not active.
func TestOAuthAPIHeldRecordWithoutListEntry(t *testing.T) {
	a, keys, _ := newOAuthAPI(t, oaServer("crm", true, ""), oaRule("everyone", v1.AccessRuleSpec{AllSignedIn: true, Servers: []v1.ServerAccess{{Name: "crm"}}}))
	keys.PersonKey = testPersonKey
	ctx := context.Background()
	mustBind(t, keys, "alice@acme.com", signIn1(srcAcme, "u-1"))
	if got := serversOf(t, a, "alice@acme.com"); len(got) != 1 {
		t.Fatalf("servers %v", got)
	}
	if _, err := keys.BindPerson(ctx, "alice@acme.com", signIn1(srcAcme, "u-2"), ViaOAuth); !errors.Is(err, ErrAddressReused) {
		t.Fatal(err)
	}
	keys.mu.Lock()
	err := keys.setHeldListed(ctx, "alice@acme.com", false)
	keys.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if l := heldList(t, keys); len(l) != 0 {
		t.Fatalf("held list %v", l)
	}
	if got := serversOf(t, a, "alice@acme.com"); len(got) != 0 {
		t.Fatalf("a held address is offered %v", got)
	}
}

// U2: after a rotation of the session key the hash of an unchanged account is another one. The record still has the account ID, so the
// account is let in and its hash is renewed; another account is still held.
func TestBindSurvivesARotationOfTheSessionKey(t *testing.T) {
	s, _ := personSvc(t)
	ctx := context.Background()
	p := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	old := ownerOf(t, s, userEmail).Identities[0].SubjectHash
	s.PersonKey = PersonIdentityKey([]byte("another-session-key-0123456789ab"))
	if s.subjectHash(srcAcme, "u-1") == old {
		t.Fatal("the key did not change the hash")
	}
	if got := mustBind(t, s, userEmail, signIn1(srcAcme, "u-1")); got != p {
		t.Fatalf("person %q, want %q", got, p)
	}
	if h := ownerOf(t, s, userEmail).Identities[0].SubjectHash; h != s.subjectHash(srcAcme, "u-1") {
		t.Fatalf("the hash was not renewed: %q", h)
	}
	if _, err := s.BindPerson(ctx, userEmail, signIn1(srcAcme, "u-2"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("another account: %v", err)
	}
}

// Codex round 2 MAJOR6: a repair takes over only the same stale run on the same hold: a wrong run ID or a replaced hold
// is refused, and a stale approval does not finish a newer hold.
func TestTakeOverNewPersonRequiresOriginalHoldAndRun(t *testing.T) {
	s, clk := personSvc(t)
	ctx := context.Background()
	mustBind(t, s, userEmail, signIn1(srcAcme, "u-1"))
	if _, err := s.BindPerson(ctx, userEmail, signIn1(srcAcme, "u-2"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatal(err)
	}
	holdAt := ownerOf(t, s, userEmail).Held.At
	first, err := s.BeginNewPerson(ctx, userEmail, "admin@acme.com", holdAt)
	if err != nil {
		t.Fatal(err)
	}
	clk.Set(clk.Now().Add(resolveWindow + time.Minute))
	if _, err := s.TakeOverNewPerson(ctx, userEmail, "wrong-run", holdAt); !errors.Is(err, ErrResolving) {
		t.Fatalf("wrong run ID: %v", err)
	}
	if _, err := s.TakeOverNewPerson(ctx, userEmail, first, holdAt.Add(time.Second)); !errors.Is(err, ErrHoldChanged) {
		t.Fatalf("wrong hold time: %v", err)
	}
	if o := ownerOf(t, s, userEmail); o.Resolving == nil || o.Resolving.ID != first || o.Held == nil {
		t.Fatalf("a refused takeover changed the record: %+v", o)
	}
	second, err := s.TakeOverNewPerson(ctx, userEmail, first, holdAt)
	if err != nil || second == first {
		t.Fatalf("valid takeover: %q %v", second, err)
	}
	if err := s.DecisionLive(ctx, userEmail, second); err != nil {
		t.Fatalf("the new run is not live: %v", err)
	}
	if err := s.DecisionLive(ctx, userEmail, first); !errors.Is(err, ErrResolving) {
		t.Fatalf("the old run is still live: %v", err)
	}
}

// Codex round 2 MAJOR6: a stale "new person" run left on an old hold cannot finish a newer hold opened after it.
func TestStaleDecisionDoesNotFinishANewHold(t *testing.T) {
	f := newPeopleFix(t)
	ctx := context.Background()
	f.hold()
	oldAt := ownerOf(t, f.keys, heldEmail).Held.At
	// a decision on the old hold that stopped more than ten minutes ago
	if _, _, err := f.keys.changeOwner(ctx, heldEmail, nil, func(o *Owner, _ bool) (bool, error) {
		o.Resolving = &PersonResolving{ID: "stale-run", Decision: "new-person", By: "admin@example.com", At: time.Now().Add(-resolveWindow - time.Minute), HoldAt: oldAt}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	// the old hold is refused with not-this-account and a different account holds the address again
	if _, err := f.keys.ResolveNotThisAccount(ctx, heldEmail, "admin@example.com", oldAt); err != nil {
		t.Fatal(err)
	}
	if _, err := f.keys.BindPerson(ctx, heldEmail, signIn1(srcAcme, "u-new-hold"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("new hold: %v", err)
	}
	newAt := ownerOf(t, f.keys, heldEmail).Held.At
	if newAt.Equal(oldAt) {
		t.Fatal("the new hold did not get a new hold time")
	}
	if _, err := f.keys.TakeOverNewPerson(ctx, heldEmail, "stale-run", oldAt); err == nil {
		t.Fatal("a stale run took over the new hold")
	}
	if err := f.people.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	o := ownerOf(t, f.keys, heldEmail)
	if o.Held == nil || o.Resolving != nil {
		t.Fatalf("a stale decision finished or changed the new hold: %+v", o)
	}
}
