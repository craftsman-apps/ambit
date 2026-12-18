package console

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Grant is one user's authorisation for one Connection: the tokens the provider issued to them.
type Grant struct {
	Email string `json:"email"`
	// Person is the person ID of the grant's owner when it was connected ("" for a grant made before 0.9.0 that no sign-in has
	// stamped yet, legacy).
	Person       string    `json:"person,omitempty"`
	Connection   string    `json:"connection"`
	AccessToken  string    `json:"accessToken"`
	RefreshToken string    `json:"refreshToken,omitempty"`
	Expiry       time.Time `json:"expiry"`
	// Resource and ServerURL are what the tokens were issued for; empty for grants from before them.
	Resource  string `json:"resource,omitempty"`
	ServerURL string `json:"serverURL,omitempty"`
	// State is "connected" or "broken" (a refresh failed; the user must reconnect).
	State       string    `json:"state"`
	Error       string    `json:"error,omitempty"`
	ConnectedAt time.Time `json:"connectedAt"`
	CheckedAt   time.Time `json:"checkedAt"`
	// ToolReaderFor lists the Servers (by UID) whose tools this user agreed to have read with this grant.
	// A new grant (reconnect) starts empty, which ends the consent.
	ToolReaderFor []string `json:"toolReaderFor,omitempty"`
	// Revision identifies this stored version of the grant: every Put writes a new random one, so a reader can tell
	// a reconnect or renewal from the grant it read.
	Revision string `json:"revision,omitempty"`
}

const (
	grantConnectedState = "connected"
	grantBrokenState    = "broken"
	grantUserLabel      = "ambitproject.dev/user"
	grantConnLabel      = "ambitproject.dev/connection"
)

// GrantStore keeps each grant in its own Secret in a namespace that holds nothing else, so the
// console's Secret rights there cannot reach other Secrets. The payload is also sealed with
// AES-256-GCM, so a copy of the Secret without the console's key reveals nothing.
// ponytail: one Secret per grant is fine to tens of thousands of grants; move to PostgreSQL beyond.
type GrantStore struct {
	Client    client.Client
	Namespace string
	Key       []byte // 32 bytes, from ambit-console-keys
}

// userHash names a user in labels and object names without putting their email there.
func userHash(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(email)))
	return hex.EncodeToString(sum[:])[:32]
}

func grantName(email, conn string) string { return "grant-" + conn + "-" + userHash(email) }

func (s *GrantStore) seal(plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(s.Key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, nil), nil
}

func (s *GrantStore) open(sealed []byte) ([]byte, error) {
	block, err := aes.NewCipher(s.Key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, errors.New("grant: sealed data too short")
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], nil)
}

func (s *GrantStore) decode(sec *corev1.Secret) (*Grant, error) {
	plain, err := s.open(sec.Data["grant"])
	if err != nil {
		return nil, fmt.Errorf("grant %s: %w", sec.Name, err)
	}
	var g Grant
	return &g, json.Unmarshal(plain, &g)
}

// Get returns the grant for person, or nil when the user has not connected this app or the grant belongs to another person.
// A legacy grant (person "") counts for the address's bound person only while the migration window is open (person is the
// address's bound person).
func (s *GrantStore) Get(ctx context.Context, email, conn, person string, windowOpen bool) (*Grant, error) {
	g, err := s.GetAny(ctx, email, conn)
	if err != nil || g == nil || !grantMatches(g, person, windowOpen) {
		return nil, err
	}
	return g, nil
}

func grantMatches(g *Grant, person string, windowOpen bool) bool {
	if g.Person != "" {
		return g.Person == person
	}
	return windowOpen
}

// GetAny returns the grant of the address regardless of its person (offboarding, repair, renewal and tests of the store).
func (s *GrantStore) GetAny(ctx context.Context, email, conn string) (*Grant, error) {
	var sec corev1.Secret
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: grantName(email, conn)}, &sec); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return s.decode(&sec)
}

// Put creates or replaces the grant.
func (s *GrantStore) Put(ctx context.Context, g *Grant) error {
	g.Revision = randomString()
	plain, err := json.Marshal(g)
	if err != nil {
		return err
	}
	sealed, err := s.seal(plain)
	if err != nil {
		return err
	}
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: grantName(g.Email, g.Connection), Namespace: s.Namespace,
			Labels: map[string]string{grantUserLabel: userHash(g.Email), grantConnLabel: g.Connection, "app.kubernetes.io/managed-by": "ambit-console"}},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{"grant": sealed},
	}
	err = s.Client.Create(ctx, sec)
	if apierrors.IsAlreadyExists(err) {
		var cur corev1.Secret
		if err := s.Client.Get(ctx, client.ObjectKeyFromObject(sec), &cur); err != nil {
			return err
		}
		cur.Data = sec.Data
		return s.Client.Update(ctx, &cur)
	}
	return err
}

