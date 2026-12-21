package adminpw

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

const ns = "ambit-system"

func TestNewIsReadableAndDifferent(t *testing.T) {
	a, b := New(), New()
	if len(a) != 24 || a == b {
		t.Fatalf("want two different 24-character passwords, got %d characters, equal=%v", len(a), a == b)
	}
	if strings.ContainsAny(a, "0OolI1") {
		t.Fatalf("password has characters that are easy to misread: %q", a)
	}
}

func TestCheck(t *testing.T) {
	pw := New()
	hash, err := Hash(pw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(hash), pw) {
		t.Fatal("the hash contains the password")
	}
	for _, c := range []struct {
		name string
		hash []byte
		pw   string
		want bool
	}{
		{"right password", hash, pw, true},
		{"wrong password", hash, pw + "x", false},
		{"empty password", hash, "", false},
		{"no hash", nil, pw, false},
		{"plain text instead of a hash", []byte(pw), pw, false},
	} {
		if got := Check(c.hash, c.pw); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHashIsSaltedAndIterated(t *testing.T) {
	a, _ := Hash("same password")
	b, _ := Hash("same password")
	if string(a) == string(b) {
		t.Fatal("two hashes of one password are equal: no salt")
	}
	if !strings.HasPrefix(string(a), "$2a$12$") && !strings.HasPrefix(string(a), "$2b$12$") {
		t.Fatalf("want bcrypt with cost 12, got prefix %q", string(a)[:7])
	}
}

func TestStoreCreatesSecretWithHashOnly(t *testing.T) {
	kube := fake.NewClientset()
	pw := New()
	hash, _ := Hash(pw)
	if err := Store(t.Context(), kube, ns, hash); err != nil {
		t.Fatal(err)
	}
	sec, err := kube.CoreV1().Secrets(ns).Get(t.Context(), Secret, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sec.Data) != 2 || string(sec.Data["email"]) != Email || string(sec.Data["hash"]) != string(hash) {
		t.Fatalf("want keys email and hash only, got %d keys", len(sec.Data))
	}
	for k, v := range sec.Data {
		if strings.Contains(string(v), pw) {
			t.Fatalf("key %s holds the plain password", k)
		}
	}
}

func TestStoreReplacesLegacyPlainPasswordAndClearsSyncMark(t *testing.T) {
	kube := fake.NewClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: Secret, Namespace: ns, Annotations: map[string]string{SyncedAnnotation: "old"}},
		Data: map[string][]byte{"email": []byte(Email), "password": []byte("legacy plain password")}})
	hash, _ := Hash("new")
	if err := Store(t.Context(), kube, ns, hash); err != nil {
		t.Fatal(err)
	}
	sec, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), Secret, metav1.GetOptions{})
	if _, ok := sec.Data["password"]; ok {
		t.Fatal("the plain password is still in the Secret")
	}
	if string(sec.Data["hash"]) != string(hash) || sec.Annotations[SyncedAnnotation] != "" {
		t.Fatal("hash not stored, or the old sync mark stayed")
	}
}

func TestWaitSynced(t *testing.T) {
	kube := fake.NewClientset()
	hash, _ := Hash("x")
	if err := Store(t.Context(), kube, ns, hash); err != nil {
		t.Fatal(err)
	}
	if err := WaitSynced(t.Context(), kube, ns, hash, 50*time.Millisecond, 10*time.Millisecond); err == nil {
		t.Fatal("want a timeout while the console has not marked the Secret")
	}
	sec, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), Secret, metav1.GetOptions{})
	sec.Annotations = map[string]string{SyncedAnnotation: Digest(hash)}
	kube.CoreV1().Secrets(ns).Update(t.Context(), sec, metav1.UpdateOptions{})
	if err := WaitSynced(t.Context(), kube, ns, hash, time.Second, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
}
