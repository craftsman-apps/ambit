package controller

// The admission policy ambit-toolhive-workload-secrets (charts/ambit/templates/workload-accounts.yaml, policy 7) refuses the workloads
// that the ToolHive operator writes when they use a Secret of Ambit's own, whatever ToolHive object asked for it. These tests make a
// ToolHive upgrade that adds a property to the spec of a kind that makes pods, or a new kind, come with a new look at Secret
// references (a property that the operator turns into a secretKeyRef, envFrom, Secret volume or image pull Secret). The policy itself
// runs against a real API server in internal/console (TestAdmissionToolHiveWorkloadsMayNotUseAmbitSecrets).

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// Review these for Secret references before you update the list.
var reviewedPodKindSpecFields = map[string][]string{
	"MCPServer": {
		"args", "audit", "authServerRef", "authzConfig", "authzConfigRef", "backendReplicas", "endpointPrefix", "env", "externalAuthConfigRef",
		"groupRef", "image", "instructions", "maxRequestBodySize", "mcpPort", "oidcConfigRef", "permissionProfile", "podTemplateSpec",
		"proxyMode", "proxyPort", "proxyReadTimeout", "rateLimiting", "replicas", "resourceOverrides", "resources", "secrets",
		"serviceAccount", "sessionAffinity", "sessionStorage", "telemetryConfigRef", "toolConfigRef", "transport", "trustProxyHeaders",
		"volumes", "webhookConfigRef",
	},
	"VirtualMCPServer": {
		"authServerConfig", "authServerUpstreamFilter", "config", "embeddingServerRef", "groupRef", "imagePullSecrets", "incomingAuth",
		"instructions", "outgoingAuth", "passthroughHeaders", "podTemplateSpec", "replicas", "serviceAccount", "serviceType",
		"sessionAffinity", "sessionStorage", "telemetryConfigRef",
	},
	"MCPRemoteProxy": {
		"allowPrivateEndpoint", "audit", "authServerRef", "authzConfig", "authzConfigRef", "endpointPrefix", "externalAuthConfigRef",
		"groupRef", "headerForward", "instructions", "oidcConfigRef", "podTemplateSpec", "proxyPort", "remoteUrl", "replicas",
		"resourceOverrides", "resources", "serviceAccount", "sessionAffinity", "sessionStorage", "telemetryConfigRef", "toolConfigRef",
		"transport", "trustProxyHeaders",
	},
	"MCPRegistry": {"configYAML", "displayName", "imagePullSecrets", "pgpassSecretRef", "podTemplateSpec", "volumeMounts", "volumes"},
	"EmbeddingServer": {
		"args", "env", "hfTokenSecretRef", "image", "imagePullPolicy", "model", "modelCache", "podTemplateSpec", "port", "replicas",
		"resourceOverrides", "resources",
	},
}

// Review these for Secret references before you update the list. The kinds in ToolHive's CRDs: the first five make pods; the others
// make none (reviewed in ToolHive 0.79.1).
var reviewedToolHiveKinds = []string{
	"MCPServer", "VirtualMCPServer", "MCPRemoteProxy", "MCPRegistry", "EmbeddingServer",
	"MCPAuthzConfig", "MCPExternalAuthConfig", "MCPGroup", "MCPOIDCConfig", "MCPServerEntry", "MCPTelemetryConfig", "MCPToolConfig",
	"MCPWebhookConfig", "VirtualMCPCompositeToolDefinition",
}

// Review these for Secret references before you update the list. These are the properties anywhere in the MCPServer spec whose
// name has "secret" in it or ends in "Ref" (the affinity of the proxy Deployment is Kubernetes' own type and not scanned). The
// policy refuses all of them except spec.secrets (the way that Ambit gives an MCP server a Secret key; policies 5 and 6 limit it)
// and spec.authzConfigRef, spec.groupRef and spec.toolConfigRef (objects that name no Secret in ToolHive 0.79.1).
var reviewedMCPServerSecretFields = []string{
	"spec.authServerRef",
	"spec.authzConfigRef",
	"spec.externalAuthConfigRef",
	"spec.groupRef",
	"spec.oidcConfigRef",
	"spec.resourceOverrides.proxyDeployment.imagePullSecrets",
	"spec.secrets",
	"spec.sessionStorage.passwordRef",
	"spec.sessionStorage.tls.caCertSecretRef",
	"spec.telemetryConfigRef",
	"spec.toolConfigRef",
	"spec.webhookConfigRef",
}

