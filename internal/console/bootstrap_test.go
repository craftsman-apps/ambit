package console

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/adminpw"
	"github.com/dexidp/dex/api/v2"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// fakeDex records calls; embedding the interface panics on any call we did not expect.
type fakeDex struct {
	api.DexClient
	clients   map[string]*api.Client
	passwords map[string][]byte
	calls     []string
	failSet   error // CreatePassword answers this when it is set
}

func newFakeDex() *fakeDex {
	return &fakeDex{clients: map[string]*api.Client{}, passwords: map[string][]byte{}}
}

func (f *fakeDex) CreateClient(_ context.Context, in *api.CreateClientReq, _ ...grpc.CallOption) (*api.CreateClientResp, error) {
	f.calls = append(f.calls, "CreateClient")
	if _, ok := f.clients[in.Client.Id]; ok {
		return &api.CreateClientResp{AlreadyExists: true}, nil
	}
	f.clients[in.Client.Id] = in.Client
	return &api.CreateClientResp{Client: in.Client}, nil
}

func (f *fakeDex) DeleteClient(_ context.Context, in *api.DeleteClientReq, _ ...grpc.CallOption) (*api.DeleteClientResp, error) {
	f.calls = append(f.calls, "DeleteClient")
	delete(f.clients, in.Id)
	return &api.DeleteClientResp{}, nil
}

func (f *fakeDex) UpdateClient(_ context.Context, in *api.UpdateClientReq, _ ...grpc.CallOption) (*api.UpdateClientResp, error) {
	f.calls = append(f.calls, "UpdateClient")
	f.clients[in.Id].RedirectUris = in.RedirectUris
	return &api.UpdateClientResp{}, nil
}

func (f *fakeDex) CreatePassword(_ context.Context, in *api.CreatePasswordReq, _ ...grpc.CallOption) (*api.CreatePasswordResp, error) {
	f.calls = append(f.calls, "CreatePassword")
	if f.failSet != nil {
		return nil, f.failSet
	}
	if _, ok := f.passwords[in.Password.Email]; ok {
		return &api.CreatePasswordResp{AlreadyExists: true}, nil
	}
	f.passwords[in.Password.Email] = in.Password.Hash
	return &api.CreatePasswordResp{}, nil
}

func (f *fakeDex) UpdatePassword(_ context.Context, in *api.UpdatePasswordReq, _ ...grpc.CallOption) (*api.UpdatePasswordResp, error) {
	f.calls = append(f.calls, "UpdatePassword")
	f.passwords[in.Email] = in.NewHash
	return &api.UpdatePasswordResp{}, nil
}

const ns = "ambit-system"
const pub = "http://console.localtest.me:8080"

func TestBootstrapFirstStart(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	keys, err := Bootstrap(t.Context(), kube, dex, ns, pub, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys.SessionKey) != 32 || keys.ClientSecret == "" {
		t.Fatalf("keys not generated: %+v", keys)
	}
	c := dex.clients[ClientID]
	if c == nil || c.Secret != keys.ClientSecret || c.RedirectUris[0] != pub+"/auth/callback" {
		t.Fatalf("dex client wrong: %+v", c)
	}
	// The CLI makes and shows the admin password; a console that starts first makes none.
	if _, err := kube.CoreV1().Secrets(ns).Get(t.Context(), AdminSecret, metav1.GetOptions{}); err == nil {
		t.Fatal("the console made an admin Secret on its own")
	}
	if len(dex.passwords) != 0 {
		t.Fatal("Dex has an admin password nobody knows")
	}
}

// setAdminPassword is what the CLI does: only the hash goes into the Secret.
func setAdminPassword(t *testing.T, kube *fake.Clientset, pw string) {
	t.Helper()
	hash, err := adminpw.Hash(pw)
	if err != nil {
		t.Fatal(err)
	}
	if err := adminpw.Store(t.Context(), kube, ns, hash); err != nil {
		t.Fatal(err)
	}
}

