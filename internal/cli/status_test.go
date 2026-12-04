package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"github.com/craftsman-apps/ambit/internal/cli/checks"
	"github.com/craftsman-apps/ambit/internal/cli/helmx"
	"github.com/craftsman-apps/ambit/internal/cli/kindx"
	"github.com/craftsman-apps/ambit/internal/cli/kube"
	"github.com/craftsman-apps/ambit/internal/cli/local"
)

// localKubeconfig has the context a kind cluster named ambit makes, besides the production one.
const localKubeconfig = `apiVersion: v1
kind: Config
clusters: [{name: prod, cluster: {server: "https://1.2.3.4:6443"}}, {name: kind-ambit, cluster: {server: "https://127.0.0.1:50123"}}]
users: [{name: u, user: {token: t}}]
contexts: [{name: prod-eu, context: {cluster: prod, user: u}}, {name: kind-ambit, context: {cluster: kind-ambit, user: u}}]
current-context: prod-eu
`

// statusRig is an installRig for the summary, with a local environment of fakes.
type statusRig struct {
	*installRig
	docker    func() local.DockerInfo
	kind      *statusKind
	localHelm *fakeHelm // answers for the context kind-ambit, when set
	store     local.Store
	contexts  []string // the contexts newHelm was asked for
	running   bool
}

