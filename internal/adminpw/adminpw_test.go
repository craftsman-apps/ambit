package adminpw

import (
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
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
	costed := func(cost int) []byte {
		h, err := bcrypt.GenerateFromPassword([]byte(pw), cost)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	tooHigh := []byte(strings.Replace(string(hash), "$12$", "$17$", 1)) // the cost is read from the text
	for _, c := range []struct {
		name string
		hash []byte
		pw   string
		want bool
	}{
		{"right password", hash, pw, true},
		{"the lowest cost that Dex accepts", costed(MinCost), pw, true},
		{"a cost below what Dex accepts (htpasswd -B without -C makes 5)", costed(5), pw, false},
		{"a cost above what Dex accepts", tooHigh, pw, false},
		{"wrong password", hash, pw + "x", false},
		{"empty password", hash, "", false},
		{"the right start followed by more than bcrypt reads", hash, pw + strings.Repeat("x", 80), false},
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
	sec.Annotations = map[string]string{SyncedAnnotation: Mark(hash)}
	kube.CoreV1().Secrets(ns).Update(t.Context(), sec, metav1.UpdateOptions{})
	if err := WaitSynced(t.Context(), kube, ns, hash, time.Second, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

func TestStoreWritesOnlyForAConsoleThatReadsTheHash(t *testing.T) {
	hash, _ := Hash("x")
	console := func(ann map[string]string) *appsv1.Deployment {
		return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "ambit-console", Namespace: ns, Annotations: ann}}
	}
	for _, c := range []struct {
		name string
		objs []runtime.Object
		ok   bool
	}{
		{"a console of an older release (no mark)", []runtime.Object{console(nil)}, false},
		{"a console that reads the hash", []runtime.Object{console(map[string]string{ConsoleAnnotation: "hash"})}, true},
		{"no console Deployment known (another name, GitOps)", nil, true},
	} {
		kube := fake.NewClientset(c.objs...)
		err := Store(t.Context(), kube, ns, hash)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok=%v", c.name, err, c.ok)
		}
		if _, gerr := kube.CoreV1().Secrets(ns).Get(t.Context(), Secret, metav1.GetOptions{}); (gerr == nil) != c.ok {
			t.Errorf("%s: the Secret exists = %v, want %v (an older console must find its plain key untouched)", c.name, gerr == nil, c.ok)
		}
	}
}

func TestStoreRemovesKubectlsCopyOfAPlainPassword(t *testing.T) {
	kube := fake.NewClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: Secret, Namespace: ns,
		Annotations: map[string]string{LastApplied: `{"stringData":{"password":"plain"}}`}}, Data: map[string][]byte{"password": []byte("plain")}})
	hash, _ := Hash("new")
	if err := Store(t.Context(), kube, ns, hash); err != nil {
		t.Fatal(err)
	}
	sec, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), Secret, metav1.GetOptions{})
	if _, ok := sec.Annotations[LastApplied]; ok {
		t.Fatal("the last-applied copy of the plain password is still there")
	}
}

func TestWaitSyncedStopsWhenAnotherPasswordWasSet(t *testing.T) {
	kube := fake.NewClientset()
	mine, _ := Hash("mine")
	other, _ := Hash("other")
	Store(t.Context(), kube, ns, other)
	err := WaitSynced(t.Context(), kube, ns, mine, time.Minute, 10*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "another password") {
		t.Fatalf("want an immediate error about another password, got %v", err)
	}
}
