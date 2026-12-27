package console

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/craftsman-apps/ambit/internal/capture"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

// CaptureKeysSecretPrefix starts the name of the Secret that holds the private key of a window. The console reads it (ambit-capture has no right on
// Secrets; so can anyone who may read Secrets in the namespace, and the controller while model routing is on); the admission policy ambit-capture-keys-writer lets only the console write it.
const CaptureKeysSecretPrefix = "ambit-capture-keys-"

// CaptureKeys makes and destroys the keys of capture windows (keys design A: one X25519 key pair per window).
//
//	Secret ambit-capture-keys-<window>   private: the 32 bytes of the private key. Read by the console (and see CaptureKeysSecretPrefix).
//	ConfigMap ambit-capture-pubkeys      salt, window.<name> (public key), erased.<subject hash>. Read by ambit-capture.
//
// A person's content in a window is told apart by the subject hash in the associated data of each sealed text, so erasing a person
// deletes their rows (and writes the erased marker so that nothing of them is stored again); it does not destroy a key. Destroying the
// window's key makes every row of the window unreadable.
type CaptureKeys struct {
	Kube      kubernetes.Interface
	Namespace string
	mu        sync.Mutex // one change of the keys at a time: Start, the expiry and an erasure run in different goroutines
}

func keysSecretName(window string) string { return CaptureKeysSecretPrefix + window }

// Provision makes the key pair of a window and publishes its public key, and makes the install salt when there is none. Safe to repeat:
// an existing pair is kept (content sealed to it must stay readable), and a public key that is missing is published again.
func (k *CaptureKeys) Provision(ctx context.Context, window string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	priv, err := k.ensurePrivate(ctx, window)
	if err != nil {
		return err
	}
	pub := base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes())
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	return k.editPubKeys(ctx, func(d map[string]string) bool {
		changed := false
		if d["salt"] == "" {
			d["salt"], changed = base64.StdEncoding.EncodeToString(salt), true
		}
		if d["window."+window] != pub {
			d["window."+window], changed = pub, true
		}
		return changed
	})
}

func (k *CaptureKeys) ensurePrivate(ctx context.Context, window string) (*ecdh.PrivateKey, error) {
	secrets := k.Kube.CoreV1().Secrets(k.Namespace)
	if priv, err := k.PrivateKey(ctx, window); err == nil {
		return priv, nil
	} else if !apierrors.IsNotFound(err) {
		return nil, err
	}
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	_, err = secrets.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: keysSecretName(window)}, Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{"private": priv.Bytes()}}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) { // two callers raced: use the winner's pair
		return k.PrivateKey(ctx, window)
	}
	if err != nil {
		return nil, fmt.Errorf("store the key of window %s: %w", window, err)
	}
	return priv, nil
}

