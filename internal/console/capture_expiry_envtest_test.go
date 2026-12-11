package console

// The expiry as the console's own service account, with the console Role that the chart renders, against a real API server (envtest).
// A verb that the Role lacks fails here and not in a cluster. Run with `make test-go`; plain `go test` skips it.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

func TestExpiryRunsWithTheConsolesRole(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	const ns = "ambit-system"
	for name, capture := range map[string]string{"capture on": "true", "capture off": "false"} { // the expiry also runs with capture off
		t.Run(name, func(t *testing.T) {
			set := []string{"--set", "evidence.enabled=true"}
			if capture == "true" {
				set = append(set, "--set", "capture.enabled=true")
			}
			rendered, err := exec.Command("helm", append([]string{"template", "ambit", "../../charts/ambit", "-n", ns, "-f", "../../deploy/quickstart.yaml",
				"--show-only", "templates/console/rbac.yaml"}, set...)...).CombinedOutput()
			if err != nil {
				t.Fatalf("helm template: %v\n%s", err, rendered)
			}
			env := &envtest.Environment{CRDDirectoryPaths: []string{filepath.Join("..", "..", "charts", "ambit-crds", "templates", "ambit")}}
			cfg, err := env.Start()
			if err != nil {
				t.Fatal(err)
			}
			defer env.Stop()
			scheme := runtime.NewScheme()
			_ = clientgoscheme.AddToScheme(scheme)
			_ = v1.AddToScheme(scheme)
			root, err := client.New(cfg, client.Options{Scheme: scheme})
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(root.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
			for _, doc := range strings.Split(string(rendered), "\n---") { // the rules of the console, and nothing else
				var u unstructured.Unstructured
				must(yaml.Unmarshal([]byte(doc), &u.Object))
				switch u.GetKind() {
				case "Role", "RoleBinding":
					u.SetNamespace(ns) // helm template leaves it to -n
					must(root.Create(ctx, &u))
				case "ClusterRole", "ClusterRoleBinding":
					must(root.Create(ctx, &u))
				}
			}
			asConsole := rest.CopyConfig(cfg)
			asConsole.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:" + ns + ":ambit-console"}
			c, err := client.New(asConsole, client.Options{Scheme: scheme})
			if err != nil {
				t.Fatal(err)
			}
			kube, err := kubernetes.NewForConfig(asConsole)
			if err != nil {
				t.Fatal(err)
			}
			// The API server's RBAC authorizer learns a new Role a moment after it is created. Wait until it allows the service account, so a
			// first call does not fail with "role not found". After 15 s go on: the real call then shows the real error.
			for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
				r, err := kube.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authzv1.SelfSubjectAccessReview{Spec: authzv1.SelfSubjectAccessReviewSpec{
					ResourceAttributes: &authzv1.ResourceAttributes{Namespace: ns, Verb: "create", Resource: "secrets"}}}, metav1.CreateOptions{})
				if err == nil && r.Status.Allowed {
					break
				}
			}
			keys := &CaptureKeys{Kube: kube, Namespace: ns}
			must(keys.Provision(ctx, "cw-old"))
			end := time.Now().UTC().Add(-10 * 24 * time.Hour).Truncate(time.Second)
			w := &v1.CaptureWindow{ObjectMeta: metav1.ObjectMeta{Name: "cw-old", Namespace: ns},
				Spec: v1.CaptureWindowSpec{Scope: v1.CaptureScope{People: []string{"a@b.co"}}, Start: metav1.NewTime(end.Add(-time.Hour)), End: metav1.NewTime(end),
					Retention: metav1.Duration{Duration: 168 * time.Hour}, Reason: "case", StartedBy: "admin@corp.example"}}
			must(root.Create(ctx, w))
			w.Status.State = v1.CaptureEnded
			must(root.Status().Update(ctx, w))

			st := &memStore{rows: map[string]uint64{"cw-old": 9}}
			e := &CaptureExpiry{Windows: &CaptureWindows{Client: c, Namespace: ns, Keys: keys}, Keys: keys, Store: st, Margin: 10 * time.Minute}
			must(e.Once(ctx))
			var got v1.CaptureWindow
			must(root.Get(ctx, client.ObjectKey{Namespace: ns, Name: "cw-old"}, &got))
			if got.Status.State != v1.CaptureDeleted || got.Status.KeysDestroyedAt == nil || len(st.proofs) != 2 || st.proofs[1].Action != ProofRowsDeleted ||
				st.proofs[1].RowsBefore != 9 || st.deleted != 1 {
				t.Fatalf("the expiry did not finish as the console: state %q, proofs %+v, deletions %d", got.Status.State, st.proofs, st.deleted)
			}
		})
	}
}
