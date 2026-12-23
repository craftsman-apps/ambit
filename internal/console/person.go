package console

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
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

// The person of an email address (docs/oauth.md, "One address, one account"). Ambit used to treat a verified email address as the
// person. Now the owner record of the address (keys.go) remembers which identity provider account holds it: a source (the issuer of
// the provider, or dex:<connector> when the connector does not show the provider's account) and the account's ID there (the "sub").
// A sign-in with the known address and another account of the same source is refused and the address is held until an admin decides.
//
// Everything here compares hashes of the account ID. The raw ID is kept only for the admin's list of held addresses, and only until
// an erase clears it; no log line, History event, refusal record or error text holds it.

const (
	// ViaConsole and ViaOAuth say which sign-in a refusal came from.
	ViaConsole = "console-sign-in"
	ViaOAuth   = "oauth-sign-in"

	// AddressReusedText is what a refused sign-in is told, by the console and by ambit-auth.
	AddressReusedText = "Sign-in refused: this email address belonged to another account before. An admin of Ambit must confirm that it now belongs to you."
	// SignInUnavailableText is the answer while the sign-in cannot write (no key Lease, or the record cannot be read).
	SignInUnavailableText = "Sign-in is not available now. Try again in a minute."

	// bootstrapSource is the source of the bootstrap admin (Dex's local connector).
	bootstrapSource = "dex:local"
	// offboardedHeldKey is the key of ConfigMap ambit-offboarded that lists the held addresses.
	offboardedHeldKey = "held"
	// personIdentityLabel derives the key of the account hashes from the console's session key (as AgentRecordKey does for records).
	personIdentityLabel = "ambit person identity v1"
)

var (
	// ErrAddressReused: the sign-in came with another account of the same source than the one the address is bound to. The address is
	// held now. The text is the sentence that the person is told.
	ErrAddressReused = errors.New(AddressReusedText)
	// ErrAddressHeld: the address was held before this sign-in.
	ErrAddressHeld = errors.New(AddressReusedText)
	// ErrSignInAgain is for a session whose person is not the address's current person (keys.go uses it).
	errPersonChanged = fmt.Errorf("%w: Sign in again to make a key", ErrBadInput)
	// ErrHoldChanged: the address was held again (another account, another time) since the admin saw it.
	ErrHoldChanged = errors.New("this address was held again since it was shown to you; reload the held addresses")
	// errFormerAccount: same-person cannot decide a hold by an account of a former person of the address.
	errFormerAccount = fmt.Errorf("%w: this is an account of the address's former person. Choose not-this-account to refuse it, or new-person to give the address to it.", ErrBadInput)
)

var personIDPattern = regexp.MustCompile(`^p-[a-z2-7]{24}$`)

// NormalizeSource removes the trailing slashes of an issuer string (M-1c): an identity provider that writes its issuer with and
// without a trailing slash is one source. A Microsoft Entra v2 issuer is one source independent of the case in which its tenant
// GUID is written (the tenant GUID is case-insensitive). The console's connector map, the console sign-in and the OAuth sign-in
// all pass here.
func NormalizeSource(s string) string {
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	if u, err := url.Parse(s); err == nil && u.Scheme == "https" && strings.EqualFold(u.Host, "login.microsoftonline.com") {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) == 2 && parts[0] != "" && strings.EqualFold(parts[1], "v2.0") {
			return "https://login.microsoftonline.com/" + strings.ToLower(parts[0]) + "/v2.0"
		}
	}
	return s
}

func sameAccount(aSource, aHash, bSource, bHash string) bool {
	return NormalizeSource(aSource) == NormalizeSource(bSource) && aHash == bHash
}

func refusedAccount(o Owner, source, hash string) bool {
	return slices.ContainsFunc(o.Refused, func(a PersonAccount) bool { return sameAccount(a.Source, a.SubjectHash, source, hash) })
}

func accountInPrevious(o Owner, source, hash string) bool {
	return slices.ContainsFunc(o.Previous, func(pv PersonPrevious) bool {
		return slices.ContainsFunc(pv.Accounts, func(a PersonAccount) bool { return sameAccount(a.Source, a.SubjectHash, source, hash) })
	})
}

// PersonIdentity is one identity provider account of a person, one per source.
type PersonIdentity struct {
	Source      string    `json:"source"`
	Subject     string    `json:"subject,omitempty"` // "" after an erase
	SubjectHash string    `json:"subjectHash"`
	First       time.Time `json:"first"`
	Last        time.Time `json:"last"`
}

// PersonHeld is the refused account while the address waits for an admin.
type PersonHeld struct {
	Source      string    `json:"source"`
	Subject     string    `json:"subject,omitempty"`
	SubjectHash string    `json:"subjectHash"`
	At          time.Time `json:"at"`
	Via         string    `json:"via"`
}

// PersonPrevious is a former person of the address.
type PersonPrevious struct {
	Person   string    `json:"person"`
	Until    time.Time `json:"until"`
	By       string    `json:"by"`
	Decision string    `json:"decision"`
	// Accounts are the accounts (source and keyed hash, never the raw ID) that the former person was bound to when the address was given
	// to a new person: a sign-in with one of them does not join the new person through a source that the new person has not used.
	Accounts []PersonAccount `json:"accounts,omitempty"`
}