// PrivateKey reads the private key of a window. The error satisfies apierrors.IsNotFound when there is no key (never made, or destroyed).
func (k *CaptureKeys) PrivateKey(ctx context.Context, window string) (*ecdh.PrivateKey, error) {
	sec, err := k.Kube.CoreV1().Secrets(k.Namespace).Get(ctx, keysSecretName(window), metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	return ecdh.X25519().NewPrivateKey(sec.Data["private"])
}

// Destroy removes the public key first (nothing is sealed to the window after it), then the private key. Safe to repeat.
func (k *CaptureKeys) Destroy(ctx context.Context, window string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	err := k.editPubKeys(ctx, func(d map[string]string) bool {
		_, ok := d["window."+window]
		delete(d, "window."+window)
		return ok
	})
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if err := k.Kube.CoreV1().Secrets(k.Namespace).Delete(ctx, keysSecretName(window), metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete the key of window %s: %w", window, err)
	}
	return nil
}

// ErrCaptureNoSalt: capture has never made a key, so no person was ever stored (the install salt is made with the first key).
var ErrCaptureNoSalt = errors.New("capture has no install salt yet: nothing was ever captured")

// decodeSalt reads the install salt of the capture ConfigMap (nil when there is none or it is too short).
func decodeSalt(d map[string]string) []byte {
	salt, err := base64.StdEncoding.DecodeString(d["salt"])
	if err != nil || len(salt) < 16 {
		return nil
	}
	return salt
}

// Salt reads the install salt of capture (without changing anything); ErrCaptureNoSalt when it does not exist yet.
func (k *CaptureKeys) Salt(ctx context.Context) ([]byte, error) {
	cm, err := k.Kube.CoreV1().ConfigMaps(k.Namespace).Get(ctx, capture.PubKeysConfigMap, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, ErrCaptureNoSalt
	}
	if err != nil {
		return nil, err
	}
	salt := decodeSalt(cm.Data)
	if salt == nil {
		return nil, ErrCaptureNoSalt
	}
	return salt, nil
}

// EnsureSalt reads the install salt, or makes and stores one when capture has none yet (an erasure makes one, so every
// erasure leaves an erased mark even when no capture window was ever opened). It does not make a window key.
func (k *CaptureKeys) EnsureSalt(ctx context.Context) ([]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if salt, err := k.Salt(ctx); err == nil {
		return salt, nil
	} else if !errors.Is(err, ErrCaptureNoSalt) {
		return nil, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	b64 := base64.StdEncoding.EncodeToString(raw)
	if err := k.editPubKeys(ctx, func(d map[string]string) bool {
		if decodeSalt(d) != nil {
			return false
		}
		d["salt"] = b64
		return true
	}); err != nil {
		return nil, fmt.Errorf("make the capture install salt: %w", err)
	}
	return k.Salt(ctx)
}

// SubjectHash is the hash the receiver stores for a person (their lower-case email), with the install salt.
func (k *CaptureKeys) SubjectHash(ctx context.Context, email string) (string, error) {
	salt, err := k.Salt(ctx)
	if err != nil {
		return "", err
	}
	return capture.SubjectHash(salt, strings.ToLower(strings.TrimSpace(email))), nil
}

// erasePeriod is one person's period recorded with an erasure: zero From or To is open. It is written with the erased
// mark (and with the subject tombstones) so that a later Sessions copy or fill deletes only the erased person's rows.
type erasePeriod struct {
	From, To time.Time
}

// formatErasePeriod encodes a period as "from|to" with RFC 3339 nanoseconds (empty for an open bound).
func formatErasePeriod(from, to time.Time) string {
	f, t := "", ""
	if !from.IsZero() {
		f = from.UTC().Format(time.RFC3339Nano)
	}
	if !to.IsZero() {
		t = to.UTC().Format(time.RFC3339Nano)
	}
	return f + "|" + t
}

func parseErasePeriod(s string) (erasePeriod, error) {
	f, t, ok := strings.Cut(s, "|")
	if !ok {
		return erasePeriod{}, fmt.Errorf("period %q has no separator", s)
	}
	var p erasePeriod
	if f != "" {
		v, err := time.Parse(time.RFC3339Nano, f)
		if err != nil {
			return erasePeriod{}, fmt.Errorf("period %q: %w", s, err)
		}
		p.From = v.UTC()
	}
	if t != "" {
		v, err := time.Parse(time.RFC3339Nano, t)
		if err != nil {
			return erasePeriod{}, fmt.Errorf("period %q: %w", s, err)
		}
		p.To = v.UTC()
	}
	return p, nil
}

// MarkErased tells the receiver that the person with this subject hash was erased: it stores nothing of them again. Safe to repeat.
func (k *CaptureKeys) MarkErased(ctx context.Context, subjectHash string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.editPubKeys(ctx, func(d map[string]string) bool {
		if _, ok := d["erased."+subjectHash]; ok {
			return false
		}
		d["erased."+subjectHash] = "1"
		return true
	})
}

// MarkErasedPeriod is MarkErased for a person record: the mark also records the person's period, so that the Sessions
// copy deletes only the address's rows of that period (and leaves those of another person of the address). Safe to repeat.
func (k *CaptureKeys) MarkErasedPeriod(ctx context.Context, subjectHash string, from, to time.Time) error {
	p := formatErasePeriod(from, to)
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.editPubKeys(ctx, func(d map[string]string) bool {
		key := "erased." + subjectHash
		v := d[key]
		if v == "" {
			d[key] = "scoped:" + p
			return true
		}
		if !strings.HasPrefix(v, "scoped:") { // older whole-address mark: keep it whole
			return false
		}
		body := strings.TrimPrefix(v, "scoped:")
		for _, e := range strings.Split(body, ";") {
			if e == p {
				return false
			}
		}
		if body == "" {
			d[key] = "scoped:" + p
		} else {
			d[key] = v + ";" + p
		}
		return true
	})
}

// erasedMarks parses the erased marks of the pubkeys ConfigMap data.
func erasedMarks(data map[string]string) (map[string][]erasePeriod, error) {
	out := map[string][]erasePeriod{}
	for key, v := range data {
		h, ok := strings.CutPrefix(key, "erased.")
		if !ok || h == "" {
			continue
		}
		if !strings.HasPrefix(v, "scoped:") {
			out[h] = nil
			continue
		}
		body := strings.TrimPrefix(v, "scoped:")
		if body == "" {
			return nil, fmt.Errorf("erased mark %s has no period", h)
		}
		var ps []erasePeriod
		for _, item := range strings.Split(body, ";") {
			p, err := parseErasePeriod(item)
			if err != nil {
				return nil, fmt.Errorf("erased mark %s: %w", h, err)
			}
			ps = append(ps, p)
		}
		out[h] = ps
	}
	return out, nil
}

// ErasedMarkScopes returns every erased mark with its periods (nil when the mark has no periods and applies to the whole
// address, as a mark of an older console or of an erasure with no person record does).
func (k *CaptureKeys) ErasedMarkScopes(ctx context.Context) (map[string][]erasePeriod, error) {
	cm, err := k.Kube.CoreV1().ConfigMaps(k.Namespace).Get(ctx, capture.PubKeysConfigMap, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return erasedMarks(cm.Data)
}

// ErasedFilter returns a function that says whether an email address is a person who was erased from capture (it has an erased mark). The
// ConfigMap is read once, so one pass over many addresses reads it once.
func (k *CaptureKeys) ErasedFilter(ctx context.Context) (func(email string) bool, error) {
	cm, err := k.Kube.CoreV1().ConfigMaps(k.Namespace).Get(ctx, capture.PubKeysConfigMap, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return func(string) bool { return false }, nil
	}
	if err != nil {
		return nil, err
	}
	salt, err := base64.StdEncoding.DecodeString(cm.Data["salt"])
	if err != nil || len(salt) < 16 {
		return func(string) bool { return false }, nil
	}
	marks := map[string]bool{}
	for key := range cm.Data {
		if h, ok := strings.CutPrefix(key, "erased."); ok && h != "" {
			marks[h] = true
		}
	}
	return func(email string) bool {
		return len(marks) > 0 && marks[capture.SubjectHash(salt, strings.ToLower(strings.TrimSpace(email)))]
	}, nil
}

// ErasedMarks returns the subject hashes (hex) that have an erased mark in the ConfigMap, sorted. The marks are permanent.
func (k *CaptureKeys) ErasedMarks(ctx context.Context) ([]string, error) {
	return k.hashesWithPrefix(ctx, "erased.")
}

// ErasingMarks returns the subject hashes (hex) of erasures that the console started and has not finished: the console sets the key before its
// first record and removes it after its last one (MarkErasing, ClearErasing). The ConfigMap is written only by the console, so this list is what
// a restart may finish; a row in the audit table alone is not. The receiver ignores these keys.
func (k *CaptureKeys) ErasingMarks(ctx context.Context) ([]string, error) {
	return k.hashesWithPrefix(ctx, "erasing.")
}

func (k *CaptureKeys) hashesWithPrefix(ctx context.Context, prefix string) ([]string, error) {
	cm, err := k.Kube.CoreV1().ConfigMaps(k.Namespace).Get(ctx, capture.PubKeysConfigMap, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for key := range cm.Data {
		if h, ok := strings.CutPrefix(key, prefix); ok && h != "" {
			out = append(out, h)
		}
	}
	sort.Strings(out)
	return out, nil
}

// legacyErasingValue is the value of a note that an older console wrote (it had no erasure ID).
const legacyErasingValue = "1"

// MarkErasing records that the erasure with this ID was started for this person. A note that is there already (an earlier erasure that
// did not finish) is replaced: the note always names the newest erasure, and the console that finishes the earlier one removes the note
// only when it still names that one (ClearErasing). Safe to repeat.
func (k *CaptureKeys) MarkErasing(ctx context.Context, subjectHash, eraseID string) error {
	_, err := k.ReplaceErasing(ctx, subjectHash, eraseID)
	return err
}

// ReplaceErasing is MarkErasing that also returns the note it replaced ("" when there was none; "1" is the note of an older console), so that
// an erasure that does not start can put it back (RestoreErasing): the note of the earlier erasure is the only thing that finishes it.
func (k *CaptureKeys) ReplaceErasing(ctx context.Context, subjectHash, eraseID string) (prev string, err error) {
	return k.ReplaceErasingForScope(ctx, subjectHash, eraseID, "", erasePeriod{}, false)
}

// ReplaceErasingForScope is ReplaceErasing with the metadata an unfinished erasure needs when the console starts again: the
// person whose raw account IDs are cleared when the erasure reaches its erased record, and the person record's period (so
// the mark the restart writes is scoped and cannot delete another person's Sessions rows). scoped false: no person record.
// The metadata stays only while the erasure is unfinished.
func (k *CaptureKeys) ReplaceErasingForScope(ctx context.Context, subjectHash, eraseID, person string, period erasePeriod, scoped bool) (prev string, err error) {
	value := erasingValue(eraseID)
	if scoped {
		value += "|" + person + "|" + formatErasePeriod(period.From, period.To)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	err = k.editPubKeys(ctx, func(d map[string]string) bool {
		prev = d["erasing."+subjectHash]
		if prev == value {
			prev = ""
			return false
		}
		d["erasing."+subjectHash] = value
		return true
	})
	return prev, err
}

// erasingID is the erasure ID of a note value (the part before optional "|person|from|to" metadata).
func erasingID(v string) string {
	id, _, _ := strings.Cut(v, "|")
	return id
}

// RestoreErasing puts back the note that ReplaceErasing replaced, but only while the note still names this erasure; with no earlier note it
// removes the note (as ClearErasing does). Safe to repeat.
func (k *CaptureKeys) RestoreErasing(ctx context.Context, subjectHash, eraseID, prev string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.editPubKeys(ctx, func(d map[string]string) bool {
		if v, ok := d["erasing."+subjectHash]; !ok || erasingID(v) != erasingValue(eraseID) {
			return false
		}
		if prev == "" {
			delete(d, "erasing."+subjectHash)
		} else {
			d["erasing."+subjectHash] = prev
		}
		return true
	})
}

// ClearErasing removes the record of a started erasure (it is finished, or it never began), but only while it still names this erasure: a
// newer erasure of the same person keeps its note. An empty eraseID is the note of an older console. Safe to repeat.
func (k *CaptureKeys) ClearErasing(ctx context.Context, subjectHash, eraseID string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.editPubKeys(ctx, func(d map[string]string) bool {
		if v, ok := d["erasing."+subjectHash]; !ok || erasingID(v) != erasingValue(eraseID) {
			return false
		}
		delete(d, "erasing."+subjectHash)
		return true
	})
}

func erasingValue(eraseID string) string {
	if eraseID == "" {
		return legacyErasingValue
	}
	return eraseID
}

// ErasingNotes is ErasingMarks with the ID of the erasure that each note names ("" for the note of an older console).
func (k *CaptureKeys) ErasingNotes(ctx context.Context) (map[string]string, error) {
	cm, err := k.Kube.CoreV1().ConfigMaps(k.Namespace).Get(ctx, capture.PubKeysConfigMap, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for key, v := range cm.Data {
		if h, ok := strings.CutPrefix(key, "erasing."); ok && h != "" {
			id := erasingID(v)
			if id == legacyErasingValue {
				id = ""
			}
			out[h] = id
		}
	}
	return out, nil
}

// erasingNoteMeta is the metadata of an unfinished erasure note: the current person whose raw account IDs are cleared when
// the erasure reaches its erased record ("" when none), and the person record's period when the note has one.
type erasingNoteMeta struct {
	Person string
	Period erasePeriod
	Scoped bool
}

// ErasingNoteMeta returns the metadata recorded with each unfinished erasure note.
func (k *CaptureKeys) ErasingNoteMeta(ctx context.Context) (map[string]erasingNoteMeta, error) {
	cm, err := k.Kube.CoreV1().ConfigMaps(k.Namespace).Get(ctx, capture.PubKeysConfigMap, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]erasingNoteMeta{}
	for key, v := range cm.Data {
		h, ok := strings.CutPrefix(key, "erasing.")
		if !ok || h == "" {
			continue
		}
		fields := strings.Split(v, "|")
		var m erasingNoteMeta
		if len(fields) >= 2 {
			m.Person = fields[1]
		}
		if len(fields) >= 4 {
			p, err := parseErasePeriod(fields[2] + "|" + fields[3])
			if err != nil {
				return nil, fmt.Errorf("erasure note %s: %w", h, err)
			}
			m.Period, m.Scoped = p, true
		}
		out[h] = m
	}
	return out, nil
}

// editPubKeys changes the ConfigMap with edit (which returns false when it changed nothing), and makes the ConfigMap when it is missing.
func (k *CaptureKeys) editPubKeys(ctx context.Context, edit func(map[string]string) bool) error {
	cms := k.Kube.CoreV1().ConfigMaps(k.Namespace)
	// A conflict, or another creator that was faster (AlreadyExists), is repeated with a fresh read.
	return retry.OnError(retry.DefaultBackoff, func(err error) bool { return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) }, func() error {
		cm, err := cms.Get(ctx, capture.PubKeysConfigMap, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			d := map[string]string{}
			edit(d)
			_, err = cms.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: capture.PubKeysConfigMap}, Data: d}, metav1.CreateOptions{})
			return err
		}
		if err != nil {
			return err
		}
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		if !edit(cm.Data) {
			return nil
		}
		_, err = cms.Update(ctx, cm, metav1.UpdateOptions{})
		return err
	})
}
