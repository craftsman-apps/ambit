package cli

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/craftsman-apps/ambit/internal/adminpw"
	"github.com/craftsman-apps/ambit/internal/cli/checks"
)

var shownPassword = regexp.MustCompile(`password: (\S{24})\n`)

func adminSecret(t *testing.T, r *installRig) *corev1.Secret {
	t.Helper()
	sec, err := r.kube.CoreV1().Secrets("ambit-system").Get(context.Background(), adminpw.Secret, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("no Secret %s: %v", adminpw.Secret, err)
	}
	return sec
}

func TestInstallOnATerminalShowsThePasswordOnceAndStoresOnlyTheHash(t *testing.T) {
	r := newInstallRig(t)
	r.outTTY = true
	code, s := r.run("install", "-f", r.path("values.yaml"), "--yes")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	m := shownPassword.FindStringSubmatch(s)
	if m == nil {
		t.Fatalf("no password in the output:\n%s", s)
	}
	pw := m[1]
	if strings.Count(s, pw) != 1 {
		t.Fatalf("the password must be shown exactly once, was shown %d times:\n%s", strings.Count(s, pw), s)
	}
	for _, want := range []string{"Ambit 0.5.0 is installed", "shown once", "ambit admin reset-password"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	// The password line comes last: after the install summary.
	if strings.Index(s, "is installed") > strings.Index(s, pw) {
		t.Fatal("the password is shown before the install ends")
	}
	sec := adminSecret(t, r)
	if len(sec.Data) != 2 || string(sec.Data["email"]) != adminpw.Email || !adminpw.Check(sec.Data["hash"], pw) {
		t.Fatalf("the Secret must hold email and the hash of the shown password only (keys: %d)", len(sec.Data))
	}
	for k, v := range sec.Data {
		if strings.Contains(string(v), pw) {
			t.Fatalf("key %s holds the plain password", k)
		}
	}
	if string(r.synced) != string(sec.Data["hash"]) {
		t.Fatal("the CLI did not wait for the console to apply the stored hash")
	}
	if strings.Contains(strings.Join(r.helm.applied, " "), pw) {
		t.Fatal("the password went into a Helm release")
	}
}

func TestInstallWithoutATerminalMakesNoPassword(t *testing.T) {
	r := newInstallRig(t)
	code, s := r.run("install", "-f", r.path("values.yaml"), "--yes")
	if code != 0 || !strings.Contains(s, "has no password yet") || !strings.Contains(s, "ambit admin reset-password") {
		t.Fatalf("exit %d\n%s", code, s)
	}
	if _, err := r.kube.CoreV1().Secrets("ambit-system").Get(context.Background(), adminpw.Secret, metav1.GetOptions{}); err == nil {
		t.Fatal("a Secret was made although nobody could see the password")
	}
}

func TestInstallWithAFailedChecklistStillSetsTheAdminPassword(t *testing.T) {
	r := newInstallRig(t)
	r.outTTY = true
	r.results[checks.GroupProduction] = []checks.Result{{ID: "P3", Status: checks.Fail, Message: "no TLS"}}
	code, s := r.run("install", "-f", r.path("values.yaml"), "--yes")
	if code != 3 || !shownPassword.MatchString(s) {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

func TestInstallWithTheBootstrapAdminOffMakesNoSecret(t *testing.T) {
	r := newInstallRig(t)
	r.outTTY = true
	if err := os.WriteFile(r.path("values.yaml"), []byte("console: {url: https://console.example.com}\nbootstrapAdmin: {enabled: false}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, s := r.run("install", "-f", r.path("values.yaml"), "--yes")
	if code != 0 || strings.Contains(s, "assword") {
		t.Fatalf("exit %d\n%s", code, s)
	}
	if _, err := r.kube.CoreV1().Secrets("ambit-system").Get(context.Background(), adminpw.Secret, metav1.GetOptions{}); err == nil {
		t.Fatal("a Secret was made although the bootstrap admin is off")
	}
}

func TestInstallKeepsAHashThatThePersonWrote(t *testing.T) {
	hash, _ := adminpw.Hash("chosen by the person")
	r := newInstallRig(t, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: adminpw.Secret, Namespace: "ambit-system"},
		Data: map[string][]byte{"hash": hash}})
	r.outTTY = true
	code, s := r.run("install", "-f", r.path("values.yaml"), "--yes")
	if code != 0 || shownPassword.MatchString(s) || string(adminSecret(t, r).Data["hash"]) != string(hash) {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

func TestResetPasswordReplacesAPlainSecretAndPrintsThePasswordLast(t *testing.T) {
	r := newInstallRig(t, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: adminpw.Secret, Namespace: "ambit-system"},
		Data: map[string][]byte{"email": []byte(adminpw.Email), "password": []byte("old plain password")}})
	code, s := r.run("admin", "reset-password", "--yes")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	lines := strings.Split(strings.TrimSpace(s), "\n")
	pw := lines[len(lines)-1]
	if len(pw) != 24 {
		t.Fatalf("the last line must be the password, got %q", pw)
	}
	sec := adminSecret(t, r)
	if _, ok := sec.Data["password"]; ok || !adminpw.Check(sec.Data["hash"], pw) {
		t.Fatal("the Secret must hold the hash of the new password and no plain key")
	}
	if strings.Contains(strings.Join(lines[:len(lines)-1], "\n"), pw) {
		t.Fatal("the password is in the output more than once")
	}
	if string(r.synced) != string(sec.Data["hash"]) {
		t.Fatal("the CLI did not wait for the console")
	}
}

func TestResetPasswordNeedsConfirmationWithoutATerminal(t *testing.T) {
	r := newInstallRig(t)
	code, s := r.run("admin", "reset-password")
	if code != 2 || strings.Contains(s, "assword: ") {
		t.Fatalf("exit %d\n%s", code, s)
	}
	if _, err := r.kube.CoreV1().Secrets("ambit-system").Get(context.Background(), adminpw.Secret, metav1.GetOptions{}); err == nil {
		t.Fatal("the password was set without confirmation")
	}
}

func TestResetPasswordRefusesWhenTheBootstrapAdminIsOff(t *testing.T) {
	r := newInstallRig(t)
	r.helm.values = map[string]map[string]any{"ambit/all": {"bootstrapAdmin": map[string]any{"enabled": false}}}
	code, s := r.run("admin", "reset-password", "--yes")
	if code != 1 || !strings.Contains(s, "the bootstrap admin is turned off") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// The hash is stored and the console may apply it later: then the old password is gone, so the new one must be shown.
func TestInstallShowsThePasswordWhenTheConsoleHasNotAppliedItYet(t *testing.T) {
	r := newInstallRig(t)
	r.outTTY = true
	r.syncErr = errors.New("the console has not applied the new password yet (is the console running?)")
	code, s := r.run("install", "-f", r.path("values.yaml"), "--yes")
	m := shownPassword.FindStringSubmatch(s)
	if code == 0 || m == nil || !strings.Contains(s, "works as soon as the console applies it") {
		t.Fatalf("exit %d, password shown: %v\n%s", code, m != nil, s)
	}
	if !adminpw.Check(adminSecret(t, r).Data["hash"], m[1]) {
		t.Fatal("the shown password is not the stored one")
	}
}

func TestInstallDoesNotShowAPasswordThatAnotherResetReplaced(t *testing.T) {
	r := newInstallRig(t)
	r.outTTY = true
	r.syncErr = adminpw.ErrReplaced
	code, s := r.run("install", "-f", r.path("values.yaml"), "--yes")
	if code == 0 || shownPassword.MatchString(s) {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

func TestResetPasswordShowsThePasswordWhenTheConsoleIsSlow(t *testing.T) {
	r := newInstallRig(t)
	r.syncErr = errors.New("the console has not applied the new password yet (is the console running?)")
	code, s := r.run("admin", "reset-password", "--yes")
	if code == 0 || !strings.Contains(s, "works as soon as the console applies it") {
		t.Fatalf("exit %d\n%s", code, s)
	}
	found := false
	for _, l := range strings.Split(s, "\n") {
		if len(l) == 24 && adminpw.Check(adminSecret(t, r).Data["hash"], l) {
			found = true
		}
	}
	if !found {
		t.Fatalf("the stored password is not shown:\n%s", s)
	}
}