// PersonAccount is an account as the comparison knows it: the source and the keyed hash of the account ID.
type PersonAccount struct {
	Source      string `json:"source"`
	SubjectHash string `json:"subjectHash"`
}

// PersonResolving marks a "new person" decision that is running; the repair finishes it.
type PersonResolving struct {
	// ID tells the run of a decision from another run of it: a run that stopped for a while cannot finish or repeat a decision that a
	// later run has taken over.
	ID       string    `json:"id,omitempty"`
	Decision string    `json:"decision"`
	By       string    `json:"by"`
	At       time.Time `json:"at"`
	// HoldAt is the hold this run started on: a repair taking the run over requires the same hold still in place.
	HoldAt time.Time `json:"holdAt,omitzero"`
}

// LegacyStampState is the persisted progress of the adoption stamps (M2/M3) for one person. Event is true once the one
// person-bound event with the completed totals was written.
type LegacyStampState struct {
	Person string `json:"person"`
	Keys   int    `json:"keys,omitempty"`
	Agents int    `json:"agents,omitempty"`
	Grants int    `json:"grants,omitempty"`
	Event  bool   `json:"event,omitempty"`
}

// LegacyRetireState is the persisted progress of the retirement (M4) of an address whose binding is not eligible. Event is
// true once the one legacy-retired event with the completed totals was written.
type LegacyRetireState struct {
	Keys   int  `json:"keys,omitempty"`
	Agents int  `json:"agents,omitempty"`
	Grants int  `json:"grants,omitempty"`
	Event  bool `json:"event,omitempty"`
}

// SignInIdentity is the account of a sign-in.
type SignInIdentity struct{ Source, Subject string }

// PersonIdentityKey derives the key of the account hashes from the console's session key.
func PersonIdentityKey(sessionKey []byte) []byte {
	m := hmac.New(sha256.New, sessionKey)
	m.Write([]byte(personIdentityLabel))
	return m.Sum(nil)
}

// SubjectHash is the hex HMAC-SHA256 of source + "\n" + subject. Every comparison of accounts uses it.
func SubjectHash(key []byte, source, subject string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(source + "\n" + subject))
	return hex.EncodeToString(m.Sum(nil))
}

func (s *KeyService) subjectHash(source, subject string) string {
	return SubjectHash(s.PersonKey, source, subject)
}

// newPersonID is "p-" and 24 characters of lower-case base32 (a-z, 2-7) from crypto/rand: 120 bits.
func newPersonID() (string, error) {
	b := make([]byte, 15)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "p-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)), nil
}

// bindAct is what the binding rule decides for a sign-in.
type bindAct int

const (
	actAllow   bindAct = iota // the account is bound and was seen today
	actTouch                  // the account is bound; its last sign-in is older than today
	actLink                   // a new source: the identity is added to the person
	actBind                   // no person yet (or released): a new person
	actHold                   // another account of a known source: refuse and hold
	actHeld                   // held already
	actRefused                // an account an admin said "not this account": refuse without a hold
	actBoot                   // the bootstrap admin with a new account: the identity of its source is replaced
)

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.UTC().Date()
	by, bm, bd := b.UTC().Date()
	return ay == by && am == bm && ad == bd
}

// bindDecision is the binding rule (the table of docs/oauth.md) as a function of the record: it reads nothing else and writes
// nothing. boot is the bootstrap admin of Dex's local connector: bound like everyone, never held.
func bindDecision(o Owner, exists bool, source, subject, hash string, boot bool, now time.Time) bindAct {
	if exists && o.Held != nil && !boot {
		return actHeld
	}
	if !exists || o.Person == "" || o.Released {
		return actBind
	}
	if !boot && refusedAccount(o, source, hash) {
		return actRefused
	}
	source = NormalizeSource(source)
	for _, idn := range o.Identities {
		if NormalizeSource(idn.Source) != source {
			continue
		}
		// The hash is the comparison. A record that still has the account ID in clear (not erased) also matches by it: after a rotation of
		// the session key the hash of an unchanged account is another one, and the write of the touch below stores the new hash.
		same := idn.SubjectHash == hash || (idn.Subject != "" && idn.Subject == subject)
		switch {
		case same && idn.SubjectHash == hash && sameDay(idn.Last, now):
			return actAllow
		case same:
			return actTouch
		case boot:
			return actBoot
		}
		return actHold
	}
	for _, pv := range o.Previous { // an account of a former person of the address does not join the new person through another source
		if slices.ContainsFunc(pv.Accounts, func(a PersonAccount) bool { return sameAccount(a.Source, a.SubjectHash, source, hash) }) {
			return actHold
		}
	}
	return actLink
}

