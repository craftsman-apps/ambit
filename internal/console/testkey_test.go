package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/controller"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The console test key (docs/maintainers/console-test-key.md). All tests use a fake API server: no gateway, no model.

func readyMode(rulesVersion string) *corev1.ConfigMap {
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: controller.AccessModeConfigMap, Namespace: "ambit-system"},
		Data: map[string]string{"rulesVersion": rulesVersion, controller.ConsoleTestMCPKey: rulesVersion, controller.ConsoleTestLLMKey: rulesVersion}}
}

func newTestKeySvc(t *testing.T, objs ...client.Object) (*KeyService, *syncClock) {
	t.Helper()
	return newKeySvc(t, append([]client.Object{readyMode("v1")}, objs...)...)
}

var oneTool = TestKeySpec{Kind: "server", Object: "crm", Scope: ScopeMCP, Targets: []string{"tool:crm/read"}}

func TestCreateTestKeyIsShortSingleTargetAndHidden(t *testing.T) {
	s, _ := newTestKeySvc(t)
	ctx := context.Background()
	tk, err := s.CreateTest(ctx, user01("eng"), oneTool)
	if err != nil {
		t.Fatal(err)
	}
	k := tk.Key()
	if !k.Until.Equal(t0.Add(5*time.Minute)) || !k.Ceiling.Equal(k.Until) || !k.Expires.Equal(k.Until) {
		t.Errorf("life: until %v ceiling %v", k.Until, k.Ceiling)
	}
	if k.Test == nil || !slices.Equal(k.Test.Targets, []string{"tool:crm/read"}) || k.Scope != ScopeMCP || k.Prefix != "console-test" {
		t.Errorf("key %+v", k)
	}
	sec := secretOf(t, s, k.ID)
	if sec.Labels[keyTestLabel] != "true" || sec.Labels[keyMCPLabel] != "true" || sec.Labels[keyLLMLabel] != "" {
		t.Errorf("labels %v", sec.Labels)
	}
	var e keyEntry
	if err := json.Unmarshal(sec.Data["key"], &e); err != nil || !e.Metadata.ConsoleTest || !slices.Equal(e.Metadata.ConsoleTestTargets, []string{"tool:crm/read"}) {
		t.Errorf("metadata %+v (%v)", e.Metadata, err)
	}
	// the person's own list and limits do not see it; an admin's list does, with the tag
	mine, _ := s.List(ctx, "user01@acme.com")
	for _, m := range mine {
		if m.ID == k.ID {
			t.Error("a test key is in the person's own list")
		}
	}
	all, _ := s.ListAll(ctx)
	if !slices.ContainsFunc(all, func(a Key) bool { return a.ID == k.ID && a.Test != nil }) {
		t.Error("an admin's list does not show the test key")
	}
	// nothing but the hash is stored: the value is in no Secret field, annotation, or event
	plain := tk.reveal()
	dump := fmt.Sprint(sec.Data, sec.Annotations, sec.Labels)
	ev, _ := keyChanges(s)
	dump += fmt.Sprintf("%+v", ev)
	for _, part := range []string{plain, plain[:10], strings.TrimPrefix(plain, "ambit_")} {
		if strings.Contains(dump, part) {
			t.Errorf("the key value (or a part of it) is stored: %q", part)
		}
	}
	if len(ev) != 0 {
		t.Errorf("a press writes a key event: %+v", ev)
	}
	// it never prints
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		if strings.Contains(fmt.Sprintf(f, tk), plain[10:]) {
			t.Errorf("format %s prints the key", f)
		}
	}
}

