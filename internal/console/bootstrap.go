package console

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/craftsman-apps/ambit/internal/adminpw"
	"github.com/dexidp/dex/api/v2"
	"golang.org/x/crypto/bcrypt"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	ClientID    = "ambit-console"
	KeysSecret  = "ambit-console-keys"
	AdminSecret = adminpw.Secret
)

// EnsureClickHousePassword creates the audit store's password once (Secret ambit-clickhouse, key
// password), for ClickHouse, the collector and the console. The chart never renders it (GitOps rule 6).
func EnsureClickHousePassword(ctx context.Context, kube kubernetes.Interface, ns string) (string, error) {
	secrets := kube.CoreV1().Secrets(ns)
	sec, err := secrets.Get(ctx, "ambit-clickhouse", metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		sec, err = secrets.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ambit-clickhouse"},
			Data: map[string][]byte{"password": []byte(randomPassword(40))}}, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			sec, err = secrets.Get(ctx, "ambit-clickhouse", metav1.GetOptions{})
		}
	}
	if err != nil {
		return "", fmt.Errorf("ambit-clickhouse: %w", err)
	}
	return string(sec.Data["password"]), nil
}

// valkeyACLFile is the ACL file of the bundled Valkey: the default user stays on, with every key, channel and
// command, and only the SHA-256 of the password (the Valkey pod never holds the plain password).
func valkeyACLFile(password string) string {
	sum := sha256.Sum256([]byte(password))
	return "user default on #" + hex.EncodeToString(sum[:]) + " ~* &* +@all\n"
}

var valkeyPasswordPattern = regexp.MustCompile(`^[A-Za-z0-9]{32,}$`)

// EnsureValkeyPassword creates the bundled Valkey's password once (Secret ambit-valkey, keys password and
// users.acl), for the Valkey pod, ratelimit, ambit-auth and the console. The chart never renders it (GitOps rule 6).
// Two consoles that start together both create it: the API server accepts one Create, and the other reads that Secret.
func EnsureValkeyPassword(ctx context.Context, kube kubernetes.Interface, ns string) (string, error) {
	secrets := kube.CoreV1().Secrets(ns)
	pw := randomPassword(40)
	sec, err := secrets.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ambit-valkey"},
		Data: map[string][]byte{"password": []byte(pw), "users.acl": []byte(valkeyACLFile(pw))}}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		sec, err = secrets.Get(ctx, "ambit-valkey", metav1.GetOptions{})
	}
	if err != nil {
		return "", fmt.Errorf("ambit-valkey: %w", err)
	}
	pw = string(sec.Data["password"])
	if !valkeyPasswordPattern.MatchString(pw) {
		return "", fmt.Errorf("ambit-valkey: key password must be at least 32 letters and digits; delete the Secret and restart the console to make a new one")
	}
	if string(sec.Data["users.acl"]) != valkeyACLFile(pw) {
		return "", fmt.Errorf("ambit-valkey: key users.acl does not match key password; delete the Secret and restart the console to make a new one")
	}
	return pw, nil
}

type Keys struct {
	SessionKey   []byte
	ClientSecret string
	GrantKey     []byte // AES-256 key for users' SaaS tokens (Connections); added on upgrade if missing
	SCIMToken    string // bearer token the identity provider uses for SCIM offboarding
}

