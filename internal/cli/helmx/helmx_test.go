package helmx

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/cli"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	"helm.sh/helm/v4/pkg/registry"
	relcommon "helm.sh/helm/v4/pkg/release/common"
	rel "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
)

// memClient is a Client on Helm's in-memory release store and a fake Kubernetes client.
func memClient(t *testing.T) Client {
	t.Helper()
	rc, err := registry.NewClient()
	if err != nil {
		t.Fatal(err)
	}
	cfg := action.NewConfiguration()
	cfg.Releases = storage.Init(driver.NewMemory())
	cfg.KubeClient = &kubefake.PrintingKubeClient{Out: io.Discard}
	cfg.Capabilities = common.DefaultCapabilities
	cfg.RegistryClient = rc
	return &sdk{cfg: cfg, settings: cli.New(), ns: "ambit-system", allCfg: func() (*action.Configuration, error) { return cfg, nil }}
}

func TestApplyInstallsThenUpgrades(t *testing.T) {
	c := memClient(t)
	ctx := context.Background()
	if r, err := c.Get("interop"); err != nil || r != nil {
		t.Fatalf("Get before install = %v, %v; want nil, nil", r, err)
	}
	r1, err := c.Apply(ctx, "interop", "testdata/interop", "", map[string]any{"greeting": "one"}, ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if r1.Revision != 1 || r1.Chart != "interop" || r1.ChartVersion != "0.1.0" || r1.Status != "deployed" {
		t.Fatalf("install = %+v", r1)
	}
	r2, err := c.Apply(ctx, "interop", "testdata/interop", "", map[string]any{"greeting": "two"}, ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if r2.Revision != 2 {
		t.Fatalf("upgrade revision = %d, want 2", r2.Revision)
	}
	got, err := c.Get("interop")
	if err != nil || got == nil || got.Revision != 2 {
		t.Fatalf("Get after upgrade = %+v, %v", got, err)
	}
}

func TestValuesUserSuppliedVersusAll(t *testing.T) {
	c := memClient(t)
	if _, err := c.Apply(context.Background(), "interop", "testdata/interop", "", map[string]any{"extra": "x"}, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	user, err := c.Values("interop", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := user["greeting"]; ok || user["extra"] != "x" {
		t.Fatalf("user values = %v; want only extra", user)
	}
	all, err := c.Values("interop", true)
	if err != nil {
		t.Fatal(err)
	}
	if all["greeting"] != "hello" || all["extra"] != "x" {
		t.Fatalf("all values = %v", all)
	}
}

// The kube client puts objects that name no namespace into the namespace of the REST client getter. New must set
// it from Options, or the chart's resources land in the kubeconfig's default namespace (found by the Helm 3 gate).
func TestNewUsesNamespaceForResources(t *testing.T) {
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	const cfg = `apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://127.0.0.1:1"}}]
users: [{name: u, user: {token: t}}]
contexts: [{name: x, context: {cluster: c, user: u, namespace: kubeconfig-default}}]
current-context: x
`
	if err := os.WriteFile(kc, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := New(Options{Kubeconfig: kc, Namespace: "ambit-system"})
	if err != nil {
		t.Fatal(err)
	}
	ns, _, err := c.(*sdk).settings.RESTClientGetter().ToRawKubeConfigLoader().Namespace()
	if err != nil || ns != "ambit-system" {
		t.Fatalf("namespace of the REST client getter = %q, %v; want ambit-system", ns, err)
	}
}

// pendingRelease installs revision 1 and leaves it in status st, as a hard stop during the Helm step does.
func pendingRelease(t *testing.T, st relcommon.Status) Client {
	t.Helper()
	c := memClient(t)
	if _, err := c.Apply(context.Background(), "interop", "testdata/interop", "", map[string]any{"greeting": "one"}, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	s := c.(*sdk)
	last, err := s.cfg.Releases.Last("interop")
	if err != nil {
		t.Fatal(err)
	}
	r := last.(*rel.Release)
	r.Info.Status = st
	if err := s.cfg.Releases.Update(r); err != nil {
		t.Fatal(err)
	}
	return c
}

// #107: on a shared cluster another person may be in the middle of an upgrade. Without RecoverPending, Apply
// refuses a pending release and changes nothing.
func TestApplyRefusesPendingReleaseWithoutRecoverPending(t *testing.T) {
	for _, st := range []relcommon.Status{relcommon.StatusPendingInstall, relcommon.StatusPendingUpgrade, relcommon.StatusPendingRollback} {
		t.Run(string(st), func(t *testing.T) {
			c := pendingRelease(t, st)
			_, err := c.Apply(context.Background(), "interop", "testdata/interop", "", map[string]any{"greeting": "two"}, ApplyOptions{})
			var pe *PendingError
			if !errors.As(err, &pe) || pe.Name != "interop" || pe.Status != string(st) || pe.Revision != 1 || pe.Started.IsZero() {
				t.Fatalf("err = %#v, want *PendingError for revision 1", err)
			}
			if !strings.Contains(err.Error(), "is "+string(st)+" since") {
				t.Errorf("message = %q", err.Error())
			}
			got, _ := c.Get("interop")
			if got.Revision != 1 || got.Status != string(st) {
				t.Fatalf("the refused Apply changed the release: %+v", got)
			}
		})
	}
}

// Final review, Minor 1: a hard stop during the Helm step leaves the last revision pending, which Helm refuses to
// upgrade. With RecoverPending (local up on a cluster it owns) Apply marks that revision failed (nothing is
// deleted) and goes on.
func TestApplyRecoversPendingRelease(t *testing.T) {
	for _, st := range []relcommon.Status{relcommon.StatusPendingInstall, relcommon.StatusPendingUpgrade} {
		t.Run(string(st), func(t *testing.T) {
			c := pendingRelease(t, st)
			got, err := c.Apply(context.Background(), "interop", "testdata/interop", "", map[string]any{"greeting": "two"}, ApplyOptions{RecoverPending: true})
			if err != nil || got.Status != "deployed" || got.Revision != 2 {
				t.Fatalf("Apply over a %s release = %+v, %v", st, got, err)
			}
		})
	}
}

func TestListFindsReleasesByChart(t *testing.T) {
	c := memClient(t)
	ctx := context.Background()
	for _, name := range []string{"my-ambit", "other"} {
		if _, err := c.Apply(ctx, name, "testdata/interop", "", nil, ApplyOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, all := range []bool{false, true} {
		rs, err := c.List(all)
		if err != nil || len(rs) != 2 {
			t.Fatalf("List(%v) = %+v, %v", all, rs, err)
		}
		for _, r := range rs {
			if r.Chart != "interop" || r.Namespace != "ambit-system" || r.Status != "deployed" || r.Updated.IsZero() {
				t.Errorf("List(%v): %+v", all, r)
			}
		}
	}
}

func TestUninstallRemovesTheRelease(t *testing.T) {
	c := memClient(t)
	if _, err := c.Apply(context.Background(), "interop", "testdata/interop", "", nil, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	r, err := c.Uninstall("interop")
	if err != nil || r.Revision != 1 || r.Name != "interop" {
		t.Fatalf("Uninstall = %+v, %v", r, err)
	}
	if got, err := c.Get("interop"); got != nil || err != nil {
		t.Fatalf("Get after uninstall = %+v, %v", got, err)
	}
}

func TestRenderChangesNothing(t *testing.T) {
	c := memClient(t)
	m, err := c.Render(context.Background(), "interop", "testdata/interop", "", map[string]any{"greeting": "rendered"}, "v1.31.0")
	if err != nil || !strings.Contains(m, "rendered") || !strings.Contains(m, "kind: ConfigMap") {
		t.Fatalf("Render = %q, %v", m, err)
	}
	if got, _ := c.Get("interop"); got != nil {
		t.Fatalf("Render stored a release: %+v", got)
	}
}

// ambit upgrade --reuse-values: the values stored in the release stay (Helm's --reset-then-reuse-values), and
// --recover-pending writes its own note on the revision it marks failed.
func TestApplyReuseValuesAndRecoverNote(t *testing.T) {
	c := pendingRelease(t, relcommon.StatusPendingUpgrade)
	note := "marked failed by ambit upgrade --recover-pending"
	r, err := c.Apply(context.Background(), "interop", "testdata/interop", "", nil,
		ApplyOptions{RecoverPending: true, RecoverNote: note, ResetThenReuseValues: true})
	if err != nil || r.Revision != 2 {
		t.Fatalf("Apply = %+v, %v", r, err)
	}
	if v, _ := c.Values("interop", false); v["greeting"] != "one" {
		t.Fatalf("user values = %v; want the stored greeting one", v)
	}
	s := c.(*sdk)
	first, err := s.cfg.Releases.Get("interop", 1)
	if err != nil || first.(*rel.Release).Info.Description != note {
		t.Fatalf("revision 1 = %+v, %v", first, err)
	}
}

// ambit upgrade -f file --reuse-values: the stored values stay, and the values of the file win over them (#460: one
// value changed on an install without a reset of the others).
func TestApplyReuseValuesWithOverlay(t *testing.T) {
	c := pendingRelease(t, relcommon.StatusDeployed)
	r, err := c.Apply(context.Background(), "interop", "testdata/interop", "", map[string]any{"other": "two"}, ApplyOptions{ResetThenReuseValues: true})
	if err != nil || r.Revision != 2 {
		t.Fatalf("Apply = %+v, %v", r, err)
	}
	v, _ := c.Values("interop", false)
	if v["greeting"] != "one" || v["other"] != "two" {
		t.Fatalf("user values = %v; want the stored greeting one and other two", v)
	}
	r, err = c.Apply(context.Background(), "interop", "testdata/interop", "", map[string]any{"greeting": "three"}, ApplyOptions{ResetThenReuseValues: true})
	if v, _ = c.Values("interop", false); err != nil || v["greeting"] != "three" || v["other"] != "two" {
		t.Fatalf("overlay = %v, %v", v, err)
	}
}

// -f alone replaces all values: also a file with no values. Helm keeps the stored values when the new ones are empty,
// unless ResetValues is set.
func TestApplyWithoutReuseReplacesAllValuesAlsoWhenEmpty(t *testing.T) {
	c := pendingRelease(t, relcommon.StatusDeployed) // stored: greeting one
	if _, err := c.Apply(context.Background(), "interop", "testdata/interop", "", map[string]any{}, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if v, _ := c.Values("interop", false); len(v) != 0 {
		t.Fatalf("user values = %v; want none (the stored ones are replaced)", v)
	}
}

// Get returns the highest revision: the release Secrets are listed in name order, where v9 comes after v10.
func TestGetReturnsTheHighestRevision(t *testing.T) {
	c := memClient(t)
	for i := 1; i <= 10; i++ {
		if _, err := c.Apply(context.Background(), "interop", "testdata/interop", "", map[string]any{"greeting": "g"}, ApplyOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if r, err := c.Get("interop"); err != nil || r == nil || r.Revision != 10 {
		t.Fatalf("Get = %+v, %v; want revision 10", r, err)
	}
}

// After a pending revision is marked failed, Helm reuses the values of the deployed revision. Values shows those, so
// the CLI checks the values that Helm applies.
func TestValuesOfAPendingReleaseAreThoseOfTheDeployedRevision(t *testing.T) {
	c := pendingRelease(t, relcommon.StatusDeployed) // revision 1: greeting one, deployed
	if _, err := c.Apply(context.Background(), "interop", "testdata/interop", "", map[string]any{"greeting": "two"}, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	s := c.(*sdk)
	// revision 1 is deployed again, revision 2 is pending (it carries greeting two)
	r1, _ := s.cfg.Releases.Get("interop", 1)
	r1.(*rel.Release).Info.Status = relcommon.StatusDeployed
	s.cfg.Releases.Update(r1)
	r2, _ := s.cfg.Releases.Get("interop", 2)
	r2.(*rel.Release).Info.Status = relcommon.StatusPendingUpgrade
	s.cfg.Releases.Update(r2)
	if v, err := c.Values("interop", false); err != nil || v["greeting"] != "one" {
		t.Fatalf("values = %v, %v; want greeting one (revision 1, deployed)", v, err)
	}
}

// #710: a newer pending revision must not hide what is deployed.
func TestDeployedIgnoresANewerPendingRevision(t *testing.T) {
	c := pendingRelease(t, relcommon.StatusDeployed) // revision 1, deployed
	if _, err := c.Apply(context.Background(), "interop", "testdata/interop", "", map[string]any{"greeting": "two"}, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	s := c.(*sdk)
	r1, _ := s.cfg.Releases.Get("interop", 1)
	r1.(*rel.Release).Info.Status = relcommon.StatusDeployed
	s.cfg.Releases.Update(r1)
	r2, _ := s.cfg.Releases.Get("interop", 2)
	r2.(*rel.Release).Info.Status = relcommon.StatusPendingUpgrade
	s.cfg.Releases.Update(r2)
	if g, err := c.Get("interop"); err != nil || g.Revision != 2 {
		t.Fatalf("Get = %+v, %v; want the pending revision 2", g, err)
	}
	if d, err := c.Deployed("interop"); err != nil || d == nil || d.Revision != 1 {
		t.Fatalf("Deployed = %+v, %v; want revision 1", d, err)
	}
}

func TestDeployedIsNilWithoutADeployedRevision(t *testing.T) {
	if d, err := pendingRelease(t, relcommon.StatusPendingInstall).Deployed("interop"); err != nil || d != nil {
		t.Fatalf("Deployed = %+v, %v; want nil, nil", d, err)
	}
	if d, err := memClient(t).Deployed("none"); err != nil || d != nil {
		t.Fatalf("Deployed of a missing release = %+v, %v; want nil, nil", d, err)
	}
}

// Helm would let HELM_KUBEAPISERVER win over the kubeconfig: the CLI shows and checks one cluster, so Helm must use it.
func TestNewIgnoresTheHelmClusterOverrides(t *testing.T) {
	t.Setenv("HELM_KUBEAPISERVER", "https://staging.example.com")
	t.Setenv("HELM_KUBETOKEN", "token-123456")
	t.Setenv("HELM_KUBEASUSER", "someone")
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	os.WriteFile(kc, []byte("apiVersion: v1\nkind: Config\ncurrent-context: c\nclusters:\n- {name: c, cluster: {server: 'https://127.0.0.1:1'}}\ncontexts:\n- {name: c, context: {cluster: c, user: u}}\nusers:\n- {name: u, user: {}}\n"), 0o600)
	c, err := New(Options{Kubeconfig: kc, Context: "c", Namespace: "ambit-system"})
	if err != nil {
		t.Fatal(err)
	}
	s := c.(*sdk).settings
	if s.KubeAPIServer != "" || s.KubeToken != "" || s.KubeAsUser != "" {
		t.Fatalf("settings = %q %q %q; the environment must not select the cluster", s.KubeAPIServer, s.KubeToken, s.KubeAsUser)
	}
}
