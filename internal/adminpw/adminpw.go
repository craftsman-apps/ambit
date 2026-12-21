// Package adminpw holds the bootstrap admin's password rules in one place, for the console and the CLI: the password
// is made and shown once by the CLI; the cluster keeps only a salted, iterated bcrypt hash of it (Secret ambit-initial-admin,
// key hash). No code path stores or compares a plain password.
package adminpw

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"time"

	"golang.org/x/crypto/bcrypt"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

const (
	Secret = "ambit-initial-admin"
	Email  = "admin@ambit.local"
	// SyncedAnnotation is set by the console on the Secret, to Mark of the hash it has put into Dex.
	SyncedAnnotation = "ambitproject.dev/dex-synced"
	// ConsoleAnnotation is on the console Deployment of a chart whose console reads the key hash (and puts it into Dex).
	// Store refuses to write a hash for an older console: that console would never apply it.
	ConsoleAnnotation = "ambitproject.dev/admin-password"
	// LastApplied is kubectl apply's copy of the last applied manifest. Of a Secret that a person applied with a plain
	// password it holds that password, so every write here removes it.
	LastApplied = "kubectl.kubernetes.io/last-applied-configuration"
	// Cost is the bcrypt cost: 12 (Dex's default is 10). A hash of a cost from MinCost to MaxCost (the range that Dex
	// accepts) is also accepted.
	Cost    = 12
	MinCost = 10
	MaxCost = 16
	// MaxPassword is the longest password that bcrypt reads: it ignores the rest.
	MaxPassword = 72
)

// New makes a password of 24 characters without the ones that are easy to misread when copied from a terminal.
func New() string {
	const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 24)
	for i := range b {
		j, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic(err) // the system's random source failed: no safe password can be made
		}
		b[i] = alphabet[j.Int64()]
	}
	return string(b)
}

// Hash returns the salted, iterated bcrypt hash of pw.
func Hash(pw string) ([]byte, error) { return bcrypt.GenerateFromPassword([]byte(pw), Cost) }

// Check reports whether pw matches hash. An empty password, one longer than bcrypt reads (72 bytes: the rest would be
// ignored), an empty hash, a value that is not a bcrypt hash and a cost outside 10 to 16 all give false.
func Check(hash []byte, pw string) bool {
	return pw != "" && len(pw) <= MaxPassword && ValidHash(hash) == nil && bcrypt.CompareHashAndPassword(hash, []byte(pw)) == nil
}

// ValidHash refuses a value that is not a bcrypt hash, and a bcrypt cost that Dex refuses (Dex accepts 10 to 16): a hash
// of another cost would be accepted by the console and refused by Dex.
func ValidHash(hash []byte) error {
	c, err := bcrypt.Cost(hash)
	if err != nil {
		return errors.New("not a bcrypt hash")
	}
	if c < MinCost || c > MaxCost {
		return fmt.Errorf("bcrypt cost %d, but %d to %d is accepted", c, MinCost, MaxCost)
	}
	return nil
}

// Mark is the value of SyncedAnnotation for hash: the bcrypt salt of the hash (22 characters). The salt is public by design
// (it is in the hash), differs for each hash and is not taken from the password, so a mark does not help to guess a
// password the way the whole hash would, in an annotation that tools show in full. A value that is no bcrypt hash gives "".
func Mark(hash []byte) string {
	if len(hash) < 29 {
		return ""
	}
	return string(hash[7:29])
}

// Store writes hash as the admin's password: the Secret gets the keys email and hash only. A plain password key of an
// older install is removed, and the console's sync mark is cleared so that the console puts the new hash into Dex.
func Store(ctx context.Context, kube kubernetes.Interface, ns string, hash []byte) error {
	// A console of an older release does not read the key hash: it would keep checking the plain key that this removes.
	// No Deployment of that name (another release name, GitOps): nothing is known, so the write goes on.
	dep, err := kube.AppsV1().Deployments(ns).Get(ctx, "ambit-console", metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return fmt.Errorf("read the console Deployment, to check that its release reads the password hash: %w", err)
	case dep.Annotations[ConsoleAnnotation] != "hash":
		return errors.New("the console of this install is from an older release and does not read the password hash; upgrade Ambit first (ambit upgrade)")
	}
	secrets := kube.CoreV1().Secrets(ns)
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		sec, err := secrets.Get(ctx, Secret, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			_, err = secrets.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: Secret},
				Data: map[string][]byte{"email": []byte(Email), "hash": hash}}, metav1.CreateOptions{})
			if apierrors.IsAlreadyExists(err) {
				return apierrors.NewConflict(corev1.Resource("secrets"), Secret, err) // somebody was faster: read it and update
			}
			return err
		}
		if err != nil {
			return err
		}
		sec.Data = map[string][]byte{"email": []byte(Email), "hash": hash}
		delete(sec.Annotations, SyncedAnnotation)
		delete(sec.Annotations, LastApplied)
		_, err = secrets.Update(ctx, sec, metav1.UpdateOptions{})
		return err
	})
}

// ErrReplaced is the answer of WaitSynced when the Secret holds another hash: another reset ran, so this password is void.
var ErrReplaced = errors.New("another password was set meanwhile (somebody else ran a reset)")

// WaitSynced waits until the console has put hash into Dex (it marks the Secret), so that the password works.
func WaitSynced(ctx context.Context, kube kubernetes.Interface, ns string, hash []byte, timeout, every time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		sec, err := kube.CoreV1().Secrets(ns).Get(ctx, Secret, metav1.GetOptions{})
		if err == nil && string(sec.Data["hash"]) != string(hash) {
			return ErrReplaced
		}
		if err == nil && sec.Annotations[SyncedAnnotation] == Mark(hash) {
			return nil
		}
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("read %s: %w", Secret, err)
		}
		if time.Now().After(deadline) {
			return errors.New("the console has not applied the new password yet (is the console running?)")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}