// Bootstrap prepares everything the chart deliberately does not generate (GitOps rule 6):
// the session key, the Dex OAuth client and the bootstrap admin. Safe to run on every start.
// ponytail: assumes one console replica; add leader election before scaling out.
// With bootstrapAdmin false it removes the bootstrap admin from Dex and deletes its password Secret.
func Bootstrap(ctx context.Context, kube kubernetes.Interface, dex api.DexClient, ns, publicURL string, bootstrapAdmin bool) (Keys, error) {
	secrets := kube.CoreV1().Secrets(ns)
	redirect := strings.TrimSuffix(publicURL, "/") + "/auth/callback"

	keysSec, err := secrets.Get(ctx, KeysSecret, metav1.GetOptions{})
	newKeys := apierrors.IsNotFound(err)
	if err != nil && !newKeys {
		return Keys{}, fmt.Errorf("read %s: %w", KeysSecret, err)
	}
	if newKeys {
		keysSec = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: KeysSecret}, Data: map[string][]byte{
			"session-key": randomBytes(32), "client-secret": []byte(randomPassword(40)), "grant-key": randomBytes(32),
		}}
		if keysSec, err = secrets.Create(ctx, keysSec, metav1.CreateOptions{}); err != nil {
			return Keys{}, fmt.Errorf("create %s: %w", KeysSecret, err)
		}
	}
	if len(keysSec.Data["grant-key"]) != 32 || len(keysSec.Data["scim-token"]) == 0 { // installs from before steps 5 and 6
		if len(keysSec.Data["grant-key"]) != 32 {
			keysSec.Data["grant-key"] = randomBytes(32)
		}
		if len(keysSec.Data["scim-token"]) == 0 {
			keysSec.Data["scim-token"] = []byte(randomPassword(48))
		}
		if keysSec, err = secrets.Update(ctx, keysSec, metav1.UpdateOptions{}); err != nil {
			return Keys{}, fmt.Errorf("add keys to %s: %w", KeysSecret, err)
		}
	}
	keys := Keys{SessionKey: keysSec.Data["session-key"], ClientSecret: string(keysSec.Data["client-secret"]),
		GrantKey: keysSec.Data["grant-key"], SCIMToken: string(keysSec.Data["scim-token"])}

	client := &api.Client{Id: ClientID, Name: "Ambit", Secret: keys.ClientSecret, RedirectUris: []string{redirect}}
	resp, err := dex.CreateClient(ctx, &api.CreateClientReq{Client: client})
	if err != nil {
		return Keys{}, fmt.Errorf("dex CreateClient: %w", err)
	}
	if resp.AlreadyExists {
		if newKeys { // Dex cannot change a client's secret, so replace the client.
			if _, err := dex.DeleteClient(ctx, &api.DeleteClientReq{Id: ClientID}); err != nil {
				return Keys{}, fmt.Errorf("dex DeleteClient: %w", err)
			}
			if _, err := dex.CreateClient(ctx, &api.CreateClientReq{Client: client}); err != nil {
				return Keys{}, fmt.Errorf("dex CreateClient: %w", err)
			}
		} else if _, err := dex.UpdateClient(ctx, &api.UpdateClientReq{Id: ClientID, Name: "Ambit", RedirectUris: []string{redirect}}); err != nil {
			return Keys{}, fmt.Errorf("dex UpdateClient: %w", err)
		}
	}

	if !bootstrapAdmin {
		if _, err := dex.DeletePassword(ctx, &api.DeletePasswordReq{Email: BootstrapEmail}); err != nil {
			return Keys{}, fmt.Errorf("dex DeletePassword: %w", err)
		}
		if err := secrets.Delete(ctx, AdminSecret, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return Keys{}, fmt.Errorf("delete %s: %w", AdminSecret, err)
		}
		return keys, nil
	}

	if err := SyncAdmin(ctx, kube, dex, ns, true); err != nil {
		return Keys{}, err
	}
	return keys, nil
}

// SyncAdmin makes Dex accept the bootstrap admin's password: the hash in the Secret ambit-initial-admin (key hash) is put
// into Dex, and the Secret is marked with the digest of that hash. The console never makes or holds a plain password: the
// CLI makes it, shows it once and writes only the hash (ambit local up, ambit install, ambit admin reset-password).
//   - No Secret: nothing to do; the admin cannot sign in until the CLI has set a password.
//   - A Secret of an install from 0.9.0 or earlier has the plain key password: its hash is made here, put into Dex and the
//     Secret, and the plain key is removed in the same write. A Secret that has both keys keeps its hash (a reset wins).
//   - force false (the periodic run): a hash already marked is not sent to Dex again.
func SyncAdmin(ctx context.Context, kube kubernetes.Interface, dex api.DexClient, ns string, force bool) error {
	// A write conflict means the CLI or another console changed the Secret while Dex was being set: read it again and set Dex
	// again, so that Dex ends with the hash that the Secret holds now.
	var err error
	for try := 0; try < 3; try++ {
		if err = syncAdminOnce(ctx, kube, dex, ns, force || try > 0); !apierrors.IsConflict(err) {
			return err
		}
	}
	return err
}