func TestBootstrapPutsTheHashIntoDexAndMarksTheSecret(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	setAdminPassword(t, kube, "first password")
	if _, err := Bootstrap(t.Context(), kube, dex, ns, pub, true); err != nil {
		t.Fatal(err)
	}
	sec, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), AdminSecret, metav1.GetOptions{})
	if err := bcrypt.CompareHashAndPassword(dex.passwords[BootstrapEmail], []byte("first password")); err != nil {
		t.Fatalf("Dex does not hold the hash of the password: %v", err)
	}
	if string(dex.passwords[BootstrapEmail]) != string(sec.Data["hash"]) || sec.Annotations[adminpw.SyncedAnnotation] != adminpw.Mark(sec.Data["hash"]) {
		t.Fatal("the Secret is not marked as synced with the hash that Dex holds")
	}
	if _, ok := sec.Data["password"]; ok {
		t.Fatal("a plain password key exists")
	}
}

func TestSyncAdminPeriodicRunSendsOnlyANewHash(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	setAdminPassword(t, kube, "one")
	known, err := SyncAdmin(t.Context(), kube, dex, ns, AdminSync{})
	if err != nil {
		t.Fatal(err)
	}
	dex.calls = nil
	if k, err := SyncAdmin(t.Context(), kube, dex, ns, known); err != nil || k.Seen != known.Seen || k.Applied != known.Applied || len(dex.calls) != 0 {
		t.Fatalf("a hash that Dex holds was sent again: %v %v", dex.calls, err)
	}
	setAdminPassword(t, kube, "two") // a reset: the new hash has no mark
	known, err = SyncAdmin(t.Context(), kube, dex, ns, known)
	if err != nil {
		t.Fatal(err)
	}
	if bcrypt.CompareHashAndPassword(dex.passwords[BootstrapEmail], []byte("two")) != nil {
		t.Fatal("the reset password does not work in Dex")
	}
	dex.calls = nil
	if _, err := SyncAdmin(t.Context(), kube, dex, ns, AdminSync{}); err != nil || len(dex.calls) == 0 {
		t.Fatalf("a start must send the hash (Dex may have lost it): %v %v", dex.calls, err)
	}
}

// A Secret that is restored from a copy, or applied by GitOps from one, has a mark of its own. The mark is for the CLI only.
func TestSyncAdminDoesNotTrustTheMarkInTheSecret(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	setAdminPassword(t, kube, "one")
	known, _ := SyncAdmin(t.Context(), kube, dex, ns, AdminSync{})
	setAdminPassword(t, kube, "two")
	h, _ := adminpw.Hash("two")
	sec, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), AdminSecret, metav1.GetOptions{})
	sec.Data["hash"] = h
	sec.Annotations = map[string]string{adminpw.SyncedAnnotation: adminpw.Mark(h)} // the copy says that Dex has it
	if _, err := kube.CoreV1().Secrets(ns).Update(t.Context(), sec, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := SyncAdmin(t.Context(), kube, dex, ns, known); err != nil {
		t.Fatal(err)
	}
	if bcrypt.CompareHashAndPassword(dex.passwords[BootstrapEmail], []byte("two")) != nil {
		t.Fatal("Dex keeps the old hash because the Secret says that it is synced")
	}
}

func TestSyncAdminRefusesABcryptCostThatDexRefuses(t *testing.T) {
	for _, cost := range []int{4, 9, 17} {
		h, err := bcrypt.GenerateFromPassword([]byte("pw"), cost)
		if err != nil {
			t.Fatal(err)
		}
		kube, dex := fake.NewClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: AdminSecret, Namespace: ns},
			Data: map[string][]byte{"hash": h}}), newFakeDex()
		dex.passwords[BootstrapEmail] = []byte("the hash that Dex held before")
		r, err := SyncAdmin(t.Context(), kube, dex, ns, AdminSync{})
		if err == nil || !strings.Contains(err.Error(), "cost") {
			t.Fatalf("cost %d: want an error that names the cost, got %v", cost, err)
		}
		if _, ok := dex.passwords[BootstrapEmail]; ok || r.Seen != "" {
			t.Fatalf("cost %d: the old password still signs in (a hash that is refused must remove it)", cost)
		}
		if ok, _ := BootstrapPasswordCheck(kube, ns)(t.Context(), "pw"); ok {
			t.Fatalf("cost %d: the console accepted a hash that Dex refuses", cost)
		}
	}
}

