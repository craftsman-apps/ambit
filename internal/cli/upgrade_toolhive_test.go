package cli

import (
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func toolHiveWorkload(name string) *appsv1.Deployment {
	ctrl := true
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ambit-system", OwnerReferences: []metav1.OwnerReference{{
			APIVersion: "toolhive.stacklok.dev/v1beta1", Kind: "MCPServer", Name: name, Controller: &ctrl,
		}}},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "mcp", Env: []corev1.EnvVar{{Name: "TOKEN",
				ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "ambit-console-keys"}, Key: "token"}}}}}},
		}}},
	}
}

// #980: before the question, `ambit upgrade` prints the same list as check H11.
func TestUpgradeShowsToolHiveWorkloadsThatUseAmbitSecrets(t *testing.T) {
	r := newInstallRig(t, toolHiveWorkload("wa-th"))
	r.helm.list = installed("0.5.0", "deployed", time.Now())
	r.tty, r.stdin = true, "n\n"
	code, s := r.run("upgrade")
	if code == 0 {
		t.Fatalf("the person said no, but exit 0\n%s", s)
	}
	i := strings.Index(s, "H11 1 workload made from a ToolHive object uses Ambit's own Secrets")
	j := strings.Index(s, "ambit-system: Deployment wa-th, made from MCPServer wa-th, uses Secret ambit-console-keys")
	k := strings.Index(s, "Upgrade? [y/N]")
	if i < 0 || j < i || k < j {
		t.Fatalf("the warning and its list must come before the question (%d, %d, %d):\n%s", i, j, k, s)
	}
	if r.wrote() {
		t.Error("the step wrote to the cluster")
	}
}

func TestUpgradeDryRunShowsToolHiveWorkloads(t *testing.T) {
	r := newInstallRig(t, toolHiveWorkload("wa-th"))
	r.helm.list = installed("0.5.0", "deployed", time.Now())
	code, s := r.run("upgrade", "--dry-run")
	if code != 0 || !strings.Contains(s, "H11 1 workload made from a ToolHive object uses Ambit's own Secrets") ||
		!strings.Contains(s, "ambit-system: Deployment wa-th, made from MCPServer wa-th, uses Secret ambit-console-keys") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

func TestUpgradeSaysNothingAboutToolHiveWorkloadsOnACleanCluster(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.5.0", "deployed", time.Now())
	code, s := r.run("upgrade", "--yes")
	if code != 0 || strings.Contains(s, "H11") || strings.Contains(s, "made from MCPServer") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}
