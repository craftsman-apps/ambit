package console

// E1 and E3 of the person binding, against a real API server (envtest) with the rendered chart: the admission policies and
// the RBAC of the console, the controller and ambit-auth, as they are installed. Run with `make test-go`; plain `go test` skips it.

import (
	"context"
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
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

func renderChart(t *testing.T, template string, args ...string) []unstructured.Unstructured {
	t.Helper()
	argv := append([]string{"template", "ambit", "../../charts/ambit", "-n", admNS, "--show-only", template}, args...)
	out, err := exec.Command("helm", argv...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm %v: %v\n%s", argv, err, out)
	}
	var objs []unstructured.Unstructured
	for _, doc := range strings.Split(string(out), "\n---") {
		var u unstructured.Unstructured
		if err := yaml.Unmarshal([]byte(doc), &u.Object); err != nil {
			t.Fatal(err)
		}
		if len(u.Object) > 0 {
			objs = append(objs, u)
		}
	}
	return objs
}

func TestPersonRecordsAndHeldListAgainstTheAPIServer(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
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
	must(admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: admNS, Labels: map[string]string{"kubernetes.io/metadata.name": admNS}}}))
	// The admission policies of the keys, applied as rendered. Everyone may write Secrets and ConfigMaps by RBAC (like the console's
	// account does in the chart): admission decides who may write the key objects.
	must(admin.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"*"}}}}))
	must(admin.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, RoleRef: rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "writers"},
		Subjects: []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "Group", Name: "system:authenticated"}}}))
	for _, u := range renderChart(t, "templates/keys/admission.yaml", "-f", "../../deploy/quickstart.yaml") {
		must(admin.Create(ctx, &u))
	}
	// The RBAC of the three readers and writers of the held list, as rendered (Roles and their bindings only: cluster-wide rules
	// are not part of this test, and the Role of ambit-auth needs the OAuth values).
	applyRoles := func(objs []unstructured.Unstructured) {
		for _, u := range objs {
			if u.GetKind() != "Role" && u.GetKind() != "RoleBinding" {
				continue
			}
			u := u
			u.SetNamespace(admNS) // helm leaves it out; kubectl apply -n would set it
			must(admin.Create(ctx, &u))
		}
	}
	applyRoles(renderChart(t, "templates/console/rbac.yaml", "-f", "../../deploy/quickstart.yaml"))
	applyRoles(renderChart(t, "templates/oauth-auth.yaml", "-f", "../../deploy/quickstart.yaml", "-f", "../../test/frontdoor/values.yaml", "-f", "../../test/oauth/values.yaml"))
	// The controller reads ConfigMaps with a ClusterRole in the chart: take its rules from the rendered template.
	for _, u := range renderChart(t, "templates/controller/rbac.yaml", "-f", "../../deploy/quickstart.yaml") {
		if u.GetKind() == "ClusterRole" || u.GetKind() == "ClusterRoleBinding" || u.GetKind() == "Role" || u.GetKind() == "RoleBinding" {
			u := u
			if u.GetKind() == "Role" || u.GetKind() == "RoleBinding" {
				u.SetNamespace(admNS)
			}
			must(admin.Create(ctx, &u))
		}
	}

	adm := admClient(t, cfg, "admin", "")
	other := admClient(t, cfg, "someone", "")
	podA := admClient(t, cfg, admConsoleUser, "pod-a")
	nsCtl := admClient(t, cfg, admNSController, "")
	secrets := func(c kubernetes.Interface) interface {
		Create(context.Context, *corev1.Secret, metav1.CreateOptions) (*corev1.Secret, error)
		Update(context.Context, *corev1.Secret, metav1.UpdateOptions) (*corev1.Secret, error)
		Delete(context.Context, string, metav1.DeleteOptions) error
	} {
		return c.CoreV1().Secrets(admNS)
	}
	refused := func(err error) bool { return err != nil && strings.Contains(err.Error(), msgWriter) }
	waitRefused := func(what string, try func() error) {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for !refused(try()) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: still not refused after 60 s", what)
			}
			time.Sleep(250 * time.Millisecond)
		}
	}

	// E1. An owner record with the person fields, and a key whose metadata carries person: only the console writes them.
	ownerJSON := `{"email":"alice@acme.test","person":"p-aaaaaaaaaaaaaaaaaaaaaaaa","generation":1,"identities":[{"source":"https://login.acme.test","subjectHash":"00","first":"2026-12-17T00:00:00Z","last":"2026-12-17T00:00:00Z"}],"boundAt":"2026-12-17T00:00:00Z"}`
	rec := func(name string) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: admNS, Labels: map[string]string{"ambitproject.dev/key-owner-record": "true"}},
			Data: map[string][]byte{"owner.json": []byte(ownerJSON)}}
	}
	keyWith := func(name, person string) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: admNS, Labels: map[string]string{"ambitproject.dev/key": "true"}},
			Data: map[string][]byte{"metadata": []byte(`{"person":"` + person + `"}`)}}
	}
	waitRefused("an owner record by an admin", func() error {
		s, err := secrets(adm).Create(ctx, rec("probe-rec"), metav1.CreateOptions{})
		if err == nil {
			_ = secrets(nsCtl).Delete(ctx, s.Name, metav1.DeleteOptions{})
		}
		return err
	})
	if _, err := secrets(other).Create(ctx, rec("by-other"), metav1.CreateOptions{}); !refused(err) {
		t.Errorf("anyone writing an owner record with the person fields must be refused: %v", err)
	}
	r, err := secrets(podA).Create(ctx, rec("ambit-key-owner-test"), metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("the console writes an owner record: %v", err)
	}
	r.Data["owner.json"] = []byte(strings.Replace(ownerJSON, "p-aaaaaaaaaaaaaaaaaaaaaaaa", "p-bbbbbbbbbbbbbbbbbbbbbbbb", 1))
	for who, c := range map[string]kubernetes.Interface{"an admin": adm, "another user": other} {
		if _, err := secrets(c).Update(ctx, r, metav1.UpdateOptions{}); !refused(err) {
			t.Errorf("%s changes the person of an owner record: %v", who, err)
		}
		if err := secrets(c).Delete(ctx, r.Name, metav1.DeleteOptions{}); !refused(err) {
			t.Errorf("%s deletes an owner record: %v", who, err)
		}
	}
	if _, err := secrets(podA).Update(ctx, r, metav1.UpdateOptions{}); err != nil {
		t.Errorf("the console changes an owner record: %v", err)
	}
	k, err := secrets(podA).Create(ctx, keyWith("ambit-key-test", "p-aaaaaaaaaaaaaaaaaaaaaaaa"), metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("the console writes a key: %v", err)
	}
	k.Data["metadata"] = []byte(`{"person":"p-bbbbbbbbbbbbbbbbbbbbbbbb"}`)
	for who, c := range map[string]kubernetes.Interface{"an admin": adm, "another user": other} {
		if _, err := secrets(c).Update(ctx, k, metav1.UpdateOptions{}); !refused(err) {
			t.Errorf("%s changes the person of a key: %v", who, err)
		}
	}
	if _, err := secrets(podA).Update(ctx, k, metav1.UpdateOptions{}); err != nil {
		t.Errorf("the console changes a key: %v", err)
	}

	// E3. The console writes key held of ConfigMap ambit-offboarded; the controller and ambit-auth read it. No other account writes it.
	cms := func(c kubernetes.Interface) interface {
		Create(context.Context, *corev1.ConfigMap, metav1.CreateOptions) (*corev1.ConfigMap, error)
		Get(context.Context, string, metav1.GetOptions) (*corev1.ConfigMap, error)
		Update(context.Context, *corev1.ConfigMap, metav1.UpdateOptions) (*corev1.ConfigMap, error)
	} {
		return c.CoreV1().ConfigMaps(admNS)
	}
	console := admClient(t, cfg, admConsoleUser, "pod-a")
	cm, err := cms(console).Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: admNS}, Data: map[string]string{"emails": "[]"}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("the console creates ambit-offboarded: %v", err)
	}
	cm.Data["held"] = `["alice@acme.test"]`
	if cm, err = cms(console).Update(ctx, cm, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("the console writes key held: %v", err)
	}
	for who, user := range map[string]string{"the controller": "system:serviceaccount:ambit-system:ambit-controller", "ambit-auth": "system:serviceaccount:ambit-system:ambit-auth"} {
		got, err := cms(admClient(t, cfg, user, "")).Get(ctx, OffboardedConfigMap, metav1.GetOptions{})
		if err != nil || got.Data["held"] != `["alice@acme.test"]` {
			t.Errorf("%s reads key held: %v %v", who, got, err)
		}
		got.Data["held"] = "[]"
		if _, err := cms(admClient(t, cfg, user, "")).Update(ctx, got, metav1.UpdateOptions{}); !apierrors.IsForbidden(err) {
			t.Errorf("%s must not write the list: %v", who, err)
		}
	}
	if _, err := cms(other).Get(ctx, OffboardedConfigMap, metav1.GetOptions{}); !apierrors.IsForbidden(err) {
		t.Errorf("an account without a rule reads the list: %v", err)
	}
	_ = cm
}
