package console

// The admission policy ambit-toolhive-workload-secrets (policy 7 in charts/ambit/templates/workload-accounts.yaml) against a real API
// server (envtest), with the rendered chart template. Run with `make test-go`; plain `go test` skips it.

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

func TestAdmissionToolHiveWorkloadsMayNotUseAmbitSecrets(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	rendered, err := exec.Command("helm", "template", "ambit", "../../charts/ambit", "-n", admNS, "-f", "../../deploy/quickstart.yaml",
		"--set", "toolhive-operator.operator.rbac.allowedNamespaces={ambit-system,th2}", "--show-only", "templates/workload-accounts.yaml").CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, rendered)
	}
	rendered = withoutWorkloadCreators(rendered)
	env := &envtest.Environment{}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer env.Stop()
	ctx := context.Background()
	admin, err := client.New(cfg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const otherNS, secondNS = "someone-elses", "th2" // th2: another namespace of the operator's allowedNamespaces
	for _, ns := range []string{admNS, otherNS, secondNS} {
		must(admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{"kubernetes.io/metadata.name": ns}}}))
	}
	// Everyone may write workloads by RBAC; admission is what is under test. (The policy needs no ToolHive CRD.)
	must(admin.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{"apps"}, Resources: []string{"deployments", "statefulsets", "daemonsets", "replicasets"}, Verbs: []string{"*"}},
		{APIGroups: []string{"batch"}, Resources: []string{"jobs", "cronjobs"}, Verbs: []string{"*"}},
		{APIGroups: []string{""}, Resources: []string{"pods", "pods/ephemeralcontainers", "serviceaccounts", "replicationcontrollers"}, Verbs: []string{"*"}}}}))
	must(admin.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, RoleRef: rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "writers"},
		Subjects: []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "Group", Name: "system:authenticated"}}}))
	for _, doc := range strings.Split(string(rendered), "\n---") {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(doc), &u.Object))
		if len(u.Object) == 0 || u.GetName() != "ambit-toolhive-workload-secrets" { // the others are tested in workload_proxy_envtest_test.go
			continue
		}
		must(admin.Create(ctx, &u))
	}

	operator := admClient(t, cfg, "system:serviceaccount:"+admNS+":toolhive-operator", "")
	proxy := admClient(t, cfg, "system:serviceaccount:"+admNS+":demo-proxy-runner", "")
	secondProxy := admClient(t, cfg, "system:serviceaccount:"+secondNS+":demo-proxy-runner", "")
	person := admClient(t, cfg, "someone", "")
	controller := admClient(t, cfg, "system:serviceaccount:"+admNS+":ambit-controller", "")
	elsewhere := admClient(t, cfg, "system:serviceaccount:"+otherNS+":toolhive-operator", "")
	dry := metav1.CreateOptions{DryRun: []string{"All"}}
	const msg = "may not use a Secret that Ambit uses itself"
	refused := func(err error) bool { return err != nil && strings.Contains(err.Error(), msg) }

	secretEnv := corev1.EnvVar{Name: "X", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "ambit-console-keys"}, Key: "k"}}}
	podSpec := func(mod func(*corev1.PodSpec)) corev1.PodSpec {
		s := corev1.PodSpec{Containers: []corev1.Container{{Name: "toolhive", Image: "example.com/proxy:1"}}}
		if mod != nil {
			mod(&s)
		}
		return s
	}
	deployment := func(ns, name string, spec corev1.PodSpec) *appsv1.Deployment {
		l := map[string]string{"app": name}
		return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: l}, Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: l}, Spec: spec}}}
	}
	secretVolume := func(secret string) func(*corev1.PodSpec) {
		return func(s *corev1.PodSpec) {
			s.Volumes = []corev1.Volume{{Name: "v", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: secret}}}}
		}
	}

	// The policy reaches the admission plugin through an informer: poll until a write that must be refused is refused.
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(250 * time.Millisecond) {
		_, err := operator.AppsV1().Deployments(admNS).Create(ctx, deployment(admNS, "probe", podSpec(func(s *corev1.PodSpec) { s.Containers[0].Env = []corev1.EnvVar{secretEnv} })), dry)
		if refused(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the policy is still not in force after 60 s (last error: %v)", err)
		}
	}

	// What each shape of the operator's output does with a Secret of Ambit's.
	shapes := []struct {
		name string
		mod  func(*corev1.PodSpec)
	}{
		{"the proxy Deployment of an MCPServer: env secretKeyRef (sessionStorage.passwordRef)", func(s *corev1.PodSpec) { s.Containers[0].Env = []corev1.EnvVar{secretEnv} }},
		{"a Deployment of a VirtualMCPServer: a Secret volume (podTemplateSpec)", secretVolume("ambit-console-keys")},
		{"a Deployment of an MCPRemoteProxy: envFrom a Secret", func(s *corev1.PodSpec) {
			s.Containers[0].EnvFrom = []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "ambit-console-keys"}}}}
		}},
		{"an init container with an env secretKeyRef", func(s *corev1.PodSpec) {
			s.InitContainers = []corev1.Container{{Name: "init", Image: "example.com/x:1", Env: []corev1.EnvVar{secretEnv}}}
		}},
		{"a projected Secret source", func(s *corev1.PodSpec) {
			s.Volumes = []corev1.Volume{{Name: "v", VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{
				{ConfigMap: &corev1.ConfigMapProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "cm"}}},
				{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "ambit-console-keys"}}}}}}}}
		}},
		{"an image pull Secret", func(s *corev1.PodSpec) {
			s.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "ambit-console-keys"}}
		}},
		{"a Secret with a prefix of Ambit's", secretVolume("ambit-conn-someapp")},
		{"a Secret of the Helm release", secretVolume("sh.helm.release.v1.ambit.v1")},
	}
	// #1025: the nine volume types that hand a Secret to a node plugin name it in a field of the volume; that name is compared with Ambit's own list.
	pluginSecret := func(name string) map[string]corev1.VolumeSource {
		ref := &corev1.LocalObjectReference{Name: name}
		return map[string]corev1.VolumeSource{
			"csi":        {CSI: &corev1.CSIVolumeSource{Driver: "x.example.com", NodePublishSecretRef: ref}},
			"flexVolume": {FlexVolume: &corev1.FlexVolumeSource{Driver: "x.example.com/flex", SecretRef: ref}},
			"cephfs":     {CephFS: &corev1.CephFSVolumeSource{Monitors: []string{"m.example.com"}, SecretRef: ref}},
			"rbd":        {RBD: &corev1.RBDVolumeSource{CephMonitors: []string{"m.example.com"}, RBDImage: "i", SecretRef: ref}},
			"iscsi":      {ISCSI: &corev1.ISCSIVolumeSource{TargetPortal: "t.example.com", IQN: "iqn.2026-12.example.com:t", Lun: 0, SecretRef: ref}},
			"azureFile":  {AzureFile: &corev1.AzureFileVolumeSource{SecretName: name, ShareName: "s"}},
			"cinder":     {Cinder: &corev1.CinderVolumeSource{VolumeID: "v", SecretRef: ref}},
			"scaleIO":    {ScaleIO: &corev1.ScaleIOVolumeSource{Gateway: "g.example.com", System: "s", SecretRef: ref, VolumeName: "v"}},
			"storageos":  {StorageOS: &corev1.StorageOSVolumeSource{VolumeName: "v", SecretRef: ref}},
		}
	}
	for name, src := range pluginSecret("ambit-console-keys") {
		src := src
		shapes = append(shapes, struct {
			name string
			mod  func(*corev1.PodSpec)
		}{"a " + name + " volume that names a Secret of Ambit's", func(s *corev1.PodSpec) { s.Volumes = []corev1.Volume{{Name: "v", VolumeSource: src}} }})
	}
	for name, src := range pluginSecret("ambit-conn-someapp") {
		src := src
		shapes = append(shapes, struct {
			name string
			mod  func(*corev1.PodSpec)
		}{"a " + name + " volume that names a Secret with a prefix of Ambit's", func(s *corev1.PodSpec) { s.Volumes = []corev1.Volume{{Name: "v", VolumeSource: src}} }})
	}
	for _, who := range []struct {
		name string
		cl   kubernetes.Interface
	}{{"the operator", operator}, {"a proxy account", proxy}} {
		for _, sh := range shapes {
			if _, err := who.cl.AppsV1().Deployments(admNS).Create(ctx, deployment(admNS, "x", podSpec(sh.mod)), dry); !refused(err) {
				t.Errorf("%s, a Deployment with %s: %v", who.name, sh.name, err)
			}
		}
		// The other workload kinds, and a ServiceAccount.
		sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: admNS}, Spec: appsv1.StatefulSetSpec{ServiceName: "x",
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"a": "b"}}, Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"a": "b"}}, Spec: podSpec(secretVolume("ambit-console-keys"))}}}
		if _, err := who.cl.AppsV1().StatefulSets(admNS).Create(ctx, sts, dry); !refused(err) {
			t.Errorf("%s, a StatefulSet: %v", who.name, err)
		}
		job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: admNS}, Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: podSpec(func(s *corev1.PodSpec) {
			s.RestartPolicy = corev1.RestartPolicyNever
			s.Containers[0].Env = []corev1.EnvVar{secretEnv}
		})}}}
		if _, err := who.cl.BatchV1().Jobs(admNS).Create(ctx, job, dry); !refused(err) {
			t.Errorf("%s, a Job: %v", who.name, err)
		}
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: admNS}, Spec: podSpec(secretVolume("ambit-console-keys"))}
		if _, err := who.cl.CoreV1().Pods(admNS).Create(ctx, pod, dry); !refused(err) {
			t.Errorf("%s, a Pod: %v", who.name, err)
		}
		lbl := map[string]string{"a": "b"}
		ownSpec := podSpec(secretVolume("ambit-console-keys"))
		tpl := corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: lbl}, Spec: ownSpec}
		ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: admNS}, Spec: appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: lbl}, Template: tpl}}
		if _, err := who.cl.AppsV1().DaemonSets(admNS).Create(ctx, ds, dry); !refused(err) {
			t.Errorf("%s, a DaemonSet: %v", who.name, err)
		}
		rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: admNS}, Spec: appsv1.ReplicaSetSpec{Selector: &metav1.LabelSelector{MatchLabels: lbl}, Template: tpl}}
		if _, err := who.cl.AppsV1().ReplicaSets(admNS).Create(ctx, rs, dry); !refused(err) {
			t.Errorf("%s, a ReplicaSet: %v", who.name, err)
		}
		cj := &batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: admNS}, Spec: batchv1.CronJobSpec{Schedule: "0 0 1 1 *", JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: podSpec(func(s *corev1.PodSpec) {
			s.RestartPolicy = corev1.RestartPolicyNever
			secretVolume("ambit-console-keys")(s)
		})}}}}}
		if _, err := who.cl.BatchV1().CronJobs(admNS).Create(ctx, cj, dry); !refused(err) {
			t.Errorf("%s, a CronJob: %v", who.name, err)
		}
		rc := &corev1.ReplicationController{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: admNS}, Spec: corev1.ReplicationControllerSpec{Selector: lbl, Template: &tpl}}
		if _, err := who.cl.CoreV1().ReplicationControllers(admNS).Create(ctx, rc, dry); !refused(err) {
			t.Errorf("%s, a ReplicationController: %v", who.name, err)
		}
		for _, sa := range []*corev1.ServiceAccount{
			{ObjectMeta: metav1.ObjectMeta{Name: "x-sa", Namespace: admNS}, ImagePullSecrets: []corev1.LocalObjectReference{{Name: "ambit-console-keys"}}},
			{ObjectMeta: metav1.ObjectMeta{Name: "x-sa", Namespace: admNS}, Secrets: []corev1.ObjectReference{{Name: "ambit-initial-admin"}}},
		} {
			if _, err := who.cl.CoreV1().ServiceAccounts(admNS).Create(ctx, sa, dry); err == nil || !strings.Contains(err.Error(), "may not list a Secret that Ambit uses itself") {
				t.Errorf("%s, a ServiceAccount: %v", who.name, err)
			}
		}
	}

	// The pods/ephemeralcontainers subresource: a pod that exists (made by a person) gets an ephemeral container with the Secret.
	_, err = person.CoreV1().Pods(admNS).Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "debugged", Namespace: admNS}, Spec: podSpec(nil)}, metav1.CreateOptions{})
	must(err)
	ephemeral := func(env ...corev1.EnvVar) *corev1.Pod {
		p, err := person.CoreV1().Pods(admNS).Get(ctx, "debugged", metav1.GetOptions{})
		must(err)
		p.Spec.EphemeralContainers = []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "dbg", Image: "example.com/dbg:1", Env: env}}}
		return p
	}
	for who, cl := range map[string]kubernetes.Interface{"the operator": operator, "a proxy account": proxy} {
		_, err := cl.CoreV1().Pods(admNS).UpdateEphemeralContainers(ctx, "debugged", ephemeral(secretEnv), metav1.UpdateOptions{})
		if !refused(err) {
			t.Errorf("%s, an ephemeral container with the Secret: %v", who, err)
		}
	}
	if _, err := operator.CoreV1().Pods(admNS).UpdateEphemeralContainers(ctx, "debugged", ephemeral(corev1.EnvVar{Name: "X", Value: "y"}), metav1.UpdateOptions{}); err != nil {
		t.Errorf("the operator, an ephemeral container without a Secret: %v", err)
	}
	// A proxy account of another namespace of the operator's allowedNamespaces is covered as well.
	if _, err := secondProxy.AppsV1().Deployments(secondNS).Create(ctx, deployment(secondNS, "x", podSpec(secretVolume("ambit-console-keys"))), dry); !refused(err) {
		t.Errorf("a proxy account in %s: %v", secondNS, err)
	}

	// Not refused: workloads of the operator and the proxies that use no Secret of Ambit's, a Secret of your own, and what the
	// policy does not cover (other requesters, other namespaces).
	own := podSpec(secretVolume("ambit-console-keys"))
	for name, ok := range map[string]corev1.PodSpec{
		"no Secret": podSpec(nil),
		"a Secret of your own": podSpec(func(s *corev1.PodSpec) {
			secretVolume("customer-token")(s)
			s.Containers[0].Env = []corev1.EnvVar{{Name: "X", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "demo-token"}, Key: "t"}}}}
		}),
		"an image pull Secret of your own": podSpec(func(s *corev1.PodSpec) { s.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "regcred"}} }),
	} {
		if _, err := operator.AppsV1().Deployments(admNS).Create(ctx, deployment(admNS, "ok", ok), dry); err != nil {
			t.Errorf("the operator, %s: %v", name, err)
		}
		if _, err := proxy.AppsV1().Deployments(admNS).Create(ctx, deployment(admNS, "ok", ok), dry); err != nil {
			t.Errorf("a proxy account, %s: %v", name, err)
		}
	}
	// The policy compares the Secret's name only: a volume that names a Secret of your own, or none, is not its business (policy 5 limits the proxies).
	for name, src := range pluginSecret("customer-token") {
		if _, err := operator.AppsV1().Deployments(admNS).Create(ctx, deployment(admNS, "ok", podSpec(func(s *corev1.PodSpec) { s.Volumes = []corev1.Volume{{Name: "v", VolumeSource: src}} })), dry); err != nil {
			t.Errorf("the operator, a %s volume that names a Secret of your own: %v", name, err)
		}
	}
	if _, err := operator.AppsV1().Deployments(admNS).Create(ctx, deployment(admNS, "ok", podSpec(func(s *corev1.PodSpec) {
		s.Volumes = []corev1.Volume{{Name: "v", VolumeSource: corev1.VolumeSource{CSI: &corev1.CSIVolumeSource{Driver: "x.example.com"}}}}
	})), dry); err != nil {
		t.Errorf("the operator, a csi volume without a Secret: %v", err)
	}
	for name, cl := range map[string]kubernetes.Interface{"a person": person, "the Ambit controller": controller} {
		if _, err := cl.AppsV1().Deployments(admNS).Create(ctx, deployment(admNS, "mine", own), dry); err != nil {
			t.Errorf("%s: %v (the policy limits the operator and the proxies)", name, err)
		}
	}
	if _, err := elsewhere.AppsV1().Deployments(otherNS).Create(ctx, deployment(otherNS, "mine", own), dry); err != nil {
		t.Errorf("an operator of another namespace: %v", err)
	}
	if _, err := operator.CoreV1().ServiceAccounts(admNS).Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "x-sa", Namespace: admNS}, ImagePullSecrets: []corev1.LocalObjectReference{{Name: "regcred"}}}, dry); err != nil {
		t.Errorf("the operator, a ServiceAccount with an image pull Secret of your own: %v", err)
	}

	// A real Deployment that the operator wrote without the Secret may not get it later, and may keep changing otherwise.
	d, err := operator.AppsV1().Deployments(admNS).Create(ctx, deployment(admNS, "demo", podSpec(nil)), metav1.CreateOptions{})
	must(err)
	d.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{secretEnv}
	if _, err := operator.AppsV1().Deployments(admNS).Update(ctx, d, metav1.UpdateOptions{}); !refused(err) {
		t.Errorf("an update that adds the Secret: %v", err)
	}
	d, err = operator.AppsV1().Deployments(admNS).Get(ctx, "demo", metav1.GetOptions{})
	must(err)
	d.Spec.Template.Spec.Containers[0].Image = "example.com/proxy:2"
	if _, err := operator.AppsV1().Deployments(admNS).Update(ctx, d, metav1.UpdateOptions{}); err != nil {
		t.Errorf("an update without the Secret: %v", err)
	}
}
