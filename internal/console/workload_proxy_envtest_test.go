package console

// The admission policies for the account of an MCP server proxy (ToolHive: <server>-proxy-runner), against a real API server
// (envtest), with the rendered chart template and the MCPServer CRD of the vendored ToolHive version. Run with `make test-go`; plain `go test` skips it.

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

func TestAdmissionLimitsMCPServerProxyAccounts(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	rendered, err := exec.Command("helm", "template", "ambit", "../../charts/ambit", "-n", admNS, "-f", "../../deploy/quickstart.yaml",
		"--show-only", "templates/workload-accounts.yaml").CombinedOutput()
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
	const otherNS = "someone-elses"
	for _, ns := range []string{admNS, otherNS} {
		must(admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{"kubernetes.io/metadata.name": ns}}}))
	}
	// Everyone may write StatefulSets and Services by RBAC; admission is what is under test.
	must(admin.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{"apps"}, Resources: []string{"statefulsets"}, Verbs: []string{"*"}},
		{APIGroups: []string{""}, Resources: []string{"services", "pods", "pods/attach"}, Verbs: []string{"*"}}}}))
	// The Secrets policy takes the MCPServer as its parameter: the CRD has to exist before the policy.
	files, _ := filepath.Glob("../../deploy/crds/toolhive-crds-*.yaml")
	if len(files) != 1 {
		t.Fatalf("want one deploy/crds/toolhive-crds-<version>.yaml, got %v", files)
	}
	crds, err := os.ReadFile(files[0])
	must(err)
	for _, doc := range strings.Split(string(crds), "\n---") {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(doc), &u.Object))
		if u.GetName() == "mcpservers.toolhive.stacklok.dev" {
			must(admin.Create(ctx, &u))
		}
	}
	mcpServer := func(name, secrets string) {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(`{apiVersion: toolhive.stacklok.dev/v1beta1, kind: MCPServer, metadata: {name: `+name+`, namespace: `+admNS+`},
spec: {image: example.com/mcp:1, transport: stdio, secrets: `+secrets+`}}`), &u.Object))
		for end := time.Now().Add(30 * time.Second); ; time.Sleep(250 * time.Millisecond) { // until the CRD is established
			err := admin.Create(ctx, &u)
			if err == nil {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("MCPServer %s: %v", name, err)
			}
		}
	}
	mcpServer("demo", "[{name: demo-token, key: token, targetEnvName: DEMO_TOKEN}]")
	mcpServer("other", "[{name: other-token, key: token}]")
	must(admin.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, RoleRef: rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "writers"},
		Subjects: []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "Group", Name: "system:authenticated"}}}))
	for _, doc := range strings.Split(string(rendered), "\n---") {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(doc), &u.Object))
		if len(u.Object) == 0 {
			continue
		}
		must(admin.Create(ctx, &u))
	}

	proxy := admClient(t, cfg, "system:serviceaccount:"+admNS+":demo-proxy-runner", "")
	outside := admClient(t, cfg, "system:serviceaccount:"+otherNS+":demo-proxy-runner", "")
	person := admClient(t, cfg, "someone", "")
	const (
		msgName    = "may create or change only the StatefulSet named like its server"
		msgSpec    = "has to run as <server>-sa and may not have a PersistentVolumeClaim"
		msgOwner   = "may not change a Service that another object owns"
		msgPod     = "may carry only the label app=<server>"
		msgSvc     = "has to select app=<server>, be of type ClusterIP or NodePort and have no externalIPs"
		msgAttach  = "may attach only to the pods of its own StatefulSet"
		msgSuffix  = "may not make Services for a server whose name ends in -proxy or -headless"
		msgSecret  = "may take only the Secret keys that its MCPServer names"
		msgOwn     = "may not use a Secret that Ambit uses itself"
		msgVolumes = "may have only emptyDir, configMap, downwardAPI, projected and secret volumes"
	)
	refused := func(err error, msg string) bool { return err != nil && strings.Contains(err.Error(), msg) }
	sts := func(ns, name, account string, volumes ...corev1.Volume) *appsv1.StatefulSet {
		l := map[string]string{"app": name}
		return &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: appsv1.StatefulSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: l}, ServiceName: name,
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name, "toolhive": "true", "toolhive-name": name}, Annotations: map[string]string{
				"kubectl.kubernetes.io/restartedAt": "2026-01-01T00:00:00Z", "toolhive.stacklok.dev/mcpserver-generation": "3"}}, Spec: corev1.PodSpec{
				ServiceAccountName: account, Volumes: volumes, Containers: []corev1.Container{{Name: "mcp", Image: "example.com/mcp:1"}}}}}}
	}
	svc := func(ns, name string) *corev1.Service {
		server := strings.TrimSuffix(strings.TrimPrefix(name, "mcp-"), "-headless")
		return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": server}, Ports: []corev1.ServicePort{{Port: 8080, TargetPort: intstr.FromInt32(8080)}}}}
	}
	pvc := corev1.Volume{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "clickhouse-data"}}}
	ephemeral := corev1.Volume{Name: "scratch", VolumeSource: corev1.VolumeSource{Ephemeral: &corev1.EphemeralVolumeSource{VolumeClaimTemplate: &corev1.PersistentVolumeClaimTemplate{
		Spec: corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}}}}}}}
	withClaims := func(s *appsv1.StatefulSet) *appsv1.StatefulSet {
		s.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{{ObjectMeta: metav1.ObjectMeta{Name: "data"}, Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}}}}}
		return s
	}
	// The policy reaches the admission plugin through an informer: poll until a write that must be refused is refused.
	deadline := time.Now().Add(60 * time.Second)
	for {
		_, err := proxy.AppsV1().StatefulSets(admNS).Create(ctx, sts(admNS, "probe", "probe-sa"), metav1.CreateOptions{})
		if refused(err, msgName) {
			break
		}
		if err == nil {
			_ = admin.Delete(ctx, sts(admNS, "probe", ""))
		}
		if time.Now().After(deadline) {
			t.Fatalf("the policy is still not in force after 60 s (last error: %v)", err)
		}
		time.Sleep(250 * time.Millisecond)
	}

	secretRef := func(name, key string) corev1.EnvVar {
		return corev1.EnvVar{Name: "X", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: key}}}
	}
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(250 * time.Millisecond) {
		bad := sts(admNS, "demo", "demo-sa")
		bad.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{secretRef("other-token", "token")}
		_, err := proxy.AppsV1().StatefulSets(admNS).Create(ctx, bad, metav1.CreateOptions{DryRun: []string{"All"}})
		if refused(err, msgSecret) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the Secrets policy is still not in force after 60 s (last error: %v)", err)
		}
	}

	// The normal start of an MCP server named "demo": ToolHive applies its StatefulSet and then the two Services (server-side apply,
	// forced, with the StatefulSet as the owner of both Services).
	yes := true
	proxyCl := func(user string) client.Client {
		c := rest.CopyConfig(cfg)
		c.Impersonate = rest.ImpersonationConfig{UserName: user}
		cl, err := client.New(c, client.Options{})
		must(err)
		return cl
	}
	demo := proxyCl("system:serviceaccount:" + admNS + ":demo-proxy-runner")
	ssa := func(cl client.Client, obj client.Object) error {
		return cl.Patch(ctx, obj, client.Apply, client.ForceOwnership, client.FieldOwner("toolhive-container-client"))
	}
	typed := func(obj client.Object, apiVersion, kind string) client.Object {
		u := &unstructured.Unstructured{}
		b, err := yaml.Marshal(obj)
		must(err)
		must(yaml.Unmarshal(b, &u.Object))
		u.SetAPIVersion(apiVersion)
		u.SetKind(kind)
		delete(u.Object, "status")
		if m, ok := u.Object["metadata"].(map[string]any); ok {
			delete(m, "creationTimestamp")
		}
		return u
	}
	if err := ssa(demo, typed(sts(admNS, "demo", "demo-sa"), "apps/v1", "StatefulSet")); err != nil {
		t.Errorf("the proxy applies its StatefulSet: %v", err)
	}
	created, err := proxy.AppsV1().StatefulSets(admNS).Get(ctx, "demo", metav1.GetOptions{})
	must(err)
	owned := func(name string) *corev1.Service {
		s := svc(admNS, name)
		s.OwnerReferences = []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: "demo", UID: created.UID, Controller: &yes, BlockOwnerDeletion: &yes}}
		return s
	}
	for _, n := range []string{"mcp-demo", "mcp-demo-headless"} {
		if err := ssa(demo, typed(owned(n), "v1", "Service")); err != nil {
			t.Errorf("the proxy applies the Service %s: %v", n, err)
		}
	}
	// The same objects again, as on every reconcile of a running server.
	if err := ssa(demo, typed(sts(admNS, "demo", "demo-sa"), "apps/v1", "StatefulSet")); err != nil {
		t.Errorf("the proxy applies its StatefulSet again: %v", err)
	}
	if err := ssa(demo, typed(owned("mcp-demo"), "v1", "Service")); err != nil {
		t.Errorf("the proxy applies the Service mcp-demo again: %v", err)
	}
	// ToolHive applies the same objects again on every reconcile.
	again := sts(admNS, "demo", "demo-sa")
	again.Spec.Template.Spec.Containers[0].Image = "example.com/mcp:2"
	if _, err := proxy.AppsV1().StatefulSets(admNS).Update(ctx, again, metav1.UpdateOptions{}); err != nil {
		t.Errorf("the proxy updates its StatefulSet: %v", err)
	}

	// The pods of a server carry app=<server>, toolhive* labels and ToolHive's two annotations; the old object is checked as well.
	podCase := func(f func(*appsv1.StatefulSet)) *appsv1.StatefulSet {
		x := sts(admNS, "demo", "demo-sa")
		f(x)
		return x
	}
	for what, x := range map[string]*appsv1.StatefulSet{
		"a pod label of another workload": podCase(func(x *appsv1.StatefulSet) { x.Spec.Template.Labels["app.kubernetes.io/name"] = "ambit-clickhouse" }),
		"a gateway pod label": podCase(func(x *appsv1.StatefulSet) {
			x.Spec.Template.Labels["gateway.networking.k8s.io/gateway-name"] = "ambit"
		}),
		"a pod annotation": podCase(func(x *appsv1.StatefulSet) { x.Spec.Template.Annotations["example.com/inject"] = "yes" }),
	} {
		if _, err := proxy.AppsV1().StatefulSets(admNS).Update(ctx, x, metav1.UpdateOptions{DryRun: []string{"All"}}); !refused(err, msgPod) {
			t.Errorf("%s must be refused, got %v", what, err)
		}
	}
	// The new pod template has to carry toolhive=true (the network policies of the MCP servers select it); the old one is judged as before.
	const msgToolhive = "has to carry the label toolhive=true"
	for what, x := range map[string]*appsv1.StatefulSet{
		"a pod template without toolhive": podCase(func(x *appsv1.StatefulSet) { delete(x.Spec.Template.Labels, "toolhive") }),
		"toolhive=false":                  podCase(func(x *appsv1.StatefulSet) { x.Spec.Template.Labels["toolhive"] = "false" }),
		"toolhive=yes":                    podCase(func(x *appsv1.StatefulSet) { x.Spec.Template.Labels["toolhive"] = "yes" }),
	} {
		if _, err := proxy.AppsV1().StatefulSets(admNS).Update(ctx, x, metav1.UpdateOptions{DryRun: []string{"All"}}); !refused(err, msgToolhive) {
			t.Errorf("%s must be refused on update, got %v", what, err)
		}
	}
	noLabel := sts(admNS, "nolabel", "nolabel-sa")
	delete(noLabel.Spec.Template.Labels, "toolhive")
	if _, err := admClient(t, cfg, "system:serviceaccount:"+admNS+":nolabel-proxy-runner", "").AppsV1().StatefulSets(admNS).Create(ctx, noLabel, metav1.CreateOptions{DryRun: []string{"All"}}); !refused(err, msgToolhive) {
		t.Errorf("a new StatefulSet without toolhive=true must be refused, got %v", err)
	}
	// A StatefulSet made before without the label (by an admin) is not locked: the proxy may change it to one that has the label.
	oldNoLabel := sts(admNS, "oldlabel", "oldlabel-sa")
	delete(oldNoLabel.Spec.Template.Labels, "toolhive")
	must(admin.Create(ctx, oldNoLabel))
	oldProxy := admClient(t, cfg, "system:serviceaccount:"+admNS+":oldlabel-proxy-runner", "")
	if _, err := oldProxy.AppsV1().StatefulSets(admNS).Update(ctx, oldNoLabel, metav1.UpdateOptions{DryRun: []string{"All"}}); !refused(err, msgToolhive) {
		t.Errorf("an update that keeps the template without toolhive=true must be refused, got %v", err)
	}
	if _, err := oldProxy.AppsV1().StatefulSets(admNS).Update(ctx, sts(admNS, "oldlabel", "oldlabel-sa"), metav1.UpdateOptions{}); err != nil {
		t.Errorf("an update of an old template to one with toolhive=true must be accepted, got %v", err)
	}
	other2 := sts(admNS, "app2", "app2-sa")
	other2.Spec.Selector.MatchLabels = map[string]string{"app": "ambit-clickhouse"}
	other2.Spec.Template.Labels["app"] = "ambit-clickhouse"
	if _, err := admClient(t, cfg, "system:serviceaccount:"+admNS+":app2-proxy-runner", "").AppsV1().StatefulSets(admNS).Create(ctx, other2, metav1.CreateOptions{DryRun: []string{"All"}}); !refused(err, msgPod) {
		t.Errorf("the pods of the server app2 with another app label must be refused, got %v", err)
	}
	// A StatefulSet of that name that has other labels (an Ambit component named like a server) is neither changed nor deleted.
	db := sts(admNS, "ambit-db", "ambit-db-sa")
	db.Spec.Template.Labels["app.kubernetes.io/name"] = "db"
	must(admin.Create(ctx, db))
	dbProxy := admClient(t, cfg, "system:serviceaccount:"+admNS+":ambit-db-proxy-runner", "")
	if _, err := dbProxy.AppsV1().StatefulSets(admNS).Update(ctx, sts(admNS, "ambit-db", "ambit-db-sa"), metav1.UpdateOptions{}); !refused(err, msgPod) {
		t.Errorf("a proxy changing a StatefulSet whose pods have other labels must be refused, got %v", err)
	}
	if err := dbProxy.AppsV1().StatefulSets(admNS).Delete(ctx, "ambit-db", metav1.DeleteOptions{}); !refused(err, msgPod) {
		t.Errorf("a proxy deleting a StatefulSet whose pods have other labels must be refused, got %v", err)
	}

	// Annotations of an old StatefulSet do not lock the proxy: it can change the object to the allowed ones.
	annOld := sts(admNS, "ann", "ann-sa")
	annOld.Spec.Template.Annotations["example.com/old"] = "yes"
	must(admin.Create(ctx, annOld))
	if _, err := admClient(t, cfg, "system:serviceaccount:"+admNS+":ann-proxy-runner", "").AppsV1().StatefulSets(admNS).Update(ctx, sts(admNS, "ann", "ann-sa"), metav1.UpdateOptions{}); err != nil {
		t.Errorf("a proxy removing an annotation that is not allowed must be allowed: %v", err)
	}

	// The Services of a server select its own pods, are of type ClusterIP or NodePort and have no external IPs.
	svcCase := func(f func(*corev1.Service)) *corev1.Service {
		x := svc(admNS, "mcp-app3")
		f(x)
		return x
	}
	app3 := admClient(t, cfg, "system:serviceaccount:"+admNS+":app3-proxy-runner", "")
	for what, x := range map[string]*corev1.Service{
		"a Service that selects another workload": svcCase(func(x *corev1.Service) {
			x.Spec.Selector = map[string]string{"app.kubernetes.io/name": "ambit-clickhouse"}
		}),
		"a Service with no selector":           svcCase(func(x *corev1.Service) { x.Spec.Selector = nil }),
		"a Service that selects more than app": svcCase(func(x *corev1.Service) { x.Spec.Selector = map[string]string{"app": "app3", "tier": "db"} }),
		"a LoadBalancer Service":               svcCase(func(x *corev1.Service) { x.Spec.Type = corev1.ServiceTypeLoadBalancer }),
		"an ExternalName Service": svcCase(func(x *corev1.Service) {
			x.Spec.Type = corev1.ServiceTypeExternalName
			x.Spec.ExternalName = "db.example.com"
		}),
		"a Service with external IPs": svcCase(func(x *corev1.Service) { x.Spec.ExternalIPs = []string{"192.0.2.10"} }),
	} {
		if _, err := app3.CoreV1().Services(admNS).Create(ctx, x, metav1.CreateOptions{DryRun: []string{"All"}}); !refused(err, msgSvc) {
			t.Errorf("%s must be refused, got %v", what, err)
		}
	}
	for what, x := range map[string]*corev1.Service{
		"a headless Service":      svcCase(func(x *corev1.Service) { x.Spec.ClusterIP = corev1.ClusterIPNone }),
		"a NodePort Service":      svcCase(func(x *corev1.Service) { x.Spec.Type = corev1.ServiceTypeNodePort; x.Spec.Ports[0].NodePort = 30123 }),
		"a Service with affinity": svcCase(func(x *corev1.Service) { x.Spec.SessionAffinity = corev1.ServiceAffinityClientIP }),
	} {
		if _, err := app3.CoreV1().Services(admNS).Create(ctx, x, metav1.CreateOptions{DryRun: []string{"All"}}); err != nil {
			t.Errorf("%s must be allowed: %v", what, err)
		}
	}

	// attach: only to the pods <server>-<number>.
	must(admin.Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: admNS}}))
	for _, n := range []string{"demo-0", "other-0"} {
		must(admin.Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: admNS}, Spec: corev1.PodSpec{NodeName: "n1", Containers: []corev1.Container{{Name: "mcp", Image: "x", Stdin: true}}}}))
	}
	attach := func(cl kubernetes.Interface, pod string) error {
		return cl.CoreV1().RESTClient().Post().Resource("pods").Namespace(admNS).Name(pod).SubResource("attach").
			Param("container", "mcp").Param("stdin", "true").Param("stdout", "true").Do(ctx).Error()
	}
	for _, n := range []string{"demo-0", "demo-12"} {
		// No node answers in envtest: the request gets past admission and fails later.
		if err := attach(proxy, n); err != nil && strings.Contains(err.Error(), "ValidatingAdmissionPolicy") {
			t.Errorf("attach to the pod %s must be allowed, got %v", n, err)
		}
	}
	for _, n := range []string{"other-0", "demo-", "demo-x", "demo-0-1", "demo2-0", "mcp-demo-0"} {
		if err := attach(proxy, n); !refused(err, msgAttach) {
			t.Errorf("attach to the pod %s must be refused, got %v", n, err)
		}
	}
	if err := attach(person, "other-0"); err != nil && strings.Contains(err.Error(), "ValidatingAdmissionPolicy") {
		t.Errorf("a person attaching to a pod is not limited by the policies: %v", err)
	}

	// Secrets: only the keys that the MCPServer of the same name names in spec.secrets, and only plain volume types.
	secretCase := func(f func(*corev1.PodSpec)) *appsv1.StatefulSet {
		x := sts(admNS, "demo", "demo-sa")
		f(&x.Spec.Template.Spec)
		return x
	}
	volume := func(name string, src corev1.VolumeSource) corev1.Volume {
		return corev1.Volume{Name: name, VolumeSource: src}
	}
	for what, x := range map[string]*appsv1.StatefulSet{
		"the Secret key that the MCPServer names": secretCase(func(p *corev1.PodSpec) { p.Containers[0].Env = []corev1.EnvVar{secretRef("demo-token", "token")} }),
		"a ConfigMap and an emptyDir volume": secretCase(func(p *corev1.PodSpec) {
			p.Volumes = []corev1.Volume{volume("cfg", corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "demo-cfg"}}}),
				volume("tmp", corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}})}
		}),
		"a projected volume of a token": secretCase(func(p *corev1.PodSpec) {
			p.Volumes = []corev1.Volume{volume("tok", corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: "t"}}}}})}
		}),
	} {
		if _, err := proxy.AppsV1().StatefulSets(admNS).Update(ctx, x, metav1.UpdateOptions{DryRun: []string{"All"}}); err != nil {
			t.Errorf("%s must be allowed: %v", what, err)
		}
	}
	for what, x := range map[string]*appsv1.StatefulSet{
		"a Secret key of another MCPServer": secretCase(func(p *corev1.PodSpec) { p.Containers[0].Env = []corev1.EnvVar{secretRef("other-token", "token")} }),
		"another key of the Secret that the MCPServer names": secretCase(func(p *corev1.PodSpec) {
			p.Containers[0].Env = []corev1.EnvVar{secretRef("demo-token", "other-key")}
		}),
		"all keys of a Secret": secretCase(func(p *corev1.PodSpec) {
			p.Containers[0].EnvFrom = []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "demo-token"}}}}
		}),
		"a Secret volume": secretCase(func(p *corev1.PodSpec) {
			p.Volumes = []corev1.Volume{volume("s", corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "demo-token"}})}
		}),
		"a projected volume with a Secret": secretCase(func(p *corev1.PodSpec) {
			p.Volumes = []corev1.Volume{volume("s", corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "demo-token"}}}}}})}
		}),
		"a projected token with an audience": secretCase(func(p *corev1.PodSpec) {
			p.Volumes = []corev1.Volume{volume("tok", corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: "t", Audience: "https://vault.example.com"}}}}})}
		}),
		"an image pull Secret": secretCase(func(p *corev1.PodSpec) { p.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "registry-creds"}} }),
	} {
		if _, err := proxy.AppsV1().StatefulSets(admNS).Update(ctx, x, metav1.UpdateOptions{DryRun: []string{"All"}}); !refused(err, msgSecret) {
			t.Errorf("%s must be refused, got %v", what, err)
		}
	}
	// A volume type outside the allow list (policy 5): with an MCPServer both policy 5 and policy 6 refuse it, and the API server reports one of them.
	nfs := secretCase(func(p *corev1.PodSpec) {
		p.Volumes = []corev1.Volume{volume("n", corev1.VolumeSource{NFS: &corev1.NFSVolumeSource{Server: "nfs.example.com", Path: "/"}})}
	})
	if _, err := proxy.AppsV1().StatefulSets(admNS).Update(ctx, nfs, metav1.UpdateOptions{DryRun: []string{"All"}}); !refused(err, msgVolumes) && !refused(err, msgSecret) {
		t.Errorf("an NFS volume must be refused, got %v", err)
	}
	// Volume types that hand a Secret to a node plugin (#918), and others outside the allow list (nfs, image), are refused whatever the Secret's name,
	// also without an MCPServer. The server has no MCPServer, so policy 6 allows the object and only policy 5 refuses it.
	plugin := admClient(t, cfg, "system:serviceaccount:"+admNS+":plugin-proxy-runner", "")
	pluginCase := func(f func(*corev1.PodSpec)) *appsv1.StatefulSet {
		x := sts(admNS, "plugin", "plugin-sa")
		f(&x.Spec.Template.Spec)
		return x
	}
	pluginVolumes := map[string]corev1.VolumeSource{
		"csi":        {CSI: &corev1.CSIVolumeSource{Driver: "x.example.com"}},
		"flexVolume": {FlexVolume: &corev1.FlexVolumeSource{Driver: "x.example.com/flex"}},
		"cephfs":     {CephFS: &corev1.CephFSVolumeSource{Monitors: []string{"m.example.com"}}},
		"rbd":        {RBD: &corev1.RBDVolumeSource{CephMonitors: []string{"m.example.com"}, RBDImage: "i"}},
		"iscsi":      {ISCSI: &corev1.ISCSIVolumeSource{TargetPortal: "t.example.com", IQN: "iqn.2026-12.example.com:t", Lun: 0}},
		"azureFile":  {AzureFile: &corev1.AzureFileVolumeSource{SecretName: "any", ShareName: "s"}},
		"cinder":     {Cinder: &corev1.CinderVolumeSource{VolumeID: "v"}},
		"scaleIO":    {ScaleIO: &corev1.ScaleIOVolumeSource{Gateway: "g.example.com", System: "s", SecretRef: &corev1.LocalObjectReference{Name: "any"}, VolumeName: "v"}},
		"storageos":  {StorageOS: &corev1.StorageOSVolumeSource{VolumeName: "v", SecretRef: &corev1.LocalObjectReference{Name: "any"}}},
		"nfs":        {NFS: &corev1.NFSVolumeSource{Server: "nfs.example.com", Path: "/"}},
		"image":      {Image: &corev1.ImageVolumeSource{Reference: "example.com/data:1"}},
	}
	for what, src := range pluginVolumes {
		x := pluginCase(func(p *corev1.PodSpec) { p.Volumes = []corev1.Volume{volume("v", src)} })
		if _, err := plugin.AppsV1().StatefulSets(admNS).Create(ctx, x, metav1.CreateOptions{DryRun: []string{"All"}}); !refused(err, msgVolumes) {
			t.Errorf("a %s volume must be refused with %q, got %v", what, msgVolumes, err)
		}
	}
	// #1025: since ToolHive 0.79 the proxy's own write is a patch of the StatefulSet that the operator made. A patch that adds a volume of
	// each of the nine types is refused as well, also without an MCPServer.
	must(admin.Create(ctx, sts(admNS, "plugin", "plugin-sa")))
	for what, src := range pluginVolumes {
		b, err := json.Marshal(corev1.Volume{Name: "v", VolumeSource: src})
		must(err)
		patch := []byte(`{"spec":{"template":{"spec":{"volumes":[` + string(b) + `]}}}}`)
		if _, err := plugin.AppsV1().StatefulSets(admNS).Patch(ctx, "plugin", types.StrategicMergePatchType, patch, metav1.PatchOptions{DryRun: []string{"All"}}); !refused(err, msgVolumes) {
			t.Errorf("a patch that adds a %s volume must be refused with %q, got %v", what, msgVolumes, err)
		}
	}
	// The five types of the allow list pass when no MCPServer exists, with a Secret of the customer's own for the Secret volume.
	for what, src := range map[string]corev1.VolumeSource{
		"emptyDir":    {EmptyDir: &corev1.EmptyDirVolumeSource{}},
		"configMap":   {ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "customer-config"}}},
		"downwardAPI": {DownwardAPI: &corev1.DownwardAPIVolumeSource{}},
		"projected":   {Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: "t"}}}}},
		"secret":      {Secret: &corev1.SecretVolumeSource{SecretName: "customer-token"}},
	} {
		x := pluginCase(func(p *corev1.PodSpec) { p.Volumes = []corev1.Volume{volume("v", src)} })
		if _, err := plugin.AppsV1().StatefulSets(admNS).Update(ctx, x, metav1.UpdateOptions{DryRun: []string{"All"}}); err != nil {
			t.Errorf("a %s volume is in the allow list and must pass without an MCPServer, got %v", what, err)
		}
	}
	// A Secret that Ambit uses itself: refused by policy 5 also when the MCPServer does not exist yet (policy 6 allows a missing
	// parameter), and when it does (then either policy may give the message).
	ghost := admClient(t, cfg, "system:serviceaccount:"+admNS+":ghost-proxy-runner", "")
	ownCase := func(f func(*corev1.PodSpec)) *appsv1.StatefulSet {
		x := sts(admNS, "ghost", "ghost-sa")
		f(&x.Spec.Template.Spec)
		return x
	}
	for what, x := range map[string]*appsv1.StatefulSet{
		"a Secret key of Ambit": ownCase(func(p *corev1.PodSpec) { p.Containers[0].Env = []corev1.EnvVar{secretRef("ambit-console-keys", "k")} }),
		"a Secret key of a name that Ambit makes with a prefix": ownCase(func(p *corev1.PodSpec) {
			p.Containers[0].Env = []corev1.EnvVar{secretRef("ambit-llm-openai", "k")}
		}),
		"a Secret key in an init container": ownCase(func(p *corev1.PodSpec) {
			p.InitContainers = []corev1.Container{{Name: "init", Image: "x", Env: []corev1.EnvVar{secretRef("ambit-dex-config", "k")}}}
		}),
		"all keys of a Secret of Ambit": ownCase(func(p *corev1.PodSpec) {
			p.Containers[0].EnvFrom = []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "ambit-conn-crm"}}}}
		}),
		"a volume of a Secret of Ambit": ownCase(func(p *corev1.PodSpec) {
			p.Volumes = []corev1.Volume{volume("s", corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "kgateway-xds-cert"}})}
		}),
		"a projected volume of a Secret of Ambit": ownCase(func(p *corev1.PodSpec) {
			p.Volumes = []corev1.Volume{volume("s", corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "ambit-session-key"}}}}}})}
		}),
		"an image pull Secret of Ambit": ownCase(func(p *corev1.PodSpec) {
			p.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "sh.helm.release.v1.ambit.v1"}}
		}),
	} {
		if _, err := ghost.AppsV1().StatefulSets(admNS).Create(ctx, x, metav1.CreateOptions{DryRun: []string{"All"}}); !refused(err, msgOwn) {
			t.Errorf("%s must be refused by policy 5 when the MCPServer does not exist, got %v", what, err)
		}
	}
	for what, x := range map[string]*appsv1.StatefulSet{
		"a Secret key of a normal name": ownCase(func(p *corev1.PodSpec) { p.Containers[0].Env = []corev1.EnvVar{secretRef("customer-token", "token")} }),
		// not on the list: Ambit's names start with ambit-capture-, ambit-conn-, and so on, not with ambit-customer-
		"a Secret key of a name that starts with ambit- and is not on the list": ownCase(func(p *corev1.PodSpec) {
			p.Containers[0].Env = []corev1.EnvVar{secretRef("ambit-customer-mcp", "token")}
		}),
	} {
		if _, err := ghost.AppsV1().StatefulSets(admNS).Create(ctx, x, metav1.CreateOptions{DryRun: []string{"All"}}); err != nil {
			t.Errorf("%s: a proxy whose MCPServer does not exist is not limited by the Secrets policy: %v", what, err)
		}
	}
	for what, x := range map[string]*appsv1.StatefulSet{
		"a Secret key of Ambit": secretCase(func(p *corev1.PodSpec) { p.Containers[0].Env = []corev1.EnvVar{secretRef("ambit-console-keys", "k")} }),
		"a Secret key of Ambit in an init container": secretCase(func(p *corev1.PodSpec) {
			p.InitContainers = []corev1.Container{{Name: "init", Image: "x", Env: []corev1.EnvVar{secretRef("ambit-console-keys", "k")}}}
		}),
	} {
		_, err := proxy.AppsV1().StatefulSets(admNS).Update(ctx, x, metav1.UpdateOptions{DryRun: []string{"All"}})
		if !refused(err, msgSecret) && !refused(err, msgOwn) {
			t.Errorf("%s must be refused, got %v", what, err)
		}
	}

	// Other objects: another name, another account, no account.
	for _, c := range []struct {
		what string
		s    *appsv1.StatefulSet
		msg  string
	}{
		{"a StatefulSet of another name", sts(admNS, "ambit-x", "demo-sa"), msgName},
		{"a StatefulSet that runs as another account", sts(admNS, "demo-2", "other-sa"), msgName},
		{"a StatefulSet named like the server with another account", sts(admNS, "demo", "other-sa"), msgSpec},
		{"a StatefulSet without an account (the default account)", sts(admNS, "demo", ""), msgSpec},
	} {
		var err error
		if c.s.Name == "demo" {
			_, err = proxy.AppsV1().StatefulSets(admNS).Update(ctx, c.s, metav1.UpdateOptions{})
		} else {
			_, err = proxy.AppsV1().StatefulSets(admNS).Create(ctx, c.s, metav1.CreateOptions{})
		}
		if !refused(err, c.msg) {
			t.Errorf("%s must be refused, got %v", c.what, err)
		}
	}
	// A new StatefulSet (the API server checks an update of an existing one for immutable fields before admission).
	// The server "vol" has no MCPServer, so policy 6 allows these objects and only policy 5 refuses them.
	vol := admClient(t, cfg, "system:serviceaccount:"+admNS+":vol-proxy-runner", "")
	if _, err := vol.AppsV1().StatefulSets(admNS).Create(ctx, sts(admNS, "vol", "vol-sa", pvc), metav1.CreateOptions{DryRun: []string{"All"}}); !refused(err, msgSpec) {
		t.Errorf("a StatefulSet with a PersistentVolumeClaim volume must be refused, got %v", err)
	}
	if _, err := vol.AppsV1().StatefulSets(admNS).Create(ctx, sts(admNS, "vol", "vol-sa", ephemeral), metav1.CreateOptions{}); !refused(err, msgSpec) {
		t.Errorf("a StatefulSet with a generic ephemeral volume must be refused, got %v", err)
	}
	if _, err := vol.AppsV1().StatefulSets(admNS).Create(ctx, withClaims(sts(admNS, "vol", "vol-sa")), metav1.CreateOptions{}); !refused(err, msgSpec) {
		t.Errorf("a StatefulSet with a volume claim template must be refused, got %v", err)
	}
	for _, n := range []string{"ambit-console", "mcp-demo-2", "mcp-demox", "mcp-demo-headless-2", "demo"} {
		if _, err := proxy.CoreV1().Services(admNS).Create(ctx, svc(admNS, n), metav1.CreateOptions{}); !refused(err, msgName) {
			t.Errorf("the proxy creating the Service %s must be refused, got %v", n, err)
		}
	}

	// Objects of other workloads: no change, no deletion.
	must(admin.Create(ctx, sts(admNS, "ambit-x", "other-sa")))
	must(admin.Create(ctx, svc(admNS, "ambit-console")))
	other := sts(admNS, "ambit-x", "demo-sa")
	if _, err := proxy.AppsV1().StatefulSets(admNS).Update(ctx, other, metav1.UpdateOptions{}); !refused(err, msgName) {
		t.Errorf("the proxy changing another StatefulSet must be refused, got %v", err)
	}
	if err := proxy.AppsV1().StatefulSets(admNS).Delete(ctx, "ambit-x", metav1.DeleteOptions{}); !refused(err, msgName) {
		t.Errorf("the proxy deleting another StatefulSet must be refused, got %v", err)
	}
	s, err := proxy.CoreV1().Services(admNS).Get(ctx, "ambit-console", metav1.GetOptions{})
	must(err)
	s.Labels = map[string]string{"changed": "yes"}
	if _, err := proxy.CoreV1().Services(admNS).Update(ctx, s, metav1.UpdateOptions{}); !refused(err, msgName) {
		t.Errorf("the proxy changing another Service must be refused, got %v", err)
	}
	if err := proxy.CoreV1().Services(admNS).Delete(ctx, "ambit-console", metav1.DeleteOptions{}); !refused(err, msgName) {
		t.Errorf("the proxy deleting another Service must be refused, got %v", err)
	}
	// Its own objects it may remove (the operator's cleanup when the MCP server goes).
	for _, n := range []string{"mcp-demo", "mcp-demo-headless"} {
		if err := proxy.CoreV1().Services(admNS).Delete(ctx, n, metav1.DeleteOptions{}); err != nil {
			t.Errorf("the proxy deletes the Service %s: %v", n, err)
		}
	}
	if err := proxy.AppsV1().StatefulSets(admNS).Delete(ctx, "demo", metav1.DeleteOptions{}); err != nil {
		t.Errorf("the proxy deletes its StatefulSet: %v", err)
	}

	// The proxy of a server whose name ends in -proxy or -headless may not make Services: those of "demo-proxy" would be named like
	// the proxy Service that the operator makes for "demo" (mcp-demo-proxy). Its StatefulSet is not refused (a stdio server has no Services).
	for _, server := range []string{"demo-proxy", "demo-headless"} {
		clash := admClient(t, cfg, "system:serviceaccount:"+admNS+":"+server+"-proxy-runner", "")
		if _, err := clash.AppsV1().StatefulSets(admNS).Create(ctx, sts(admNS, server, server+"-sa"), metav1.CreateOptions{DryRun: []string{"All"}}); err != nil {
			t.Errorf("the account of the server %s creating its StatefulSet must be allowed, got %v", server, err)
		}
		if _, err := clash.CoreV1().Services(admNS).Create(ctx, svc(admNS, "mcp-"+server), metav1.CreateOptions{}); !refused(err, msgSuffix) {
			t.Errorf("the account of the server %s creating its Service must be refused, got %v", server, err)
		}
	}
	// A Service of the right name that another object owns (the second guard of the same rule): no change, no deletion.
	mcpOwned := svc(admNS, "mcp-demo")
	mcpOwned.OwnerReferences = []metav1.OwnerReference{{APIVersion: "toolhive.stacklok.dev/v1beta1", Kind: "MCPServer", Name: "demo", UID: "11111111-1111-1111-1111-111111111111"}}
	must(admin.Create(ctx, mcpOwned))
	got, err := proxy.CoreV1().Services(admNS).Get(ctx, "mcp-demo", metav1.GetOptions{})
	must(err)
	got.Spec.Ports[0].Port = 9999
	if _, err := proxy.CoreV1().Services(admNS).Update(ctx, got, metav1.UpdateOptions{}); !refused(err, msgOwner) {
		t.Errorf("a proxy changing the Service that another object owns must be refused, got %v", err)
	}
	if err := proxy.CoreV1().Services(admNS).Delete(ctx, "mcp-demo", metav1.DeleteOptions{}); !refused(err, msgOwner) {
		t.Errorf("a proxy deleting the Service that another object owns must be refused, got %v", err)
	}
	// A name that ends twice in -proxy-runner belongs to the server "x-proxy-runner"; an account that is no proxy account is not limited.
	double := admClient(t, cfg, "system:serviceaccount:"+admNS+":x-proxy-runner-proxy-runner", "")
	if _, err := double.AppsV1().StatefulSets(admNS).Create(ctx, sts(admNS, "x", "x-sa"), metav1.CreateOptions{}); !refused(err, msgName) {
		t.Errorf("the account of the server x-proxy-runner creating the StatefulSet x must be refused, got %v", err)
	}
	if _, err := double.AppsV1().StatefulSets(admNS).Create(ctx, sts(admNS, "x-proxy-runner", "x-proxy-runner-sa"), metav1.CreateOptions{}); err != nil {
		t.Errorf("the account of the server x-proxy-runner creates its StatefulSet: %v", err)
	}
	bare := admClient(t, cfg, "system:serviceaccount:"+admNS+":-proxy-runner", "")
	if _, err := bare.AppsV1().StatefulSets(admNS).Create(ctx, sts(admNS, "y", "default"), metav1.CreateOptions{}); !refused(err, msgName) {
		t.Errorf("an account with an empty server name creating any StatefulSet must be refused, got %v", err)
	}
	if _, err := admClient(t, cfg, "system:serviceaccount:"+admNS+":ambit-console", "").AppsV1().StatefulSets(admNS).Create(ctx, sts(admNS, "z", "default"), metav1.CreateOptions{}); err != nil {
		t.Errorf("an account that is not a proxy account is not limited by this policy: %v", err)
	}

	// A Service from before ToolHive made owner references has none: the proxy of that server may still apply it.
	must(admin.Create(ctx, svc(admNS, "mcp-legacy")))
	if err := ssa(proxyCl("system:serviceaccount:"+admNS+":legacy-proxy-runner"), typed(svc(admNS, "mcp-legacy"), "v1", "Service")); err != nil {
		t.Errorf("the proxy applies a Service that has no owner: %v", err)
	}

	// Not limited: a person, and a proxy account outside Ambit's namespaces.
	if _, err := person.AppsV1().StatefulSets(admNS).Create(ctx, sts(admNS, "mine", "default", pvc), metav1.CreateOptions{}); err != nil {
		t.Errorf("a person creates a StatefulSet: %v", err)
	}
	if _, err := outside.AppsV1().StatefulSets(otherNS).Create(ctx, sts(otherNS, "mine", "default", pvc), metav1.CreateOptions{}); err != nil {
		t.Errorf("a proxy account outside Ambit's namespaces creates a StatefulSet: %v", err)
	}
	if _, err := outside.CoreV1().Services(otherNS).Create(ctx, svc(otherNS, "mine"), metav1.CreateOptions{}); err != nil {
		t.Errorf("a proxy account outside Ambit's namespaces creates a Service: %v", err)
	}
}

