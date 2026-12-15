package kube

import (
	"context"
	"os"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func nsWith(labels map[string]string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ambit-system", Labels: labels}}
}

func TestEnsurePodSecuritySetsTheLevelOnAnUnlabelledNamespace(t *testing.T) {
	cs := fake.NewSimpleClientset(nsWith(map[string]string{"team": "platform"}))
	r, err := EnsurePodSecurity(context.Background(), cs, nil, "ambit-system")
	if err != nil || !r.Set || r.Existing != "" {
		t.Fatalf("result %+v err=%v", r, err)
	}
	got, _ := cs.CoreV1().Namespaces().Get(context.Background(), "ambit-system", metav1.GetOptions{})
	if got.Labels[PodSecurityLabel] != "baseline" || got.Labels["team"] != "platform" {
		t.Fatalf("labels %v: want the level set and the other label kept", got.Labels)
	}
}

func TestEnsurePodSecurityKeepsALevelThatAPersonChose(t *testing.T) {
	for _, level := range []string{"privileged", "restricted"} {
		cs := fake.NewSimpleClientset(nsWith(map[string]string{PodSecurityLabel: level}))
		r, err := EnsurePodSecurity(context.Background(), cs, nil, "ambit-system")
		if err != nil || r.Set || r.Existing != level {
			t.Fatalf("%s: result %+v err=%v: the label of a person stays and is reported", level, r, err)
		}
		got, _ := cs.CoreV1().Namespaces().Get(context.Background(), "ambit-system", metav1.GetOptions{})
		if got.Labels[PodSecurityLabel] != level {
			t.Fatalf("labels %v: want %s", got.Labels, level)
		}
	}
}

func TestEnsurePodSecurityNamesAMissingNamespace(t *testing.T) {
	_, err := EnsurePodSecurity(context.Background(), fake.NewSimpleClientset(), nil, "ambit-system")
	if err == nil || !strings.Contains(err.Error(), "ambit-system") {
		t.Fatalf("err %v: want the namespace named", err)
	}
}

// The chart labels the grants namespace itself (templates/connections.yaml); the CLI labels the release namespace.
func TestPodSecurityLevelMatchesTheChart(t *testing.T) {
	b, err := os.ReadFile("../../../charts/ambit/templates/connections.yaml")
	if err != nil {
		t.Fatal(err)
	}
	// the chart keeps a level that the namespace has and otherwise sets connections.podSecurityLevel, which is the CLI's level by default
	want := `dig "` + PodSecurityLabel + `" ((.Values.connections.podSecurityLevel | default "` + PodSecurityLevel + `")`
	if !strings.Contains(string(b), want) {
		t.Fatalf("charts/ambit/templates/connections.yaml has no %q on the grants namespace", want)
	}
	v, err := os.ReadFile("../../../charts/ambit/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(v), "\n  podSecurityLevel: "+PodSecurityLevel+"\n") {
		t.Fatalf("charts/ambit/values.yaml does not default connections.podSecurityLevel to %s", PodSecurityLevel)
	}
}

// Only privileged (and a value that is not a level) is a risk; baseline and restricted are not.
func TestPodSecurityRiskSaysWhatAnUnknownValueDoes(t *testing.T) {
	if got := PodSecurityRisk("strict"); !strings.Contains(got, "treats it as restricted") {
		t.Fatalf("%q: an unknown value is evaluated as restricted by the API server", got)
	}
}

func TestPodSecurityRisk(t *testing.T) {
	for level, risky := range map[string]bool{"baseline": false, "restricted": false, "privileged": true, "": true, "strict": true} {
		if got := PodSecurityRisk(level) != ""; got != risky {
			t.Errorf("level %q: risk=%v, want %v", level, got, risky)
		}
	}
}