func toolhiveCRDs(t *testing.T) map[string]map[string]any {
	t.Helper()
	files, _ := filepath.Glob("../../deploy/crds/toolhive-crds-*.yaml")
	if len(files) != 1 {
		t.Fatalf("want exactly one deploy/crds/toolhive-crds-<version>.yaml, got %v", files)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, doc := range strings.Split(string(raw), "\n---") {
		var u unstructured.Unstructured
		if err := yaml.Unmarshal([]byte(doc), &u.Object); err != nil || u.GetKind() != "CustomResourceDefinition" {
			continue
		}
		kind, _, _ := unstructured.NestedString(u.Object, "spec", "names", "kind")
		out[kind] = u.Object
	}
	return out
}

func TestToolHiveCRDsHaveOnlyReviewedKinds(t *testing.T) {
	var got []string
	for kind := range toolhiveCRDs(t) {
		got = append(got, kind)
	}
	want := append([]string(nil), reviewedToolHiveKinds...)
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the ToolHive CRDs define %v, the reviewed kinds are %v: read what the operator makes for the new or removed kind. If it makes a "+
			"workload, or gives the account of the workload access to Secrets (a Role the operator writes), add it to reviewedPodKindSpecFields here and check policies 7 and 8 in charts/ambit/templates/workload-accounts.yaml; then update the list", got, want)
	}
}

func TestPodKindsHaveOnlyReviewedSpecFields(t *testing.T) {
	crds := toolhiveCRDs(t)
	for kind, reviewed := range reviewedPodKindSpecFields {
		versions, _, _ := unstructured.NestedSlice(crds[kind], "spec", "versions")
		if len(versions) == 0 {
			t.Fatalf("no CRD for %s", kind)
		}
		for _, v := range versions {
			m := v.(map[string]any)
			props, found, _ := unstructured.NestedMap(m, "schema", "openAPIV3Schema", "properties", "spec", "properties")
			if !found {
				t.Fatalf("%s %v has no spec schema", kind, m["name"])
			}
			var got []string
			for name := range props {
				got = append(got, name)
			}
			want := append([]string(nil), reviewed...)
			sort.Strings(got)
			sort.Strings(want)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("spec of %s %v has the properties %v, the reviewed list is %v: a ToolHive upgrade added or removed a property. "+
					"Read what the operator does with it; if it ends as a reference to a Secret (secretKeyRef, envFrom, a Secret volume, an image pull "+
					"Secret) in a workload or service account, or gives the account of the workload access to Secrets (a Role the operator writes), check that policy 7 (ambit-toolhive-workload-secrets in "+
					"charts/ambit/templates/workload-accounts.yaml) sees it; then update the list here", kind, m["name"], got, want)
			}
		}
	}
}

// specSchemas returns the spec schema of every version of the CRD.
func specSchemas(t *testing.T, crd map[string]any) map[string]map[string]any {
	t.Helper()
	versions, _, _ := unstructured.NestedSlice(crd, "spec", "versions")
	out := map[string]map[string]any{}
	for _, v := range versions {
		m := v.(map[string]any)
		s, found, _ := unstructured.NestedMap(m, "schema", "openAPIV3Schema", "properties", "spec")
		if !found {
			t.Fatalf("version %v has no spec schema", m["name"])
		}
		out[m["name"].(string)] = s
	}
	return out
}

