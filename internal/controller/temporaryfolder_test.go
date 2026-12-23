package controller

import (
	"context"
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

// Folders that public server images write to (a test of 59 images).
var serverWriteFolders = []string{"/tmp", "/home/mcp", "/app/logs", "/.cache", "/home/node/.cache", "/var/lib/mcp/.local"}

func folderServer(name string, f *v1.TemporaryFolder) v1.Server {
	s := server(name, "stdio")
	s.Spec.TemporaryFolder = f
	return s
}

func TestTemporaryFolderPodTemplate(t *testing.T) {
	// Without the setting the MCPServer is what it was before the field existed, so no server restarts at an upgrade.
	plain := mcpServer(folderServer("a", nil)).Object["spec"].(map[string]any)
	want := map[string]any{"image": plain["image"], "transport": "stdio", "proxyPort": int64(proxyPort)}
	if !reflect.DeepEqual(plain, want) {
		t.Errorf("a Server without temporaryFolder: %v", plain)
	}
	for _, path := range []string{"", "/data/memory"} {
		spec := mcpServer(folderServer("a", &v1.TemporaryFolder{SizeMiB: 64, MountPath: path})).Object["spec"].(map[string]any)
		mount := path
		if mount == "" {
			mount = "/tmp"
		}
		tpl := map[string]any{"spec": map[string]any{
			"volumes":    []any{map[string]any{"name": "ambit-tmp", "emptyDir": map[string]any{"sizeLimit": "64Mi"}}},
			"containers": []any{map[string]any{"name": "mcp", "volumeMounts": []any{map[string]any{"name": "ambit-tmp", "mountPath": mount}}}},
		}}
		if !reflect.DeepEqual(spec["podTemplateSpec"], tpl) {
			t.Errorf("mountPath %q: %v", path, spec["podTemplateSpec"])
		}
		delete(spec, "podTemplateSpec")
		if !reflect.DeepEqual(spec, plain) {
			t.Errorf("the setting changed something else: %v", spec)
		}
	}
}

func TestTemporaryFolderValidation(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("tmp-folder-crd-%d", time.Now().UnixNano()) // unique, for -count=2
	namespace(t, ns)
	ctx := t.Context()
	n := 0
	create := func(spec v1.ServerSpec) (*v1.Server, error) {
		n++
		s := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "s" + strings.Repeat("x", n%5) + string(rune('a'+n%26)) + string(rune('a'+n/26)), Namespace: ns}, Spec: spec}
		return s, envClient.Create(ctx, s)
	}
	image := func(size int32, path string) v1.ServerSpec {
		return v1.ServerSpec{Image: digestImage, TemporaryFolder: &v1.TemporaryFolder{SizeMiB: size, MountPath: path}}
	}
	for _, path := range []string{"/tmp", "/data", "/app/data", "/var/tmp", "/var/lib/memory", "/home/node/.cache", "/runtime", "/etcetera", "/etcd-data", "/variable", "/var/running", "/var/runtime", "/usrdata", "/data/a..b",
		"/home/mcp", "/app/logs", "/.cache", "/var/lib/mcp/.local"} {
		if _, err := create(image(64, path)); err != nil {
			t.Errorf("%q refused: %v", path, err)
		}
	}
	s, err := create(image(1024, ""))
	if err != nil || s.Spec.TemporaryFolder.MountPath != "/tmp" {
		t.Errorf("default mount path: %v %+v", err, s.Spec.TemporaryFolder)
	}
	for _, path := range []string{"/", "tmp", "/tmp/", "//tmp", "/a//b", "/a b", "/a:b", "/tmp/..", "/data/../etc", "/./etc", "/.",
		"/bin", "/boot", "/dev", "/dev/shm", "/etc", "/etc/runconfig", "/lib", "/lib32", "/lib64", "/libx32", "/proc", "/run", "/run/secrets",
		"/sbin", "/sys", "/usr", "/usr/local/data", "/var", "/var/run", "/var/run/secrets", "/var/run/secrets/kubernetes.io", "/var/run/secrets/kubernetes.io/serviceaccount",
		"/var/run/secrets/kubernetes.io/serviceaccount/x", "/etc/runconfig/x", "/etc/toolhive", "/etc/x", "/" + strings.Repeat("a", 256)} {
		if _, err := create(image(64, path)); err == nil || !strings.Contains(err.Error(), "mountPath") {
			t.Errorf("%q: want a refusal of mountPath, got %v", path, err)
		}
	}
	for _, size := range []int32{-1, 0, 1025, 1 << 30} {
		if _, err := create(image(size, "/tmp")); err == nil || !strings.Contains(err.Error(), "sizeMiB") {
			t.Errorf("size %d: want a refusal, got %v", size, err)
		}
	}
	// The size is required: a typed object cannot leave it out, so the object is written by hand.
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": v1.GroupVersion.String(), "kind": "Server",
		"metadata": map[string]any{"name": "nosize", "namespace": ns},
		"spec":     map[string]any{"image": digestImage, "temporaryFolder": map[string]any{}}}}
	if err := envClient.Create(ctx, u); err == nil || !strings.Contains(err.Error(), "sizeMiB") {
		t.Errorf("no size: %v", err)
	}
	remote := v1.ServerSpec{URL: "https://mcp.example.com/mcp", Transport: "streamable-http", TemporaryFolder: &v1.TemporaryFolder{SizeMiB: 1}}
	if _, err := create(remote); err == nil || !strings.Contains(err.Error(), "a remote server (url) has none") {
		t.Errorf("a remote server with a folder: %v", err)
	}
	// A request cannot carry the setting: nobody would see it on the approval screen.
	q := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: "with-folder", Namespace: ns},
		Spec: v1.ServerRequestSpec{ServerName: "r", RequestedBy: "a@b.example", Server: image(1, "/tmp")}}
	if err := envClient.Create(ctx, q); err == nil || !strings.Contains(err.Error(), "a server request cannot ask for a temporaryFolder") {
		t.Errorf("a request with a folder: %v", err)
	}
}

