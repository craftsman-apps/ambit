package checks

import (
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

func toolHiveMeta(ns, name, kind, owner string) metav1.ObjectMeta {
	ctrl := true
	return metav1.ObjectMeta{Name: name, Namespace: ns, OwnerReferences: []metav1.OwnerReference{{
		APIVersion: "toolhive.stacklok.dev/v1beta1", Kind: kind, Name: owner, Controller: &ctrl,
	}}}
}

func secretEnv(name, secret string) corev1.EnvVar {
	return corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: secret}, Key: "k",
	}}}
}

func runH11(t *testing.T, f fx) (Result, []string) {
	t.Helper()
	e := f.env(t)
	var chk Check
	for _, c := range Catalogue {
		if c.ID == "H11" {
			chk = c
		}
	}
	if chk.ID == "" {
		t.Fatal("no H11 check")
	}
	r := runOne(context.Background(), e, chk)
	var resources []string
	for _, a := range e.Kube.(*fake.Clientset).Actions() {
		resources = append(resources, a.GetVerb()+" "+a.GetResource().Resource)
	}
	return r, resources
}

func TestH11ToolHiveWorkloads(t *testing.T) {
	const otherNS = "team-two"
	vmcp := &appsv1.Deployment{
		ObjectMeta: toolHiveMeta(ns, "wa-vmcp", "VirtualMCPServer", "wa-vmcp"),
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "vmcp", Env: []corev1.EnvVar{secretEnv("X", "ambit-console-keys")}}},
		}}},
	}
	timeSTS := &appsv1.StatefulSet{
		ObjectMeta: toolHiveMeta(otherNS, "wa-time", "MCPServer", "wa-time"),
		Spec: appsv1.StatefulSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "mcp"}},
			Volumes:    []corev1.Volume{{Name: "v", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "ambit-llm-openrouter"}}}},
		}}},
	}
	configured := &appsv1.Deployment{
		ObjectMeta: toolHiveMeta(ns, "wa-configured", "MCPServer", "wa-configured"),
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "mcp", EnvFrom: []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: "acme-hydra"},
			}}}}},
		}}},
	}
	console := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "ambit-console", Namespace: ns},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "console", Env: []corev1.EnvVar{{Name: "AMBIT_OWN_SECRETS", Value: "acme-hydra,acme-other"}}}},
		}}},
	}
	// The Secret holds a value that the check must never print or read.
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ambit-console-keys", Namespace: ns},
		Data: map[string][]byte{"key": []byte("super-secret-value")}}
	r, actions := runH11(t, fx{kubeObjs: []runtime.Object{vmcp, timeSTS, configured, console, secret}})
	want(t, r, Warn, "3 workloads made from ToolHive objects use Ambit's own Secrets")
	if len(r.Lines) != 3 {
		t.Fatalf("lines = %+v", r.Lines)
	}
	wantLine := func(sub string) {
		t.Helper()
		for _, l := range r.Lines {
			if strings.Contains(l.Message, sub) {
				if l.Status != Warn {
					t.Errorf("line %q has status %s", l.Message, l.Status)
				}
				return
			}
		}
		t.Errorf("no line contains %q: %+v", sub, r.Lines)
	}
	wantLine("ambit-system: Deployment wa-vmcp, made from VirtualMCPServer wa-vmcp, uses Secret ambit-console-keys")
	wantLine("team-two: StatefulSet wa-time, made from MCPServer wa-time, uses Secret ambit-llm-openrouter")
	wantLine("ambit-system: Deployment wa-configured, made from MCPServer wa-configured, uses Secret acme-hydra")
	if strings.Contains(r.Message+stringLines(r.Lines), "super-secret-value") {
		t.Error("the output holds a Secret value")
	}
	for _, a := range actions {
		if strings.Contains(a, " secret") {
			t.Errorf("the check read a Secret: %v", actions)
		}
	}
}

func stringLines(lines []Line) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l.Message)
		b.WriteByte('\n')
	}
	return b.String()
}