func TestTestKeyRefusals(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name string
		mode *corev1.ConfigMap
		sess Session
		spec TestKeySpec
		want error
	}{
		{"no readiness mark", &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: controller.AccessModeConfigMap, Namespace: "ambit-system"}, Data: map[string]string{"rulesVersion": "v1"}}, user01(), oneTool, ErrGatewayNotReady},
		{"mark of an older version", &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: controller.AccessModeConfigMap, Namespace: "ambit-system"}, Data: map[string]string{"rulesVersion": "v2", controller.ConsoleTestMCPKey: "v1"}}, user01(), oneTool, ErrGatewayNotReady},
		{"a change is pending", &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: controller.AccessModeConfigMap, Namespace: "ambit-system"}, Data: map[string]string{"rulesVersion": "v1", controller.ConsoleTestMCPKey: "v1", "pending": "{}"}}, user01(), oneTool, ErrGatewayNotReady},
		{"empty target list", readyMode("v1"), user01(), TestKeySpec{Kind: "server", Object: "crm", Scope: ScopeMCP}, ErrBadInput},
		{"no sign-in time", readyMode("v1"), Session{Email: "user01@acme.com"}, oneTool, ErrSignInAgain},
		{"a service account", readyMode("v1"), Session{Email: "ci@svc.ambit.internal", SignedIn: t0.Unix()}, oneTool, ErrBadInput},
	} {
		s, _ := newKeySvc(t, c.mode)
		if _, err := s.CreateTest(ctx, c.sess, c.spec); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
		if secs, _ := s.keySecrets(ctx, client.MatchingLabels{keyLabel: "true"}); len(secs) != 0 {
			t.Errorf("%s: a key was made", c.name)
		}
	}
	t.Run("offboarded", func(t *testing.T) {
		s, _ := newTestKeySvc(t, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: "ambit-system"}, Data: map[string]string{"emails": `["user01@acme.com"]`}})
		if _, err := s.CreateTest(ctx, user01(), oneTool); !errors.Is(err, ErrOffboarded) {
			t.Error(err)
		}
	})
	t.Run("keys off", func(t *testing.T) {
		s, _ := newTestKeySvc(t)
		s.Settings.Enabled = false
		if _, err := s.CreateTest(ctx, user01(), oneTool); !errors.Is(err, ErrKeysOff) {
			t.Error(err)
		}
	})
	t.Run("not the key writer", func(t *testing.T) {
		s, _ := newTestKeySvc(t)
		s.EndTerm()
		if _, err := s.CreateTest(ctx, user01(), oneTool); !errors.Is(err, ErrNotLeader) {
			t.Error(err)
		}
	})
}

// The key never carries a group the person's personal keys would not carry: the owner record decides.
func TestTestKeyGroupsFollowTheOwnerRecord(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestKeySvc(t)
	// a newer sign-in with fewer groups is already in the owner record
	newer := user01("eng")
	newer.SignedIn = t0.Add(10 * time.Minute).Unix()
	if _, _, err := s.Create(ctx, newer, "laptop", ScopeLLM, 30); err != nil {
		t.Fatal(err)
	}
	old := user01("eng", "admins") // an older session that still has a group the person lost
	tk, err := s.CreateTest(ctx, old, oneTool)
	if err != nil {
		t.Fatal(err)
	}
	if g := tk.Key().Groups; !slices.Equal(g, []string{"eng"}) {
		t.Errorf("groups %v, want the owner record's [eng]", g)
	}
	// a session newer than the record: written to the record first, as for a personal key
	fresh := user01("eng", "ops")
	fresh.SignedIn = t0.Add(20 * time.Minute).Unix()
	tk2, err := s.CreateTest(ctx, fresh, oneTool)
	if err != nil {
		t.Fatal(err)
	}
	if g := tk2.Key().Groups; !slices.Equal(g, []string{"eng", "ops"}) {
		t.Errorf("groups %v", g)
	}
	o, _ := s.owner(ctx, "user01@acme.com")
	if !slices.Equal(o.Groups, []string{"eng", "ops"}) {
		t.Errorf("owner record %v", o.Groups)
	}
}

