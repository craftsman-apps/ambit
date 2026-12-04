package checks

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	ambitv1alpha1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/cli/helmx"
)

func sumDeploy(name string, want, ready int32) *appsv1.Deployment {
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: appsv1.DeploymentSpec{Replicas: &want}, Status: appsv1.DeploymentStatus{ReadyReplicas: ready}}
}

func agentRecord(name, state string) *corev1.ConfigMap {
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "ambit-agent-" + name, Namespace: ns, Labels: map[string]string{"ambitproject.dev/agent": "true"}},
		Data: map[string]string{"agent.json": `{"name":"` + name + `","state":"` + state + `"}`}}
}

func sumReady(s metav1.ConditionStatus) []metav1.Condition {
	return []metav1.Condition{{Type: "Ready", Status: s}}
}

func summaryFixture() fx {
	return fx{
		kubeObjs: []runtime.Object{
			sumDeploy("ambit-console", 1, 1), sumDeploy("ambit", 2, 2), sumDeploy("ambit-guard", 1, 0),
		},
		ctrlObjs: []runtime.Object{
			agentRecord("grok-x7k2pq", "active"), agentRecord("copilot-a1b2c3", "stopped"), agentRecord("old-one", "stopping"),
			// not a record: no ambit-agent- prefix, so it is left out
			&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "stops", Namespace: ns, Labels: map[string]string{"ambitproject.dev/agent": "true"}}},
			&ambitv1alpha1.Model{ObjectMeta: metav1.ObjectMeta{Name: "m1", Namespace: ns}, Status: ambitv1alpha1.ModelStatus{Conditions: sumReady(metav1.ConditionTrue)}},
			&ambitv1alpha1.Server{ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: ns}, Status: ambitv1alpha1.ServerStatus{Conditions: sumReady(metav1.ConditionFalse)}},
			&ambitv1alpha1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "r1", Namespace: ns}, Status: ambitv1alpha1.AccessRuleStatus{Conditions: sumReady(metav1.ConditionTrue)}},
		},
		helm: &fakeHelm{
			rel: map[string]*helmx.Release{
				"ambit":      {Name: "ambit", Chart: "ambit", ChartVersion: "0.6.0", Status: "deployed"},
				"ambit-crds": {Name: "ambit-crds", Chart: "ambit-crds", ChartVersion: "0.6.0", Status: "deployed"},
			},
			all: map[string]any{
				"console":    map[string]any{"url": "https://console.example.com"},
				"protection": map[string]any{"enabled": true, "injectionGuard": map[string]any{"enabled": true, "mode": "audit"}},
				"evidence":   map[string]any{"enabled": true},
				"limits":     map[string]any{"enabled": false},
				"frontDoor":  map[string]any{"enabled": true, "host": "mcp.example.com", "port": 8443},
				"oauth":      map[string]any{"enabled": false},
				"agents":     map[string]any{"enabled": true},
				"access":     map[string]any{"mode": "audit"},
			},
		},
	}
}

func TestSummarizeReadsEverythingTheIssueNames(t *testing.T) {
	e := summaryFixture().env(t)
	e.Context = "prod-eu"
	s := Summarize(context.Background(), e, "https://1.2.3.4:6443")

	if !s.Cluster.Reachable || s.Cluster.Context != "prod-eu" || s.Cluster.Server != "https://1.2.3.4:6443" || s.Cluster.Namespace != ns {
		t.Errorf("cluster = %+v", s.Cluster)
	}
	if !s.Versions.Installed || s.Versions.Ambit != "0.6.0" || s.Versions.CRDs != "0.6.0" || s.Versions.Status != "deployed" {
		t.Errorf("versions = %+v", s.Versions)
	}
	var notReady []string
	for _, c := range s.Components {
		if !c.Ready {
			notReady = append(notReady, c.Name)
		}
	}
	if len(s.Components) != 3 || len(notReady) != 1 || notReady[0] != "ambit-guard" {
		t.Errorf("components = %+v", s.Components)
	}
	st := s.Settings
	if st == nil || !st.Guard || !st.InjectionGuard || st.InjectionGuardMode != "audit" || !st.Audit || st.Limits || !st.FrontDoor || st.OAuth || !st.Agents || st.AccessMode != "audit" {
		t.Errorf("settings = %+v", st)
	}
	if st.ConsoleURL != "https://console.example.com" || st.PublicURL != "https://mcp.example.com:8443" {
		t.Errorf("urls = %q %q", st.ConsoleURL, st.PublicURL)
	}
	o := s.Objects
	if o == nil || *o.Models != 1 || *o.Servers != 1 || *o.AccessRules != 1 || o.NotReady != 1 {
		t.Errorf("objects = %+v", o)
	}
	a := s.Agents
	if a == nil || a.Total != 3 || strings.Join(a.Stopped, ",") != "copilot-a1b2c3,old-one" {
		t.Errorf("agents = %+v", a)
	}
	if len(s.Problems) == 0 {
		t.Error("a component that is not ready and an object that is not ready must be a problem")
	}
}

