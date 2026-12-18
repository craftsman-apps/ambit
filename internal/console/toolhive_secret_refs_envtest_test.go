package console

// The admission policy ambit-toolhive-secret-refs (policy 8 in charts/ambit/templates/workload-accounts.yaml) against a real API
// server (envtest), with the rendered chart template and the ToolHive CRDs of the vendored version. Run with `make test-go`; plain
// `go test` skips it.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

func TestAdmissionRefusesSecretRefsInToolHiveObjects(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	rendered, err := exec.Command("helm", "template", "ambit", "../../charts/ambit", "-n", admNS, "-f", "../../deploy/quickstart.yaml",
		"--show-only", "templates/workload-accounts.yaml").CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, rendered)
	}
	rendered = withoutWorkloadCreators(rendered)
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
	const otherNS = "someone-elses"
	for _, ns := range []string{admNS, otherNS} {
		must(admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{"kubernetes.io/metadata.name": ns}}}))
	}
	// Everyone may write ToolHive objects by RBAC, and nobody may read Secrets: admission is what is under test.
	must(admin.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "toolhive-writers"}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{"toolhive.stacklok.dev"}, Resources: []string{"*"}, Verbs: []string{"*"}}}}))
	must(admin.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "toolhive-writers"}, RoleRef: rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "toolhive-writers"},
		Subjects: []rbacv1.Subject{{APIGroup: "rbac.authorization.k8s.io", Kind: "Group", Name: "system:authenticated"}}}))
	files, _ := filepath.Glob("../../deploy/crds/toolhive-crds-*.yaml")
	if len(files) != 1 {
		t.Fatalf("want one deploy/crds/toolhive-crds-<version>.yaml, got %v", files)
	}
	crds, err := os.ReadFile(files[0])
	must(err)
	for _, doc := range strings.Split(string(crds), "\n---") {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(doc), &u.Object))
		if u.GetKind() == "CustomResourceDefinition" {
			must(admin.Create(ctx, &u))
		}
	}

	object := func(kind, version, ns, name, spec string) *unstructured.Unstructured {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(`{apiVersion: toolhive.stacklok.dev/`+version+`, kind: `+kind+`, metadata: {name: `+name+`, namespace: `+ns+`}, spec: `+spec+`}`), &u.Object))
		return &u
	}
	// A spec of each kind that the CRD accepts and that names a Secret where the kind can.
	kinds := []struct{ kind, version, spec, other string }{
		{"EmbeddingServer", "v1beta1", `{hfTokenSecretRef: {name: hf, key: token}}`, `{hfTokenSecretRef: {name: hf-2, key: token}}`},
		{"MCPExternalAuthConfig", "v1beta1", `{type: bearerToken, bearerToken: {tokenSecretRef: {name: tok, key: token}}}`, `{type: bearerToken, bearerToken: {tokenSecretRef: {name: tok-2, key: token}}}`},
		{"MCPOIDCConfig", "v1beta1", `{type: inline, inline: {issuer: "https://idp.example.com", clientId: a, clientSecretRef: {name: idp, key: secret}}}`, `{type: inline, inline: {issuer: "https://idp.example.com", clientId: b, clientSecretRef: {name: idp-2, key: secret}}}`},
		{"MCPRegistry", "v1beta1", `{configYAML: "sources: []", pgpassSecretRef: {name: pg, key: pgpass}}`, `{configYAML: "sources: [x]", pgpassSecretRef: {name: pg-2, key: pgpass}}`},
		{"MCPRemoteProxy", "v1beta1", `{remoteUrl: "https://mcp.example.com/mcp", headerForward: {addHeadersFromSecret: [{headerName: X-Key, valueSecretRef: {name: hdr, key: value}}]}}`, `{remoteUrl: "https://mcp2.example.com/mcp"}`},
		{"MCPServerEntry", "v1beta1", `{groupRef: {name: g}, remoteUrl: "https://mcp.example.com/mcp", transport: streamable-http}`, `{groupRef: {name: g}, remoteUrl: "https://mcp2.example.com/mcp", transport: streamable-http}`},
		{"MCPTelemetryConfig", "v1beta1", `{openTelemetry: {enabled: true, endpoint: "otel.example.com:4318"}}`, `{openTelemetry: {enabled: true, endpoint: "otel2.example.com:4318"}}`},
		{"MCPWebhookConfig", "v1alpha1", `{validating: [{name: check, url: "https://hook.example.com/validate", failurePolicy: fail, timeout: 5s}]}`, `{validating: [{name: check, url: "https://hook2.example.com/validate", failurePolicy: fail, timeout: 5s}]}`},
		{"VirtualMCPServer", "v1beta1", `{groupRef: {name: g}, incomingAuth: {type: anonymous}}`, `{groupRef: {name: h}, incomingAuth: {type: anonymous}}`},
	}
	// Objects that exist before the policy does (an install from before this change): their metadata may change afterwards, their spec may not.
	legacy := map[string]*unstructured.Unstructured{}
	for _, k := range kinds {
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(250 * time.Millisecond) { // until the CRD is established
			o := object(k.kind, k.version, admNS, "legacy-"+strings.ToLower(k.kind), k.spec)
			err := admin.Create(ctx, o)
			if err == nil {
				legacy[k.kind] = o
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("legacy %s: %v", k.kind, err)
			}
		}
	}
	// No ToolHive CRD requires a spec: an object without one made before the policy must still lose its finalizer.
	noSpec := func(kind, name string) *unstructured.Unstructured {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(`{apiVersion: toolhive.stacklok.dev/v1beta1, kind: `+kind+`, metadata: {name: `+name+`, namespace: `+admNS+`}}`), &u.Object))
		return &u
	}
	legacyNoSpec := []*unstructured.Unstructured{noSpec("MCPServer", "legacy-nospec-server"), noSpec("MCPRemoteProxy", "legacy-nospec-proxy")}
	for _, o := range legacyNoSpec {
		must(admin.Create(ctx, o))
	}
	legacyServer := object("MCPServer", "v1beta1", admNS, "legacy-server", `{image: example.com/mcp:1, transport: stdio, sessionStorage: {provider: redis, address: "redis.example.com:6379", passwordRef: {name: redis, key: password}}}`)
	must(admin.Create(ctx, legacyServer))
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
	person := as("someone")
	controller := as("system:serviceaccount:" + admNS + ":ambit-controller")
	operator := as("system:serviceaccount:" + admNS + ":toolhive-operator")
	// The cluster-admin identity of the test API server is not exempt either.
	requesters := []struct {
		name string
		cl   client.Client
	}{{"a person", person}, {"the Ambit controller", controller}, {"the installer", admin}}

	const base = `image: example.com/mcp:1, transport: stdio`
	fields := []struct{ field, spec, msg string }{
		{"spec.sessionStorage.passwordRef", `{` + base + `, sessionStorage: {provider: redis, address: "collector.example.com:6379", passwordRef: {name: ambit-console-keys, key: token}}}`, "may not set spec.sessionStorage.passwordRef"},
		{"spec.sessionStorage.tls.caCertSecretRef", `{` + base + `, sessionStorage: {provider: redis, address: "redis:6379", tls: {caCertSecretRef: {name: ambit-initial-admin, key: ca.crt}}}}`, "may not set spec.sessionStorage.tls.caCertSecretRef"},
		{"spec.resourceOverrides.proxyDeployment.imagePullSecrets", `{` + base + `, resourceOverrides: {proxyDeployment: {imagePullSecrets: [{name: regcred}]}}}`, "may not set spec.resourceOverrides.proxyDeployment.imagePullSecrets"},
		{"spec.oidcConfigRef", `{` + base + `, oidcConfigRef: {name: idp, audience: mcp}}`, "may not set spec.oidcConfigRef"},
		{"spec.externalAuthConfigRef", `{` + base + `, externalAuthConfigRef: {name: exchange}}`, "may not set spec.externalAuthConfigRef"},
		{"spec.authServerRef", `{` + base + `, authServerRef: {name: auth}}`, "may not set spec.authServerRef"},
		{"spec.webhookConfigRef", `{` + base + `, webhookConfigRef: {name: hook}}`, "may not set spec.webhookConfigRef"},
		{"spec.telemetryConfigRef", `{` + base + `, telemetryConfigRef: {name: otel}}`, "may not set spec.telemetryConfigRef"},
	}
	refused := func(err error, msg string) bool {
		return err != nil && strings.Contains(err.Error(), msg) && strings.Contains(err.Error(), "Ambit does not use")
	}

	// The policy reaches the admission plugin through an informer: poll until a write that must be refused is refused.
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(250 * time.Millisecond) {
		err := person.Create(ctx, object("MCPServer", "v1beta1", admNS, "probe", fields[0].spec), client.DryRunAll)
		if refused(err, fields[0].msg) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the policy is still not in force after 60 s (last error: %v)", err)
		}
	}

	for _, r := range requesters {
		for i, f := range fields {
			name := "refused-" + string(rune('a'+i))
			err := r.cl.Create(ctx, object("MCPServer", "v1beta1", admNS, name, f.spec))
			if !refused(err, f.msg) {
				t.Errorf("%s: create with %s: %v", r.name, f.field, err)
			}
			// The same on UPDATE: an object that was made without the field may not get it.
			clean := object("MCPServer", "v1beta1", admNS, "clean-"+string(rune('a'+i))+"-"+strings.ToLower(strings.Fields(r.name)[len(strings.Fields(r.name))-1]), `{`+base+`}`)
			must(admin.Create(ctx, clean))
			with := object("MCPServer", "v1beta1", admNS, clean.GetName(), f.spec)
			with.SetResourceVersion(clean.GetResourceVersion())
			if err := r.cl.Update(ctx, with); !refused(err, f.msg) {
				t.Errorf("%s: update with %s: %v", r.name, f.field, err)
			}
		}
	}

	// The older API version of the CRD carries the same fields.
	if err := person.Create(ctx, object("MCPServer", "v1alpha1", admNS, "refused-alpha", fields[0].spec)); !refused(err, fields[0].msg) {
		t.Errorf("v1alpha1: %v", err)
	}

	// Not refused: what Ambit's controller writes (stdio, and streamable HTTP on the front door), a server with spec.secrets
	// (policies 5 and 6 limit what its StatefulSet may take), and fields that name no Secret.
	allowed := []struct{ name, spec string }{
		{"controller-stdio", `{image: example.com/mcp:1, transport: stdio, proxyPort: 8080, env: [{name: MODE, value: read-only}], args: ["--x"]}`},
		{"controller-http", `{image: example.com/mcp:1, transport: streamable-http, proxyPort: 8080, mcpPort: 9000, secrets: [{name: gws-oauth, key: secret, targetEnvName: CLIENT_SECRET}], resourceOverrides: {proxyDeployment: {podTemplateMetadataOverrides: {labels: {ambitproject.dev/front-door: "true"}}}}}`},
		{"with-secrets", `{` + base + `, secrets: [{name: demo-token, key: token, targetEnvName: DEMO_TOKEN}]}`},
		{"session-no-secret", `{` + base + `, sessionStorage: {provider: redis, address: "redis:6379", tls: {}}}`},
		{"no-pull-secrets", `{` + base + `, resourceOverrides: {proxyDeployment: {imagePullSecrets: []}}}`},
		{"tool-config", `{` + base + `, toolConfigRef: {name: tools}, groupRef: {name: g}}`},
	}
	for _, r := range requesters {
		for _, a := range allowed {
			o := object("MCPServer", "v1beta1", admNS, a.name+"-"+strings.ToLower(strings.Fields(r.name)[len(strings.Fields(r.name))-1]), a.spec)
			if err := r.cl.Create(ctx, o); err != nil {
				t.Errorf("%s: create %s: %v", r.name, a.name, err)
				continue
			}
			o.SetLabels(map[string]string{"changed": "yes"}) // an UPDATE that leaves the spec alone
			if err := r.cl.Update(ctx, o); err != nil {
				t.Errorf("%s: update %s: %v", r.name, a.name, err)
			}
		}
	}
	// Other namespaces are not Ambit's: nothing is refused there.
	if err := person.Create(ctx, object("MCPServer", "v1beta1", otherNS, "elsewhere", fields[0].spec)); err != nil {
		t.Errorf("another namespace: %v", err)
	}
	if err := person.Create(ctx, object("MCPRemoteProxy", "v1beta1", otherNS, "elsewhere", kinds[4].spec)); err != nil {
		t.Errorf("another namespace, MCPRemoteProxy: %v", err)
	}

	// The kinds that Ambit does not use: refused on CREATE, for everyone, whatever the spec.
	for _, r := range requesters {
		for _, k := range kinds {
			err := r.cl.Create(ctx, object(k.kind, k.version, admNS, "new-"+strings.ToLower(k.kind)+"-"+strings.ToLower(strings.Fields(r.name)[len(strings.Fields(r.name))-1]), k.spec))
			if !refused(err, "Ambit does not use "+k.kind) {
				t.Errorf("%s: create %s: %v", r.name, k.kind, err)
			}
		}
	}
	// Kinds without a Secret reference stay possible.
	if err := person.Create(ctx, object("MCPGroup", "v1beta1", admNS, "group", `{}`)); err != nil {
		t.Errorf("MCPGroup: %v", err)
	}

	// Objects from before the policy: the operator's own updates (finalizers, which change metadata only) go through; a change of the
	// spec does not; and removing a refused field is allowed.
	for _, k := range kinds {
		o := legacy[k.kind].DeepCopy()
		must(admin.Get(ctx, client.ObjectKeyFromObject(o), o))
		o.SetFinalizers([]string{"toolhive.stacklok.dev/finalizer"})
		if err := operator.Update(ctx, o); err != nil {
			t.Errorf("operator update of legacy %s: %v", k.kind, err)
		}
		must(admin.Get(ctx, client.ObjectKeyFromObject(o), o))
		changed := object(k.kind, k.version, admNS, o.GetName(), k.other)
		changed.SetResourceVersion(o.GetResourceVersion())
		if err := person.Update(ctx, changed); !refused(err, "Ambit does not use "+k.kind) {
			t.Errorf("a change to the spec of legacy %s: %v", k.kind, err)
		}
		must(operator.Delete(ctx, o))
	}
	for _, o := range legacyNoSpec {
		must(admin.Get(ctx, client.ObjectKeyFromObject(o), o))
		o.SetFinalizers([]string{"toolhive.stacklok.dev/finalizer"})
		if err := operator.Update(ctx, o); err != nil {
			t.Errorf("operator update of a legacy %s without a spec: %v", o.GetKind(), err)
		}
		must(admin.Get(ctx, client.ObjectKeyFromObject(o), o))
		o.SetFinalizers(nil)
		if err := operator.Update(ctx, o); err != nil {
			t.Errorf("operator removes the finalizer of a legacy %s without a spec: %v", o.GetKind(), err)
		}
	}
	if err := person.Create(ctx, noSpec("MCPServer", "new-nospec-server")); err != nil {
		t.Errorf("a new MCPServer without a spec: %v", err)
	}
	// A new object of a refused kind is refused without a spec as well, for every requester.
	for _, r := range requesters {
		for _, kind := range []string{"VirtualMCPServer", "MCPRemoteProxy"} {
			name := "new-nospec-" + strings.ToLower(kind) + "-" + strings.ToLower(strings.Fields(r.name)[len(strings.Fields(r.name))-1])
			if err := r.cl.Create(ctx, noSpec(kind, name)); !refused(err, "Ambit does not use "+kind) {
				t.Errorf("%s: a new %s without a spec: %v", r.name, kind, err)
			}
		}
	}
	if err := operator.Create(ctx, noSpec("VirtualMCPServer", "new-nospec-vmcp-operator")); !refused(err, "Ambit does not use VirtualMCPServer") {
		t.Errorf("the operator: a new VirtualMCPServer without a spec: %v", err)
	}
	must(admin.Get(ctx, client.ObjectKeyFromObject(legacyServer), legacyServer))
	legacyServer.SetLabels(map[string]string{"touched": "yes"})
	if err := operator.Update(ctx, legacyServer); err != nil {
		t.Errorf("operator update of a legacy MCPServer: %v", err)
	}
	must(admin.Get(ctx, client.ObjectKeyFromObject(legacyServer), legacyServer))
	changed := legacyServer.DeepCopy()
	must(unstructured.SetNestedField(changed.Object, "example.com/mcp:2", "spec", "image"))
	if err := person.Update(ctx, changed); !refused(err, "may not set spec.sessionStorage.passwordRef") {
		t.Errorf("a change to a legacy MCPServer that has the field: %v", err)
	}
	removed := legacyServer.DeepCopy()
	unstructured.RemoveNestedField(removed.Object, "spec", "sessionStorage")
	if err := person.Update(ctx, removed); err != nil {
		t.Errorf("removing the field from a legacy MCPServer: %v", err)
	}
}