// A Secret that exists but has no usable hash removes the password like a missing Secret: nobody signs in with a password
// that no Secret shows (an operator who writes a new hash by hand with the wrong cost has changed the password).
func TestSyncAdminRemovesTheDexPasswordOfASecretWithNoHashKey(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	setAdminPassword(t, kube, "one")
	r, err := SyncAdmin(t.Context(), kube, dex, ns, AdminSync{})
	if err != nil || len(dex.passwords) != 1 {
		t.Fatalf("setup: %v", err)
	}
	sec, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), AdminSecret, metav1.GetOptions{})
	sec.Data = map[string][]byte{"email": []byte(BootstrapEmail)}
	if _, err := kube.CoreV1().Secrets(ns).Update(t.Context(), sec, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	r2, err := SyncAdmin(t.Context(), kube, dex, ns, r)
	if err == nil || !strings.Contains(err.Error(), "no key hash") {
		t.Fatalf("want a reason, got %v", err)
	}
	if _, ok := dex.passwords[BootstrapEmail]; ok || r2.Seen != "" || r2.Applied != "" {
		t.Fatalf("the old password still signs in: %+v", r2)
	}
}

func TestSyncAdminRefusesAPlainPasswordOfMoreThan72Bytes(t *testing.T) {
	long := strings.Repeat("x", 73)
	kube, dex := fake.NewClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: AdminSecret, Namespace: ns},
		Data: map[string][]byte{"password": []byte(long)}}), newFakeDex()
	_, err := SyncAdmin(t.Context(), kube, dex, ns, AdminSync{})
	if err == nil || !strings.Contains(err.Error(), "72") || strings.Contains(err.Error(), long) {
		t.Fatalf("want an error that names the limit and not the value, got %v", err)
	}
}

// A bad value in the admin Secret must not stop the console (SSO admins would be locked out too).
func TestBootstrapStartsWithABadAdminSecret(t *testing.T) {
	kube, dex := fake.NewClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: AdminSecret, Namespace: ns},
		Data: map[string][]byte{"hash": []byte("junk")}}), newFakeDex()
	keys, err := Bootstrap(t.Context(), kube, dex, ns, pub, true)
	if err != nil {
		t.Fatalf("the console did not start: %v", err)
	}
	if len(keys.SessionKey) == 0 || keys.Admin.Seen != "" {
		t.Fatalf("keys: %+v", keys)
	}
}

func TestWatchAdminReportsEachChangeAfterTheStart(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	setAdminPassword(t, kube, "one")
	keys, err := Bootstrap(t.Context(), kube, dex, ns, pub, true)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	changed, done := make(chan struct{}, 4), make(chan struct{})
	go func() {
		defer close(done)
		WatchAdmin(ctx, kube, dex, ns, keys.Admin, 5*time.Millisecond, func(error) {}, func() { changed <- struct{}{} })
	}()
	defer func() { cancel(); <-done }()
	wait := func(what string) {
		t.Helper()
		select {
		case <-changed:
		case <-time.After(5 * time.Second):
			t.Fatalf("no change reported: %s", what)
		}
	}
	select {
	case <-changed:
		t.Fatal("a change was reported with no change")
	case <-time.After(100 * time.Millisecond):
	}
	setAdminPassword(t, kube, "two")
	wait("a reset")
	if bcrypt.CompareHashAndPassword(dex.passwords[BootstrapEmail], []byte("two")) != nil {
		t.Fatal("the reset password does not work in Dex")
	}
	kube.CoreV1().Secrets(ns).Delete(t.Context(), AdminSecret, metav1.DeleteOptions{})
	wait("a deleted Secret")
	if _, ok := dex.passwords[BootstrapEmail]; ok {
		t.Fatal("the password stays in Dex after the Secret was deleted")
	}
}