func TestSummarizeHealthyHasNoProblem(t *testing.T) {
	f := fx{kubeObjs: []runtime.Object{sumDeploy("ambit-console", 1, 1)}, helm: summaryFixture().helm}
	s := Summarize(context.Background(), f.env(t), "https://x")
	if len(s.Problems) != 0 {
		t.Fatalf("problems = %v", s.Problems)
	}
}

func TestSummarizeNotInstalled(t *testing.T) {
	f := fx{helm: &fakeHelm{rel: map[string]*helmx.Release{}}}
	s := Summarize(context.Background(), f.env(t), "https://x")
	if !s.Cluster.Reachable || s.Versions.Installed || s.Settings != nil || s.Components != nil {
		t.Fatalf("summary = %+v", s)
	}
}

// A cluster that does not answer is a summary of its own, with the reason; nothing else is read.
func TestSummarizeUnreachable(t *testing.T) {
	e := summaryFixture().env(t)
	e.Kube.(*fake.Clientset).PrependReactor("get", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("dial tcp 127.0.0.1:1: connect: connection refused")
	})
	s := Summarize(context.Background(), e, "https://user:pw-1234@127.0.0.1:1")
	if s.Cluster.Reachable || !strings.Contains(s.Cluster.Error, "connection refused") || s.Settings != nil || s.Components != nil {
		t.Fatalf("summary = %+v", s)
	}
	if strings.Contains(marshal(t, s), "pw-1234") {
		t.Fatalf("the password of the server address is printed: %+v", s.Cluster)
	}
}

// A Helm read error on a cluster that answers is not "unreachable" and not "not installed": the rest is still read.
func TestSummarizeHelmErrorKeepsTheRest(t *testing.T) {
	f := summaryFixture()
	f.helm.err = errors.New("storage driver: 500 Internal Server Error")
	s := Summarize(context.Background(), f.env(t), "https://x")
	if !s.Cluster.Reachable || s.Versions.Installed || !strings.Contains(s.Versions.Error, "500") || len(s.Components) != 3 || s.Settings != nil {
		t.Fatalf("summary = %+v", s)
	}
	f = summaryFixture()
	f.helm.err = forbidden
	s = Summarize(context.Background(), f.env(t), "https://x")
	if !strings.Contains(s.Versions.Error, "no permission to get Secrets") || len(s.Components) != 3 {
		t.Fatalf("summary = %+v", s)
	}
}

// Helm cannot be cancelled: a read that never returns ends at the deadline, not never.
func TestSummarizeStalledHelm(t *testing.T) {
	f := summaryFixture()
	f.helm.block = make(chan struct{})
	defer close(f.helm.block)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	s := Summarize(ctx, f.env(t), "https://x")
	if !s.Cluster.Reachable || !strings.Contains(s.Versions.Error, "no answer") {
		t.Fatalf("summary = %+v", s)
	}
}

func TestSummarizeCRDsReleaseProblems(t *testing.T) {
	f := summaryFixture()
	f.helm.rel["ambit-crds"].Status = "failed"
	s := Summarize(context.Background(), f.env(t), "https://x")
	if !slices.Contains(s.Problems, "the release ambit-crds is failed") {
		t.Fatalf("problems = %v", s.Problems)
	}
	f = summaryFixture()
	delete(f.helm.rel, "ambit")
	s = Summarize(context.Background(), f.env(t), "https://x")
	if s.Versions.Installed || s.Versions.CRDs != "0.6.0" || !slices.Contains(s.Problems, "the release ambit is missing; only ambit-crds is installed") {
		t.Fatalf("summary = %+v", s)
	}
}

// The values the summary reads are not cached in the Env: a failed read must not make the checks that follow unknown.
func TestSummarizeLeavesTheChecksEnvAlone(t *testing.T) {
	f := summaryFixture()
	f.helm.err = errors.New("once")
	e := f.env(t)
	Summarize(context.Background(), e, "https://x")
	if e.loaded {
		t.Fatal("Summarize filled the values cache of the Env")
	}
}

func TestRedactURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://u:secret@host:6443/x": "https://u:xxxxx@host:6443/x",
		"https://console.example.com":  "https://console.example.com",
		"":                             "",
	} {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// A user without a permission still gets the rest: the line says what could not be read.
func TestSummarizeWithoutPermissions(t *testing.T) {
	f := summaryFixture()
	f.ctrlDenied = true
	s := Summarize(context.Background(), f.env(t), "https://x")
	if !s.Cluster.Reachable || s.Objects == nil || s.Objects.Models != nil || len(s.Components) != 3 {
		t.Fatalf("summary = %+v", s)
	}
	found := false
	for _, p := range s.Problems {
		found = found || strings.Contains(p, "models")
	}
	if found {
		t.Error("an unreadable object list is not a problem of the install; it is shown as unknown")
	}
}

func TestSummaryJSONHasNoSecretField(t *testing.T) {
	f := summaryFixture()
	f.helm.all["dex"] = map[string]any{"envVars": []any{map[string]any{"name": "SSO_SECRET", "value": "s3cret-value"}}}
	s := Summarize(context.Background(), f.env(t), "https://x")
	if b := marshal(t, s); strings.Contains(b, "s3cret-value") {
		t.Fatalf("the summary carries a value it never reads: %s", b)
	}
}

func marshal(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
