package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	ambitv1alpha1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/cli/helmx"
)

// Overview is what `ambit status` and the top of `ambit check` print (#471): what this Ambit is and how it is set,
// read without a port-forward and without a write. Every field is a name, a number or a switch; it never holds a
// value of a Secret, a key or a password. A part that could not be read is nil (or has nil counts), never a guess.
type Overview struct {
	Cluster    SummaryCluster     `json:"cluster"`
	Versions   SummaryVersions    `json:"versions"`
	Components []SummaryComponent `json:"components,omitempty"`
	Settings   *SummarySettings   `json:"settings,omitempty"`
	Objects    *SummaryObjects    `json:"objects,omitempty"`
	Agents     *SummaryAgents     `json:"agents,omitempty"`
	// Local holds what only a cluster of `ambit local up` has; the CLI fills it, not Summarize.
	Local *SummaryLocal `json:"local,omitempty"`
	// Problems are the things that are wrong with the install, one short line each; the text output ends with a
	// pointer to `ambit check` when there is one.
	Problems []string `json:"problems,omitempty"`
}

type SummaryCluster struct {
	Context   string `json:"context"`
	Server    string `json:"server"`
	Namespace string `json:"namespace"`
	Reachable bool   `json:"reachable"`
	Error     string `json:"error,omitempty"` // why it is not reachable
}

type SummaryVersions struct {
	Installed  bool   `json:"installed"`
	Ambit      string `json:"ambit,omitempty"`  // chart version of the release ambit
	CRDs       string `json:"crds,omitempty"`   // chart version of the release ambit-crds
	Status     string `json:"status,omitempty"` // Helm's status of the release ambit
	CRDsStatus string `json:"crdsStatus,omitempty"`
	// Error: the releases could not be read (no permission, or Helm failed); Installed is then unknown, not false.
	Error string `json:"error,omitempty"`
}

type SummaryComponent struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"` // Deployment or StatefulSet
	Ready   bool   `json:"ready"`
	Want    int32  `json:"want"`
	Current int32  `json:"readyReplicas"`
}

type SummarySettings struct {
	Guard              bool   `json:"guard"`
	InjectionGuard     bool   `json:"injectionGuard"`
	InjectionGuardMode string `json:"injectionGuardMode,omitempty"`
	Audit              bool   `json:"audit"`
	Limits             bool   `json:"limits"`
	FrontDoor          bool   `json:"frontDoor"`
	OAuth              bool   `json:"oauth"`
	Agents             bool   `json:"agents"`
	AccessMode         string `json:"accessMode"`
	ConsoleURL         string `json:"consoleURL,omitempty"`
	PublicURL          string `json:"publicURL,omitempty"` // with the front door on
}

// SummaryObjects count what people made. A count that could not be read is nil.
type SummaryObjects struct {
	Models      *int `json:"models"`
	Servers     *int `json:"servers"`
	AccessRules *int `json:"accessRules"`
	NotReady    int  `json:"notReady"`
}

type SummaryAgents struct {
	Total   int      `json:"total"`
	Stopped []string `json:"stopped,omitempty"` // names of agents that are stopping or stopped
}

// SummaryLocal is what is true only for `ambit local up`: Docker, the kind cluster and its host ports.
type SummaryLocal struct {
	Name           string `json:"name"`
	Docker         bool   `json:"docker"`
	DockerError    string `json:"dockerError,omitempty"`
	Cluster        string `json:"cluster"`        // "running", "stopped", "absent", "not created by ambit local up", "unknown"
	Created        bool   `json:"createdByLocal"` // both ownership proofs hold
	HTTPPort       int    `json:"httpPort"`
	HTTPSPort      int    `json:"httpsPort"`
	PortsInUse     bool   `json:"portsInUse"`
	PortsByAmbit   bool   `json:"portsInUseByAmbit"`
	ConsoleURL     string `json:"consoleURL,omitempty"`
	Next           string `json:"next,omitempty"` // the one command that fixes what is wrong
	ShownInsteadOf string `json:"shownInsteadOf,omitempty"`
}

