package console

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/capture"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func newKeys() (*CaptureKeys, *fake.Clientset) {
	kube := fake.NewSimpleClientset()
	return &CaptureKeys{Kube: kube, Namespace: testNS}, kube
}

func pubKeysMap(t *testing.T, kube *fake.Clientset) map[string]string {
	t.Helper()
	cm, err := kube.CoreV1().ConfigMaps(testNS).Get(context.Background(), capture.PubKeysConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return cm.Data
}

// What the receiver reads (the public key and the salt) is enough to seal; only the Secret's private key opens it.
func TestProvisionMakesAKeyPairThatSealsAndOpens(t *testing.T) {
	k, kube := newKeys()
	ctx := context.Background()
	if err := k.Provision(ctx, "cw-abc"); err != nil {
		t.Fatal(err)
	}
	data := pubKeysMap(t, kube)
	if data["salt"] == "" || data["window.cw-abc"] == "" {
		t.Fatalf("the ConfigMap has %v", data)
	}
	for key := range data {
		if key != "salt" && key != "window.cw-abc" {
			t.Fatalf("unexpected key %q", key)
		}
	}
	// The ConfigMap is the receiver's whole view: parse it the way the receiver does and seal.
	reader := &capture.ConfigMapKeys{Client: kube, Namespace: testNS}
	reader.Load(canceled())
	pub, ok := reader.PublicKey("cw-abc", "")
	if !ok {
		t.Fatal("the receiver finds no key")
	}
	w := capture.Where{Window: "cw-abc", SubjectHash: capture.SubjectHash(reader.Salt(), "dev.042@corp.example"), Step: "s1", Part: "prompt"}
	sealed, err := capture.Seal(pub, w, []byte("secret words"))
	if err != nil {
		t.Fatal(err)
	}
	priv, err := k.PrivateKey(ctx, "cw-abc")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := capture.Open(priv, w, sealed); err != nil || string(got) != "secret words" {
		t.Fatalf("%q %v", got, err)
	}
	// The private key is in the Secret, and nowhere the receiver reads.
	sec, err := kube.CoreV1().Secrets(testNS).Get(ctx, "ambit-capture-keys-cw-abc", metav1.GetOptions{})
	if err != nil || len(sec.Data["private"]) != 32 {
		t.Fatalf("%v %v", sec, err)
	}
	if raw, _ := base64.StdEncoding.DecodeString(data["window.cw-abc"]); string(raw) == string(sec.Data["private"]) {
		t.Fatal("the private key is in the ConfigMap")
	}
}

// Safe to repeat: a second call keeps the first key pair and the salt (content sealed to the first key must stay readable).
func TestProvisionIsIdempotentAndKeepsTheSalt(t *testing.T) {
	k, kube := newKeys()
	ctx := context.Background()
	if err := k.Provision(ctx, "cw-abc"); err != nil {
		t.Fatal(err)
	}
	first := pubKeysMap(t, kube)
	if err := k.Provision(ctx, "cw-abc"); err != nil {
		t.Fatal(err)
	}
	if err := k.Provision(ctx, "cw-two"); err != nil {
		t.Fatal(err)
	}
	second := pubKeysMap(t, kube)
	if second["salt"] != first["salt"] || second["window.cw-abc"] != first["window.cw-abc"] || second["window.cw-two"] == "" ||
		second["window.cw-two"] == second["window.cw-abc"] {
		t.Fatalf("%v then %v", first, second)
	}
}

// A crash between the Secret and the ConfigMap leaves a Secret with no public key: the next call repairs it with the same pair.
func TestProvisionRepairsAMissingPublicKey(t *testing.T) {
	k, kube := newKeys()
	ctx := context.Background()
	if err := k.Provision(ctx, "cw-abc"); err != nil {
		t.Fatal(err)
	}
	want := pubKeysMap(t, kube)["window.cw-abc"]
	cm, _ := kube.CoreV1().ConfigMaps(testNS).Get(ctx, capture.PubKeysConfigMap, metav1.GetOptions{})
	delete(cm.Data, "window.cw-abc")
	if _, err := kube.CoreV1().ConfigMaps(testNS).Update(ctx, cm, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := k.Provision(ctx, "cw-abc"); err != nil {
		t.Fatal(err)
	}
	if got := pubKeysMap(t, kube)["window.cw-abc"]; got != want {
		t.Fatalf("a new pair was made: %s vs %s", got, want)
	}
}

// After Destroy nothing can open the content: the private key is gone, and the receiver has no key to seal to.
func TestDestroyRemovesBothKeysAndIsIdempotent(t *testing.T) {
	k, kube := newKeys()
	ctx := context.Background()
	for _, n := range []string{"cw-abc", "cw-two"} {
		if err := k.Provision(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := k.Destroy(ctx, "cw-abc"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := kube.CoreV1().Secrets(testNS).Get(ctx, "ambit-capture-keys-cw-abc", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the private key is still there: %v", err)
	}
	if _, err := k.PrivateKey(ctx, "cw-abc"); err == nil {
		t.Fatal("the private key was read after Destroy")
	}
	data := pubKeysMap(t, kube)
	if _, ok := data["window.cw-abc"]; ok || data["window.cw-two"] == "" || data["salt"] == "" {
		t.Fatalf("%v", data)
	}
	if err := k.Destroy(ctx, "cw-never"); err != nil { // a window that never had keys
		t.Fatal(err)
	}
}

func TestEraseMarksThePersonForTheReceiver(t *testing.T) {
	k, kube := newKeys()
	ctx := context.Background()
	if err := k.Provision(ctx, "cw-abc"); err != nil {
		t.Fatal(err)
	}
	hash, err := k.SubjectHash(ctx, "Dev.042@corp.example")
	if err != nil {
		t.Fatal(err)
	}
	if err := k.MarkErased(ctx, hash); err != nil {
		t.Fatal(err)
	}
	if err := k.MarkErased(ctx, hash); err != nil {
		t.Fatal(err)
	}
	reader := &capture.ConfigMapKeys{Client: kube, Namespace: testNS}
	reader.Load(canceled())
	if !reader.Erased(hash) || reader.Erased("00000000000000000000000000000000") {
		t.Fatalf("erased: %v", pubKeysMap(t, kube))
	}
	// The same email, in any case, is the same person (the receiver lower-cases like the gateway).
	if h2, _ := k.SubjectHash(ctx, "dev.042@corp.example"); h2 != hash {
		t.Fatal("the hash depends on the case of the email")
	}
}

// An erased mark of a person record keeps the person's period (and accumulates the periods of an address's erasures), so
// the Sessions copy deletes only those periods; a mark with no periods applies to the whole address.
func TestErasedMarkPeriods(t *testing.T) {
	k, _ := newKeys()
	ctx := context.Background()
	if err := k.Provision(ctx, "cw-a"); err != nil {
		t.Fatal(err)
	}
	hash, err := k.SubjectHash(ctx, "two@example.com")
	if err != nil {
		t.Fatal(err)
	}
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(2 * time.Hour)
	if err := k.MarkErasedPeriod(ctx, hash, time.Time{}, t1); err != nil {
		t.Fatal(err)
	}
	if err := k.MarkErasedPeriod(ctx, hash, time.Time{}, t1); err != nil { // safe to repeat
		t.Fatal(err)
	}
	if err := k.MarkErasedPeriod(ctx, hash, t1, t2); err != nil {
		t.Fatal(err)
	}
	marks, err := k.ErasedMarkScopes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ps := marks[hash]
	if len(ps) != 2 || !ps[0].From.IsZero() || !ps[0].To.Equal(t1) || !ps[1].From.Equal(t1) || !ps[1].To.Equal(t2) {
		t.Fatalf("periods: %+v", ps)
	}
	if hashes, _ := k.ErasedMarks(ctx); len(hashes) != 1 || hashes[0] != hash {
		t.Fatalf("marks: %v", hashes)
	}
	// A mark without a period is the whole address.
	legacy := "bbbb0000bbbb0000bbbb0000bbbb0000"
	if err := k.MarkErased(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	marks, _ = k.ErasedMarkScopes(ctx)
	if ps, ok := marks[legacy]; !ok || ps != nil {
		t.Fatalf("legacy mark periods: %+v, ok %v", ps, ok)
	}
}

func canceled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

type fakeEraseRecords map[string]ErasedPerson

func (f fakeEraseRecords) EraseRecords(context.Context) (map[string]ErasedPerson, error) {
	return f, nil
}

type failingEraseRecords struct{}

func (failingEraseRecords) EraseRecords(context.Context) (map[string]ErasedPerson, error) {
	return nil, errors.New("clickhouse is down")
}

// The list for the start form comes from the permanent marks; the audit record gives the date and the admin while it exists. A person
// whose erase-started was written but whose mark was not is not listed, and the zero hash of an erasure without capture is not a mark.
func TestErasedPeopleStartsFromTheMarks(t *testing.T) {
	k, _ := newKeys()
	ctx := context.Background()
	if got, err := ErasedPeople(ctx, k, fakeEraseRecords{}); err != nil || len(got) != 0 { // no ConfigMap yet
		t.Fatalf("%v %v", got, err)
	}
	if err := k.Provision(ctx, "cw-1"); err != nil {
		t.Fatal(err)
	}
	alice, bob := "aaaa0000aaaa0000aaaa0000aaaa0000", "bbbb0000bbbb0000bbbb0000bbbb0000"
	for _, h := range []string{alice, bob} {
		if err := k.MarkErased(ctx, h); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	records := fakeEraseRecords{
		alice:                              {SubjectHash: alice, Actor: "admin@corp.example", At: at},
		"cccc0000cccc0000cccc0000cccc0000": {SubjectHash: "cccc0000cccc0000cccc0000cccc0000", Actor: "admin@corp.example", At: at}, // started, never marked
		"00000000000000000000000000000000": {SubjectHash: "00000000000000000000000000000000", Actor: "admin@corp.example", At: at}, // no capture
	}
	got, err := ErasedPeople(ctx, k, records)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	// The records cannot be read: the marks still list both people, without a date.
	if got, err := ErasedPeople(ctx, k, failingEraseRecords{}); err != nil || len(got) != 2 || !got[0].At.IsZero() || got[0].Actor != "" || !got[1].At.IsZero() {
		t.Fatalf("%+v %v", got, err)
	}
	// Bob's record has expired: still listed, without a date and an admin; the zero time sorts first.
	if got[0].SubjectHash != bob || !got[0].At.IsZero() || got[0].Actor != "" || got[1].SubjectHash != alice || got[1].Actor != "admin@corp.example" || !got[1].At.Equal(at) {
		t.Fatalf("%+v", got)
	}
}

// An erasure that the console started and did not finish (its note in the ConfigMap) is listed with its flag, also when its mark was not written
// yet. A record of the audit table that says unfinished, with no note, is not listed: only the ConfigMap is trusted.
func TestErasedPeopleListsAnUnfinishedErasure(t *testing.T) {
	k, _ := newKeys()
	ctx := context.Background()
	if err := k.Provision(ctx, "cw-1"); err != nil {
		t.Fatal(err)
	}
	alice, carol, dave := "aaaa0000aaaa0000aaaa0000aaaa0000", "cccc0000cccc0000cccc0000cccc0000", "dddd0000dddd0000dddd0000dddd0000"
	if err := k.MarkErased(ctx, alice); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{alice, carol} {
		if err := k.MarkErasing(ctx, h, ""); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	got, err := ErasedPeople(ctx, k, fakeEraseRecords{
		alice: {SubjectHash: alice, Actor: "admin@corp.example", At: at},
		carol: {SubjectHash: carol, Actor: "admin@corp.example", At: at.Add(time.Hour)},                      // noted, no mark yet
		dave:  {SubjectHash: dave, Actor: "admin@corp.example", At: at.Add(2 * time.Hour), Unfinished: true}, // a row alone
	})
	if err != nil || len(got) != 2 || got[0].SubjectHash != alice || !got[0].Unfinished || got[1].SubjectHash != carol || !got[1].Unfinished {
		t.Fatalf("%+v %v", got, err)
	}
	if err := k.ClearErasing(ctx, alice, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ = ErasedPeople(ctx, k, fakeEraseRecords{}); len(got) != 2 || got[0].Unfinished && got[0].SubjectHash == alice {
		t.Fatalf("%+v", got)
	}
}
