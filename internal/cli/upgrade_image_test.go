package cli

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
)

// setConsoleImage makes the fake cluster's ambit-controller Deployment run image, as after an upgrade that kept a pinned tag.
func setConsoleImage(t *testing.T, r *installRig, image string) {
	t.Helper()
	d, err := r.kube.AppsV1().Deployments("ambit-system").Get(context.Background(), "ambit-controller", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	d.Spec.Template.Spec.Containers = []corev1.Container{{Name: "controller", Image: image}}
	if _, err := r.kube.AppsV1().Deployments("ambit-system").Update(context.Background(), d, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

// Issue 1293: a stored console.image.tag that differs from the new version is named before the question, and the
// upgrade ends with a warning when the Deployments still run another image.
func TestUpgradeWarnsAboutPinnedConsoleImageTag(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.4.0", "deployed", time.Now().Add(-time.Hour))
	r.helm.values = map[string]map[string]any{
		"ambit/user": {"console": map[string]any{"image": map[string]any{"tag": "0.4.0"}}},
		"ambit/all":  {"console": map[string]any{"image": map[string]any{"repository": "ghcr.io/craftsman-apps/ambit-console", "tag": "0.4.0"}}},
	}
	setConsoleImage(t, r, "ghcr.io/craftsman-apps/ambit-console:0.4.0")
	r.tty, r.stdin = true, "y\n"
	code, s := r.run("upgrade")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	i, j := strings.Index(s, "console.image.tag is 0.4.0"), strings.Index(s, "Upgrade Ambit")
	if i < 0 || j < 0 || i > j {
		t.Errorf("no console.image.tag warning before the question\n%s", s)
	}
	for _, want := range []string{"0.5.0", "-f", "--set console.image.tag=0.5.0"} {
		if !strings.Contains(s, want) {
			t.Errorf("warning does not name %q\n%s", want, s)
		}
	}
	if !strings.Contains(s, "The Ambit Deployments do not run the image of 0.5.0") || !strings.Contains(s, "ambit-controller") || !strings.Contains(s, "ambit-console:0.4.0") {
		t.Errorf("no warning about the running image\n%s", s)
	}
	if !strings.Contains(s, "! Ambit 0.5.0 is upgraded") || strings.Contains(s, "✓ Ambit 0.5.0 is upgraded") {
		t.Errorf("the upgrade ends with a plain success\n%s", s)
	}
	if strings.Count(s, "[y/N]") != 1 {
		t.Errorf("the command asked a second question\n%s", s)
	}
}

// Issue 1293: --yes and no terminal do not wait, and the command ends with the warning rather than a success.
func TestUpgradeWarnsAboutPinnedConsoleImageWithYesAndNoTerminal(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.4.0", "deployed", time.Now().Add(-time.Hour))
	r.helm.values = map[string]map[string]any{"ambit/user": {"console": map[string]any{"image": map[string]any{"tag": "0.4.0"}}}}
	setConsoleImage(t, r, "ghcr.io/craftsman-apps/ambit-console:0.4.0")
	code, s := r.run("upgrade", "--yes")
	if code != 0 || !strings.Contains(s, "console.image.tag is 0.4.0") || !strings.Contains(s, "! Ambit 0.5.0 is upgraded") || strings.Contains(s, "[y/N]") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// Issue 1293: a mirror with the right tag, an image named by digest and a tag followed by a digest give no false warning.
func TestUpgradeConsoleImageWarningsAllowRightTagAndDigest(t *testing.T) {
	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name, repo, tag, image string
	}{
		{"mirror with the right tag", "mirror.example/ambit-console", "0.5.0", "mirror.example/ambit-console:0.5.0"},
		// The chart always writes repository:tag, so this is how an image is named only by its digest.
		{"image named by digest", "ghcr.io/craftsman-apps/ambit-console@sha256", strings.TrimPrefix(digest, "sha256:"), "ghcr.io/craftsman-apps/ambit-console@" + digest},
		{"tag and digest", "ghcr.io/craftsman-apps/ambit-console", "0.5.0@" + digest, "ghcr.io/craftsman-apps/ambit-console:0.5.0@" + digest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newInstallRig(t)
			r.helm.list = installed("0.4.0", "deployed", time.Now().Add(-time.Hour))
			img := map[string]any{"repository": tc.repo}
			if tc.tag != "" {
				img["tag"] = tc.tag
			}
			r.helm.values = map[string]map[string]any{
				"ambit/user": {"console": map[string]any{"image": img}},
				"ambit/all":  {"console": map[string]any{"image": img}},
			}
			setConsoleImage(t, r, tc.image)
			code, s := r.run("upgrade", "--yes")
			if code != 0 || strings.Contains(s, "console.image.tag is") || strings.Contains(s, "The Ambit Deployments do not run the image of") ||
				!strings.Contains(s, "✓ Ambit 0.5.0 is upgraded") {
				t.Fatalf("exit %d\n%s", code, s)
			}
		})
	}
}

// A local try has no production checklist; the last line still says that the Deployments run another image.
func TestUpgradeOnALocalInstallEndsWithTheImageWarning(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.4.0", "deployed", time.Now().Add(-time.Hour))
	r.helm.values = map[string]map[string]any{"ambit/all": {"console": map[string]any{"url": "http://console.localtest.me:8080"}}}
	setConsoleImage(t, r, "ghcr.io/craftsman-apps/ambit-console:0.4.0")
	code, s := r.run("upgrade", "--yes")
	if code != 0 || !strings.Contains(s, "Production checklist: skipped") || !strings.Contains(s, "! Ambit 0.5.0 is upgraded") ||
		!strings.Contains(s, "but the Ambit Deployments do not run the image of 0.5.0") || strings.Contains(s, "✓ Ambit 0.5.0 is upgraded") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// Issue 1293: with -f the files decide, so an old tag in the file is warned about too.
func TestUpgradeWarnsAboutOldConsoleImageTagInValuesFile(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.4.0", "deployed", time.Now().Add(-time.Hour))
	cfg := "console:\n  url: https://console.example.com\n  image:\n    tag: 0.4.0\n"
	if err := os.WriteFile(r.path("values.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	code, s := r.run("upgrade", "-f", r.path("values.yaml"), "--yes")
	if code != 0 || !strings.Contains(s, "console.image.tag is 0.4.0") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// clearConsoleContainers removes every container from the cluster's Deployments, so no expected container is found.
func clearConsoleContainers(t *testing.T, r *installRig) {
	t.Helper()
	list, err := r.kube.AppsV1().Deployments("ambit-system").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range list.Items {
		d := &list.Items[i]
		d.Spec.Template.Spec.Containers, d.Spec.Template.Spec.InitContainers = nil, nil
		if _, err := r.kube.AppsV1().Deployments("ambit-system").Update(context.Background(), d, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
}

// Issue 1293: when the images cannot be checked, the upgrade says so and ends with a warning, never a plain success.
func TestUpgradeWarnsWhenConsoleImagesWereNotChecked(t *testing.T) {
	for _, tc := range []struct {
		name      string
		breakIt   func(*testing.T, *installRig)
		want      string
		valuesArg bool
	}{
		{"deployments cannot be listed", func(_ *testing.T, r *installRig) {
			applied, unlabelled := false, 0
			r.helm.afterApply = func(string) { // r.run's default also makes the namespace; do it here
				applied = true
				_, _ = r.kube.CoreV1().Namespaces().Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ambit-system"}}, metav1.CreateOptions{})
			}
			r.kube.PrependReactor("list", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
				if !applied {
					return false, nil, nil
				}
				if la, ok := action.(k8stesting.ListAction); ok && la.GetListRestrictions().Labels.Empty() {
					unlabelled++
					if unlabelled == 2 { // the first is WaitWorkloads; the second is the image check
						return true, nil, errors.New("deployments is forbidden")
					}
				}
				return false, nil, nil
			})
		}, "the Deployments could not be listed", false},
		{"stored values cannot be read", func(_ *testing.T, r *installRig) {
			r.helm.valuesErr = errors.New("secrets is forbidden")
		}, "the stored values could not be read", true},
		{"no expected containers", clearConsoleContainers, "no container in namespace ambit-system runs the image from", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newInstallRig(t)
			r.helm.list = installed("0.4.0", "deployed", time.Now().Add(-time.Hour))
			tc.breakIt(t, r)
			args := []string{"upgrade", "--yes"}
			if tc.valuesArg {
				args = append(args, "-f", r.path("values.yaml"))
			}
			code, s := r.run(args...)
			if code != 0 {
				t.Fatalf("exit %d\n%s", code, s)
			}
			for _, want := range []string{"The images of the Ambit Deployments were not checked", tc.want, "! Ambit 0.5.0 is upgraded", "were not checked (see above)"} {
				if !strings.Contains(s, want) {
					t.Errorf("missing %q\n%s", want, s)
				}
			}
			if strings.Contains(s, "✓ Ambit 0.5.0 is upgraded") {
				t.Errorf("the upgrade ends with a plain success\n%s", s)
			}
		})
	}
}