func TestMCPServerSecretFieldsAreReviewed(t *testing.T) {
	re := regexp.MustCompile(`(?i:secret)|Ref$`)
	crd := toolhiveCRDs(t)["MCPServer"]
	for version, spec := range specSchemas(t, crd) {
		var got []string
		var walk func(s map[string]any, path string)
		walk = func(s map[string]any, path string) {
			props, _ := s["properties"].(map[string]any)
			for name, p := range props {
				if path == "spec.resourceOverrides.proxyDeployment" && name == "affinity" {
					continue
				}
				child := path + "." + name
				if re.MatchString(name) {
					got = append(got, child)
				}
				walk(p.(map[string]any), child)
			}
			if items, ok := s["items"].(map[string]any); ok {
				walk(items, path+"[]")
			}
			if extra, ok := s["additionalProperties"].(map[string]any); ok {
				walk(extra, path+"{}")
			}
		}
		walk(spec, "spec")
		sort.Strings(got)
		want := append([]string(nil), reviewedMCPServerSecretFields...)
		sort.Strings(want)
		// Paths below a reference (spec.secrets[].key, the name and key of a ref) are part of the reference.
		var top []string
		for _, p := range got {
			covered := false
			for _, w := range want {
				if strings.HasPrefix(p, w+".") || strings.HasPrefix(p, w+"[]") {
					covered = true
				}
			}
			if !covered {
				top = append(top, p)
			}
		}
		if !reflect.DeepEqual(top, want) {
			t.Fatalf("MCPServer %s has the Secret-like properties %v, the reviewed list is %v: review the difference for Secret references "+
				"(policy 8 in charts/ambit/templates/workload-accounts.yaml), then update the list here", version, top, want)
		}
	}
}

// The MCPServer that the controller writes sets none of the fields that policy 8 refuses (and no ToolHive object of another kind).
func TestControllerSetsNoSecretReferenceField(t *testing.T) {
	refused := []string{
		"sessionStorage", "oidcConfigRef", "externalAuthConfigRef", "authServerRef", "webhookConfigRef", "telemetryConfigRef",
	}
	var all []v1.Server
	for _, transport := range []string{"", "stdio", "streamable-http", "sse"} {
		s := server("all-"+transport, transport)
		s.Spec.Env = []v1.ServerEnv{{Name: "MODE", Value: "x"}, {Name: "TOKEN", SecretKeyRef: &v1.SecretKeyRef{Name: "s", Key: "k"}}}
		s.Spec.Args = []string{"--x"}
		s.Spec.MCPPort = 9000
		all = append(all, s)
		front := s
		front.Name += "-front"
		front.Spec.FrontDoor = &v1.ServerFrontDoor{Enabled: true, AcceptUnmaskedServerMessages: true}
		all = append(all, front)
	}
	for _, o := range Compile(nil, all, nil, route).Objects {
		if o.GetAPIVersion() != "toolhive.stacklok.dev/v1beta1" {
			continue
		}
		if o.GetKind() != "MCPServer" {
			t.Fatalf("the controller makes %s %s: policy 8 refuses the ToolHive kinds that Ambit does not use", o.GetKind(), o.GetName())
		}
		spec, _, _ := unstructured.NestedMap(o.Object, "spec")
		for _, f := range refused {
			if _, found := spec[f]; found {
				t.Fatalf("MCPServer %s sets spec.%s, which policy 8 refuses", o.GetName(), f)
			}
		}
		if _, found, _ := unstructured.NestedFieldNoCopy(spec, "resourceOverrides", "proxyDeployment", "imagePullSecrets"); found {
			t.Fatalf("MCPServer %s sets spec.resourceOverrides.proxyDeployment.imagePullSecrets, which policy 8 refuses", o.GetName())
		}
		// What the controller does set, listed: a new field is a new look at Secret references.
		for f := range spec {
			switch f {
			case "image", "transport", "proxyPort", "mcpPort", "env", "secrets", "args", "resourceOverrides":
			default:
				t.Fatalf("MCPServer %s sets spec.%s: review it for Secret references and policy 8, then add it here", o.GetName(), f)
			}
		}
	}
}