func TestTestKeysDoNotUseUpPersonalKeyLimits(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestKeySvc(t)
	s.PerHour = 2
	for i := 0; i < 2; i++ {
		tk, err := s.CreateTest(ctx, user01(), oneTool)
		if err != nil {
			t.Fatal(err)
		}
		tk.Close(ctx)
	}
	for i := 0; i < 2; i++ {
		if _, _, err := s.Create(ctx, user01(), fmt.Sprintf("k%d", i), ScopeLLM, 30); err != nil {
			t.Fatalf("personal key %d refused after test presses: %v", i, err)
		}
	}
}

func TestTestPressLimits(t *testing.T) {
	ctx := context.Background()
	t.Run("per minute and per hour", func(t *testing.T) {
		s, clk := newTestKeySvc(t)
		for i := 0; i < 6; i++ {
			tk, err := s.CreateTest(ctx, user01(), oneTool)
			if err != nil {
				t.Fatalf("press %d: %v", i, err)
			}
			tk.Close(ctx)
		}
		if _, err := s.CreateTest(ctx, user01(), oneTool); !errors.Is(err, ErrTestTooFast) {
			t.Errorf("the 7th press in a minute: %v", err)
		}
		other := Session{Email: "user02@acme.com", SignedIn: t0.Unix()}
		if tk, err := s.CreateTest(ctx, other, oneTool); err != nil {
			t.Errorf("another person is refused: %v", err)
		} else {
			tk.Close(ctx)
		}
		// 6 a minute for 10 minutes is 60: the 61st in the hour is refused although each minute is free
		for m := 1; m <= 10; m++ {
			clk.Set(t0.Add(time.Duration(m) * time.Minute))
			for i := 0; i < 6; i++ {
				tk, err := s.CreateTest(ctx, user01(), oneTool)
				if err != nil {
					if m == 10 {
						return // the hourly limit (60) is reached in minute 10
					}
					t.Fatalf("minute %d press %d: %v", m, i, err)
				}
				tk.Close(ctx)
			}
		}
		t.Error("the hourly limit never applied")
	})
	t.Run("two at the same time", func(t *testing.T) {
		s, _ := newTestKeySvc(t)
		a, err1 := s.CreateTest(ctx, user01(), oneTool)
		b, err2 := s.CreateTest(ctx, user01(), oneTool)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if _, err := s.CreateTest(ctx, user01(), oneTool); !errors.Is(err, ErrTestBusy) {
			t.Errorf("the third at once: %v", err)
		}
		a.Close(ctx)
		if c, err := s.CreateTest(ctx, user01(), oneTool); err != nil {
			t.Errorf("after one ended: %v", err)
		} else {
			c.Close(ctx)
		}
		b.Close(ctx)
	})
	t.Run("whole installation: 20 live keys", func(t *testing.T) {
		s, _ := newTestKeySvc(t)
		var live []*TestKey
		for i := 0; i < testInstallationLive; i++ {
			sess := Session{Email: fmt.Sprintf("p%02d@acme.com", i), SignedIn: t0.Unix()}
			tk, err := s.CreateTest(ctx, sess, oneTool)
			if err != nil {
				t.Fatalf("key %d: %v", i, err)
			}
			live = append(live, tk)
		}
		if _, err := s.CreateTest(ctx, Session{Email: "late@acme.com", SignedIn: t0.Unix()}, oneTool); !errors.Is(err, ErrTestInstallationBusy) {
			t.Errorf("the 21st live key: %v", err)
		}
		live[0].Close(ctx)
		if tk, err := s.CreateTest(ctx, Session{Email: "late@acme.com", SignedIn: t0.Unix()}, oneTool); err != nil {
			t.Errorf("after one ended: %v", err)
		} else {
			tk.Close(ctx)
		}
	})
	t.Run("a console that is not the key writer does not use the limit", func(t *testing.T) {
		s, _ := newTestKeySvc(t)
		s.EndTerm()
		for i := 0; i < 20; i++ {
			if _, err := s.CreateTest(ctx, user01(), oneTool); !errors.Is(err, ErrNotLeader) {
				t.Fatal(err)
			}
		}
		if err := s.StartTerm(ctx); err != nil {
			t.Fatal(err)
		}
		tk, err := s.CreateTest(ctx, user01(), oneTool)
		if err != nil {
			t.Fatalf("after the Lease came back: %v", err)
		}
		tk.Close(ctx)
	})
}