// BindPerson is the one place that binds an address to the identity provider account of a sign-in, for every sign-in path: the
// console sign-in (which also covers `ambit key create`) and the OAuth sign-in through the console API. The caller runs it after
// every other check of the sign-in (signature, issuer, nonce, audience, expiry, verified email, service domain, offboarding list),
// so a sign-in that any of them refuses never binds or holds an address.
//
// It returns the person ID. ErrAddressReused: another account of a known source; the address is held now (the caller records the
// refusal and refuses the sign-in). ErrAddressHeld: held before. ErrNotLeader: the sign-in needs a write and this console does not
// hold the key Lease (the caller answers 503). A sign-in whose account is already bound needs only a read.
func (s *KeyService) BindPerson(ctx context.Context, email string, id SignInIdentity, via string) (string, error) {
	email, ok := identity.CanonicalEmail(email)
	id.Source = NormalizeSource(id.Source)
	if !ok || id.Source == "" || id.Subject == "" { // an identity that cannot be compared is refused, never let through
		return "", ErrBadInput
	}
	if identity.IsService(email) {
		return "", ErrReserved
	}
	hash := s.subjectHash(id.Source, id.Subject)
	boot := id.Source == bootstrapSource && email == BootstrapEmail
	if o, err := s.owner(ctx, email); err == nil && o.Kind == "" {
		switch act := bindDecision(o, true, id.Source, id.Subject, hash, boot, s.now()); act {
		case actAllow:
			return o.Person, nil
		case actHeld:
			return "", ErrAddressHeld
		case actRefused:
			return "", ErrAddressReused
		case actTouch: // the day's first sign-in writes the time; when it cannot be written the sign-in still counts
			p, err := s.bindWrite(ctx, email, id, hash, boot, via)
			if err != nil && !errors.Is(err, ErrAddressReused) && !errors.Is(err, ErrAddressHeld) {
				// a fresh read must still accept the account: a decision may have replaced it since the first read
				if cur, rerr := s.owner(ctx, email); rerr == nil && cur.Kind == "" {
					if a := bindDecision(cur, true, id.Source, id.Subject, hash, boot, s.now()); a == actAllow || a == actTouch {
						slog.Warn("sign-in: the time of the sign-in was not written", "email", email, "err", err)
						return cur.Person, nil
					}
				}
			}
			return p, err
		}
	}
	return s.bindWrite(ctx, email, id, hash, boot, via)
}

// SetOAuthGroups keeps the groups of the person's last OAuth sign-in for the person page. It never touches Groups or SignedIn,
// which the person's keys carry and count their inactivity from.
func (s *KeyService) SetOAuthGroups(ctx context.Context, email, person string, groups []string) error {
	email, ok := identity.CanonicalEmail(email)
	if !ok || person == "" {
		return ErrBadInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	_, _, err = s.changeOwner(ctx, email, nil, func(o *Owner, exists bool) (bool, error) {
		if !exists || o.Person != person || o.Released || o.Offboarded || o.Held != nil {
			return false, nil
		}
		o.OAuthGroups, o.OAuthSignedIn = groups, s.now()
		return true, nil
	})
	return err
}

// bindWrite runs the rule under the key lock and inside the leadership term, and writes what it decides.
func (s *KeyService) bindWrite(ctx context.Context, email string, id SignInIdentity, hash string, boot bool, via string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return "", err
	}
	defer cancel()
	now := s.now()
	heldAt := s.exactNow()
	mig, err := s.ensureMigration(ctx) // an unreadable migration record refuses the sign-in (fail closed)
	if err != nil {
		return "", err
	}
	var act bindAct
	var first bool
	var former string
	o, _, err := s.changeOwner(ctx, email, errOwnerUnlabelled, func(o *Owner, exists bool) (bool, error) {
		act = bindDecision(*o, exists, id.Source, id.Subject, hash, boot, now)
		switch act {
		case actBind:
			person, err := newPersonID()
			if err != nil {
				return false, err
			}
			first = o.Person == "" && !o.Released
			former = o.Person
			if former != "" {
				prev := PersonPrevious{Person: former, Until: now, By: "scim", Decision: "released"}
				for _, idn := range o.Identities {
					prev.Accounts = append(prev.Accounts, PersonAccount{Source: idn.Source, SubjectHash: idn.SubjectHash})
				}
				o.Previous = append(o.Previous, prev)
			}
			if !first { // the groups of the former person are not the new person's: the next sign-in writes them
				o.Groups, o.SignedIn, o.OAuthGroups, o.OAuthSignedIn = nil, time.Time{}, nil, time.Time{}
			}
			o.Person, o.Generation, o.BoundAt, o.Released, o.Held, o.Resolving = person, o.Generation+1, now, false, nil, nil
			o.Identities = []PersonIdentity{{Source: NormalizeSource(id.Source), Subject: id.Subject, SubjectHash: hash, First: now, Last: now}}
			// Adoption eligibility is fixed at the bind: only a first bind (not after released or "a new person") inside the
			// 30-day window may stamp legacy objects, and only for this person. The hourly M3 repair and retirement use it.
			if first && now.Before(mig.WindowEnd) {
				o.AdoptPerson = person
				o.LegacyStamp = &LegacyStampState{Person: person}
			} else {
				o.AdoptPerson, o.LegacyStamp = "", nil
			}
			o.LegacyRetire = nil
		case actLink:
			o.Identities = append(o.Identities, PersonIdentity{Source: NormalizeSource(id.Source), Subject: id.Subject, SubjectHash: hash, First: now, Last: now})
		case actTouch, actBoot:
			for i := range o.Identities {
				if NormalizeSource(o.Identities[i].Source) != NormalizeSource(id.Source) {
					continue
				}
				o.Identities[i].Source = NormalizeSource(id.Source)
				if act == actBoot { // the chart gave the bootstrap admin a new userID: it replaces the identity of its source
					o.Identities[i].Subject = id.Subject
				}
				o.Identities[i].SubjectHash = hash // the same account under a new key (rotation of the session key): the hash is renewed
				o.Identities[i].Last = now
			}
		case actHold:
			o.Held = &PersonHeld{Source: id.Source, Subject: id.Subject, SubjectHash: hash, At: heldAt, Via: via}
		default: // actAllow, actHeld: nothing to write
			return false, nil
		}
		return true, nil
	})
	if err != nil {
		return "", err
	}
	switch act {
	case actBind:
		// M2: only the first bind (never after released or "a new person"), and only inside the 30-day window. After the window a
		// bind stamps nothing (no adoption).
		if o.AdoptPerson == o.Person {
			if err := s.stampAll(ctx, email, o.Person); err != nil {
				slog.Error("person bind: some legacy objects were not stamped; the hourly repair finishes it", "email", email, "err", err)
			}
		} else {
			s.emitPersonBound(ctx, email, o.Person, 0, 0, 0)
		}
	case actLink:
		s.event(ctx, consoleActor, "person-linked", "", email, fmt.Sprintf("person=%s source=%s", o.Person, id.Source))
	case actHold:
		s.holdAddress(ctx, o, via)
		return "", ErrAddressReused
	case actHeld:
		return "", ErrAddressHeld
	case actRefused:
		return "", ErrAddressReused
	}
	return o.Person, nil
}

