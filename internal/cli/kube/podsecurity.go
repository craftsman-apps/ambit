package kube

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// PodSecurityLabel is the Pod Security Admission label that makes the API server refuse pods above PodSecurityLevel. The chart
// puts the same label on the grants namespace (templates/connections.yaml); TestPodSecurityLevelMatchesTheChart keeps them equal.
const (
	PodSecurityLabel = "pod-security.kubernetes.io/enforce"
	PodSecurityLevel = "baseline"
)

type warnings struct{ list []string }

func (w *warnings) HandleWarningHeader(code int, _ string, text string) {
	if code == 299 && text != "" {
		w.list = append(w.list, text)
	}
}

// PodSecurityResult says what EnsurePodSecurity found and did.
type PodSecurityResult struct {
	Set      bool     // the label was set now
	Existing string   // the value of the label when the namespace already had one
	Warnings []string // the API server's warnings about running pods that the level would not admit
}

// PodSecurityRisk returns the sentence to show when a namespace's Pod Security level lets privileged pods or host settings
// through ("privileged"), or that is a mistake (a value that is not a level; the API server then applies restricted), and ""
// for baseline and restricted.
func PodSecurityRisk(level string) string {
	switch level {
	case "baseline", "restricted":
		return ""
	case "privileged":
		return "the level is privileged: pods with host settings (privileged containers, hostPath, host networking) are admitted there"
	}
	return fmt.Sprintf("the level %q is not one that Kubernetes knows: the API server treats it as restricted", level)
}

// EnsurePodSecurity sets PodSecurityLabel on the namespace when the namespace has none: a level that a person chose stays
// as it is and is returned in Existing. It also returns the API server's warnings about pods that already run there and
// that the level would not have admitted (they keep running; a new pod like them is refused). cfg may be nil (no warnings).
func EnsurePodSecurity(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns string) (PodSecurityResult, error) {
	cur, err := cs.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
	if err != nil {
		return PodSecurityResult{}, fmt.Errorf("read namespace %s: %w", ns, err)
	}
	if v, ok := cur.Labels[PodSecurityLabel]; ok {
		return PodSecurityResult{Existing: v}, nil
	}
	patch := fmt.Appendf(nil, `{"metadata":{"labels":{%q:%q}}}`, PodSecurityLabel, PodSecurityLevel)
	var w warnings
	if cfg != nil { // a dry run first: its warnings name the running pods that the level would refuse
		c := rest.CopyConfig(cfg)
		c.WarningHandler = &w
		if dry, err := kubernetes.NewForConfig(c); err == nil {
			_, _ = dry.CoreV1().Namespaces().Patch(ctx, ns, types.MergePatchType, patch, metav1.PatchOptions{DryRun: []string{metav1.DryRunAll}})
		}
	}
	if _, err := cs.CoreV1().Namespaces().Patch(ctx, ns, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		return PodSecurityResult{}, fmt.Errorf("label namespace %s: %w", ns, err)
	}
	return PodSecurityResult{Set: true, Warnings: w.list}, nil
}