func syncAdminOnce(ctx context.Context, kube kubernetes.Interface, dex api.DexClient, ns string, force bool) error {
	secrets := kube.CoreV1().Secrets(ns)
	sec, err := secrets.Get(ctx, AdminSecret, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", AdminSecret, err)
	}
	hash, legacy := sec.Data["hash"], len(sec.Data["password"]) > 0
	if len(hash) == 0 {
		if !legacy {
			return nil
		}
		if hash, err = bcrypt.GenerateFromPassword(sec.Data["password"], adminpw.Cost); err != nil {
			return fmt.Errorf("hash the password of %s: %w", AdminSecret, err)
		}
	}
	if _, err := bcrypt.Cost(hash); err != nil {
		return fmt.Errorf("%s: key hash is not a bcrypt hash; write a new one with ambit admin reset-password", AdminSecret)
	}
	_, hasLastApplied := sec.Annotations[adminpw.LastApplied]
	if !force && !legacy && !hasLastApplied && sec.Annotations[adminpw.SyncedAnnotation] == adminpw.Digest(hash) {
		return nil
	}
	// Dex first, Secret second: if the Secret write fails, the next run does it again.
	if err := setDexPassword(ctx, dex, hash); err != nil {
		return err
	}
	// The Secret is written even when it is marked already: the write is checked against the version that was read, so a hash
	// that somebody wrote meanwhile (and put into Dex) gives a conflict and a second run, never a stale hash in Dex.
	sec.Data = map[string][]byte{"email": []byte(BootstrapEmail), "hash": hash}
	if sec.Annotations == nil {
		sec.Annotations = map[string]string{}
	}
	sec.Annotations[adminpw.SyncedAnnotation] = adminpw.Digest(hash)
	delete(sec.Annotations, adminpw.LastApplied)
	if _, err := secrets.Update(ctx, sec, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("update %s: %w", AdminSecret, err)
	}
	return nil
}

// setDexPassword creates the bootstrap admin's password in Dex, or replaces it; an account that is deleted between the two
// calls is created again.
func setDexPassword(ctx context.Context, dex api.DexClient, hash []byte) error {
	for try := 0; try < 2; try++ {
		pr, err := dex.CreatePassword(ctx, &api.CreatePasswordReq{Password: &api.Password{
			Email: BootstrapEmail, Hash: hash, Username: "admin", UserId: "ambit-bootstrap-admin"}})
		if err != nil {
			return fmt.Errorf("dex CreatePassword: %w", err)
		}
		if !pr.AlreadyExists {
			return nil
		}
		ur, err := dex.UpdatePassword(ctx, &api.UpdatePasswordReq{Email: BootstrapEmail, NewHash: hash})
		if err != nil {
			return fmt.Errorf("dex UpdatePassword: %w", err)
		}
		if !ur.NotFound {
			return nil
		}
	}
	return errors.New("dex: the bootstrap admin's password was deleted again and again while it was set")
}

// WatchAdmin runs SyncAdmin every interval until ctx ends, so that a new password (ambit admin reset-password, or a
// hash written by hand) works within seconds without a restart. onErr gets each failure.
func WatchAdmin(ctx context.Context, kube kubernetes.Interface, dex api.DexClient, ns string, interval time.Duration, onErr func(error)) {
	t := time.NewTicker(interval)
	defer t.Stop()
	force := false // after a failed run, the next one sets Dex again even when the Secret is marked
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			err := SyncAdmin(ctx, kube, dex, ns, force)
			if err != nil {
				onErr(err)
			}
			force = err != nil
		}
	}
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// randomPassword avoids characters that are easy to misread when copied from a terminal.
func randomPassword(n int) string {
	const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, n)
	for i := range b {
		j, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		b[i] = alphabet[j.Int64()]
	}
	return string(b)
}

// BootstrapPasswordCheck checks a typed password against the hash of the bootstrap admin's password (key hash of the Secret
// ambit-initial-admin), at the moment of the call. It is the fresh password step of capture (owner decision c). No plain
// password is stored anywhere to compare with. The password is not kept and not logged; a wrong password, an empty one, a
// missing Secret and a Secret without a hash all give the same answer (false).
func BootstrapPasswordCheck(kube kubernetes.Interface, ns string) func(ctx context.Context, password string) (bool, error) {
	return func(ctx context.Context, password string) (bool, error) {
		sec, err := kube.CoreV1().Secrets(ns).Get(ctx, AdminSecret, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("read %s: %w", AdminSecret, err)
		}
		return adminpw.Check(sec.Data["hash"], password), nil
	}
}