// holdListRetryWindow and holdListRetryStep are the retry of the key held write at a hold (L-3/R1: about 30 seconds); tests shorten them.
var holdListRetryWindow, holdListRetryStep = 30 * time.Second, time.Second

// holdAddress does what a hold stops: it lists the address (the gateway, ambit-auth, key creation, the OAuth API and capture read
// the list), ends the console sessions of the address, and writes the History event. The record already says held. Call it holding s.mu.
func (s *KeyService) holdAddress(ctx context.Context, o Owner, via string) {
	err := s.setHeldListed(ctx, o.Email, true)
	for deadline := time.Now().Add(holdListRetryWindow); err != nil && time.Now().Before(deadline) && ctx.Err() == nil; {
		select {
		case <-ctx.Done():
		case <-time.After(holdListRetryStep):
			err = s.setHeldListed(ctx, o.Email, true)
		}
	}
	if err != nil {
		slog.Error("held address: the list of held addresses was not written; the fast repair writes it", "email", o.Email, "err", err)
	}
	s.stopWork.Store(true) // the leader's fast loop runs repairHeld within seconds
	if s.Sessions != nil {
		s.Sessions.RevokeUser(o.Email)
	}
	source := ""
	if o.Held != nil {
		source = o.Held.Source
	}
	s.event(ctx, consoleActor, "address-held", "", o.Email, fmt.Sprintf("person=%s source=%s via=%s", o.Person, source, via))
}

// stampKeys writes person into the legacy keys of the address (those with no person); it returns how many it stamped. A key that
// names another person is never adopted.
func (s *KeyService) stampKeys(ctx context.Context, email, person string, stamped func() error) (int, error) {
	keys, err := s.list(ctx, email)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, k := range keys {
		if k.Person != "" {
			continue // only a legacy key (no person) is adopted; a key that already names a person is never reassigned
		}
		op, err := s.changeKey(ctx, k.ID, func(cur *Key) (keyOp, error) {
			if cur.Person != "" {
				return keyKeep, nil
			}
			cur.Person = person
			return keyUpdate, nil
		}, "", consoleActor)
		switch {
		case apierrors.IsNotFound(err):
		case err != nil:
			errs = append(errs, err)
		case op == keyUpdate:
			n++
			if stamped != nil {
				if err := stamped(); err != nil {
					errs = append(errs, err)
				}
			}
		}
	}
	return n, errors.Join(errs...)
}

// CurrentPerson is the person ID that holds the address now ("" when it is not bound), and whether the address is held.
func (s *KeyService) CurrentPerson(ctx context.Context, email string) (person string, held bool, err error) {
	email, ok := identity.CanonicalEmail(email)
	if !ok {
		return "", false, ErrBadInput
	}
	o, err := s.owner(ctx, email)
	switch {
	case apierrors.IsNotFound(err):
		return "", false, nil
	case err != nil:
		return "", false, err
	}
	return o.Person, o.Held != nil, nil
}

