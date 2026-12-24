package console

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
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
	GrantKey     []byte    // AES-256 key for users' SaaS tokens (Connections); added on upgrade if missing
	SCIMToken    string    // bearer token the identity provider uses for SCIM offboarding
	Admin        AdminSync // the state of the bootstrap admin's password after the start; see WatchAdmin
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

	// A bad value in the Secret does not stop the console: SSO sign-in works without it, Dex keeps its last password, and
	// WatchAdmin tries again and logs the reason once.
	if keys.Admin, err = SyncAdmin(ctx, kube, dex, ns, AdminSync{}); err != nil {
		slog.Error("bootstrap admin password not applied; the console starts without it", "err", err)
	}
	return keys, nil
}

// AdminSync is what a run of SyncAdmin leaves behind.
//   - Seen is the hash that the Secret holds and that may sign in ("" when there is no Secret or no usable hash). A change
//     of Seen is a change of the password, for the record of it.
//   - Applied is the hash that this process put into Dex ("" when none, after the start, or when Dex has none). The same
//     hash is not sent again: the mark in the Secret is not trusted for this, because a Secret that was restored from a
//     copy carries a mark of its own.
//   - Fresh is true when this run found a hash that no console had applied yet (the Secret has no mark of it), that is a
//     password that was set while the console was not running.
type AdminSync struct {
	Seen, Applied string
	Fresh         bool
}

// SyncAdmin makes Dex accept the bootstrap admin's password: the hash in the Secret ambit-initial-admin (key hash) is put
// into Dex, and the Secret is marked with the salt of that hash (the annotation, which only the CLI reads, to know that Dex
// has it). The console never makes or holds a plain password: the CLI makes it, shows it once and writes only the hash
// (ambit local up, ambit install, ambit admin reset-password). prev is the result of the run before ("" fields at the start).
//   - No Secret, or a Secret without a usable hash (no key hash, a value that is not a bcrypt hash, a cost that Dex refuses,
//     a plain value of more than 72 bytes): the password is removed from Dex, so that nobody signs in with a password that
//     no Secret shows. A Secret with a bad value also gives an error that says why. The admin signs in again after the CLI
//     has set a new password.
//   - A Secret of an install from 0.9.0 or earlier has the plain key password: its hash is made here, put into Dex and the
//     Secret, and the plain key is removed in the same write. A Secret that has both keys keeps its hash (a reset wins).
func SyncAdmin(ctx context.Context, kube kubernetes.Interface, dex api.DexClient, ns string, prev AdminSync) (AdminSync, error) {
	// A write conflict means the CLI or another console changed the Secret while Dex was being set: read it again and set Dex
	// again, so that Dex ends with the hash that the Secret holds now.
	var (
		r   AdminSync
		err error
	)
	for try := 0; try < 3; try++ {
		if r, err = syncAdminOnce(ctx, kube, dex, ns, prev); !apierrors.IsConflict(err) {
			return r, err
		}
		prev.Applied = ""
	}
	return r, err
}

func syncAdminOnce(ctx context.Context, kube kubernetes.Interface, dex api.DexClient, ns string, prev AdminSync) (AdminSync, error) {
	secrets := kube.CoreV1().Secrets(ns)
	// noPassword removes the password from Dex. why (nil for a missing Secret) is returned as the error when it worked.
	noPassword := func(why error) (AdminSync, error) {
		if _, err := dex.DeletePassword(ctx, &api.DeletePasswordReq{Email: BootstrapEmail}); err != nil { // NotFound is an answer, not an error
			return prev, fmt.Errorf("dex DeletePassword: %w", err)
		}
		return AdminSync{}, why
	}
	sec, err := secrets.Get(ctx, AdminSecret, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return noPassword(nil)
	}
	if err != nil {
		return prev, fmt.Errorf("read %s: %w", AdminSecret, err)
	}
	hash, legacy := sec.Data["hash"], len(sec.Data["password"]) > 0
	if len(hash) == 0 {
		if !legacy {
			return noPassword(fmt.Errorf("%s has no key hash; the bootstrap admin cannot sign in until ambit admin reset-password sets one", AdminSecret))
		}
		if len(sec.Data["password"]) > adminpw.MaxPassword {
			return noPassword(fmt.Errorf("%s: the plain key password is longer than %d bytes, which bcrypt cannot hash; the bootstrap admin cannot sign in until ambit admin reset-password sets a new password", AdminSecret, adminpw.MaxPassword))
		}
		if hash, err = bcrypt.GenerateFromPassword(sec.Data["password"], adminpw.Cost); err != nil {
			return prev, fmt.Errorf("hash the password of %s: %w", AdminSecret, err)
		}
	}
	if err := adminpw.ValidHash(hash); err != nil {
		return noPassword(fmt.Errorf("%s: key hash is refused (%w); the bootstrap admin cannot sign in until the value is fixed or ambit admin reset-password sets a new one", AdminSecret, err))
	}
	mark := adminpw.Mark(hash)
	r := AdminSync{Seen: mark, Applied: prev.Applied, Fresh: !legacy && sec.Annotations[adminpw.SyncedAnnotation] != mark}
	if legacy {
		r.Seen = "plain" // the hash is made here and differs on each run: the password itself is the same one
	}
	_, hasLastApplied := sec.Annotations[adminpw.LastApplied]
	inDex := prev.Applied == string(hash)
	if inDex && !legacy && !hasLastApplied && !r.Fresh {
		return r, nil
	}
	// Dex first, Secret second: if the Secret write fails, the next run does it again.
	if !inDex {
		if err := setDexPassword(ctx, dex, hash); err != nil {
			return r, err
		}
		r.Applied = string(hash)
	}
	// The Secret is written even when it is marked already: the write is checked against the version that was read, so a hash
	// that somebody wrote meanwhile (and put into Dex) gives a conflict and a second run, never a stale hash in Dex.
	sec.Data = map[string][]byte{"email": []byte(BootstrapEmail), "hash": hash}
	if sec.Annotations == nil {
		sec.Annotations = map[string]string{}
	}
	sec.Annotations[adminpw.SyncedAnnotation] = mark
	delete(sec.Annotations, adminpw.LastApplied)
	if _, err := secrets.Update(ctx, sec, metav1.UpdateOptions{}); err != nil {
		return r, fmt.Errorf("update %s: %w", AdminSecret, err)
	}
	return r, nil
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
// hash written by hand) works within seconds without a restart. state is Keys.Admin. onErr gets a failure when its text is
// new, so that a bad Secret gives one log line, not one every interval. onChange gets every change of the password
// after the start (the password is set, replaced or removed).
func WatchAdmin(ctx context.Context, kube kubernetes.Interface, dex api.DexClient, ns string, state AdminSync, interval time.Duration, onErr func(error), onChange func()) {
	t := time.NewTicker(interval)
	defer t.Stop()
	var lastErr string
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			next, err := SyncAdmin(ctx, kube, dex, ns, state)
			msg := ""
			if err != nil {
				msg = err.Error()
			}
			if err != nil && msg != lastErr {
				onErr(err)
			}
			lastErr = msg
			if next.Seen != state.Seen {
				onChange()
			}
			state = next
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
