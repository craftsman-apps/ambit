package console

// The admission policy for the account of an MCP server proxy (ToolHive: <server>-proxy-runner), against a real API server
// (envtest), with the rendered chart template. Run with `make test-go`; plain `go test` skips it.

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/intstr"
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
		{APIGroups: []string{""}, Resources: []string{"services"}, Verbs: []string{"*"}}}}))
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
		msgName  = "may create or change only the StatefulSet named like its server"
		msgSpec  = "has to run as <server>-sa and may not have a PersistentVolumeClaim"
		msgOwner = "may not change a Service that another object owns"
	)
	refused := func(err error, msg string) bool { return err != nil && strings.Contains(err.Error(), msg) }
	sts := func(ns, name, account string, volumes ...corev1.Volume) *appsv1.StatefulSet {
		l := map[string]string{"app": name}
		return &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: appsv1.StatefulSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: l}, ServiceName: name,
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: l}, Spec: corev1.PodSpec{
				ServiceAccountName: account, Volumes: volumes, Containers: []corev1.Container{{Name: "mcp", Image: "example.com/mcp:1"}}}}}}
	}
	svc := func(ns, name string) *corev1.Service {
		return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{{Port: 8080, TargetPort: intstr.FromInt32(8080)}}}}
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

	// Other objects: another name, another account, no account, a PersistentVolumeClaim volume.
	for _, c := range []struct {
		what string
		s    *appsv1.StatefulSet
		msg  string
	}{
		{"a StatefulSet of another name", sts(admNS, "ambit-x", "demo-sa"), msgName},
		{"a StatefulSet that runs as another account", sts(admNS, "demo-2", "other-sa"), msgName},
		{"a StatefulSet named like the server with another account", sts(admNS, "demo", "other-sa"), msgSpec},
		{"a StatefulSet without an account (the default account)", sts(admNS, "demo", ""), msgSpec},
		{"a StatefulSet with a PersistentVolumeClaim volume", sts(admNS, "demo", "demo-sa", pvc), msgSpec},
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
	vol := admClient(t, cfg, "system:serviceaccount:"+admNS+":vol-proxy-runner", "")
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

	// Two servers whose names make one Service name: the proxy Service of "demo" (owned by its MCPServer) is also the backend Service
	// name of a server called "demo-proxy". The second may not take it.
	mcpOwned := svc(admNS, "mcp-demo-proxy")
	mcpOwned.OwnerReferences = []metav1.OwnerReference{{APIVersion: "toolhive.stacklok.dev/v1beta1", Kind: "MCPServer", Name: "demo", UID: "11111111-1111-1111-1111-111111111111"}}
	must(admin.Create(ctx, mcpOwned))
	clash := admClient(t, cfg, "system:serviceaccount:"+admNS+":demo-proxy-proxy-runner", "")
	clashSvc := svc(admNS, "mcp-demo-proxy")
	clashSvc.ResourceVersion = mcpOwned.ResourceVersion
	if got, err := clash.CoreV1().Services(admNS).Get(ctx, "mcp-demo-proxy", metav1.GetOptions{}); err == nil {
		clashSvc = got.DeepCopy()
		clashSvc.Spec.Ports[0].Port = 9999
	}
	if _, err := clash.CoreV1().Services(admNS).Update(ctx, clashSvc, metav1.UpdateOptions{}); !refused(err, msgOwner) {
		t.Errorf("a proxy changing the Service that another object owns must be refused, got %v", err)
	}
	if err := clash.CoreV1().Services(admNS).Delete(ctx, "mcp-demo-proxy", metav1.DeleteOptions{}); !refused(err, msgOwner) {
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