func (s *GrantStore) Delete(ctx context.Context, email, conn string) error {
	err := s.Client.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: s.Namespace, Name: grantName(email, conn)}})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

// repairGrantsLocked deletes app connections that no longer belong to the address's current person (another person's
// grant), revokes them at the provider when the feature is on, and records a History event. A legacy grant (person "") of a
// bound address after the window no longer counts for anyone and is revoked too; legacy grants of unbound addresses are
// M4's (retireLegacyLocked). Call it holding s.mu.
func (s *KeyService) repairGrantsLocked(ctx context.Context, windowOpen, retired bool) error {
	st := s.grantStore()
	if st == nil {
		return nil
	}
	all, err := st.ListAny(ctx, "")
	if err != nil {
		return err
	}
	var errs []error
	for _, g := range all {
		o, err := s.owner(ctx, g.Email)
		ownerPerson, adoptPerson := "", ""
		eligible := false
		switch {
		case apierrors.IsNotFound(err), errors.Is(err, errBadOwner), errors.Is(err, errOwnerUnlabelled):
		case err != nil:
			errs = append(errs, err)
			continue
		default:
			if o.service() {
				continue
			}
			ownerPerson, adoptPerson = o.Person, o.AdoptPerson
			eligible = o.Kind == "" && !o.Released && !o.Offboarded
		}
		legacyOK := windowOpen && eligible && ownerPerson != "" && adoptPerson == ownerPerson
		mismatch := g.Person != "" && g.Person != ownerPerson
		// Legacy grants belong to M4 until it finishes: the ordinary grant repair must not revoke an eligible grant whose
		// stamp failed at the cutoff (or a legacy grant of a replacement person before M4 runs).
		legacyStale := g.Person == "" && !legacyOK && retired
		if !mismatch && !legacyStale {
			continue // unbound legacy grants are M4's until retirement
		}
		deleted := false
		var derr error
		if s.Conns != nil {
			_, deleted, derr = s.Conns.revokeMatching(ctx, g, func(curG *Grant) bool {
				if mismatch {
					return curG.Person != "" && curG.Person != ownerPerson
				}
				return curG.Person == "" && legacyStale
			})
		} else {
			derr = st.Delete(ctx, g.Email, g.Connection)
			deleted = derr == nil
		}
		if derr != nil {
			errs = append(errs, derr)
			continue
		}
		if !deleted {
			continue // changed meanwhile: the next repair looks at it again
		}
		reason := "person-changed"
		if legacyStale {
			reason = "legacy-window-ended"
		}
		person := g.Person
		if person == "" {
			person = ownerPerson
		}
		s.event(ctx, consoleActor, "grant-person-delete", "", g.Email, "connection="+g.Connection+" reason="+reason+" person="+person)
	}
	return errors.Join(errs...)
}

// List returns the grants of one address that count for person: the grants of that person, and legacy grants (person "")
// while the migration window is open. A grant of another person is treated as no grant.
func (s *GrantStore) List(ctx context.Context, email, person string, windowOpen bool) ([]*Grant, error) {
	all, err := s.ListAny(ctx, email)
	if err != nil {
		return nil, err
	}
	out := make([]*Grant, 0, len(all))
	for _, g := range all {
		if grantMatches(g, person, windowOpen) {
			out = append(out, g)
		}
	}
	return out, nil
}

// ListAny returns every grant of one address, or of everyone when email is empty, regardless of person (repair,
// offboarding, checks and tests).
func (s *GrantStore) ListAny(ctx context.Context, email string) ([]*Grant, error) {
	opts := []client.ListOption{client.InNamespace(s.Namespace), client.HasLabels{grantConnLabel}}
	if email != "" {
		opts = append(opts, client.MatchingLabels{grantUserLabel: userHash(email)})
	}
	var l corev1.SecretList
	if err := s.Client.List(ctx, &l, opts...); err != nil {
		return nil, err
	}
	out := make([]*Grant, 0, len(l.Items))
	for i := range l.Items {
		g, err := s.decode(&l.Items[i])
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}