// agentOwnerPerson is CurrentPerson for an agent: a held, released or offboarded person record has no current person
// (the ownerPersonOf rule), and usable is false so a legacy agent does not match it either. Service-account records and
// group owners are not person records and keep their current person ("" unless set). A missing record counts as an
// unbound address (usable true, person ""). An unreadable record is an error (fail closed).
func (s *KeyService) agentOwnerPerson(ctx context.Context, email string) (person string, held, usable bool, err error) {
	if strings.HasPrefix(email, "group:") {
		return "", false, true, nil
	}
	email, ok := identity.CanonicalEmail(email)
	if !ok {
		return "", false, false, ErrBadInput
	}
	o, err := s.owner(ctx, email)
	switch {
	case apierrors.IsNotFound(err):
		return "", false, true, nil
	case err != nil:
		return "", false, false, err
	}
	held = o.Held != nil
	if o.Kind == "" && (held || o.Released || o.Offboarded) {
		return "", held, false, nil
	}
	return o.Person, held, true, nil
}

// readHeldList reads the held addresses (canonical emails) of ambit-offboarded. A missing ConfigMap holds nobody; an unreadable
// list is an error (fail closed).
func readHeldList(cm *corev1.ConfigMap) ([]string, error) {
	raw := cm.Data[offboardedHeldKey]
	if raw == "" {
		return nil, nil
	}
	var l []string
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		return nil, fmt.Errorf("%s: data.%s: %w", OffboardedConfigMap, offboardedHeldKey, err)
	}
	if l == nil { // an explicit null is not a list (the controller keeps its last good list for it too)
		return nil, fmt.Errorf("%s: data.%s: null is not a JSON list of email addresses", OffboardedConfigMap, offboardedHeldKey)
	}
	var out []string
	for _, e := range l {
		if c, ok := identity.CanonicalEmail(e); ok {
			out = append(out, c)
		}
	}
	return out, nil
}

// setHeldListed adds or removes the address in key held of ConfigMap ambit-offboarded, version-checked and retried on conflict.
// Only the console writes it (like SCIM.setBlocked writes emails); the other keys of the ConfigMap stay as they are.
func (s *KeyService) setHeldListed(ctx context.Context, email string, listed bool) error {
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var cm corev1.ConfigMap
		err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: OffboardedConfigMap}, &cm)
		create := apierrors.IsNotFound(err)
		if err != nil && !create {
			return err
		}
		if create {
			if !listed {
				return nil
			}
			cm = corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: s.Namespace,
				Labels: map[string]string{"app.kubernetes.io/managed-by": "ambit-console"}}}
		}
		cur, err := readHeldList(&cm) // an unreadable list is never replaced
		if err != nil {
			return err
		}
		has := slices.Contains(cur, email)
		if has == listed {
			return nil
		}
		next := slices.DeleteFunc(slices.Clone(cur), func(e string) bool { return e == email })
		if listed {
			next = append(next, email)
		}
		sort.Strings(next)
		b, _ := json.Marshal(nonNil(next))
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		cm.Data[offboardedHeldKey] = string(b)
		if create {
			if err := s.Client.Create(ctx, &cm); apierrors.IsAlreadyExists(err) {
				return apierrors.NewConflict(corev1.Resource("configmaps"), cm.Name, err)
			} else {
				return err
			}
		}
		return s.Client.Update(ctx, &cm)
	})
}

// repairHeld makes the list of held addresses agree with the records: an address whose record is held is listed (a hold whose list
// write failed), and an address that is listed but whose record is not held is removed (a decision whose last step failed). A list
// with an address that has no readable record stays as it is: an admin edited it. Call it holding s.mu.
func (s *KeyService) repairHeld(ctx context.Context) error {
	var cm corev1.ConfigMap
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: OffboardedConfigMap}, &cm); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	listed, err := readHeldList(&cm)
	if err != nil {
		return err
	}
	var errs []error
	owners, err := s.ownerRecords(ctx)
	if err != nil {
		return err
	}
	for _, o := range owners {
		isListed := slices.Contains(listed, o.Email)
		switch {
		case o.Held != nil && !isListed:
			errs = append(errs, s.setHeldListed(ctx, o.Email, true))
		case o.Held == nil && o.Resolving == nil && isListed && o.Person != "":
			errs = append(errs, s.setHeldListed(ctx, o.Email, false))
		}
	}
	return errors.Join(errs...)
}

// ownerRecords lists every readable owner record of a person (service accounts are left out).
func (s *KeyService) ownerRecords(ctx context.Context) ([]Owner, error) {
	var l corev1.SecretList
	if err := s.Client.List(ctx, &l, client.InNamespace(s.Namespace), client.MatchingLabels{ownerRecordLabel: "true"}); err != nil {
		return nil, err
	}
	var out []Owner
	for i := range l.Items {
		if o, err := OwnerFromSecret(&l.Items[i]); err == nil && !o.service() {
			out = append(out, o)
		}
	}
	return out, nil
}

// resolveWindow is how long a "new person" decision counts as running: a second decision on the address is refused (409) until the
// first one has finished or this time has passed; the repair then finishes it.
const resolveWindow = 10 * time.Minute