// While the MCPServer CRD is missing, the Secrets policy (it takes the MCPServer as its parameter) refuses StatefulSet writes in
// Ambit's namespaces only. Other namespaces are not affected: the API server resolves the parameter kind before it looks at the
// binding's namespace selector, so the policy carries the selector in its own match constraints as well.
func TestAdmissionSecretsPolicyWithoutMCPServerCRD(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	rendered, err := exec.Command("helm", "template", "ambit", "../../charts/ambit", "-n", admNS, "-f", "../../deploy/quickstart.yaml",
		"--show-only", "templates/workload-accounts.yaml").CombinedOutput()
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
	const otherNS = "someone-elses"
	for _, ns := range []string{admNS, otherNS} {
		must(admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{"kubernetes.io/metadata.name": ns}}}))
	}
	must(admin.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{"apps"}, Resources: []string{"statefulsets"}, Verbs: []string{"*"}}}}))
	must(admin.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, RoleRef: rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "writers"},
		Subjects: []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "Group", Name: "system:authenticated"}}}))
	// The policies as rendered, and no MCPServer CRD.
	for _, doc := range strings.Split(string(rendered), "\n---") {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(doc), &u.Object))
		if len(u.Object) == 0 {
			continue
		}
		must(admin.Create(ctx, &u))
	}
	person := admClient(t, cfg, "someone", "")
	sts := func(ns string) *appsv1.StatefulSet {
		l := map[string]string{"app": "db"}
		return &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: ns}, Spec: appsv1.StatefulSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: l}, ServiceName: "db",
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: l}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "db", Image: "example.com/db:1"}}}}}}
	}
	dry := metav1.CreateOptions{DryRun: []string{"All"}}
	// In Ambit's namespace the write is refused with the policy's configuration error, once the policy is in force.
	var last error
	for end := time.Now().Add(60 * time.Second); ; time.Sleep(250 * time.Millisecond) {
		_, last = person.AppsV1().StatefulSets(admNS).Create(ctx, sts(admNS), dry)
		if last != nil && strings.Contains(last.Error(), "ambit-mcpserver-secrets") {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("a StatefulSet in Ambit's namespace is not refused without the CRD after 60 s (last: %v)", last)
		}
	}
	// In another namespace it is not.
	if _, err := person.AppsV1().StatefulSets(otherNS).Create(ctx, sts(otherNS), dry); err != nil {
		t.Errorf("a StatefulSet in an unrelated namespace must pass while the MCPServer CRD is missing: %v", err)
	}
}
