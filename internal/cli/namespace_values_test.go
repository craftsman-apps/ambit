package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	ambitv1alpha1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/cli/helmx"
)

var wantCustom = []any{"acme"}

// acmeRig is a rig whose Ambit lives in the namespace acme: the namespace and the two ready Deployments are there.
func acmeRig(t *testing.T) *installRig {
	t.Helper()
	one := int32(1)
	ready := func(name string, labels map[string]string) *appsv1.Deployment {
		return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "acme", Labels: labels},
			Spec: appsv1.DeploymentSpec{Replicas: &one}, Status: appsv1.DeploymentStatus{ReadyReplicas: 1, UpdatedReplicas: 1}}
	}
	return newInstallRig(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}, ready("ambit-controller", nil),
		ready("ambit", map[string]string{"gateway.networking.k8s.io/gateway-name": "ambit"}))
}

func listOf(t *testing.T, vals map[string]any, path string) any {
	t.Helper()
	return lookup(vals, path)
}

// Issue 781, item 3: -n <namespace> fills both lists when the values do not set them, and keeps what they set.
func TestInstallFillsTheNamespaceListsFromN(t *testing.T) {
	r := acmeRig(t)
	code, s := r.run("install", "-n", "acme", "-f", r.path("values.yaml"), "--yes")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	v := r.helm.applyVals[1]
	for _, path := range namespaceLists {
		if got := listOf(t, v, path); !reflect.DeepEqual(got, any(wantCustom)) {
			t.Errorf("%s = %v, want %v", path, got, wantCustom)
		}
	}
	if !strings.Contains(s, "-n acme: agentgateway.rbac.gatewayNamespaces and toolhive-operator.operator.rbac.allowedNamespaces set to [acme]") {
		t.Errorf("the person is not told:\n%s", s)
	}
}

func TestInstallKeepsTheNamespaceListsTheValuesSet(t *testing.T) {
	r := acmeRig(t)
	os.WriteFile(r.path("v2.yaml"), []byte("agentgateway: {rbac: {gatewayNamespaces: [acme, gw2]}}\ntoolhive-operator: {operator: {rbac: {allowedNamespaces: []}}}\n"), 0o600)
	code, s := r.run("install", "-n", "acme", "-f", r.path("values.yaml"), "-f", r.path("v2.yaml"), "--yes")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	v := r.helm.applyVals[1]
	if got := listOf(t, v, "agentgateway.rbac.gatewayNamespaces"); !reflect.DeepEqual(got, any([]any{"acme", "gw2"})) {
		t.Errorf("gatewayNamespaces = %v", got)
	}
	if got := listOf(t, v, "toolhive-operator.operator.rbac.allowedNamespaces"); !reflect.DeepEqual(got, any([]any{})) {
		t.Errorf("an empty list the values set must stay: %v", got)
	}
	if strings.Contains(s, "set to [acme]") {
		t.Errorf("nothing was filled, but the output says so:\n%s", s)
	}
}

// In the default namespace the chart's own defaults hold: the values stay as the person wrote them.
func TestInstallInTheDefaultNamespaceAddsNothing(t *testing.T) {
	r := newInstallRig(t)
	code, s := r.run("install", "-f", r.path("values.yaml"), "--yes")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	if v := r.helm.applyVals[1]; lookup(v, "agentgateway") != nil || lookup(v, "toolhive-operator") != nil {
		t.Errorf("values = %v", v)
	}
}

func acmeReleases() []helmx.Release {
	rs := installed("0.5.0", "deployed", time.Now())
	for i := range rs {
		rs[i].Namespace = "acme"
	}
	return rs
}

func TestUpgradeFillsTheNamespaceListsFromN(t *testing.T) {
	// With the stored values reused (no -f): the lists go on top of them.
	r := acmeRig(t)
	r.helm.list = acmeReleases()
	code, s := r.run("upgrade", "-n", "acme", "--yes")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	for _, path := range namespaceLists {
		if got := listOf(t, r.helm.applyVals[1], path); !reflect.DeepEqual(got, any(wantCustom)) {
			t.Errorf("reuse: %s = %v", path, got)
		}
	}
	if !r.helm.applyOpts[1].ResetThenReuseValues {
		t.Errorf("the stored values are not reused: %+v", r.helm.applyOpts[1])
	}
	// -f alone replaces the values: the lists are added to the files' values.
	r = acmeRig(t)
	r.helm.list = acmeReleases()
	if code, s = r.run("upgrade", "-n", "acme", "-f", r.path("values.yaml"), "--yes"); code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	for _, path := range namespaceLists {
		if got := listOf(t, r.helm.applyVals[1], path); !reflect.DeepEqual(got, any(wantCustom)) {
			t.Errorf("-f: %s = %v", path, got)
		}
	}
}