// Summarize reads the overview of the cluster e points at. server is the API server address, for the first line.
// It runs no check and opens no port-forward; each part that cannot be read says so instead of failing the rest.
func Summarize(ctx context.Context, e *Env, server string) Overview {
	s := Overview{Cluster: SummaryCluster{Context: e.Context, Server: RedactURL(server), Namespace: e.Namespace}}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	// One cheap read tells whether the cluster answers at all. A refusal (forbidden) is an answer.
	probe, stop := context.WithTimeout(ctx, 5*time.Second)
	_, err := e.Kube.CoreV1().Namespaces().Get(probe, e.Namespace, metav1.GetOptions{})
	stop()
	if err != nil && !apierrors.IsForbidden(err) && !apierrors.IsNotFound(err) {
		s.Cluster.Error = err.Error()
		return s
	}
	s.Cluster.Reachable = true

	// Helm has no context to cancel, so a stalled read is given up after the deadline.
	var app, crds *helmx.Release
	var aerr, cerr error
	if !within(ctx, func() { app, aerr = e.Helm.Get("ambit"); crds, cerr = e.Helm.Get("ambit-crds") }) {
		aerr = fmt.Errorf("no answer from the cluster within 20 seconds")
	}
	if aerr == nil {
		aerr = cerr
	}
	switch {
	case aerr != nil:
		if denied(aerr) {
			s.Versions.Error = "no permission to get Secrets in " + e.Namespace + ", where Helm keeps the releases"
		} else {
			s.Versions.Error = firstLine(aerr.Error())
		}
		s.Problems = append(s.Problems, "cannot read the Helm releases: "+s.Versions.Error)
	case app == nil && crds == nil:
		return s // not installed
	default:
		if crds != nil {
			s.Versions.CRDs, s.Versions.CRDsStatus = crds.ChartVersion, crds.Status
		}
		if app != nil {
			s.Versions.Installed, s.Versions.Ambit, s.Versions.Status = true, app.ChartVersion, app.Status
		}
		switch {
		case app == nil:
			s.Problems = append(s.Problems, "the release ambit is missing; only ambit-crds is installed")
		case app.Status != "deployed":
			s.Problems = append(s.Problems, fmt.Sprintf("the release ambit is %s", app.Status))
		}
		if crds != nil && crds.Status != "deployed" {
			s.Problems = append(s.Problems, fmt.Sprintf("the release ambit-crds is %s", crds.Status))
		}
		if app != nil && crds != nil && crds.ChartVersion != app.ChartVersion {
			s.Problems = append(s.Problems, fmt.Sprintf("ambit-crds %s and ambit %s are at different versions", crds.ChartVersion, app.ChartVersion))
		}
	}

	s.Components = components(ctx, e)
	for _, c := range s.Components {
		if !c.Ready {
			s.Problems = append(s.Problems, fmt.Sprintf("%s is not ready (%d of %d)", c.Name, c.Current, c.Want))
		}
	}
	// Not e.values(): that caches its error for the checks that run after the summary.
	var all map[string]any
	var verr error
	if within(ctx, func() { all, verr = e.Helm.Values("ambit", true) }) && verr == nil && s.Versions.Installed {
		s.Settings = settings(all)
	}
	s.Objects = objects(ctx, e)
	if s.Objects.NotReady > 0 {
		s.Problems = append(s.Problems, fmt.Sprintf("%d Models, Servers or AccessRules are not Ready", s.Objects.NotReady))
	}
	s.Agents = agents(ctx, e)
	return s
}

