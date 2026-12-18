package checks

import (
	"context"
	"fmt"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	ambitv1alpha1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// H11: Deployments and StatefulSets made from ToolHive objects whose pod template uses one of Ambit's own Secrets. It reads
// only the workloads' metadata and pod templates and the AMBIT_OWN_SECRETS list of the console and controller Deployments:
// never a Secret object or a Secret value. Ambit's own Secrets are the list of api/v1alpha1 (OwnSecretRefused), with the
// names that the chart passes to the console and the controller in AMBIT_OWN_SECRETS.
func h11ToolHiveWorkloads(ctx context.Context, e *Env) Result {
	deps, err := e.Kube.AppsV1().Deployments("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return unknownFor(err, "list", "deployments in all namespaces", "", "live objects")
	}
	sts, err := e.Kube.AppsV1().StatefulSets("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return unknownFor(err, "list", "statefulsets in all namespaces", "", "live objects")
	}
	configured := ownSecretsOfDeployments(deps.Items, e.Namespace)
	var findings []toolHiveWorkloadFinding
	for i := range deps.Items {
		d := &deps.Items[i]
		addToolHiveFinding(&findings, d.Namespace, "Deployment", d.Name, d.OwnerReferences, &d.Spec.Template.Spec, configured)
	}
	for i := range sts.Items {
		s := &sts.Items[i]
		addToolHiveFinding(&findings, s.Namespace, "StatefulSet", s.Name, s.OwnerReferences, &s.Spec.Template.Spec, configured)
	}
	if len(findings) == 0 {
		return res(Pass, "live objects", "no Deployment or StatefulSet made from a ToolHive object uses Ambit's own Secrets")
	}
	sort.Slice(findings, func(i, j int) bool {
		a, b := findings[i], findings[j]
		if a.namespace != b.namespace {
			return a.namespace < b.namespace
		}
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		return a.name < b.name
	})
	lines := make([]Line, 0, len(findings))
	for _, f := range findings {
		lines = append(lines, Line{Status: Warn, Message: fmt.Sprintf("%s: %s %s, made from %s, uses %s",
			f.namespace, f.kind, f.name, strings.Join(f.owners, " and "), secretNamesWords(f.secrets))})
	}
	msg := fmt.Sprintf("%d workloads made from ToolHive objects use Ambit's own Secrets", len(findings))
	if len(findings) == 1 {
		msg = "1 workload made from a ToolHive object uses Ambit's own Secrets"
	}
	return Result{Status: Warn, Source: "live objects", Message: msg, Lines: lines}
}

type toolHiveWorkloadFinding struct {
	namespace, kind, name string
	owners, secrets       []string
}

// ownSecretsOfDeployments reads AMBIT_OWN_SECRETS from the console and controller Deployments of the release namespace (the
// list that the chart helper ambit.ownSecrets renders). A release older than that variable has none: the Secret names that
// the console and controller pod templates use are Ambit's own then (the chart's own Secrets, without writing a second
// list here). A release without either still gives the fixed names and prefixes of api/v1alpha1.
func ownSecretsOfDeployments(deps []appsv1.Deployment, namespace string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(names ...string) {
		for _, n := range names {
			if n != "" && !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	for i := range deps {
		d := &deps[i]
		if d.Namespace != namespace || (d.Name != "ambit-console" && d.Name != "ambit-controller") {
			continue
		}
		cs := append(append([]corev1.Container{}, d.Spec.Template.Spec.InitContainers...), d.Spec.Template.Spec.Containers...)
		for _, c := range cs {
			for _, env := range c.Env {
				if env.Name == "AMBIT_OWN_SECRETS" {
					add(ambitv1alpha1.ParseOwnSecrets(env.Value)...)
				}
			}
		}
		add(podSecretNames(&d.Spec.Template.Spec)...)
	}
	return out
}

// toolHiveOwners are the ownerReferences to ToolHive objects (toolhive.stacklok.dev), as "Kind name". A controller owner
// comes first.
func toolHiveOwners(refs []metav1.OwnerReference) []string {
	var ctrl, other []string
	for _, r := range refs {
		if !strings.HasPrefix(r.APIVersion, "toolhive.stacklok.dev/") {
			continue
		}
		s := r.Kind + " " + r.Name
		if r.Controller != nil && *r.Controller {
			ctrl = append(ctrl, s)
		} else {
			other = append(other, s)
		}
	}
	sort.Strings(ctrl)
	sort.Strings(other)
	return append(ctrl, other...)
}

// podSecretNames are the Secret names that a pod template uses: secretKeyRef and secretRef of env and envFrom of every
// container, imagePullSecrets, Secret volumes and the Secret sources of projected volumes. No Secret is read.
func podSecretNames(spec *corev1.PodSpec) []string {
	set := map[string]bool{}
	add := func(n string) {
		if n != "" {
			set[n] = true
		}
	}
	addContainer := func(env []corev1.EnvVar, envFrom []corev1.EnvFromSource) {
		for _, e := range env {
			if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
				add(e.ValueFrom.SecretKeyRef.Name)
			}
		}
		for _, e := range envFrom {
			if e.SecretRef != nil {
				add(e.SecretRef.Name)
			}
		}
	}
	for _, c := range spec.Containers {
		addContainer(c.Env, c.EnvFrom)
	}
	for _, c := range spec.InitContainers {
		addContainer(c.Env, c.EnvFrom)
	}
	for _, c := range spec.EphemeralContainers {
		addContainer(c.Env, c.EnvFrom)
	}
	for _, r := range spec.ImagePullSecrets {
		add(r.Name)
	}
	for _, v := range spec.Volumes {
		if v.Secret != nil {
			add(v.Secret.SecretName)
		}
		if v.Projected != nil {
			for _, s := range v.Projected.Sources {
				if s.Secret != nil {
					add(s.Secret.Name)
				}
			}
		}
		// The volume types that hand a Secret to a node plugin, as charts/ambit/templates/_ownsecrets.tpl lists them.
		if v.CSI != nil && v.CSI.NodePublishSecretRef != nil {
			add(v.CSI.NodePublishSecretRef.Name)
		}
		if v.AzureFile != nil {
			add(v.AzureFile.SecretName)
		}
		if v.FlexVolume != nil && v.FlexVolume.SecretRef != nil {
			add(v.FlexVolume.SecretRef.Name)
		}
		if v.CephFS != nil && v.CephFS.SecretRef != nil {
			add(v.CephFS.SecretRef.Name)
		}
		if v.RBD != nil && v.RBD.SecretRef != nil {
			add(v.RBD.SecretRef.Name)
		}
		if v.ISCSI != nil && v.ISCSI.SecretRef != nil {
			add(v.ISCSI.SecretRef.Name)
		}
		if v.Cinder != nil && v.Cinder.SecretRef != nil {
			add(v.Cinder.SecretRef.Name)
		}
		if v.ScaleIO != nil && v.ScaleIO.SecretRef != nil {
			add(v.ScaleIO.SecretRef.Name)
		}
		if v.StorageOS != nil && v.StorageOS.SecretRef != nil {
			add(v.StorageOS.SecretRef.Name)
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func addToolHiveFinding(findings *[]toolHiveWorkloadFinding, ns, kind, name string, refs []metav1.OwnerReference, spec *corev1.PodSpec, configured []string) {
	owners := toolHiveOwners(refs)
	if len(owners) == 0 {
		return
	}
	var own []string
	for _, s := range podSecretNames(spec) {
		if ambitv1alpha1.OwnSecretRefused(s, configured) {
			own = append(own, s)
		}
	}
	if len(own) == 0 {
		return
	}
	*findings = append(*findings, toolHiveWorkloadFinding{namespace: ns, kind: kind, name: name, owners: owners, secrets: own})
}

func secretNamesWords(names []string) string {
	if len(names) == 1 {
		return "Secret " + names[0]
	}
	return "Secrets " + strings.Join(names, ", ")
}
