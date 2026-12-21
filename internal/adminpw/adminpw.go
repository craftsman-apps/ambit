// Package adminpw holds the bootstrap admin's password rules in one place, for the console and the CLI: the password
// is made and shown once by the CLI; the cluster keeps only a salted, iterated bcrypt hash of it (Secret ambit-initial-admin,
// key hash). No code path stores or compares a plain password.
package adminpw

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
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
	// SyncedAnnotation is set by the console on the Secret, to Digest of the hash it has put into Dex.
	SyncedAnnotation = "ambitproject.dev/dex-synced"
	// Cost is the bcrypt cost: 12 (Dex's default is 10). A hash made with another cost still checks.
	Cost = 12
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

// Check reports whether pw matches hash. An empty password, an empty hash and a value that is not a bcrypt hash all give false.
func Check(hash []byte, pw string) bool {
	return len(hash) > 0 && pw != "" && bcrypt.CompareHashAndPassword(hash, []byte(pw)) == nil
}

// Digest names a hash in SyncedAnnotation without repeating it.
func Digest(hash []byte) string {
	sum := sha256.Sum256(hash)
	return hex.EncodeToString(sum[:])
}

// Store writes hash as the admin's password: the Secret gets the keys email and hash only. A plain password key of an
// older install is removed, and the console's sync mark is cleared so that the console puts the new hash into Dex.
func Store(ctx context.Context, kube kubernetes.Interface, ns string, hash []byte) error {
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
		_, err = secrets.Update(ctx, sec, metav1.UpdateOptions{})
		return err
	})
}

// WaitSynced waits until the console has put hash into Dex (it marks the Secret), so that the password works.
func WaitSynced(ctx context.Context, kube kubernetes.Interface, ns string, hash []byte, timeout, every time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		sec, err := kube.CoreV1().Secrets(ns).Get(ctx, Secret, metav1.GetOptions{})
		if err == nil && sec.Annotations[SyncedAnnotation] == Digest(hash) {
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