func TestUpgradeKeepsTheListsOfTheStoredValuesAndTheFiles(t *testing.T) {
	r := acmeRig(t)
	r.helm.list = acmeReleases()
	r.helm.values = map[string]map[string]any{"ambit/user": {"agentgateway": map[string]any{"rbac": map[string]any{"gatewayNamespaces": []any{"acme", "gw2"}}}}}
	os.WriteFile(r.path("v2.yaml"), []byte("toolhive-operator: {operator: {rbac: {allowedNamespaces: [acme, th2]}}}\n"), 0o600)
	code, s := r.run("upgrade", "-n", "acme", "-f", r.path("v2.yaml"), "--reuse-values", "--yes")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	v := r.helm.applyVals[1]
	if lookup(v, "agentgateway") != nil {
		t.Errorf("a stored list is Helm's to reuse, not part of the overlay: %v", v)
	}
	if got := listOf(t, v, "toolhive-operator.operator.rbac.allowedNamespaces"); !reflect.DeepEqual(got, any([]any{"acme", "th2"})) {
		t.Errorf("allowedNamespaces = %v", got)
	}
	if strings.Contains(s, "set to [acme]") {
		t.Errorf("nothing was filled:\n%s", s)
	}
}

func TestInitWritesTheNamespaceListsForN(t *testing.T) {
	dir := t.TempDir()
	code, s := initRun(t, dir, &scripted{answers: initPaths["oidc-own-tokens"]}, false, "init", "-n", "acme")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	b, err := os.ReadFile(filepath.Join(dir, "values.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := yaml.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	for _, path := range namespaceLists {
		if got := listOf(t, v, path); !reflect.DeepEqual(got, any(wantCustom)) {
			t.Errorf("%s = %v", path, got)
		}
	}
	// the default namespace: the file stays as before
	dir = t.TempDir()
	if code, s = initRun(t, dir, &scripted{answers: initPaths["oidc-own-tokens"]}, false, "init"); code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "values.yaml"))
	if strings.Contains(string(b), "gatewayNamespaces") || strings.Contains(string(b), "allowedNamespaces") {
		t.Errorf("the default namespace needs no list:\n%s", b)
	}
}