func TestSyncAdminRefusesAHashThatIsNotBcrypt(t *testing.T) {
	kube, dex := fake.NewClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: AdminSecret, Namespace: ns},
		Data: map[string][]byte{"hash": []byte("not a hash")}}), newFakeDex()
	if _, err := SyncAdmin(t.Context(), kube, dex, ns, AdminSync{}); err == nil || strings.Contains(err.Error(), "not a hash") {
		t.Fatalf("want an error that does not repeat the value, got %v", err)
	}
	if len(dex.passwords) != 0 {
		t.Fatal("junk reached Dex")
	}
}

// An install from 0.9.0 or earlier has the plain password in the Secret and its bcrypt hash in Dex.
func TestUpgradeFromPlainSecretKeepsTheAdminAndRemovesThePlainPassword(t *testing.T) {
	const old = "pw-of-a-0.9.0-install"
	oldHash, _ := bcrypt.GenerateFromPassword([]byte(old), bcrypt.DefaultCost)
	kube := fake.NewClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: AdminSecret, Namespace: ns},
		Data: map[string][]byte{"email": []byte(BootstrapEmail), "password": []byte(old)}})
	dex := newFakeDex()
	dex.passwords[BootstrapEmail] = oldHash
	if _, err := Bootstrap(t.Context(), kube, dex, ns, pub, true); err != nil {
		t.Fatal(err)
	}
	sec, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), AdminSecret, metav1.GetOptions{})
	if _, ok := sec.Data["password"]; ok {
		t.Fatal("the plain password is still in the Secret after the upgrade")
	}
	for k, v := range sec.Data {
		if strings.Contains(string(v), old) {
			t.Fatalf("key %s still holds the plain password", k)
		}
	}
	for name, hash := range map[string][]byte{"Secret": sec.Data["hash"], "Dex": dex.passwords[BootstrapEmail]} {
		if bcrypt.CompareHashAndPassword(hash, []byte(old)) != nil {
			t.Fatalf("the old password no longer works in the %s: the admin is locked out", name)
		}
	}
	if ok, err := BootstrapPasswordCheck(kube, ns)(t.Context(), old); !ok || err != nil {
		t.Fatalf("the password step refuses the old password: %v %v", ok, err)
	}
	// A restart does not change anything again.
	before := string(sec.Data["hash"])
	if _, err := Bootstrap(t.Context(), kube, dex, ns, pub, true); err != nil {
		t.Fatal(err)
	}
	sec, _ = kube.CoreV1().Secrets(ns).Get(t.Context(), AdminSecret, metav1.GetOptions{})
	if string(sec.Data["hash"]) != before {
		t.Fatal("the hash changed on the second start")
	}
}

// A reset on an old install writes a hash while the plain key is still there: the new hash wins and the plain key goes.
func TestResetOnAPlainSecretWinsOverTheOldPassword(t *testing.T) {
	kube := fake.NewClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: AdminSecret, Namespace: ns},
		Data: map[string][]byte{"email": []byte(BootstrapEmail), "password": []byte("old")}})
	dex := newFakeDex()
	hash, _ := adminpw.Hash("new")
	sec, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), AdminSecret, metav1.GetOptions{})
	sec.Data["hash"] = hash
	kube.CoreV1().Secrets(ns).Update(t.Context(), sec, metav1.UpdateOptions{})
	if _, err := SyncAdmin(t.Context(), kube, dex, ns, AdminSync{}); err != nil {
		t.Fatal(err)
	}
	sec, _ = kube.CoreV1().Secrets(ns).Get(t.Context(), AdminSecret, metav1.GetOptions{})
	if _, ok := sec.Data["password"]; ok || bcrypt.CompareHashAndPassword(dex.passwords[BootstrapEmail], []byte("new")) != nil {
		t.Fatal("the old password was kept")
	}
}

func TestBootstrapIsIdempotent(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	setAdminPassword(t, kube, "a password")
	k1, _ := Bootstrap(t.Context(), kube, dex, ns, pub, true)
	hash1 := string(dex.passwords[BootstrapEmail])
	dex.calls = nil
	k2, err := Bootstrap(t.Context(), kube, dex, ns, pub, true)
	if err != nil {
		t.Fatal(err)
	}
	if string(k1.SessionKey) != string(k2.SessionKey) || k1.ClientSecret != k2.ClientSecret {
		t.Fatal("keys changed on restart; every session and the Dex client would break")
	}
	if string(dex.passwords[BootstrapEmail]) != hash1 {
		t.Fatal("admin password changed on restart")
	}
	for _, c := range dex.calls {
		if c == "DeleteClient" {
			t.Fatalf("unexpected %s on restart (calls %v)", c, dex.calls)
		}
	}
}