// within runs f and reports whether it ended before ctx did. A call that never returns keeps its goroutine until the
// process ends, which is the end of the command.
func within(ctx context.Context, f func()) bool {
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

// RedactURL hides a password in the address, so a summary never prints one (a kubeconfig server or a console URL may carry it).
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	return u.Redacted()
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func components(ctx context.Context, e *Env) []SummaryComponent {
	var cs []SummaryComponent
	if ds, err := e.Kube.AppsV1().Deployments(e.Namespace).List(ctx, metav1.ListOptions{}); err == nil {
		for _, d := range ds.Items {
			cs = append(cs, component(d.Name, "Deployment", d.Spec.Replicas, d.Status.ReadyReplicas))
		}
	}
	if ss, err := e.Kube.AppsV1().StatefulSets(e.Namespace).List(ctx, metav1.ListOptions{}); err == nil {
		for _, d := range ss.Items {
			cs = append(cs, component(d.Name, "StatefulSet", d.Spec.Replicas, d.Status.ReadyReplicas))
		}
	}
	slices.SortFunc(cs, func(a, b SummaryComponent) int { return strings.Compare(a.Name, b.Name) })
	return cs
}

func component(name, kind string, replicas *int32, ready int32) SummaryComponent {
	want := int32(1) // Kubernetes' default
	if replicas != nil {
		want = *replicas
	}
	return SummaryComponent{Name: name, Kind: kind, Want: want, Current: ready, Ready: ready >= want}
}

func settings(all map[string]any) *SummarySettings {
	s := &SummarySettings{
		Guard: boolean(all, "protection.enabled"), InjectionGuard: boolean(all, "protection.injectionGuard.enabled"),
		Audit: boolean(all, "evidence.enabled"), Limits: boolean(all, "limits.enabled"), FrontDoor: boolean(all, "frontDoor.enabled"),
		OAuth: boolean(all, "oauth.enabled"), Agents: boolean(all, "agents.enabled"), AccessMode: str(all, "access.mode"),
		ConsoleURL: RedactURL(str(all, "console.url")),
	}
	if s.InjectionGuard {
		s.InjectionGuardMode = str(all, "protection.injectionGuard.mode")
	}
	if s.FrontDoor && str(all, "frontDoor.host") != "" {
		s.PublicURL = "https://" + str(all, "frontDoor.host")
		if p := number(all, "frontDoor.port"); p != 0 && p != 443 {
			s.PublicURL += fmt.Sprintf(":%d", p)
		}
	}
	return s
}

func objects(ctx context.Context, e *Env) *SummaryObjects {
	o := &SummaryObjects{}
	var models ambitv1alpha1.ModelList
	var servers ambitv1alpha1.ServerList
	var rules ambitv1alpha1.AccessRuleList
	count := func(l client.ObjectList, dst **int, n func() int, conds func(i int) []metav1.Condition) {
		if err := e.Ctrl.List(ctx, l, client.InNamespace(e.Namespace)); err != nil {
			return
		}
		c := n()
		*dst = &c
		for i := 0; i < c; i++ {
			if !meta.IsStatusConditionTrue(conds(i), "Ready") {
				o.NotReady++
			}
		}
	}
	count(&models, &o.Models, func() int { return len(models.Items) }, func(i int) []metav1.Condition { return models.Items[i].Status.Conditions })
	count(&servers, &o.Servers, func() int { return len(servers.Items) }, func(i int) []metav1.Condition { return servers.Items[i].Status.Conditions })
	count(&rules, &o.AccessRules, func() int { return len(rules.Items) }, func(i int) []metav1.Condition { return rules.Items[i].Status.Conditions })
	return o
}

// agents reads the agent records: ConfigMaps that the console writes, one per agent (docs/agents.md). The CLI cannot
// check their signature (that needs the console's session key, which it never reads), so a record that does not
// parse or has no ambit-agent- name is left out, and the count is what the cluster holds, not a proof.
func agents(ctx context.Context, e *Env) *SummaryAgents {
	var l corev1.ConfigMapList
	if err := e.Ctrl.List(ctx, &l, client.InNamespace(e.Namespace), client.MatchingLabels{"ambitproject.dev/agent": "true"}); err != nil {
		return nil
	}
	a := &SummaryAgents{}
	for _, cm := range l.Items {
		if !strings.HasPrefix(cm.Name, "ambit-agent-") {
			continue
		}
		var r struct{ Name, State string }
		if json.Unmarshal([]byte(cm.Data["agent.json"]), &r) != nil || r.Name == "" {
			continue
		}
		a.Total++
		if r.State == "stopped" || r.State == "stopping" {
			a.Stopped = append(a.Stopped, r.Name)
		}
	}
	slices.Sort(a.Stopped)
	return a
}