// Issue 826: the servers that check H10 names are shown before the question, with the link.
func serverObj(name, image, url, transport string) client.Object {
	return &ambitv1alpha1.Server{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ambit-system"}, Spec: ambitv1alpha1.ServerSpec{Image: image, URL: url, Transport: transport}}
}

func TestUpgradeShowsTheServersThatH10Names(t *testing.T) {
	const img = "ghcr.io/org/x@sha256:abc"
	r := newInstallRig(t)
	r.ctrl = fakeCtrl(nil, serverObj("x-proxy", img, "", "streamable-http"), serverObj("docs-headless", "", "https://x/mcp", "streamable-http"), serverObj("ok", img, "", "sse"))
	r.helm.list = installed("0.5.0", "deployed", time.Now())
	r.tty, r.stdin = true, "n\n"
	code, s := r.run("upgrade")
	if code == 0 {
		t.Fatalf("the person said no, but exit 0\n%s", s)
	}
	i, j, k := strings.Index(s, "H10 x-proxy: a server"), strings.Index(s, "Read https://ambitproject.dev/docs/upgrading#servers-with-a-name-that-ends-in--proxy-or--headless before you upgrade."), strings.Index(s, "Upgrade? [y/N]")
	if i < 0 || j < i || k < j {
		t.Fatalf("the servers and the link must come before the question (%d, %d, %d):\n%s", i, j, k, s)
	}
	if strings.Contains(s, "docs-headless") || strings.Contains(s, "ok,") {
		t.Errorf("a server that the rule does not refuse is named:\n%s", s)
	}
	if r.wrote() {
		t.Error("the step wrote to the cluster")
	}
}

func TestUpgradeSaysNothingAboutServersOnACleanCluster(t *testing.T) {
	const img = "ghcr.io/org/x@sha256:abc"
	for name, objs := range map[string][]client.Object{"no servers": nil, "good names": {serverObj("jira", img, "", "streamable-http"), serverObj("wiki-proxy", img, "", "stdio")}} {
		r := newInstallRig(t)
		r.ctrl = fakeCtrl(nil, objs...)
		r.helm.list = installed("0.5.0", "deployed", time.Now())
		code, s := r.run("upgrade", "--yes")
		if code != 0 || strings.Contains(s, "H10") || strings.Contains(s, "docs/upgrading#servers-with") {
			t.Errorf("%s: exit %d\n%s", name, code, s)
		}
	}
}

// With --dry-run the list shows too (the person decides before the real run).
func TestUpgradeDryRunShowsTheServersThatH10Names(t *testing.T) {
	r := newInstallRig(t)
	r.ctrl = fakeCtrl(nil, serverObj("x-proxy", "ghcr.io/org/x@sha256:abc", "", "sse"))
	r.helm.list = installed("0.5.0", "deployed", time.Now())
	if code, s := r.run("upgrade", "--dry-run"); !strings.Contains(s, "H10 x-proxy:") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// The same lists, rendered by the real chart (needs charts/ambit/charts: helm dependency build charts/ambit): -n <namespace> makes the
// chart render where the chart alone refuses, and the cluster scope of the ToolHive operator is refused with a message that names the fix.
func TestNamespaceListsRenderWithTheRealChart(t *testing.T) {
	if _, err := os.Stat("../../charts/ambit/charts"); err != nil {
		if os.Getenv("AMBIT_RENDER_CHARTS") == "1" {
			t.Fatal("charts/ambit/charts is missing: helm dependency build charts/ambit")
		}
		t.Skip("charts/ambit/charts is missing (helm dependency build charts/ambit)")
	}
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	os.WriteFile(kc, []byte(prodKubeconfig), 0o600)
	h, err := helmx.New(helmx.Options{Kubeconfig: kc, Namespace: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	base := func() map[string]any {
		return map[string]any{"mcp": map[string]any{"enabled": false}}
	}
	render := func(v map[string]any) error {
		_, err := h.Render(context.Background(), "ambit", "../../charts/ambit", "", v, "v1.31.0")
		return err
	}
	// The chart's default list is [ambit-system]: in the namespace acme it refuses.
	if err := render(base()); err == nil || !strings.Contains(err.Error(), "must include the release namespace") {
		t.Fatalf("the chart should refuse the default list in another namespace: %v", err)
	}
	v := base()
	fillNamespaceLists("acme", v)
	if err := render(v); err != nil {
		t.Fatalf("the filled values do not render: %v", err)
	}
	// the same with the ToolHive operator (MCP on)
	v = map[string]any{"mcp": map[string]any{"enabled": true, "jwt": map[string]any{"issuer": "https://i.example.com", "jwksURL": "https://i.example.com/keys"}}}
	fillNamespaceLists("acme", v)
	if err := render(v); err != nil {
		t.Fatalf("the filled values with MCP do not render: %v", err)
	}
	set(v, "toolhive-operator.operator.rbac.scope", "cluster")
	err = render(v)
	if err == nil || !strings.Contains(err.Error(), "toolhive-operator.operator.rbac.scope is \"cluster\"") || !strings.Contains(err.Error(), "Set toolhive-operator.operator.rbac.scope=namespace") {
		t.Fatalf("the cluster scope must be refused with its fix: %v", err)
	}
	if _, err := json.Marshal(v); err != nil {
		t.Fatal(err)
	}
}

// A key that the values set (also to null, with a parent that is null) is the person's: nothing is filled over it.
func TestFillNamespaceListsKeepsNullParents(t *testing.T) {
	v := map[string]any{"toolhive-operator": map[string]any{"operator": map[string]any{"rbac": nil}}, "agentgateway": map[string]any{"rbac": map[string]any{"gatewayNamespaces": nil}}}
	if got := fillNamespaceLists("acme", v); len(got) != 0 {
		t.Fatalf("filled %v over null values: %v", got, v)
	}
	v = map[string]any{"agentgateway": map[string]any{"image": map[string]any{"tag": "x"}}}
	if got := fillNamespaceLists("acme", v); len(got) != 2 || lookup(v, "agentgateway.image.tag") != "x" {
		t.Fatalf("filled %v: %v", got, v)
	}
}