func TestBootstrapRecreatesClientWhenKeysSecretLost(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	Bootstrap(t.Context(), kube, dex, ns, pub, true)
	kube.CoreV1().Secrets(ns).Delete(t.Context(), KeysSecret, metav1.DeleteOptions{})
	k, err := Bootstrap(t.Context(), kube, dex, ns, pub, true)
	if err != nil {
		t.Fatal(err)
	}
	if dex.clients[ClientID].Secret != k.ClientSecret {
		t.Fatal("Dex still has the old client secret; sign-in would fail")
	}
}

// Deleting the Secret removes the password (the 0.9.0 recipe for a new one): no password works that no Secret shows.
func TestBootstrapRemovesTheDexPasswordWhenAdminSecretLost(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	setAdminPassword(t, kube, "a password")
	Bootstrap(t.Context(), kube, dex, ns, pub, true)
	kube.CoreV1().Secrets(ns).Delete(t.Context(), AdminSecret, metav1.DeleteOptions{})
	if _, err := Bootstrap(t.Context(), kube, dex, ns, pub, true); err != nil {
		t.Fatal(err)
	}
	if _, err := kube.CoreV1().Secrets(ns).Get(t.Context(), AdminSecret, metav1.GetOptions{}); err == nil {
		t.Fatal("the console made a Secret on its own")
	}
	if _, ok := dex.passwords[BootstrapEmail]; ok {
		t.Fatal("Dex still accepts the old password with no Secret")
	}
	if ok, _ := BootstrapPasswordCheck(kube, ns)(t.Context(), "a password"); ok {
		t.Fatal("the password step passed without a Secret")
	}
}

func TestBootstrapUpdatesRedirectWhenURLChanges(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	Bootstrap(t.Context(), kube, dex, ns, pub, true)
	if _, err := Bootstrap(t.Context(), kube, dex, ns, "https://ambit.acme.com", true); err != nil {
		t.Fatal(err)
	}
	if got := dex.clients[ClientID].RedirectUris[0]; got != "https://ambit.acme.com/auth/callback" {
		t.Fatalf("redirect not updated: %s", got)
	}
}

func (f *fakeDex) DeletePassword(_ context.Context, in *api.DeletePasswordReq, _ ...grpc.CallOption) (*api.DeletePasswordResp, error) {
	f.calls = append(f.calls, "DeletePassword")
	if _, ok := f.passwords[in.Email]; !ok {
		return &api.DeletePasswordResp{NotFound: true}, nil
	}
	delete(f.passwords, in.Email)
	return &api.DeletePasswordResp{}, nil
}