// noDelete is a client whose Delete always fails.
type noDelete struct{ client.Client }

func (noDelete) Delete(context.Context, client.Object, ...client.DeleteOption) error {
	return errors.New("the API server refused the delete")
}

// A delete that fails leaves a live key. Its slot stays taken, so failing deletes cannot raise the number of live test
// keys above the limit, and a second Close reports the same failure.
func TestFailedDeleteKeepsTheSlotAndReportsTheError(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestKeySvc(t)
	s.Client = noDelete{s.Client}
	for i := 0; i < testConcurrent; i++ {
		tk, err := s.CreateTest(ctx, user01(), oneTool)
		if err != nil {
			t.Fatal(err)
		}
		if tk.Close(ctx) == nil || tk.Close(ctx) == nil {
			t.Fatal("a failed delete must be reported, also by the second Close")
		}
	}
	if _, err := s.CreateTest(ctx, user01(), oneTool); !errors.Is(err, ErrTestBusy) {
		t.Fatalf("with %d undeleted test keys the person's slots must stay taken, got %v", testConcurrent, err)
	}
}

func TestCloseDeletesInTheHardCases(t *testing.T) {
	for name, hard := range map[string]func(t *testing.T, s *KeyService, id string) context.Context{
		"the client left (the request context is cancelled)": func(t *testing.T, s *KeyService, id string) context.Context {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx
		},
		"a refresh changed the Secret meanwhile (new resource version)": func(t *testing.T, s *KeyService, id string) context.Context {
			sec := secretOf(t, s, id)
			sec.Annotations["touched"] = "1"
			if err := s.Client.Update(context.Background(), &sec); err != nil {
				t.Fatal(err)
			}
			return context.Background()
		},
		"the Lease was lost": func(t *testing.T, s *KeyService, id string) context.Context {
			s.EndTerm()
			return context.Background()
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newTestKeySvc(t)
			tk, err := s.CreateTest(context.Background(), user01(), oneTool)
			if err != nil {
				t.Fatal(err)
			}
			ctx := hard(t, s, tk.Key().ID)
			if err := tk.Close(ctx); err != nil {
				t.Fatalf("close: %v", err)
			}
			var sec corev1.Secret
			if err := s.Client.Get(context.Background(), client.ObjectKey{Namespace: "ambit-system", Name: "ambit-key-" + tk.Key().ID}, &sec); err == nil {
				t.Error("the key is still there")
			}
			// closing twice is harmless and the concurrency slot is free again
			if err := tk.Close(ctx); err != nil {
				t.Errorf("second close: %v", err)
			}
		})
	}
}

// Refresh and repair never update a test key, and the repair deletes one that is not from a press.
func TestTestKeysAreNeverRefreshedAndTheRepairDeletesOldOnes(t *testing.T) {
	ctx := context.Background()
	s, clk := newTestKeySvc(t)
	tk, err := s.CreateTest(ctx, user01("eng"), oneTool)
	if err != nil {
		t.Fatal(err)
	}
	id := tk.Key().ID
	before := secretOf(t, s, id)
	newer := user01("eng", "ops")
	newer.SignedIn = t0.Add(time.Second).Unix()
	if err := s.Refresh(ctx, newer); err != nil {
		t.Fatal(err)
	}
	after := secretOf(t, s, id)
	if string(before.Data["key"]) != string(after.Data["key"]) {
		t.Error("a refresh rewrote the test key")
	}
	// the API server sets creationTimestamp; the fake client does not
	set := func(sec corev1.Secret, created time.Time) {
		sec.CreationTimestamp = metav1.NewTime(created)
		if err := s.Client.Update(ctx, &sec); err != nil {
			t.Fatal(err)
		}
	}
	set(after, t0)
	clk.Set(t0.Add(90 * time.Second)) // a press lasts at most 60 s: still young
	if _, err := s.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	_ = secretOf(t, s, id)
	clk.Set(t0.Add(3 * time.Minute)) // older than 2 minutes: not from a press
	rep, err := s.Repair(ctx)
	if err != nil || rep.Deleted != 1 {
		t.Fatalf("repair %+v %v", rep, err)
	}
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: "ambit-system", Name: "ambit-key-" + id}, &corev1.Secret{}); err == nil {
		t.Error("the old test key is still there")
	}
	if ev, _ := keyChanges(s); !slices.ContainsFunc(ev, func(e KeyEvent) bool { return e.Action == "repair-delete" && e.KeyID == id }) {
		t.Errorf("no repair-delete event: %+v", ev)
	}
}