var (
	// ErrNotHeld: the address is not held (no record, or the record has no hold).
	ErrNotHeld = errors.New("this address is not held")
	// ErrResolving: a decision on the address is running.
	ErrResolving = errors.New("a decision on this address is running; wait for it to finish")
)

// ResolveSame is the decision "the same person": the refused account replaces the known account of its source; the person ID stays;
// the hold ends. It returns the person ID. Safe to repeat: an address that is not held answers ErrNotHeld.
func (s *KeyService) ResolveSame(ctx context.Context, email, by string, holdAt time.Time) (string, error) {
	return s.ResolveSameOf(ctx, email, by, "", holdAt)
}

// ResolveSameOf is ResolveSame for a hold of the given source only ("": any): a decision that an admin made for the holds they saw
// does not decide another hold of the address that was opened since.
func (s *KeyService) ResolveSameOf(ctx context.Context, email, by, source string, holdAt time.Time) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return "", err
	}
	defer cancel()
	return s.resolveSameLocked(ctx, email, by, "same-person", source, holdAt)
}

func (s *KeyService) resolveSameLocked(ctx context.Context, email, by, decision, source string, holdAt time.Time) (string, error) {
	email, ok := identity.CanonicalEmail(email)
	if !ok {
		return "", ErrBadInput
	}
	now := s.now()
	o, _, err := s.changeOwner(ctx, email, nil, func(o *Owner, exists bool) (bool, error) {
		switch {
		case !exists || o.Held == nil:
			return false, ErrNotHeld
		case o.Resolving != nil && now.Sub(o.Resolving.At) < resolveWindow:
			return false, ErrResolving
		case source != "" && NormalizeSource(o.Held.Source) != NormalizeSource(source):
			return false, ErrNotHeld // another hold than the one that was decided
		case !holdAt.IsZero() && !o.Held.At.Equal(holdAt):
			return false, ErrHoldChanged
		case accountInPrevious(*o, o.Held.Source, o.Held.SubjectHash):
			return false, errFormerAccount
		}
		h := o.Held
		replaced := false
		for i := range o.Identities {
			if NormalizeSource(o.Identities[i].Source) == NormalizeSource(h.Source) {
				o.Identities[i].Source = NormalizeSource(h.Source)
				o.Identities[i].Subject, o.Identities[i].SubjectHash, o.Identities[i].Last = h.Subject, h.SubjectHash, now
				replaced = true
			}
		}
		if !replaced {
			o.Identities = append(o.Identities, PersonIdentity{Source: NormalizeSource(h.Source), Subject: h.Subject, SubjectHash: h.SubjectHash, First: now, Last: now})
		}
		o.Held, o.Resolving = nil, nil
		return true, nil
	})
	if err != nil {
		return "", err
	}
	if err := s.setHeldListed(ctx, email, false); err != nil {
		slog.Error("decision: the address stays in the list of held addresses; the hourly repair removes it", "email", email, "err", err)
	}
	s.event(ctx, by, "person-resolved", "", email, fmt.Sprintf("person=%s decision=%s", o.Person, decision))
	return o.Person, nil
}

// ResolveNotThisAccount is the decision "not this account" (M-2): the hold ends, the person and its identities stay, and the
// refused account's keyed hash is kept in the address's list of refused accounts. Its next sign-in is refused without a new hold
// and without ending the person's sessions again. Safe to repeat: an address that is not held answers ErrNotHeld.
func (s *KeyService) ResolveNotThisAccount(ctx context.Context, email, by string, holdAt time.Time) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return "", err
	}
	defer cancel()
	email, ok := identity.CanonicalEmail(email)
	if !ok {
		return "", ErrBadInput
	}
	now := s.now()
	o, _, err := s.changeOwner(ctx, email, nil, func(o *Owner, exists bool) (bool, error) {
		switch {
		case !exists || o.Held == nil:
			return false, ErrNotHeld
		case o.Resolving != nil && now.Sub(o.Resolving.At) < resolveWindow:
			return false, ErrResolving
		case !holdAt.IsZero() && !o.Held.At.Equal(holdAt):
			return false, ErrHoldChanged
		}
		h := o.Held
		a := PersonAccount{Source: NormalizeSource(h.Source), SubjectHash: h.SubjectHash}
		if !slices.ContainsFunc(o.Refused, func(cur PersonAccount) bool {
			return sameAccount(cur.Source, cur.SubjectHash, a.Source, a.SubjectHash)
		}) {
			o.Refused = append(o.Refused, a)
		}
		o.Held, o.Resolving = nil, nil
		return true, nil
	})
	if err != nil {
		return "", err
	}
	if err := s.setHeldListed(ctx, email, false); err != nil {
		slog.Error("decision: the address stays in the list of held addresses; the hourly repair removes it", "email", email, "err", err)
	}
	s.event(ctx, by, "person-resolved", "", email, fmt.Sprintf("person=%s decision=not-this-account", o.Person))
	return o.Person, nil
}

