package console

// Policy 9, ambit-workload-creators (the allow list per creator of workloads), against a real API server (envtest), with the rendered
// chart template. The cases carry the ids of the build plan: O the ToolHive operator, P the account of an MCP server proxy, A the agentgateway
// controller, W another account of Ambit's namespaces, H a person, X an account of another namespace, K a controller of kube-system.
// Run with `make test-go`; plain `go test` skips it.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

const (
	// Policy 3's message: a Deployment named like its account passes policy 9 (rule 3), so only policy 3 refuses it.
	wcMsgComponent = "may not create or change a workload that runs as the account of an Ambit component"
	wcMsgOperator  = "the ToolHive operator may start only the proxy Deployment <server> as <server>-proxy-runner and the StatefulSet <server> as <server>-sa with 0 replicas"
	wcMsgProxy     = "the account of an MCP server proxy may start only the StatefulSet of its own server, in its own namespace, as <server>-sa"
	wcMsgGateway   = "the agentgateway controller may start only the workload of a gateway: a Deployment or DaemonSet that runs as the account of its own name (not one that ends in -proxy-runner or -sa)"
	wcMsgOthers    = "only the ToolHive operator may start a workload as the account of an MCP server proxy (<server>-proxy-runner)"
)

// wcPodSpec returns the pod spec of a workload of any kind that the policy sees.
func wcPodSpec(o client.Object) *corev1.PodSpec {
	switch x := o.(type) {
	case *appsv1.Deployment:
		return &x.Spec.Template.Spec
	case *appsv1.StatefulSet:
		return &x.Spec.Template.Spec
	case *appsv1.DaemonSet:
		return &x.Spec.Template.Spec
	case *appsv1.ReplicaSet:
		return &x.Spec.Template.Spec
	case *corev1.ReplicationController:
		return &x.Spec.Template.Spec
	case *batchv1.Job:
		return &x.Spec.Template.Spec
	case *batchv1.CronJob:
		return &x.Spec.JobTemplate.Spec.Template.Spec
	case *corev1.Pod:
		return &x.Spec
	}
	panic("no pod spec")
}

func wcReplicas(o client.Object, n int32) {
	switch x := o.(type) {
	case *appsv1.Deployment:
		x.Spec.Replicas = &n
	case *appsv1.StatefulSet:
		x.Spec.Replicas = &n
	case *appsv1.ReplicaSet:
		x.Spec.Replicas = &n
	default:
		panic("no replicas")
	}
}

// wcObject makes a workload of the kind that starts no pod by itself (0 replicas, no parallelism, suspended), as account.
func wcObject(kind, ns, name, account string, replicas int32) client.Object {
	l := map[string]string{"app": name}
	meta := metav1.ObjectMeta{Name: name, Namespace: ns}
	tmplMeta := metav1.ObjectMeta{Labels: map[string]string{"app": name, "toolhive": "true"}}
	pod := corev1.PodSpec{ServiceAccountName: account, Containers: []corev1.Container{{Name: "c", Image: "busybox"}}}
	tmpl := corev1.PodTemplateSpec{ObjectMeta: tmplMeta, Spec: pod}
	sel := &metav1.LabelSelector{MatchLabels: l}
	switch kind {
	case "Deployment":
		return &appsv1.Deployment{ObjectMeta: meta, Spec: appsv1.DeploymentSpec{Replicas: &replicas, Selector: sel, Template: tmpl}}
	case "StatefulSet":
		return &appsv1.StatefulSet{ObjectMeta: meta, Spec: appsv1.StatefulSetSpec{Replicas: &replicas, ServiceName: name, Selector: sel, Template: tmpl}}
	case "DaemonSet":
		return &appsv1.DaemonSet{ObjectMeta: meta, Spec: appsv1.DaemonSetSpec{Selector: sel, Template: tmpl}}
	case "ReplicaSet":
		return &appsv1.ReplicaSet{ObjectMeta: meta, Spec: appsv1.ReplicaSetSpec{Replicas: &replicas, Selector: sel, Template: tmpl}}
	case "ReplicationController":
		return &corev1.ReplicationController{ObjectMeta: meta, Spec: corev1.ReplicationControllerSpec{Replicas: &replicas, Selector: l, Template: &tmpl}}
	case "Job":
		tmpl.Spec.RestartPolicy = corev1.RestartPolicyNever
		return &batchv1.Job{ObjectMeta: meta, Spec: batchv1.JobSpec{Parallelism: ptr.To[int32](0), Template: tmpl}}
	case "CronJob":
		tmpl.Spec.RestartPolicy = corev1.RestartPolicyNever
		return &batchv1.CronJob{ObjectMeta: meta, Spec: batchv1.CronJobSpec{Schedule: "0 0 1 1 *", Suspend: ptr.To(true),
			JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: tmpl}}}}
	case "Pod":
		pod.NodeSelector = map[string]string{"never": "scheduled"}
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{"app": name}}, Spec: pod}
	}
	panic("unknown kind " + kind)
}