// A key that carries the test label but is not a short test key (a long-lived key hidden by label) is deleted at once.
func TestRepairDeletesALongLivedKeyWithTheTestLabel(t *testing.T) {
	ctx := context.Background()
	s, clk := newTestKeySvc(t)
	_, k, err := s.Create(ctx, user01("eng"), "laptop", ScopeLLM, 30)
	if err != nil {
		t.Fatal(err)
	}
	sec := secretOf(t, s, k.ID)
	sec.Labels[keyTestLabel] = "true"
	sec.CreationTimestamp = metav1.NewTime(t0)
	if err := s.Client.Update(ctx, &sec); err != nil {
		t.Fatal(err)
	}
	clk.Set(t0.Add(10 * time.Second))
	if _, err := s.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: "ambit-system", Name: "ambit-key-" + k.ID}, &corev1.Secret{}); err == nil {
		t.Error("the hidden long-lived key is still there")
	}
}

// The person's list and the refresh hide a key by the test mark in its data. The repair must find the same keys: a key that
// has the mark but no test label (planted by someone who can write key Secrets) is deleted too, whatever its end date.
func TestRepairDeletesALongLivedKeyThatHasTheTestMarkButNoLabel(t *testing.T) {
	ctx := context.Background()
	s, clk := newTestKeySvc(t)
	tk, err := s.CreateTest(ctx, user01("eng"), oneTool)
	if err != nil {
		t.Fatal(err)
	}
	cur := secretOf(t, s, tk.Key().ID)
	k, err := KeyFromSecret(&cur)
	if err != nil {
		t.Fatal(err)
	}
	k.Until, k.Expires, k.Ceiling = t0.AddDate(10, 0, 0), t0.AddDate(10, 0, 0), t0.AddDate(10, 0, 0)
	planted := k.Secret("ambit-system")
	delete(planted.Labels, keyTestLabel)
	planted.ResourceVersion, planted.UID, planted.CreationTimestamp = cur.ResourceVersion, cur.UID, metav1.NewTime(t0)
	if err := s.Client.Update(ctx, planted); err != nil {
		t.Fatal(err)
	}
	if got, err := s.List(ctx, "user01@acme.com"); err != nil || len(got) != 0 {
		t.Fatalf("the person's list must hide a key with the test mark: %v %v", got, err)
	}
	clk.Set(t0.Add(48 * time.Hour))
	if _, err := s.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: "ambit-system", Name: "ambit-key-" + k.ID}, &corev1.Secret{}); err == nil {
		t.Error("a key with the test mark and no label survived the repair")
	}
	if ev, _ := keyChanges(s); !slices.ContainsFunc(ev, func(e KeyEvent) bool { return e.Action == "repair-delete" && e.KeyID == k.ID }) {
		t.Errorf("no repair-delete event: %+v", ev)
	}
}

func TestOffboardingDeletesTestKeysToo(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestKeySvc(t)
	tk, err := s.CreateTest(ctx, user01("eng"), oneTool)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.OffboardKeys(ctx, "user01@acme.com", "scim"); err != nil {
		t.Fatal(err)
	}
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: "ambit-system", Name: "ambit-key-" + tk.Key().ID}, &corev1.Secret{}); err == nil {
		t.Error("the test key survived offboarding")
	}
}