// BeginNewPerson marks the address as being decided ("resolving") and returns the ID of this run. The address must be held. A
// decision that was marked more than resolveWindow ago (a run that did not finish) is taken over by this one; the earlier run
// cannot do a step after that (Live), and cannot finish the decision (FinishNewPerson).
func (s *KeyService) BeginNewPerson(ctx context.Context, email, by string, holdAt time.Time) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return "", err
	}
	defer cancel()
	email, ok := identity.CanonicalEmail(email)
	if !ok {
		return "", ErrBadInput
	}
	id, err := newPersonID()
	if err != nil {
		return "", err
	}
	now := s.now()
	_, _, err = s.changeOwner(ctx, email, nil, func(o *Owner, exists bool) (bool, error) {
		switch {
		case !exists || o.Held == nil:
			return false, ErrNotHeld
		case o.Resolving != nil && now.Sub(o.Resolving.At) < resolveWindow:
			return false, ErrResolving
		case !holdAt.IsZero() && !o.Held.At.Equal(holdAt):
			return false, ErrHoldChanged
		}
		o.Resolving = &PersonResolving{ID: id, Decision: "new-person", By: by, At: now, HoldAt: o.Held.At}
		return true, nil
	})
	return id, err
}

// TakeOverNewPerson replaces the stale "new person" run oldID on the same hold with a new run. A repair uses it: a decision
// approval is for the hold it was made on, never for a hold that replaced it while the repair was starting.
func (s *KeyService) TakeOverNewPerson(ctx context.Context, email, oldID string, holdAt time.Time) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return "", err
	}
	defer cancel()
	email, ok := identity.CanonicalEmail(email)
	if !ok {
		return "", ErrBadInput
	}
	id, err := newPersonID()
	if err != nil {
		return "", err
	}
	now := s.now()
	_, _, err = s.changeOwner(ctx, email, nil, func(o *Owner, exists bool) (bool, error) {
		switch {
		case !exists || o.Held == nil:
			return false, ErrNotHeld
		case o.Resolving == nil || o.Resolving.ID != oldID || o.Resolving.Decision != "new-person":
			return false, ErrResolving
		case now.Sub(o.Resolving.At) < resolveWindow:
			return false, ErrResolving // not stale: the run is still going
		case !holdAt.IsZero() && !o.Held.At.Equal(holdAt):
			return false, ErrHoldChanged
		case !o.Resolving.HoldAt.Equal(o.Held.At):
			return false, ErrHoldChanged // the run was for another hold that has since been replaced
		}
		o.Resolving = &PersonResolving{ID: id, Decision: "new-person", By: o.Resolving.By, At: now, HoldAt: o.Held.At}
		return true, nil
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// DecisionLive says whether run id of a "new person" decision is still the one that holds the address: the address is held and
// marked with this run. A run checks it before each step that deletes something, so a run that stopped for a while does nothing to
// what a later run, or the new person, has made since.
func (s *KeyService) DecisionLive(ctx context.Context, email, id string) error {
	email, ok := identity.CanonicalEmail(email)
	if !ok {
		return ErrBadInput
	}
	o, err := s.owner(ctx, email)
	switch {
	case apierrors.IsNotFound(err):
		return ErrNotHeld
	case err != nil:
		return err
	case o.Held == nil || o.Resolving == nil:
		return ErrNotHeld
	case o.Resolving.ID != id:
		return ErrResolving
	}
	return nil
}

// FinishNewPerson is steps 3 and 4 of "a new person", in one write: a new person ID, generation + 1, the refused account as the
// only identity, the former person ID in previous, and the hold ends. The caller has completed the offboarding of the former person
// (step 1) and ended the capture windows (step 2). Safe to repeat: an address that is not being decided answers ErrNotHeld.
func (s *KeyService) FinishNewPerson(ctx context.Context, email, id string) (former, person string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel, err := s.opCtx(ctx)
	if err != nil {
		return "", "", err
	}
	defer cancel()
	now := s.now()
	var by string
	o, _, err := s.changeOwner(ctx, email, nil, func(o *Owner, exists bool) (bool, error) {
		if !exists || o.Held == nil || o.Resolving == nil {
			return false, ErrNotHeld
		}
		if o.Resolving.ID != id { // another run of the decision has taken over
			return false, ErrResolving
		}
		newID, err := newPersonID()
		if err != nil {
			return false, err
		}
		by, former = o.Resolving.By, o.Person
		prev := PersonPrevious{Person: o.Person, Until: now, By: by, Decision: "new-person"}
		for _, idn := range o.Identities {
			prev.Accounts = append(prev.Accounts, PersonAccount{Source: idn.Source, SubjectHash: idn.SubjectHash})
		}
		o.Previous = append(o.Previous, prev)
		h := o.Held
		o.Person, o.Generation, o.BoundAt = newID, o.Generation+1, now
		o.Groups, o.SignedIn, o.OAuthGroups, o.OAuthSignedIn = nil, time.Time{}, nil, time.Time{} // the groups of the former person are not the new person's: the next sign-in writes them
		o.Identities = []PersonIdentity{{Source: NormalizeSource(h.Source), Subject: h.Subject, SubjectHash: h.SubjectHash, First: now, Last: now}}
		o.Held, o.Resolving, o.Released = nil, nil, false
		o.AdoptPerson, o.LegacyStamp, o.LegacyRetire = "", nil, nil // a new person adopts nothing
		return true, nil
	})
	if err != nil {
		return "", "", err
	}
	if err := s.setHeldListed(ctx, email, false); err != nil {
		slog.Error("decision: the address stays in the list of held addresses; the hourly repair removes it", "email", email, "err", err)
	}
	s.event(ctx, by, "person-resolved", "", email, fmt.Sprintf("former=%s person=%s decision=new-person", former, o.Person))
	return former, o.Person, nil
}

// PersonAt is one person of an email address and the period in which they held it. Since is zero for the first person of the
// address; Until is zero for the current person (it holds the address until now). Subjects are the raw account IDs still
// kept in the record for that person (current person only; empty after an erase), never serialized.
type PersonAt struct {
	Person   string
	Since    time.Time
	Until    time.Time
	Current  bool
	Subjects []string `json:"-"`
}

// personsOf lists every person of an owner record, oldest first, with each period.
func personsOf(o Owner) []PersonAt {
	out := []PersonAt{}
	var since time.Time
	for _, pv := range o.Previous {
		out = append(out, PersonAt{Person: pv.Person, Since: since, Until: pv.Until})
		since = pv.Until
	}
	if o.Person != "" {
		p := PersonAt{Person: o.Person, Since: since, Current: true}
		for _, idn := range o.Identities {
			if idn.Subject != "" {
				p.Subjects = append(p.Subjects, idn.Subject)
			}
		}
		out = append(out, p)
	}
	return out
}

// PeopleAt returns the persons of an address (oldest first), or none when the address has no readable person record.
func (s *KeyService) PeopleAt(ctx context.Context, email string) ([]PersonAt, error) {
	c, ok := identity.CanonicalEmail(email)
	if !ok {
		return nil, nil
	}
	o, err := s.owner(ctx, c)
	switch {
	case apierrors.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, err
	}
	if o.Kind != "" {
		return nil, nil
	}
	return personsOf(o), nil
}

// ClearErasedSubject removes the raw identity provider account IDs (subject) after an erasure (owner decision D6 B): from
// every identity when person is the current person, and from a held-address dialog when the held account is one of that
// person's current or previous accounts (the keyed SubjectHash stays, so reuse detection and the dialog still work). Of the
// current person it also removes the groups and times of their sign-ins (their keys keep their own copy) and ends the console
// sessions of the address: with no sign-in time in the record, an older session could write its groups there again. It is
// safe to repeat. It does not wait for the key Lease: an erasure may reach any console replica; the owner record write is
// version-checked and fenced by admission (only the console writes owner records).
func (s *KeyService) ClearErasedSubject(ctx context.Context, email, person string) error {
	email, ok := identity.CanonicalEmail(email)
	if !ok || person == "" {
		return ErrBadInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkDecisionFence(ctx); err != nil {
		return err
	}
	_, _, err := s.changeOwner(ctx, email, nil, func(o *Owner, exists bool) (bool, error) {
		if !exists || o.Kind != "" {
			return false, nil
		}
		changed := false
		if o.Person == person {
			if s.Sessions != nil { // before the write, so that no request of an older session comes after it
				s.Sessions.RevokeUser(email)
			}
			if !o.SignedIn.IsZero() || !o.OAuthSignedIn.IsZero() || len(o.Groups) > 0 {
				o.Groups, o.SignedIn, o.OAuthGroups, o.OAuthSignedIn, changed = nil, time.Time{}, nil, time.Time{}, true
			}
			for i := range o.Identities {
				if o.Identities[i].Subject != "" {
					o.Identities[i].Subject = ""
					changed = true
				}
			}
		}
		if o.Held != nil && o.Held.Subject != "" {
			matches := false
			if o.Person == person {
				for _, idn := range o.Identities {
					if idn.SubjectHash == o.Held.SubjectHash {
						matches = true
						break
					}
				}
			}
			if !matches {
				for _, pv := range o.Previous {
					if pv.Person != person {
						continue
					}
					for _, a := range pv.Accounts {
						if a.SubjectHash == o.Held.SubjectHash {
							matches = true
							break
						}
					}
				}
			}
			if matches {
				o.Held.Subject = ""
				changed = true
			}
		}
		return changed, nil
	})
	return err
}

// HeldOwners returns the owner records that are held, by address.
func (s *KeyService) HeldOwners(ctx context.Context) ([]Owner, error) {
	all, err := s.ownerRecords(ctx)
	if err != nil {
		return nil, err
	}
	out := slices.DeleteFunc(all, func(o Owner) bool { return o.Held == nil })
	slices.SortFunc(out, func(a, b Owner) int { return strings.Compare(a.Email, b.Email) })
	return out, nil
}

// StaleResolving returns the held addresses whose "new person" decision was marked more than resolveWindow ago and not finished.
func (s *KeyService) StaleResolving(ctx context.Context) ([]Owner, error) {
	held, err := s.HeldOwners(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	return slices.DeleteFunc(held, func(o Owner) bool { return o.Resolving == nil || now.Sub(o.Resolving.At) < resolveWindow }), nil
}
