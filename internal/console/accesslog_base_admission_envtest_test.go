package console

// Admission fencing for ConfigMap ambit-access-log-base, against a real API server (envtest), with the rendered chart template.
// The controller writes the access-log policies from it; an Ambit service account must not write it (Helm does).
// Run with `make test-go`; plain `go test` skips it.

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

func TestAdmissionFencesAccessLogBase(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	rendered, err := exec.Command("helm", "template", "ambit", "../../charts/ambit", "-n", admNS, "-f", "../../deploy/quickstart.yaml",
		"--show-only", "templates/keys/admission.yaml").CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, rendered)
	}
	env := &envtest.Environment{}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer env.Stop()
	ctx := t.Context()
	root, err := client.New(cfg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(root.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: admNS, Labels: map[string]string{"kubernetes.io/metadata.name": admNS}}}))
	must(root.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"*"}}}}))
	must(root.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, RoleRef: rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "writers"},
		Subjects: []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "Group", Name: "system:authenticated"}}}))
	for _, doc := range strings.Split(string(rendered), "\n---") {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(doc), &u.Object))
		if len(u.Object) > 0 {
			must(root.Create(ctx, &u))
		}
	}
	as := func(user string) client.Client {
		rc := rest.CopyConfig(cfg)
		rc.Impersonate = rest.ImpersonationConfig{UserName: user}
		c, err := client.New(rc, client.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	const msg = "a service account of the Ambit namespace may not write ambit-access-log-base"
	refused := func(err error) bool { return err != nil && strings.Contains(err.Error(), msg) }
	base := func() *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "ambit-access-log-base", Namespace: admNS}, Data: map[string]string{"spec.yaml": "targetRefs: []"}}
	}
	// Every service account of the release namespace is refused: the ones of Ambit, the ones of other components that run there (the MCP
	// operator, the gateway's own account, the sign-in) and any other name.
	ambit := map[string]client.Client{}
	for _, sa := range []string{"ambit-console", "ambit-controller", "ambit-capture", "ambit-auth", "ambit-guard", "ambit-hydra", "ambit-dex",
		"ambit-router", "ambit-agentgateway", "toolhive-operator", "deployer"} {
		ambit[sa] = as("system:serviceaccount:" + admNS + ":" + sa)
	}
	// Helm (a person or a CI account), an account of another namespace (also one named like an Ambit account), and the cleanup of the
	// namespace are not affected.
	helm := as("someone")
	otherNS := as("system:serviceaccount:other:ambit-console")
	cleanup := as("system:serviceaccount:kube-system:namespace-controller")

	// The policy and its binding reach the admission plugin through informers: poll until a write that must be refused is refused.
	deadline := time.Now().Add(60 * time.Second)
	for {
		err := ambit["ambit-console"].Create(ctx, base())
		if refused(err) {
			break
		}
		if err == nil {
			_ = root.Delete(ctx, base())
		}
		if time.Now().After(deadline) {
			t.Fatalf("the console could write the base after 60 seconds: %v", err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	for sa, c := range ambit {
		if err := c.Create(ctx, base()); !refused(err) {
			t.Errorf("%s created the base: %v", sa, err)
		}
	}
	if err := helm.Create(ctx, base()); err != nil {
		t.Fatalf("Helm cannot create the base: %v", err)
	}
	changed := base()
	changed.Data = map[string]string{"spec.yaml": "targetRefs: [x]"}
	for sa, c := range ambit {
		if err := c.Update(ctx, changed.DeepCopy()); !refused(err) {
			t.Errorf("%s changed the base: %v", sa, err)
		}
		// A merge patch and a server-side apply reach admission as an update (or a create): they are refused too.
		if err := c.Patch(ctx, changed.DeepCopy(), client.MergeFrom(base())); !refused(err) {
			t.Errorf("%s changed the base with a merge patch: %v", sa, err)
		}
		applied := changed.DeepCopy()
		applied.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"}
		if err := c.Patch(ctx, applied, client.Apply, client.FieldOwner("test-"+sa), client.ForceOwnership); !refused(err) {
			t.Errorf("%s changed the base with a server-side apply: %v", sa, err)
		}
		if err := c.Delete(ctx, base()); !refused(err) {
			t.Errorf("%s deleted the base: %v", sa, err)
		}
		// A delete by collection names no object: the old object has the name.
		if err := c.DeleteAllOf(ctx, &corev1.ConfigMap{}, client.InNamespace(admNS)); !refused(err) {
			t.Errorf("%s deleted the base by collection: %v", sa, err)
		}
	}
	if err := root.Get(ctx, client.ObjectKeyFromObject(base()), &corev1.ConfigMap{}); err != nil {
		t.Fatalf("the base is gone after refused deletes: %v", err)
	}
	if err := helm.Update(ctx, changed.DeepCopy()); err != nil {
		t.Errorf("Helm cannot upgrade the base: %v", err)
	}
	// Helm applies by a merge patch or a server-side apply too.
	if err := helm.Patch(ctx, base(), client.MergeFrom(changed)); err != nil {
		t.Errorf("Helm cannot change the base with a merge patch: %v", err)
	}
	helmApplied := changed.DeepCopy()
	helmApplied.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"}
	if err := helm.Patch(ctx, helmApplied, client.Apply, client.FieldOwner("helm"), client.ForceOwnership); err != nil {
		t.Errorf("Helm cannot change the base with a server-side apply: %v", err)
	}
	if err := otherNS.Update(ctx, changed.DeepCopy()); err != nil {
		t.Errorf("an account of another namespace was fenced: %v", err)
	}
	// Other ConfigMaps are not fenced for these accounts.
	other := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "ambit-access-log-base-copy", Namespace: admNS}}
	if err := ambit["ambit-console"].Create(ctx, other); err != nil {
		t.Errorf("a ConfigMap with another name was fenced: %v", err)
	}
	if err := cleanup.DeleteAllOf(ctx, &corev1.ConfigMap{}, client.InNamespace(admNS)); err != nil {
		t.Errorf("the namespace cleanup cannot delete ConfigMaps by collection: %v", err)
	}
	if err := helm.Delete(ctx, base()); !apierrors.IsNotFound(err) {
		t.Errorf("the base is still there after the cleanup: %v", err)
	}
	if err := helm.Create(ctx, base()); err != nil {
		t.Errorf("Helm cannot create the base again: %v", err)
	}
	if err := helm.Delete(ctx, base()); err != nil {
		t.Errorf("Helm cannot delete the base: %v", err)
	}
}