func newStatusRig(t *testing.T, objs ...runtime.Object) *statusRig {
	r := &statusRig{installRig: newInstallRig(t, objs...), kind: &statusKind{}, running: true}
	if err := os.WriteFile(r.kc, []byte(localKubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	r.store = local.Store{Dir: t.TempDir()}
	r.kind.exists = true
	r.store.Write(local.State{Name: "ambit", Status: "ready", ContainerID: "abc"})
	r.docker = func() local.DockerInfo {
		return local.ParseDockerInfo([]byte(`{"ServerVersion":"29.1.0","OperatingSystem":"Docker Desktop","MemTotal":8217030656}`))
	}
	r.helm.list = installed("0.5.0", "deployed", metav1.Now().Time)
	r.helm.releases = map[string]*helmx.Release{"ambit": &r.helm.list[0], "ambit-crds": &r.helm.list[1]}
	r.helm.values = map[string]map[string]any{"ambit/all": {"console": map[string]any{"url": "http://console.localtest.me:8080"},
		"protection": map[string]any{"enabled": false}, "agents": map[string]any{"enabled": true}, "evidence": map[string]any{"enabled": true}, "access": map[string]any{"mode": "enforce"}}}
	return r
}

// down makes the API server not answer.
func (r *statusRig) down(msg string) {
	r.kube.PrependReactor("get", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New(msg) })
}

func (r *statusRig) run(args ...string) (int, string) {
	r.t.Helper()
	var b bytes.Buffer
	a := &app{in: strings.NewReader(""), out: &b, errw: &b,
		newHelm: func(o helmx.Options) (helmx.Client, error) {
			r.contexts = append(r.contexts, o.Context)
			if r.localHelm != nil && strings.HasPrefix(o.Context, "kind-") {
				return r.localHelm, nil
			}
			return r.helm, nil
		},
		testKube: &kube.Clients{Kube: r.kube, Ctrl: r.ctrl},
		testLocalEnv: &local.Env{Store: r.store, Kind: r.kind, Docker: r.docker, PortFree: func(int) bool { return false },
			ContainerID:      func(string) (string, error) { return "abc", nil },
			OpenOps:          func(_, _ string) (local.Ops, error) { return labelOps{}, nil },
			ContainerRunning: func(string) (bool, error) { return r.running, nil }},
		testChecks: func(g map[string]bool) []checks.Result {
			return []checks.Result{{ID: "H1", Status: checks.Pass, Message: "fine"}}
		}}
	root := a.root()
	root.SetArgs(append(args, "--kubeconfig", r.kc))
	root.SetOut(&b)
	root.SetErr(&b)
	return a.exit(root.Execute()), b.String()
}

func TestStatusPrintsTheSummaryAndWritesNothing(t *testing.T) {
	r := newStatusRig(t)
	code, s := r.run("status")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	for _, want := range []string{
		"context prod-eu (https://1.2.3.4:6443), namespace ambit-system: reachable",
		"ambit CLI 0.5.0", "ambit 0.5.0", "deployed", "2 of 2 ready", "ambit-controller 1/1",
		"audit: on", "guard: off", "access mode: enforce", "console: http://console.localtest.me:8080",
		"Objects: 0 models, 0 servers, 0 access rules", "Agents: 0",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	if strings.Contains(s, "ambit check") {
		t.Errorf("a healthy install has no pointer to ambit check:\n%s", s)
	}
	if r.wrote() || len(r.checked) != 0 {
		t.Errorf("status wrote or ran the checks: %v", r.checked)
	}
}

// ambit status is ambit check --summary: the same output.
func TestStatusIsCheckSummary(t *testing.T) {
	_, a := newStatusRig(t).run("status")
	_, b := newStatusRig(t).run("check", "--summary")
	if a != b || a == "" {
		t.Fatalf("status:\n%s\ncheck --summary:\n%s", a, b)
	}
}

func TestStatusJSON(t *testing.T) {
	r := newStatusRig(t)
	code, s := r.run("status", "--output", "json")
	var o checks.Overview
	if err := json.Unmarshal([]byte(s), &o); err != nil || code != 0 {
		t.Fatalf("exit %d, not JSON: %v\n%s", code, err, s)
	}
	if !o.Cluster.Reachable || o.Versions.Ambit != "0.5.0" || o.Settings == nil || !o.Settings.Audit {
		t.Fatalf("overview = %+v", o)
	}
}

func TestStatusPointsToCheckWhenSomethingIsWrong(t *testing.T) {
	r := newStatusRig(t)
	r.helm.list[0].Status = "failed"
	code, s := r.run("status")
	if code != 0 || !strings.Contains(s, "the release ambit is failed") || !strings.Contains(s, "Run `ambit check` for the details") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

func TestStatusNeedsAnUpgradeWhenTheClusterIsOlder(t *testing.T) {
	r := newStatusRig(t)
	r.helm.list = installed("0.4.0", "deployed", metav1.Now().Time)
	r.helm.releases = map[string]*helmx.Release{"ambit": &r.helm.list[0], "ambit-crds": &r.helm.list[1]}
	if _, s := r.run("status"); !strings.Contains(s, "older version than this CLI") || !strings.Contains(s, "ambit upgrade") {
		t.Fatalf("no upgrade hint:\n%s", s)
	}
}

func TestStatusNotInstalledExitsZero(t *testing.T) {
	r := newStatusRig(t)
	r.helm.releases, r.helm.list = map[string]*helmx.Release{}, nil
	code, s := r.run("status")
	if code != 0 || !strings.Contains(s, "Ambit is not installed in namespace ambit-system") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// A cluster that cannot be read: the reason and the context it tried, exit 1.
func TestStatusUnreachableExitsOne(t *testing.T) {
	r := newStatusRig(t)
	r.down("dial tcp 1.2.3.4:6443: i/o timeout")
	os.Remove(r.store.Path("ambit")) // no cluster of ambit local up to show instead
	code, s := r.run("status")
	if code != 1 || !strings.Contains(s, "context prod-eu (https://1.2.3.4:6443): not reachable") || !strings.Contains(s, "i/o timeout") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

func TestStatusLocalUsesTheKindContext(t *testing.T) {
	r := newStatusRig(t)
	code, s := r.run("status", "--local")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	for _, want := range []string{"context kind-ambit (https://127.0.0.1:50123)", "Docker: running", "kind cluster ambit: running", "ports 8080 and 8443: in use"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	if len(r.contexts) == 0 || r.contexts[0] != "kind-ambit" {
		t.Errorf("helm was opened for %v", r.contexts)
	}
}

// ambit local status is ambit check --summary --local, with --name.
func TestLocalStatusIsCheckSummaryLocal(t *testing.T) {
	_, a := newStatusRig(t).run("local", "status")
	_, b := newStatusRig(t).run("check", "--summary", "--local")
	_, c := newStatusRig(t).run("status", "--local")
	if a != b || a != c || a == "" {
		t.Fatalf("local status:\n%s\ncheck --summary --local:\n%s\nstatus --local:\n%s", a, b, c)
	}
}

func TestLocalStatusNameFlag(t *testing.T) {
	r := newStatusRig(t)
	code, s := r.run("local", "status", "--name", "try")
	if code != 1 || !strings.Contains(s, "kind-try") || !strings.Contains(s, "ambit local up --name try") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

func TestLocalStatusDockerStopped(t *testing.T) {
	r := newStatusRig(t)
	r.docker = func() local.DockerInfo { return local.DockerInfo{Err: "Cannot connect to the Docker daemon"} }
	r.down("dial tcp 127.0.0.1:50123: connect: connection refused")
	code, s := r.run("local", "status")
	if code != 1 || !strings.Contains(s, "Docker: not running") || !strings.Contains(s, ", then run ambit local up") || r.kind.calls != 0 {
		t.Fatalf("exit %d, kind calls %d\n%s", code, r.kind.calls, s)
	}
}

func TestLocalStatusNodeStopped(t *testing.T) {
	r := newStatusRig(t)
	r.running = false
	r.down("connection refused")
	code, s := r.run("local", "status")
	if code != 1 || !strings.Contains(s, "kind cluster ambit: stopped") || !strings.Contains(s, "docker start ambit-control-plane") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// With no Ambit in the current context but a cluster of ambit local up, status says so and shows the local one.
func TestStatusFallsBackToTheLocalCluster(t *testing.T) {
	r := newStatusRig(t)
	r.localHelm = &fakeHelm{releases: r.helm.releases, values: r.helm.values}
	r.helm.releases = nil
	code, s := r.run("status")
	if code != 0 || !strings.Contains(s, "no Ambit in the current context prod-eu") || !strings.Contains(s, "context kind-ambit") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

func TestSummaryFlagsThatDoNotFit(t *testing.T) {
	for _, args := range [][]string{
		{"check", "--summary", "--pre"}, {"check", "--summary", "--deep"}, {"check", "--summary", "--production"},
		{"check", "--summary", "--fail-on-unknown"}, {"status", "--local", "--context", "prod-eu"},
	} {
		if code, s := newStatusRig(t).run(args...); code != 2 {
			t.Errorf("%v: exit %d\n%s", args, code, s)
		}
	}
}

// The full check prints the summary first, and its JSON stays the list of results.
func TestCheckPrintsTheSummaryFirst(t *testing.T) {
	r := newStatusRig(t)
	code, s := r.run("check", "--no-production")
	i, j := strings.Index(s, "context prod-eu (https://1.2.3.4:6443), namespace ambit-system: reachable"), strings.Index(s, "H1")
	_ = code // the fake cluster has no CRDs, so some checks fail; the order is what this test is about
	if i < 0 || j < i {
		t.Fatalf("exit %d, summary at %d, checklist at %d\n%s", code, i, j, s)
	}
	_, js := r.run("check", "--no-production", "--output", "json")
	var rs []checks.Result
	if err := json.Unmarshal([]byte(js), &rs); err != nil {
		t.Fatalf("check --output json is not the list of results: %v\n%s", err, js)
	}
	if _, s := r.run("check", "--pre"); strings.Contains(s, "Components") {
		t.Errorf("--pre prints no summary:\n%s", s)
	}
}

// statusKind is a kind whose cluster exists or not, counting the calls Docker would have to answer.
type statusKind struct {
	noKind
	exists bool
	calls  int
}

func (k *statusKind) Exists(n string) (bool, error) { k.calls++; return n == "ambit" && k.exists, nil }
func (k *statusKind) ControlPlane(n string) (string, error) {
	k.calls++
	return n + "-control-plane", nil
}

// labelOps answers the one call of the ownership check: the node of the kind cluster carries ambit's label.
type labelOps struct{ local.Ops }

func (labelOps) NodeLabels(context.Context) (map[string]map[string]string, error) {
	return map[string]map[string]string{"ambit-control-plane": {kindx.Label: kindx.LabelValue}}, nil
}

// A context that the user named is never replaced by the local cluster.
func TestStatusNamedContextIsNotReplaced(t *testing.T) {
	r := newStatusRig(t)
	r.down("dial tcp 1.2.3.4:6443: i/o timeout")
	code, s := r.run("status", "--context", "prod-eu")
	if code != 1 || strings.Contains(s, "kind cluster") || !strings.Contains(s, "context prod-eu") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// A successful read of the current context stays exit 0 when a stale state file points to a local cluster that is down.
func TestStatusStaleLocalStateKeepsExitZero(t *testing.T) {
	r := newStatusRig(t)
	r.helm.releases, r.helm.list = map[string]*helmx.Release{}, nil
	r.localHelm = &fakeHelm{}
	r.kind.exists = false // the state file is left over; the cluster is gone
	code, s := r.run("status")
	if code != 0 || !strings.Contains(s, "kind cluster ambit: absent") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// A Helm read error on a cluster that answers is not exit 1 and not "not installed".
func TestStatusHelmErrorOnAReachableCluster(t *testing.T) {
	r := newStatusRig(t)
	r.helm.err = errors.New("storage driver: 500 Internal Server Error")
	code, s := r.run("status")
	if code != 0 || strings.Contains(s, "not installed") || !strings.Contains(s, "installed: unknown (cannot read the Helm releases: storage driver: 500") ||
		!strings.Contains(s, "Components: 2 of 2 ready") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

func TestStatusLocalMissingKubeconfigIsUsageError(t *testing.T) {
	r := newStatusRig(t)
	var b bytes.Buffer
	a := &app{in: strings.NewReader(""), out: &b, errw: &b, newHelm: func(helmx.Options) (helmx.Client, error) { return r.helm, nil },
		testLocalEnv: &local.Env{Store: r.store, Kind: r.kind, Docker: r.docker, PortFree: func(int) bool { return true }}}
	root := a.root()
	root.SetArgs([]string{"local", "status", "--kubeconfig", r.dir + "/does-not-exist"})
	root.SetOut(&b)
	root.SetErr(&b)
	if code := a.exit(root.Execute()); code != 2 {
		t.Fatalf("exit %d\n%s", code, b.String())
	}
}

func TestStatusNeverPrintsAPasswordOfTheServerAddress(t *testing.T) {
	r := newStatusRig(t)
	r.helm.values["ambit/all"]["console"] = map[string]any{"url": "https://admin:s3cr3t-pw@console.example.com"}
	if _, s := r.run("status"); strings.Contains(s, "s3cr3t-pw") || !strings.Contains(s, "console: https://admin:xxxxx@console.example.com") {
		t.Fatalf("output:\n%s", s)
	}
}

// One busy port is not "in use by Ambit": the cluster may have been made with other ports.
func TestLocalStatusOneBusyPort(t *testing.T) {
	r := newStatusRig(t)
	var b bytes.Buffer
	a := &app{in: strings.NewReader(""), out: &b, errw: &b, newHelm: func(helmx.Options) (helmx.Client, error) { return r.helm, nil },
		testKube: &kube.Clients{Kube: r.kube, Ctrl: r.ctrl},
		testLocalEnv: &local.Env{Store: r.store, Kind: r.kind, Docker: r.docker, PortFree: func(p int) bool { return p != 8080 },
			ContainerID: func(string) (string, error) { return "abc", nil }, OpenOps: func(_, _ string) (local.Ops, error) { return labelOps{}, nil }}}
	root := a.root()
	root.SetArgs([]string{"local", "status", "--kubeconfig", r.kc})
	root.SetOut(&b)
	root.SetErr(&b)
	a.exit(root.Execute())
	if s := b.String(); !strings.Contains(s, "ports 8080 and 8443: in use\n") {
		t.Fatalf("output:\n%s", s)
	}
}
