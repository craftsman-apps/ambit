package console

// Admission fencing for capture windows and capture keys, against a real API server (envtest), with the rendered chart template.
// Run with `make test-go`; plain `go test` skips it.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

func TestAdmissionFencesCapture(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	rendered, err := exec.Command("helm", "template", "ambit", "../../charts/ambit", "-n", admNS, "-f", "../../deploy/quickstart.yaml",
		"--set", "capture.enabled=true", "--set", "evidence.enabled=true", "--show-only", "templates/capture/admission.yaml").CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, rendered)
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{filepath.Join("..", "..", "charts", "ambit-crds", "templates", "ambit")}}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer env.Stop()
	ctx := t.Context()
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1.AddToScheme(scheme)
	as := func(user, pod string) client.Client {
		c := rest.CopyConfig(cfg)
		c.Impersonate = rest.ImpersonationConfig{UserName: user}
		if pod != "" {
			c.Impersonate.Extra = map[string][]string{"authentication.kubernetes.io/pod-name": {pod}}
		}
		k, err := client.New(c, client.Options{Scheme: scheme})
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	admin := as("admin", "") // impersonation of an unknown name has no rights; the test's own rights come from the binding below
	root, err := client.New(cfg, client.Options{Scheme: scheme})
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
	must(root.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{"secrets", "configmaps"}, Verbs: []string{"*"}},
		{APIGroups: []string{"ambitproject.dev"}, Resources: []string{"capturewindows", "capturewindows/status"}, Verbs: []string{"*"}}}}))
	must(root.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, RoleRef: rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "writers"},
		Subjects: []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "Group", Name: "system:authenticated"}}}))
	for _, doc := range strings.Split(string(rendered), "\n---") {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(doc), &u.Object))
		if len(u.Object) > 0 {
			must(root.Create(ctx, &u))
		}
	}
	console := as(admConsoleUser, "pod-a")
	noPod := as(admConsoleUser, "")
	controller := as("system:serviceaccount:ambit-system:ambit-controller", "")
	capSvc := as("system:serviceaccount:ambit-system:ambit-capture", "")
	cleanup := as(admNSController, "")
	_ = admin

	window := func(name string, end time.Duration, retention time.Duration) *v1.CaptureWindow {
		start := time.Now().UTC().Truncate(time.Second)
		return &v1.CaptureWindow{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: admNS}, Spec: v1.CaptureWindowSpec{
			Scope: v1.CaptureScope{People: []string{"a@corp.example"}}, Start: metav1.NewTime(start), End: metav1.NewTime(start.Add(end)),
			Retention: metav1.Duration{Duration: retention}, Reason: "case", StartedBy: "sec@corp.example"}}
	}
	const msg = "only the Ambit console may write capture windows"
	refused := func(err error, m string) bool { return err != nil && strings.Contains(err.Error(), m) }
	// The policy reaches the admission plugin through an informer: wait until a write that must be refused is refused.
	deadline := time.Now().Add(60 * time.Second)
	for i := 0; ; i++ {
		w := window("probe-"+string(rune('a'+i%26))+string(rune('a'+i/26)), time.Hour, time.Hour)
		err := controller.Create(ctx, w)
		if refused(err, msg) {
			break
		}
		if err == nil {
			_ = cleanup.Delete(ctx, w)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the writer policy was not in force after 60 s: %v", err)
		}
		time.Sleep(250 * time.Millisecond)
	}

	// Only the console's service account, with a pod name, creates a window or changes its status.
	if err := noPod.Create(ctx, window("cw-nopod", time.Hour, time.Hour)); !refused(err, msg) {
		t.Errorf("the console's account without a pod name created a window: %v", err)
	}
	if err := capSvc.Create(ctx, window("cw-capture", time.Hour, time.Hour)); !refused(err, msg) {
		t.Errorf("ambit-capture created a window: %v", err)
	}
	w := window("cw-ok", 48*time.Hour, 168*time.Hour)
	if err := console.Create(ctx, w); err != nil {
		t.Fatalf("the console cannot create a window: %v", err)
	}
	w.Status.State = v1.CaptureActive
	if err := console.Status().Update(ctx, w); err != nil {
		t.Fatalf("the console cannot set a status: %v", err)
	}
	// The console starts and stops a window with dates in UTC, with a capital T and Z and whole seconds.
	stopAt := time.Now().UTC().Truncate(time.Second)
	cur := &v1.CaptureWindow{}
	if err := console.Get(ctx, client.ObjectKeyFromObject(w), cur); err != nil {
		t.Fatalf("the console cannot read a window: %v", err)
	}
	cur.Status.State = v1.CaptureStopped
	cur.Status.Stopped = v1.CaptureStop{By: "ambit-console", At: &metav1.Time{Time: stopAt}, Why: "stopped in the test"}
	if err := console.Status().Update(ctx, cur); err != nil {
		t.Fatalf("the console cannot stop a window: %v", err)
	}
	// A date in UTC with a lower-case t or z is refused in stopped.at and keysDestroyedAt, and the status stays as it was.
	const dateMsg = "the dates of a capture window must be in UTC, with a capital T and Z and whole seconds"
	badDate := func(field, patch string) {
		t.Helper()
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(v1.GroupVersion.WithKind("CaptureWindow"))
		must(console.Get(ctx, client.ObjectKeyFromObject(w), u))
		if err := console.Status().Patch(ctx, u, client.RawPatch(types.MergePatchType, []byte(patch))); !refused(err, dateMsg) {
			t.Errorf("%s with a lower-case date: %v", field, err)
		}
		var after v1.CaptureWindow
		must(root.Get(ctx, client.ObjectKeyFromObject(w), &after))
		if after.Status.Stopped.At == nil || !after.Status.Stopped.At.Time.Equal(stopAt) || after.Status.KeysDestroyedAt != nil {
			t.Errorf("status changed after refused %s: %+v", field, after.Status)
		}
	}
	badDate("stopped.at", `{"status":{"stopped":{"at":"2026-12-01t00:00:00z"}}}`)
	badDate("keysDestroyedAt", `{"status":{"keysDestroyedAt":"2026-12-01t00:00:00z"}}`)
	var got v1.CaptureWindow
	must(controller.Get(ctx, client.ObjectKeyFromObject(w), &got)) // reading is open to the controller
	got.Status.State = v1.CaptureEnded
	for who, c := range map[string]client.Client{"the controller": controller, "ambit-capture": capSvc} {
		if err := c.Status().Update(ctx, &got); !refused(err, msg) {
			t.Errorf("%s changed a window's status: %v", who, err)
		}
	}
	// The limits of the chart are checked again in admission, so that no writer can talk around the console's check.
	if err := console.Create(ctx, window("cw-long", 169*time.Hour, time.Hour)); !refused(err, "capture.maxWindow") {
		t.Errorf("a window of 169 h: %v", err)
	}
	if err := console.Create(ctx, window("cw-retention", time.Hour, 721*time.Hour)); !refused(err, "capture.maxRetention") {
		t.Errorf("a retention of 721 h: %v", err)
	}
	if err := cleanup.Delete(ctx, w); err != nil {
		t.Errorf("namespace cleanup cannot delete a window: %v", err)
	}

	// The keys Secret (by name, and by generateName) and the public-key ConfigMap are fenced the same way; other Secrets are not.
	secret := func(name, gen string) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, GenerateName: gen, Namespace: admNS}, StringData: map[string]string{"k": "v"}}
	}
	const keyMsg = "only the Ambit console may write capture keys"
	for who, c := range map[string]client.Client{"the controller": controller, "ambit-capture": capSvc, "no pod": noPod} {
		if err := c.Create(ctx, secret("ambit-capture-keys-cw-x", "")); !refused(err, keyMsg) {
			t.Errorf("%s created a capture key Secret: %v", who, err)
		}
		if err := c.Create(ctx, secret("", "ambit-capture-keys-")); !refused(err, keyMsg) {
			t.Errorf("%s created a capture key Secret by generateName: %v", who, err)
		}
		if err := c.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "ambit-capture-pubkeys", Namespace: admNS}}); !refused(err, keyMsg) {
			t.Errorf("%s created the public-key ConfigMap: %v", who, err)
		}
	}
	if err := console.Create(ctx, secret("ambit-capture-keys-cw-ok", "")); err != nil {
		t.Errorf("the console cannot create a capture key Secret: %v", err)
	}
	if err := controller.Delete(ctx, secret("ambit-capture-keys-cw-ok", "")); !refused(err, keyMsg) {
		t.Errorf("the controller deleted a capture key Secret: %v", err)
	}
	if err := console.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "ambit-capture-pubkeys", Namespace: admNS}}); err != nil {
		t.Errorf("the console cannot create the public-key ConfigMap: %v", err)
	}
	// The receiver's certificate, its CA and its ClickHouse password are the console's too: ambit-capture could not otherwise be trusted
	// to be the one the gateway sends unmasked content to.
	for _, name := range []string{"ambit-capture-tls", "ambit-capture-client", "ambit-capture-ca-key", "ambit-capture-clickhouse"} {
		for who, c := range map[string]client.Client{"the controller": controller, "ambit-capture": capSvc, "no pod": noPod} {
			if err := c.Create(ctx, secret(name, "")); !refused(err, keyMsg) {
				t.Errorf("%s created Secret %s: %v", who, name, err)
			}
		}
		if err := console.Create(ctx, secret(name, "")); err != nil {
			t.Errorf("the console cannot create Secret %s: %v", name, err)
		}
	}
	for who, c := range map[string]client.Client{"the controller": controller, "ambit-capture": capSvc} {
		if err := c.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "ambit-capture-ca", Namespace: admNS}}); !refused(err, keyMsg) {
			t.Errorf("%s created the CA ConfigMap: %v", who, err)
		}
	}
	if err := console.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "ambit-capture-ca", Namespace: admNS}}); err != nil {
		t.Errorf("the console cannot create the CA ConfigMap: %v", err)
	}
	if err := controller.Create(ctx, secret("some-other-secret", "")); err != nil {
		t.Errorf("an unrelated Secret was fenced: %v", err)
	}
	if err := controller.Create(ctx, secret("", "other-")); err != nil {
		t.Errorf("an unrelated Secret made with generateName was fenced: %v", err)
	}
	// The state of the windows (ambit-capture-state) is written by the controller only; the console's service account can write other
	// ConfigMaps in the namespace, and this is what stops it here (#859). A delete is fenced too: a missing state would give a probe another 30 seconds after a restart.
	const stateMsg = "only the Ambit controller may write ambit-capture-state"
	state := func() *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "ambit-capture-state", Namespace: admNS}, Data: map[string]string{"state": "{}"}}
	}
	for who, c := range map[string]client.Client{"the console": console, "the console without a pod name": noPod, "ambit-capture": capSvc} {
		if err := c.Create(ctx, state()); !refused(err, stateMsg) {
			t.Errorf("%s created the state of the windows: %v", who, err)
		}
	}
	if err := controller.Create(ctx, state()); err != nil {
		t.Fatalf("the controller cannot create the state of the windows: %v", err)
	}
	changed := state()
	changed.Data = map[string]string{"state": `{"capturing":["cw-x"]}`}
	for who, c := range map[string]client.Client{"the console": console, "the console without a pod name": noPod, "ambit-capture": capSvc} {
		if err := c.Update(ctx, changed.DeepCopy()); !refused(err, stateMsg) {
			t.Errorf("%s changed the state of the windows: %v", who, err)
		}
	}
	if err := controller.Update(ctx, changed.DeepCopy()); err != nil {
		t.Errorf("the controller cannot change the state of the windows: %v", err)
	}
	if err := console.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "ambit-capture-state-other", Namespace: admNS}}); err != nil {
		t.Errorf("a ConfigMap with another name was fenced: %v", err)
	}
	// A delete is the controller's (and the namespace's cleanup): a deleted state would give a probe another 30 seconds after a restart.
	for who, c := range map[string]client.Client{"the console": console, "ambit-capture": capSvc} {
		if err := c.Delete(ctx, state()); !refused(err, stateMsg) {
			t.Errorf("%s deleted the state of the windows: %v", who, err)
		}
	}
	if err := cleanup.Delete(ctx, state()); err != nil {
		t.Errorf("namespace cleanup cannot delete the state of the windows: %v", err)
	}
	if err := controller.Create(ctx, state()); err != nil {
		t.Errorf("the controller cannot create the state again: %v", err)
	}
	if err := controller.Delete(ctx, state()); err != nil {
		t.Errorf("the controller cannot delete the state of the windows: %v", err)
	}
	// A delete by collection has no object name in the request: the policy judges the old object, so the console cannot remove the state
	// this way either (the state is made again by the controller first).
	if err := controller.Create(ctx, state()); err != nil {
		t.Fatalf("the controller cannot create the state for the collection delete: %v", err)
	}
	// The console may delete the other ConfigMaps of the namespace, so only the state policy can refuse it. ambit-capture may not delete
	// the capture keys either, so which policy answers first depends on the order of the objects: any refusal is enough for it.
	if err := console.DeleteAllOf(ctx, &corev1.ConfigMap{}, client.InNamespace(admNS)); !refused(err, stateMsg) {
		t.Errorf("the console deleted the state of the windows by collection: %v", err)
	}
	if err := capSvc.DeleteAllOf(ctx, &corev1.ConfigMap{}, client.InNamespace(admNS)); err == nil {
		t.Error("ambit-capture deleted ConfigMaps by collection, the state of the windows with them")
	}
	if err := root.Get(ctx, client.ObjectKeyFromObject(state()), &corev1.ConfigMap{}); err != nil {
		t.Errorf("the state of the windows is gone after a refused collection delete: %v", err)
	}
	// Namespace deletion removes objects by collection (no object name in the request): the fence must not stand in its way.
	if err := cleanup.DeleteAllOf(ctx, &corev1.Secret{}, client.InNamespace(admNS)); err != nil {
		t.Errorf("namespace cleanup cannot delete Secrets by collection: %v", err)
	}
	if err := cleanup.DeleteAllOf(ctx, &corev1.ConfigMap{}, client.InNamespace(admNS)); err != nil {
		t.Errorf("namespace cleanup cannot delete ConfigMaps by collection: %v", err)
	}
	var left corev1.SecretList
	must(root.List(ctx, &left, client.InNamespace(admNS)))
	if len(left.Items) != 0 {
		t.Errorf("%d Secrets are left after the cleanup", len(left.Items))
	}
}