// The chart's admission policy lets the controller set the pod template of the folder and no other pod setting. The
// controller's own server-side apply is used, also to take the folder away again.
func TestTemporaryFolderAdmission(t *testing.T) {
	needEnv(t)
	const ns = "ambit-system"
	rendered, err := exec.Command("helm", "template", "ambit", "../../charts/ambit", "-n", ns, "-f", "../../deploy/quickstart.yaml",
		"--show-only", "templates/workload-accounts.yaml").CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, rendered)
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Another test may have made the namespace.
	_ = envClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})
	binding := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "tmp-folder-writers", Namespace: ns},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "cluster-admin"},
		Subjects: []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "Group", Name: "system:serviceaccounts:" + ns}}}
	must(envClient.Create(ctx, binding))
	t.Cleanup(func() { _ = envClient.Delete(context.Background(), binding) })
	policies := 0
	for _, doc := range strings.Split(string(rendered), "\n---") {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(doc), &u.Object))
		if len(u.Object) == 0 || u.GetName() != "ambit-mcpserver-pod-settings" {
			continue
		}
		must(envClient.Create(ctx, &u))
		t.Cleanup(func() { _ = envClient.Delete(context.Background(), &u) })
		policies++
	}
	if policies != 2 {
		t.Fatalf("want the policy and its binding, got %d objects", policies)
	}
	as := func(account string) client.Client {
		c := rest.CopyConfig(envCfg.Config)
		c.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:" + ns + ":" + account,
			Groups: []string{"system:serviceaccounts", "system:serviceaccounts:" + ns, "system:authenticated"}}
		k, err := client.New(c, client.Options{Scheme: envScheme})
		must(err)
		return k
	}
	controller := as("ambit-controller")
	compiled := func(name string, f *v1.TemporaryFolder) *unstructured.Unstructured {
		s := folderServer(name, f)
		s.Namespace = ns
		o := mcpServer(s)
		o.SetOwnerReferences(nil)
		return o
	}
	apply := func(k client.Client, o *unstructured.Unstructured) error {
		return k.Patch(ctx, o, client.Apply, fieldOwner, client.ForceOwnership)
	}
	const msg = "may not set serviceAccount, podTemplateSpec or volumes on an MCPServer"
	refused := func(err error) bool { return err != nil && strings.Contains(err.Error(), msg) }
	// The policy reaches the admission plugin through an informer: wait until a write that must be refused is refused.
	deadline := time.Now().Add(60 * time.Second)
	for {
		probe := compiled("probe", nil)
		probe.Object["spec"].(map[string]any)["serviceAccount"] = "x"
		err := controller.Create(ctx, probe)
		if err == nil {
			must(envClient.Delete(ctx, probe))
		}
		// An earlier run of this test leaves its last (old) policy in the plugin for a moment: wait for the new one too.
		if refused(err) {
			folder := compiled("probe-folder", &v1.TemporaryFolder{SizeMiB: 1})
			if err = controller.Create(ctx, folder); err == nil {
				must(envClient.Delete(ctx, folder))
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the policy was not in force after 60 s: %v", err)
		}
		time.Sleep(250 * time.Millisecond)
	}

	for _, size := range []int32{1, 9, 64, 999, 1000, 1023, 1024} {
		if err := apply(controller, compiled("size", &v1.TemporaryFolder{SizeMiB: size})); err != nil {
			t.Errorf("the controller cannot set a folder of %d MiB: %v", size, err)
		}
	}
	must(apply(controller, compiled("folder", nil)))
	if err := apply(controller, compiled("folder", &v1.TemporaryFolder{SizeMiB: 64, MountPath: "/data"})); err != nil {
		t.Fatalf("the controller cannot add a folder: %v", err)
	}
	if err := apply(controller, compiled("folder", nil)); err != nil {
		t.Fatalf("the controller cannot take a folder away: %v", err)
	}
	got := compiled("folder", nil)
	must(envClient.Get(ctx, client.ObjectKeyFromObject(got), got))
	if tpl, ok := got.Object["spec"].(map[string]any)["podTemplateSpec"]; ok {
		t.Errorf("the pod template stayed: %v", tpl)
	}

	other := as("some-account")
	if err := apply(other, compiled("not-controller", &v1.TemporaryFolder{SizeMiB: 1})); !refused(err) {
		t.Errorf("another account of the namespace set the folder: %v", err)
	}
	for _, path := range append([]string{"/variable", "/etcd-data", "/var/tmp", "/var/running"}, serverWriteFolders...) {
		if err := apply(controller, compiled("ok-path", &v1.TemporaryFolder{SizeMiB: 1, MountPath: path})); err != nil {
			t.Errorf("path %q: %v", path, err)
		}
	}
	for what, change := range map[string]func(spec, pod, volume, container map[string]any){
		"host path": func(_, _, v, _ map[string]any) { delete(v, "emptyDir"); v["hostPath"] = map[string]any{"path": "/etc"} },
		"secret": func(_, _, v, _ map[string]any) {
			delete(v, "emptyDir")
			v["secret"] = map[string]any{"secretName": "x"}
		},
		"config map": func(_, _, v, _ map[string]any) { delete(v, "emptyDir"); v["configMap"] = map[string]any{"name": "x"} },
		"claim": func(_, _, v, _ map[string]any) {
			delete(v, "emptyDir")
			v["persistentVolumeClaim"] = map[string]any{"claimName": "x"}
		},
		"second source": func(_, _, v, _ map[string]any) { v["secret"] = map[string]any{"secretName": "x"} },
		"no size limit": func(_, _, v, _ map[string]any) { v["emptyDir"] = map[string]any{} },
		"too large":     func(_, _, v, _ map[string]any) { v["emptyDir"] = map[string]any{"sizeLimit": "1025Mi"} },
		"another unit":  func(_, _, v, _ map[string]any) { v["emptyDir"] = map[string]any{"sizeLimit": "1Ti"} },
		"memory medium": func(_, _, v, _ map[string]any) { v["emptyDir"].(map[string]any)["medium"] = "Memory" },
		"second volume": func(_, p, v, _ map[string]any) {
			p["volumes"] = []any{v, map[string]any{"name": "b", "emptyDir": map[string]any{}}}
		},
		"service account": func(_, p, _, _ map[string]any) { p["serviceAccountName"] = "ambit-console" },
		"host network":    func(_, p, _, _ map[string]any) { p["hostNetwork"] = true },
		"security context": func(_, _, _, c map[string]any) {
			c["securityContext"] = map[string]any{"readOnlyRootFilesystem": false}
		},
		"another image":       func(_, _, _, c map[string]any) { c["image"] = "example.com/x:1" },
		"second container":    func(_, p, _, c map[string]any) { p["containers"] = []any{c, map[string]any{"name": "b"}} },
		"sub path":            mountField("subPath", "x"),
		"sub path expression": mountField("subPathExpr", "$(HOSTNAME)"),
		"mount propagation":   mountField("mountPropagation", "Bidirectional"),
		"second mount": func(_, _, _, c map[string]any) {
			c["volumeMounts"] = append(c["volumeMounts"].([]any), map[string]any{"name": "ambit-tmp", "mountPath": "/b"})
		},
		"another volume name": func(_, _, v, c map[string]any) {
			v["name"] = "x"
			c["volumeMounts"].([]any)[0].(map[string]any)["name"] = "x"
		},
		"another container": func(_, _, _, c map[string]any) { c["name"] = "toolhive" },
		"init container":    func(_, p, _, _ map[string]any) { p["initContainers"] = []any{map[string]any{"name": "mcp"}} },
		"path /etc":         mountField("mountPath", "/etc/x"),
		"path /var/run":     mountField("mountPath", "/var/run/secrets/kubernetes.io/serviceaccount"),
		"path /var":         mountField("mountPath", "/var"),
		"path /":            mountField("mountPath", "/"),
		"path with ..":      mountField("mountPath", "/data/../etc"),
		"trailing slash":    mountField("mountPath", "/data/"),
		"double slash":      mountField("mountPath", "//data"),
		"volumes of ToolHive": func(s, _, _, _ map[string]any) {
			s["volumes"] = []any{map[string]any{"name": "v", "hostPath": "/etc", "mountPath": "/x"}}
		},
		"serviceAccount of ToolHive": func(s, _, _, _ map[string]any) { s["serviceAccount"] = "ambit-console" },
		"metadata of the pod": func(s, _, _, _ map[string]any) {
			s["podTemplateSpec"].(map[string]any)["metadata"] = map[string]any{"labels": map[string]any{"a": "b"}}
		},
	} {
		o := compiled("other-shape", &v1.TemporaryFolder{SizeMiB: 1})
		spec := o.Object["spec"].(map[string]any)
		pod := spec["podTemplateSpec"].(map[string]any)["spec"].(map[string]any)
		change(spec, pod, pod["volumes"].([]any)[0].(map[string]any), pod["containers"].([]any)[0].(map[string]any))
		if err := controller.Create(ctx, o); !refused(err) {
			t.Errorf("%s: want the policy's refusal, got %v", what, err)
			if err == nil {
				must(envClient.Delete(ctx, o))
			}
		}
	}

	// Incomplete shapes are refused with the policy's own message, not with an evaluation error.
	for i, tpl := range []map[string]any{
		{},
		{"spec": map[string]any{}},
		{"spec": map[string]any{"containers": []any{map[string]any{"name": "mcp"}}}},
		{"spec": map[string]any{"volumes": []any{map[string]any{"name": "ambit-tmp"}}}},
		{"spec": map[string]any{"volumes": []any{map[string]any{}}, "containers": []any{map[string]any{}}}},
		{"spec": map[string]any{"volumes": []any{map[string]any{"name": "ambit-tmp", "emptyDir": map[string]any{"sizeLimit": "1Mi"}}},
			"containers": []any{map[string]any{"name": "mcp", "volumeMounts": []any{map[string]any{"name": "ambit-tmp"}}}}}},
		{"metadata": map[string]any{}},
	} {
		o := compiled(fmt.Sprintf("incomplete-%d", i), nil)
		o.Object["spec"].(map[string]any)["podTemplateSpec"] = tpl
		if err := controller.Create(ctx, o); !refused(err) {
			t.Errorf("incomplete shape %d: %v", i, err)
		}
	}

	// During an upgrade from 0.9.0 the new controller can run against the old policy: a server without the setting is
	// written as before, and one with it waits.
	var policy unstructured.Unstructured
	policy.SetAPIVersion("admissionregistration.k8s.io/v1")
	policy.SetKind("ValidatingAdmissionPolicy")
	must(envClient.Get(ctx, client.ObjectKey{Name: "ambit-mcpserver-pod-settings"}, &policy))
	old := `!variables.ambitSA || (!object.?spec.?serviceAccount.hasValue() && !object.?spec.?podTemplateSpec.hasValue() && !object.?spec.?volumes.hasValue()) || ` +
		`(request.operation == "UPDATE" && object.?spec.?serviceAccount == oldObject.?spec.?serviceAccount && ` +
		`object.?spec.?podTemplateSpec == oldObject.?spec.?podTemplateSpec && object.?spec.?volumes == oldObject.?spec.?volumes)`
	policy.Object["spec"].(map[string]any)["validations"] = []any{map[string]any{"expression": old,
		"message": msg}}
	must(envClient.Update(ctx, &policy))
	deadline = time.Now().Add(60 * time.Second)
	for i := 0; ; i++ {
		err := controller.Create(ctx, compiled(fmt.Sprintf("old-%d", i), &v1.TemporaryFolder{SizeMiB: 1}))
		if refused(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the old policy was not in force after 60 s: %v", err)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if err := apply(controller, compiled("after-upgrade", nil)); err != nil {
		t.Errorf("a server without the setting under the old policy: %v", err)
	}
}

func mountField(key, value string) func(_, _, _, c map[string]any) {
	return func(_, _, _, c map[string]any) { c["volumeMounts"].([]any)[0].(map[string]any)[key] = value }
}