// Every field of a pod template that uses a Secret, in a container, an init container, an ephemeral container, an image
// pull Secret, a Secret volume, a projected Secret source and every volume type that hands a Secret to a node plugin.
func TestH11FindsEveryPodSecretField(t *testing.T) {
	sts := &appsv1.StatefulSet{
		ObjectMeta: toolHiveMeta(ns, "wa-many", "MCPServer", "wa-many"),
		Spec: appsv1.StatefulSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "c",
				Env:     []corev1.EnvVar{secretEnv("A", "ambit-console-keys"), secretEnv("B", "my-own-secret")},
				EnvFrom: []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "ambit-sso-okta"}}}, {ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "ambit-dex-config"}}}},
			}},
			InitContainers:      []corev1.Container{{Name: "i", Env: []corev1.EnvVar{secretEnv("C", "ambit-key-abc")}}},
			EphemeralContainers: []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "e", Env: []corev1.EnvVar{secretEnv("D", "ambit-clickhouse")}}}},
			ImagePullSecrets:    []corev1.LocalObjectReference{{Name: "ambit-capture-tls"}},
			Volumes: []corev1.Volume{
				{Name: "v1", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "ambit-conn-github"}}},
				{Name: "v2", VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{
					{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "ambit-dex-config"}}},
					{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "my-projected-secret"}}},
				}}}},
				{Name: "v3", VolumeSource: corev1.VolumeSource{CSI: &corev1.CSIVolumeSource{Driver: "secrets-store.csi.k8s.io",
					NodePublishSecretRef: &corev1.LocalObjectReference{Name: "ambit-capture-ca-key"}}}},
				{Name: "v4", VolumeSource: corev1.VolumeSource{AzureFile: &corev1.AzureFileVolumeSource{SecretName: "ambit-capture-clickhouse", ShareName: "s"}}},
				{Name: "v5", VolumeSource: corev1.VolumeSource{FlexVolume: &corev1.FlexVolumeSource{Driver: "x/flex",
					SecretRef: &corev1.LocalObjectReference{Name: "ambit-llm-flex"}}}},
				{Name: "v6", VolumeSource: corev1.VolumeSource{CephFS: &corev1.CephFSVolumeSource{Monitors: []string{"m.example.com"},
					SecretRef: &corev1.LocalObjectReference{Name: "ambit-key-ceph"}}}},
				{Name: "v7", VolumeSource: corev1.VolumeSource{RBD: &corev1.RBDVolumeSource{RBDImage: "i", CephMonitors: []string{"m.example.com"},
					SecretRef: &corev1.LocalObjectReference{Name: "ambit-sso-rbd"}}}},
				{Name: "v8", VolumeSource: corev1.VolumeSource{ISCSI: &corev1.ISCSIVolumeSource{TargetPortal: "t.example.com", IQN: "iqn:x", Lun: 0,
					SecretRef: &corev1.LocalObjectReference{Name: "ambit-conn-iscsi"}}}},
				{Name: "v9", VolumeSource: corev1.VolumeSource{Cinder: &corev1.CinderVolumeSource{VolumeID: "v",
					SecretRef: &corev1.LocalObjectReference{Name: "ambit-llm-cinder"}}}},
				{Name: "v10", VolumeSource: corev1.VolumeSource{ScaleIO: &corev1.ScaleIOVolumeSource{Gateway: "g.example.com", System: "s",
					SecretRef: &corev1.LocalObjectReference{Name: "ambit-key-scale"}}}},
				{Name: "v11", VolumeSource: corev1.VolumeSource{StorageOS: &corev1.StorageOSVolumeSource{VolumeName: "v",
					SecretRef: &corev1.LocalObjectReference{Name: "ambit-sso-storage"}}}},
				{Name: "v12", VolumeSource: corev1.VolumeSource{CSI: &corev1.CSIVolumeSource{Driver: "secrets-store.csi.k8s.io",
					NodePublishSecretRef: &corev1.LocalObjectReference{Name: "my-csi-secret"}}}},
			},
		}}},
	}
	r, _ := runH11(t, fx{kubeObjs: []runtime.Object{sts}})
	want(t, r, Warn, "1 workload made from a ToolHive object uses Ambit's own Secrets")
	if len(r.Lines) != 1 {
		t.Fatalf("lines = %+v", r.Lines)
	}
	wantText := "uses Secrets ambit-capture-ca-key, ambit-capture-clickhouse, ambit-capture-tls, ambit-clickhouse, " +
		"ambit-conn-github, ambit-conn-iscsi, ambit-console-keys, ambit-dex-config, ambit-key-abc, ambit-key-ceph, " +
		"ambit-key-scale, ambit-llm-cinder, ambit-llm-flex, ambit-sso-okta, ambit-sso-rbd, ambit-sso-storage"
	if !strings.Contains(r.Lines[0].Message, wantText) {
		t.Errorf("line = %q; want %q", r.Lines[0].Message, wantText)
	}
	for _, own := range []string{"my-own-secret", "my-projected-secret", "my-csi-secret"} {
		if strings.Contains(r.Lines[0].Message, own) {
			t.Errorf("a Secret of the workload's own (%s) is listed: %q", own, r.Lines[0].Message)
		}
	}
}

// An older release has no AMBIT_OWN_SECRETS variable on the console and controller: the Secret names of their pod
// templates are Ambit's own. The workload's own Secret is still not reported.
func TestH11LegacyReleaseWithoutOwnSecretsVariable(t *testing.T) {
	console := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "ambit-console", Namespace: ns},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "console"}},
			Volumes:    []corev1.Volume{{Name: "v", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "acme-legacy"}}}},
		}}},
	}
	controller := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "ambit-controller", Namespace: ns},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "controller", Env: []corev1.EnvVar{secretEnv("PASSWORD", "acme-control")}}},
		}}},
	}
	workload := &appsv1.Deployment{
		ObjectMeta: toolHiveMeta(ns, "wa-legacy", "MCPServer", "wa-legacy"),
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "mcp", Env: []corev1.EnvVar{
				secretEnv("A", "acme-legacy"), secretEnv("B", "acme-control"), secretEnv("C", "wa-team-token"),
			}}},
		}}},
	}
	r, actions := runH11(t, fx{kubeObjs: []runtime.Object{console, controller, workload}})
	want(t, r, Warn, "1 workload made from a ToolHive object uses Ambit's own Secrets")
	if len(r.Lines) != 1 || !strings.Contains(r.Lines[0].Message, "uses Secrets acme-control, acme-legacy") {
		t.Fatalf("lines = %+v", r.Lines)
	}
	if strings.Contains(r.Lines[0].Message, "wa-team-token") {
		t.Errorf("a Secret of the workload's own is listed: %q", r.Lines[0].Message)
	}
	for _, a := range actions {
		if strings.Contains(a, " secret") {
			t.Errorf("the check read a Secret: %v", actions)
		}
	}
}