func TestBootstrapDisabledRemovesAdmin(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	setAdminPassword(t, kube, "a password")
	if _, err := Bootstrap(t.Context(), kube, dex, ns, pub, true); err != nil {
		t.Fatal(err)
	}
	if _, err := Bootstrap(t.Context(), kube, dex, ns, pub, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := dex.passwords[BootstrapEmail]; ok {
		t.Fatal("bootstrap password still in Dex after disabling")
	}
	if _, err := kube.CoreV1().Secrets(ns).Get(t.Context(), AdminSecret, metav1.GetOptions{}); err == nil {
		t.Fatal("stale admin password Secret left behind")
	}
	if dex.clients[ClientID] == nil {
		t.Fatal("disabling the bootstrap admin must not remove the console's Dex client")
	}
}

func TestBootstrapDisabledOnFirstStartCreatesNoAdmin(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	if _, err := Bootstrap(t.Context(), kube, dex, ns, pub, false); err != nil {
		t.Fatal(err)
	}
	if len(dex.passwords) != 0 {
		t.Fatal("admin created although disabled")
	}
	// Running again stays quiet: DeletePassword on a missing entry is not an error.
	if _, err := Bootstrap(t.Context(), kube, dex, ns, pub, false); err != nil {
		t.Fatal(err)
	}
}

func TestBootstrapPasswordCheck(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	check := BootstrapPasswordCheck(kube, ns)
	if ok, err := check(t.Context(), "anything"); ok || err != nil {
		t.Fatalf("no Secret yet: %v %v", ok, err)
	}
	const pw = "Right-Password-24-chars"
	setAdminPassword(t, kube, pw)
	if _, err := Bootstrap(t.Context(), kube, dex, ns, pub, true); err != nil {
		t.Fatal(err)
	}
	for pass, want := range map[string]bool{pw: true, pw + "x": false, pw[:len(pw)-1]: false, "": false, strings.ToUpper(pw): false} {
		if ok, err := check(t.Context(), pass); ok != want || err != nil {
			t.Errorf("%q: %v %v, want %v", pass, ok, err, want)
		}
	}
	// A Secret that holds only the plain key (not yet converted) passes nothing: no code path compares with a plain password.
	kube.CoreV1().Secrets(ns).Update(t.Context(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: AdminSecret, Namespace: ns},
		Data: map[string][]byte{"password": []byte(pw)}}, metav1.UpdateOptions{})
	if ok, _ := check(t.Context(), pw); ok {
		t.Fatal("a plain password in the Secret was accepted")
	}
	// without the bootstrap admin the Secret is deleted and nothing passes
	if _, err := Bootstrap(t.Context(), kube, dex, ns, pub, false); err != nil {
		t.Fatal(err)
	}
	if ok, _ := check(t.Context(), pw); ok {
		t.Fatal("the password passed after the bootstrap admin was removed")
	}
}

// notFoundOnce makes Dex answer "not found" to the first UpdatePassword: the account was deleted between the two calls.
type notFoundOnce struct {
	*fakeDex
	done bool
}

func (f *notFoundOnce) UpdatePassword(ctx context.Context, in *api.UpdatePasswordReq, o ...grpc.CallOption) (*api.UpdatePasswordResp, error) {
	if !f.done {
		f.done = true
		f.calls = append(f.calls, "UpdatePassword")
		delete(f.passwords, in.Email)
		return &api.UpdatePasswordResp{NotFound: true}, nil
	}
	return f.fakeDex.UpdatePassword(ctx, in, o...)
}

func TestSyncAdminCreatesTheAccountAgainWhenDexLostItBetweenTheCalls(t *testing.T) {
	kube, dex := fake.NewClientset(), &notFoundOnce{fakeDex: newFakeDex()}
	dex.passwords[BootstrapEmail] = []byte("something old") // CreatePassword answers AlreadyExists
	setAdminPassword(t, kube, "a password")
	if _, err := SyncAdmin(t.Context(), kube, dex, ns, AdminSync{}); err != nil {
		t.Fatal(err)
	}
	if bcrypt.CompareHashAndPassword(dex.passwords[BootstrapEmail], []byte("a password")) != nil {
		t.Fatal("Dex has no working password for the admin after its account was deleted during the sync")
	}
}

func TestSyncAdminSetsDexAgainAfterAWriteConflict(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	setAdminPassword(t, kube, "first")
	second, _ := adminpw.Hash("second")
	conflicts := 0
	kube.PrependReactor("update", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		if conflicts == 0 { // the CLI writes a new hash while the console sets Dex (written straight into the tracker: a reactor holds the fake's lock)
			conflicts++
			kube.Tracker().Update(corev1.SchemeGroupVersion.WithResource("secrets"), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: AdminSecret, Namespace: ns},
				Data: map[string][]byte{"email": []byte(BootstrapEmail), "hash": second}}, ns)
			return true, nil, apierrors.NewConflict(corev1.Resource("secrets"), AdminSecret, errors.New("changed"))
		}
		return false, nil, nil
	})
	if _, err := SyncAdmin(t.Context(), kube, dex, ns, AdminSync{}); err != nil {
		t.Fatal(err)
	}
	if bcrypt.CompareHashAndPassword(dex.passwords[BootstrapEmail], []byte("second")) != nil {
		t.Fatal("Dex kept the hash that was replaced during the sync; the new password would not work")
	}
	sec, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), AdminSecret, metav1.GetOptions{})
	if sec.Annotations[adminpw.SyncedAnnotation] != adminpw.Mark(sec.Data["hash"]) {
		t.Fatal("the Secret is not marked with the hash that Dex holds")
	}
}