func TestAdmissionWorkloadCreatorsAllowList(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	const (
		releaseNS = admNS
		grantsNS  = "ambit-system-grants"
		gatewayNS = "gw2"
		thNS      = "th2"
		otherNS   = "someone-elses"
	)
	// Two more of Ambit's namespaces: one for gateways, one for ToolHive.
	rendered, err := exec.Command("helm", "template", "ambit", "../../charts/ambit", "-n", releaseNS, "-f", "../../deploy/quickstart.yaml",
		"--set", "agentgateway.rbac.gatewayNamespaces={"+releaseNS+","+gatewayNS+"}", "--set", "toolhive-operator.operator.rbac.allowedNamespaces={"+releaseNS+","+thNS+"}",
		"--show-only", "templates/workload-accounts.yaml").CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, rendered)
	}
	env := &envtest.Environment{}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer env.Stop()
	ctx := context.Background()
	admin, err := client.New(cfg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, ns := range []string{releaseNS, grantsNS, gatewayNS, thNS, otherNS, "kube-system"} {
		if ns == "kube-system" {
			continue // exists
		}
		must(admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{"kubernetes.io/metadata.name": ns}}}))
	}
	// Everyone may write workloads by RBAC; admission is what is under test.
	must(admin.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{"apps"}, Resources: []string{"deployments", "statefulsets", "daemonsets", "replicasets"}, Verbs: []string{"*"}},
		{APIGroups: []string{"batch"}, Resources: []string{"jobs", "cronjobs"}, Verbs: []string{"*"}},
		{APIGroups: []string{""}, Resources: []string{"pods", "pods/ephemeralcontainers", "replicationcontrollers"}, Verbs: []string{"*"}}}}))
	must(admin.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "writers"}, RoleRef: rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "writers"},
		Subjects: []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "Group", Name: "system:authenticated"}}}))
	// Policy 6 takes the MCPServer as its parameter: the CRD has to exist before the policy (no MCPServer is made: a missing parameter is allowed).
	files, _ := filepath.Glob("../../deploy/crds/toolhive-crds-*.yaml")
	if len(files) != 1 {
		t.Fatalf("want one deploy/crds/toolhive-crds-<version>.yaml, got %v", files)
	}
	crds, err := os.ReadFile(files[0])
	must(err)
	for _, doc := range strings.Split(string(crds), "\n---") {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(doc), &u.Object))
		if u.GetName() == "mcpservers.toolhive.stacklok.dev" {
			must(admin.Create(ctx, &u))
		}
	}
	// A Pod needs its service account (the API server's own admission); every other kind does not.
	for _, ns := range []string{releaseNS, grantsNS, thNS, gatewayNS} {
		for _, sa := range []string{"a-sa", "gw", "x-proxy-runner", "a-proxy-runner", "wa-own", "foo", "ambit-agentgateway", "b-sa"} {
			must(admin.Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: sa, Namespace: ns}}))
		}
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(250 * time.Millisecond) { // until the CRD is established
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(`{apiVersion: toolhive.stacklok.dev/v1beta1, kind: MCPServer, metadata: {name: probe, namespace: `+releaseNS+`}, spec: {image: example.com/mcp:1, transport: stdio}}`), &u.Object))
		if err := admin.Create(ctx, &u); err == nil {
			must(admin.Delete(ctx, &u))
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("the MCPServer CRD is not established: %v", err)
		}
	}
	for _, doc := range strings.Split(string(rendered), "\n---") {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(doc), &u.Object))
		if len(u.Object) == 0 {
			continue
		}
		must(admin.Create(ctx, &u))
	}

	as := func(user string) client.Client {
		c := rest.CopyConfig(cfg)
		c.Impersonate = rest.ImpersonationConfig{UserName: user}
		cl, err := client.New(c, client.Options{})
		must(err)
		return cl
	}
	sa := func(ns, name string) string { return "system:serviceaccount:" + ns + ":" + name }
	var (
		operator = sa(releaseNS, "toolhive-operator")
		agw      = sa(releaseNS, "ambit-agentgateway")
		proxyA   = sa(releaseNS, "a-proxy-runner")
		writer   = sa(releaseNS, "wa-writer")
		argo     = sa(otherNS, "argocd-application-controller")
		rsCtl    = sa("kube-system", "replicaset-controller")
	)
	// The policy reaches the admission plugin through an informer: poll until a write that must be refused is refused.
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(250 * time.Millisecond) {
		err := as(operator).Create(ctx, wcObject("Deployment", releaseNS, "probe", "zzz", 0), client.DryRunAll)
		if err != nil && strings.Contains(err.Error(), wcMsgOperator) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("policy 9 is still not in force after 60 s (last error: %v)", err)
		}
	}
	// The same for the other three rules, which are evaluated by the same policy; a refusal of the operator shows the policy is loaded.

	// create: the user creates a workload (a server-side dry run). update: the object exists (made by the admin, who no policy limits); the
	// user changes it with mod. want is the refusal message of policy 9 (or of policy 3 where policy 3 is the one that refuses: A8), "" when allowed.
	type tc struct {
		id, user, kind, ns, name, account string
		replicas                          int32
		existing                          string // update: the account of the existing object ("" = create)
		mod                               func(client.Object)
		want                              string
		deprecated                        bool // set only the deprecated field serviceAccount
	}
	img := func(o client.Object) { wcPodSpec(o).Containers[0].Image = "busybox:2" }
	label := func(o client.Object) {
		l := o.GetLabels()
		if l == nil {
			l = map[string]string{}
		}
		l["example.com/x"] = "y"
		o.SetLabels(l)
	}
	owner := func(o client.Object) {
		o.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "toolhive.stacklok.dev/v1beta1", Kind: "MCPServer", Name: "a", UID: types.UID("00000000-0000-0000-0000-000000000001")}})
	}
	scale := func(r int32) func(client.Object) { return func(o client.Object) { wcReplicas(o, r) } }
	setAccount := func(a string) func(client.Object) {
		return func(o client.Object) { wcPodSpec(o).ServiceAccountName = a }
	}
	R, G, T := releaseNS, grantsNS, thNS
	cases := []tc{
		// the ToolHive operator
		{id: "O1", user: operator, kind: "Deployment", ns: R, name: "a", account: "a-proxy-runner"},
		{id: "O2", user: operator, kind: "Deployment", ns: R, name: "a", account: "b-proxy-runner", want: wcMsgOperator},
		{id: "O3", user: operator, kind: "Deployment", ns: R, name: "a", account: "a-sa", want: wcMsgOperator},
		{id: "O4", user: operator, kind: "StatefulSet", ns: R, name: "a", account: "a-sa"},
		{id: "O17", user: operator, kind: "StatefulSet", ns: T, name: "a", account: "a-sa"},
		{id: "O5", user: operator, kind: "StatefulSet", ns: R, name: "a", account: "a-sa", replicas: 1, want: wcMsgOperator},
		{id: "O6", user: operator, kind: "StatefulSet", ns: R, name: "a", account: "a-proxy-runner", want: wcMsgOperator},
		{id: "O7 a person's gateway account", user: operator, kind: "Deployment", ns: R, name: "a", account: "gw", want: wcMsgOperator},
		{id: "O7 a VirtualMCPServer account", user: operator, kind: "Deployment", ns: R, name: "a", account: "a-vmcp", want: wcMsgOperator},
		{id: "O8 DaemonSet", user: operator, kind: "DaemonSet", ns: R, name: "a", account: "a-sa", want: wcMsgOperator},
		{id: "O8 ReplicaSet", user: operator, kind: "ReplicaSet", ns: R, name: "a", account: "a-sa", want: wcMsgOperator},
		{id: "O8 ReplicationController", user: operator, kind: "ReplicationController", ns: R, name: "a", account: "a-sa", want: wcMsgOperator},
		{id: "O8 Job", user: operator, kind: "Job", ns: R, name: "a", account: "a-sa", want: wcMsgOperator},
		{id: "O8 CronJob", user: operator, kind: "CronJob", ns: R, name: "a", account: "a-sa", want: wcMsgOperator},
		{id: "O8 Pod", user: operator, kind: "Pod", ns: R, name: "a", account: "a-sa", want: wcMsgOperator},
		{id: "O9 scale an existing StatefulSet", user: operator, kind: "StatefulSet", ns: R, name: "a", existing: "a-sa", mod: scale(1), want: wcMsgOperator},
		{id: "O10 change the pod template of an existing StatefulSet", user: operator, kind: "StatefulSet", ns: R, name: "a", existing: "a-sa", mod: img, want: wcMsgOperator},
		{id: "O11 a label on a StatefulSet", user: operator, kind: "StatefulSet", ns: R, name: "a", existing: "a-sa", mod: label},
		{id: "O15 an owner reference on a Deployment of another account", user: operator, kind: "Deployment", ns: R, name: "d", existing: "foo", mod: owner},
		{id: "O15 a label on a Deployment of another account", user: operator, kind: "Deployment", ns: R, name: "d", existing: "foo", mod: label},
		{id: "O12 change the pod template of the proxy Deployment", user: operator, kind: "Deployment", ns: R, name: "a", existing: "a-proxy-runner", mod: img},
		{id: "O12b scale the proxy Deployment", user: operator, kind: "Deployment", ns: R, name: "a", existing: "a-proxy-runner", replicas: 1, mod: scale(2)},
		{id: "O13 only the deprecated field, another account", user: operator, kind: "Deployment", ns: R, name: "a", account: "b-proxy-runner", deprecated: true, want: wcMsgOperator},
		{id: "O13b only the deprecated field, the right account", user: operator, kind: "Deployment", ns: R, name: "a", account: "a-proxy-runner", deprecated: true},
		{id: "O14 change the pod template of a Deployment of another account", user: operator, kind: "Deployment", ns: R, name: "d", existing: "foo", mod: img, want: wcMsgOperator},
		{id: "O16 move a Deployment of a gateway to a proxy account", user: operator, kind: "Deployment", ns: R, name: "gw", existing: "gw", mod: setAccount("gw-proxy-runner"), want: wcMsgOperator},
		// the account of an MCP server proxy (server a)
		{id: "P1 a label on its own StatefulSet", user: proxyA, kind: "StatefulSet", ns: R, name: "a", existing: "a-sa", mod: label},
		{id: "P1b the replicas of its own StatefulSet", user: proxyA, kind: "StatefulSet", ns: R, name: "a", existing: "a-sa", mod: scale(1)},
		{id: "P1c create its own StatefulSet", user: proxyA, kind: "StatefulSet", ns: R, name: "a", account: "a-sa", replicas: 1},
		{id: "P2 a Deployment", user: proxyA, kind: "Deployment", ns: R, name: "a", account: "a-sa", want: wcMsgProxy},
		{id: "P3 a Pod", user: proxyA, kind: "Pod", ns: R, name: "a", account: "a-sa", want: wcMsgProxy},
		{id: "P5 a Job", user: proxyA, kind: "Job", ns: R, name: "a", account: "a-sa", want: wcMsgProxy},
		{id: "P4 its StatefulSet in another of Ambit's namespaces", user: proxyA, kind: "StatefulSet", ns: T, name: "a", account: "a-sa", want: wcMsgProxy},
		{id: "P6 change the pod template of its own proxy Deployment", user: proxyA, kind: "Deployment", ns: R, name: "a", existing: "a-proxy-runner", mod: img, want: wcMsgProxy},
		// the agentgateway controller
		{id: "A1 Deployment of a gateway", user: agw, kind: "Deployment", ns: R, name: "gw", account: "gw", replicas: 1},
		{id: "A2 DaemonSet of a gateway", user: agw, kind: "DaemonSet", ns: R, name: "gw", account: "gw"},
		{id: "A3 Deployment of a gateway as another account", user: agw, kind: "Deployment", ns: R, name: "gw", account: "foo", want: wcMsgGateway},
		{id: "A4 Deployment named and running as x-proxy-runner", user: agw, kind: "Deployment", ns: R, name: "x-proxy-runner", account: "x-proxy-runner", want: wcMsgGateway},
		{id: "A5 Deployment named and running as x-sa", user: agw, kind: "Deployment", ns: R, name: "x-sa", account: "x-sa", want: wcMsgGateway},
		{id: "A6 StatefulSet as its own name", user: agw, kind: "StatefulSet", ns: R, name: "gw", account: "gw", want: wcMsgGateway},
		{id: "A6 Job as its own name", user: agw, kind: "Job", ns: R, name: "gw", account: "gw", want: wcMsgGateway},
		{id: "A6 Pod as its own name", user: agw, kind: "Pod", ns: R, name: "gw", account: "gw", want: wcMsgGateway},
		{id: "A7 change the pod template of a gateway", user: agw, kind: "Deployment", ns: R, name: "gw", existing: "gw", mod: img},
		{id: "A7b the gateway ambit", user: agw, kind: "Deployment", ns: R, name: "ambit", account: "ambit"},
		{id: "A8 Deployment as ambit-console", user: agw, kind: "Deployment", ns: R, name: "ambit-console", account: "ambit-console", want: wcMsgComponent},
		{id: "A9 move a Deployment of another account to its own name", user: agw, kind: "Deployment", ns: R, name: "gw", existing: "foo", mod: setAccount("gw"), want: wcMsgGateway},
		{id: "A10 a label on another Deployment", user: agw, kind: "Deployment", ns: R, name: "d", existing: "foo", mod: label},
		// another account of the release namespace and of the grants namespace
		{id: "W1 Deployment as x-proxy-runner", user: writer, kind: "Deployment", ns: R, name: "x", account: "x-proxy-runner", want: wcMsgOthers},
		{id: "W1b Deployment as x-proxy-runner, grants namespace", user: sa(grantsNS, "wa-writer"), kind: "Deployment", ns: G, name: "x", account: "x-proxy-runner", want: wcMsgOthers},
		{id: "W2 Deployment as its own account", user: writer, kind: "Deployment", ns: R, name: "x", account: "wa-own"},
		{id: "W3 change a Deployment's account to a proxy account", user: writer, kind: "Deployment", ns: R, name: "x", existing: "wa-own", mod: setAccount("x-proxy-runner"), want: wcMsgOthers},
		{id: "W4 scale a proxy Deployment", user: writer, kind: "Deployment", ns: R, name: "x", existing: "x-proxy-runner", replicas: 1, mod: scale(2)},
		{id: "W5 change the pod template of a proxy Deployment", user: writer, kind: "Deployment", ns: R, name: "x", existing: "x-proxy-runner", mod: img, want: wcMsgOthers},
		// a person, an account of another namespace, a controller of kube-system
		{id: "H1 a person: Deployment as x-proxy-runner", user: "someone", kind: "Deployment", ns: R, name: "x", account: "x-proxy-runner"},
		{id: "X1 an account of another namespace: Deployment as x-proxy-runner", user: argo, kind: "Deployment", ns: R, name: "x", account: "x-proxy-runner"},
		{id: "K1 the ReplicaSet controller: a Pod as x-proxy-runner", user: rsCtl, kind: "Pod", ns: R, name: "x", account: "x-proxy-runner"},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			var err error
			name := c.name
			if c.existing != "" {
				old := wcObject(c.kind, c.ns, name, c.existing, c.replicas)
				if err := admin.Create(ctx, old); err != nil {
					t.Fatalf("the existing %s: %v", c.kind, err)
				}
				defer admin.Delete(ctx, old)
				cur := wcObject(c.kind, c.ns, name, c.existing, 0)
				must(admin.Get(ctx, client.ObjectKeyFromObject(old), cur))
				c.mod(cur)
				err = as(c.user).Update(ctx, cur, client.DryRunAll)
			} else {
				o := wcObject(c.kind, c.ns, name, c.account, c.replicas)
				if c.deprecated {
					p := wcPodSpec(o)
					p.DeprecatedServiceAccount, p.ServiceAccountName = p.ServiceAccountName, ""
				}
				err = as(c.user).Create(ctx, o, client.DryRunAll)
			}
			if c.want == "" {
				if err != nil {
					t.Errorf("must be allowed: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("must be refused (%s)", c.want)
			}
			t.Logf("refused: %v", err)
			ok := false
			for _, m := range strings.Split(c.want, "|") {
				ok = ok || strings.Contains(err.Error(), m)
			}
			if !ok {
				t.Errorf("refused, but not with %q: %v", c.want, err)
			}
			if c.want != wcMsgComponent && !strings.Contains(err.Error(), "ValidatingAdmissionPolicy 'ambit-workload-creators'") {
				t.Errorf("not refused by policy ambit-workload-creators: %v", err)
			}
		})
	}

	// W6: an ephemeral container on a Pod that runs as x-proxy-runner (the old object has the proxy account, the new one adds a container).
	t.Run("W6 an ephemeral container on a pod that runs as a proxy account", func(t *testing.T) {
		pod := wcObject("Pod", releaseNS, "w6", "x-proxy-runner", 0)
		must(admin.Create(ctx, pod))
		defer admin.Delete(ctx, pod)
		cur := &corev1.Pod{}
		must(admin.Get(ctx, client.ObjectKeyFromObject(pod), cur))
		cur.Spec.EphemeralContainers = []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "dbg", Image: "busybox"}}}
		err := as(writer).SubResource("ephemeralcontainers").Update(ctx, cur, client.DryRunAll)
		if err == nil || !strings.Contains(err.Error(), wcMsgOthers) {
			t.Errorf("must be refused with %q, got %v", wcMsgOthers, err)
		}
	})
}

// withoutWorkloadCreators drops policy 9 and its binding from the rendered template. The tests of the other policies of the template send
// requests that policy 9 refuses as well, and the API server reports only one denial, so they run without it (policy 9 has its own test).
func withoutWorkloadCreators(rendered []byte) []byte {
	var keep []string
	for _, doc := range strings.Split(string(rendered), "\n---") {
		if !strings.Contains(doc, "ambit-workload-creators") {
			keep = append(keep, doc)
		}
	}
	return []byte(strings.Join(keep, "\n---"))
}