// An older release has no AMBIT_OWN_SECRETS variable: the Secret names of all Ambit workloads of the release namespace's pod
// templates are Ambit's own, also a Secret used only by ClickHouse. The workload's own Secret is still not reported.
func TestH11LegacyReleaseSecretUsedOnlyByClickHouse(t *testing.T) {
	clickhouse := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "ambit-clickhouse", Namespace: ns, Labels: map[string]string{"app.kubernetes.io/name": "ambit-clickhouse"}},
		Spec: appsv1.StatefulSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "clickhouse"}},
			Volumes:    []corev1.Volume{{Name: "etc", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "acme-clickhouse"}}}},
		}}},
	}
	workload := &appsv1.Deployment{
		ObjectMeta: toolHiveMeta(ns, "wa-clickhouse-secret", "MCPServer", "wa-clickhouse-secret"),
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "mcp", Env: []corev1.EnvVar{
				secretEnv("A", "acme-clickhouse"), secretEnv("B", "wa-team-token"),
			}}},
		}}},
	}
	r, _ := runH11(t, fx{kubeObjs: []runtime.Object{clickhouse, workload}})
	want(t, r, Warn, "1 workload made from a ToolHive object uses Ambit's own Secrets")
	if len(r.Lines) != 1 || !strings.Contains(r.Lines[0].Message, "uses Secret acme-clickhouse") {
		t.Fatalf("lines = %+v", r.Lines)
	}
	if strings.Contains(r.Lines[0].Message, "wa-team-token") {
		t.Errorf("a Secret of the workload's own is listed: %q", r.Lines[0].Message)
	}
}

// The Secret match is by name in every namespace, the same rule as the admission policy ambit-toolhive-workload-secrets.
func TestH11MatchesOwnSecretNamesInEveryNamespace(t *testing.T) {
	other := &appsv1.StatefulSet{
		ObjectMeta: toolHiveMeta("team-two", "wa-other", "MCPServer", "wa-other"),
		Spec: appsv1.StatefulSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "mcp", Env: []corev1.EnvVar{secretEnv("KEY", "ambit-console-keys")}}},
		}}},
	}
	r, _ := runH11(t, fx{kubeObjs: []runtime.Object{other}})
	want(t, r, Warn, "1 workload made from a ToolHive object uses Ambit's own Secrets")
	if len(r.Lines) != 1 || !strings.Contains(r.Lines[0].Message, "team-two: StatefulSet wa-other, made from MCPServer wa-other, uses Secret ambit-console-keys") {
		t.Fatalf("lines = %+v", r.Lines)
	}
}

func TestH11IgnoresOwnSecretsAndOtherOwners(t *testing.T) {
	ownSecret := &appsv1.Deployment{
		ObjectMeta: toolHiveMeta(ns, "wa-own-secret", "MCPServer", "wa-own-secret"),
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "c", Env: []corev1.EnvVar{secretEnv("TOKEN", "wa-team-token")}}},
		}}},
	}
	notToolHiveCtrl := true
	plain := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "plain", Namespace: ns, OwnerReferences: []metav1.OwnerReference{{
			APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "plain-rs", Controller: &notToolHiveCtrl,
		}}},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "c", Env: []corev1.EnvVar{secretEnv("KEY", "ambit-console-keys")}}},
		}}},
	}
	stsNoSecret := &appsv1.StatefulSet{
		ObjectMeta: toolHiveMeta(ns, "wa-empty", "MCPServer", "wa-empty"),
	}
	empty := &appsv1.Deployment{
		ObjectMeta: toolHiveMeta(ns, "wa-own-only", "MCPServer", "wa-own-only"),
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "c", Env: []corev1.EnvVar{secretEnv("TOKEN", "wa-team-token")}}},
		}}},
	}
	for name, objs := range map[string][]runtime.Object{
		"own secret":                         {ownSecret},
		"not ToolHive owner":                 {plain},
		"no Secret and no ToolHive workload": {stsNoSecret, empty},
		"no ToolHive":                        nil,
	} {
		r, _ := runH11(t, fx{kubeObjs: objs})
		if r.Status != Pass || r.Message != "no Deployment or StatefulSet made from a ToolHive object uses Ambit's own Secrets" || len(r.Lines) != 0 {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

func TestH11UnknownWithoutPermission(t *testing.T) {
	r, _ := runH11(t, fx{kubeDenied: true})
	want(t, r, Unknown, "cannot list deployments in all namespaces")
}