func TestSyncAdminRemovesKubectlsCopyOfThePlainPassword(t *testing.T) {
	kube := fake.NewClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: AdminSecret, Namespace: ns,
		Annotations: map[string]string{adminpw.LastApplied: `{"stringData":{"password":"plain-from-kubectl-apply"}}`}},
		Data: map[string][]byte{"email": []byte(BootstrapEmail), "password": []byte("plain-from-kubectl-apply")}})
	if _, err := SyncAdmin(t.Context(), kube, newFakeDex(), ns, AdminSync{}); err != nil {
		t.Fatal(err)
	}
	sec, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), AdminSecret, metav1.GetOptions{})
	for k, v := range sec.Annotations {
		if strings.Contains(v, "plain-from-kubectl-apply") {
			t.Fatalf("annotation %s still holds the plain password", k)
		}
	}
}

// The annotation is for the CLI: it must not hold the hash (tools show annotations in full).
func TestTheSyncMarkIsTheSaltNotTheHash(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	setAdminPassword(t, kube, "one")
	if _, err := SyncAdmin(t.Context(), kube, dex, ns, AdminSync{}); err != nil {
		t.Fatal(err)
	}
	sec, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), AdminSecret, metav1.GetOptions{})
	mark := sec.Annotations[adminpw.SyncedAnnotation]
	if len(mark) != 22 || strings.Contains(string(sec.Data["hash"][29:]), mark) || !strings.Contains(string(sec.Data["hash"]), mark) {
		t.Fatalf("the mark must be the 22 characters of the salt, got %q", mark)
	}
}

// Dex fails once during the start: the password did not change, so the first good run is no change.
func TestAFailedDexCallAtTheStartIsNoChangeOfThePassword(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	setAdminPassword(t, kube, "one")
	if _, err := Bootstrap(t.Context(), kube, dex, ns, pub, true); err != nil {
		t.Fatal(err)
	}
	dex.failSet = errors.New("dex is starting")
	delete(dex.passwords, BootstrapEmail)
	keys, err := Bootstrap(t.Context(), kube, dex, ns, pub, true)
	if err != nil {
		t.Fatalf("the console did not start: %v", err)
	}
	if keys.Admin.Seen == "" || keys.Admin.Applied != "" || keys.Admin.Fresh {
		t.Fatalf("state after a failed Dex call: %+v", keys.Admin)
	}
	dex.failSet = nil
	next, err := SyncAdmin(t.Context(), kube, dex, ns, keys.Admin)
	if err != nil || next.Seen != keys.Admin.Seen || bcrypt.CompareHashAndPassword(dex.passwords[BootstrapEmail], []byte("one")) != nil {
		t.Fatalf("the next run: %+v %v", next, err)
	}
}

// A hash that the CLI wrote while the console was not running has no mark: the start finds it fresh, for the record.
func TestAHashThatNoConsoleHasAppliedIsFreshAtTheStart(t *testing.T) {
	kube, dex := fake.NewClientset(), newFakeDex()
	setAdminPassword(t, kube, "one")
	keys, _ := Bootstrap(t.Context(), kube, dex, ns, pub, true)
	if !keys.Admin.Fresh {
		t.Fatal("a hash with no mark must be fresh")
	}
	keys, _ = Bootstrap(t.Context(), kube, dex, ns, pub, true)
	if keys.Admin.Fresh {
		t.Fatal("a hash that is marked is not fresh")
	}
	// An install from 0.9.0 keeps its password: the conversion is no change.
	kube2 := fake.NewClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: AdminSecret, Namespace: ns},
		Data: map[string][]byte{"email": []byte(BootstrapEmail), "password": []byte("old")}})
	if keys, _ = Bootstrap(t.Context(), kube2, newFakeDex(), ns, pub, true); keys.Admin.Fresh {
		t.Fatal("the conversion of a 0.9.0 Secret is not a change of the password")
	}
}
