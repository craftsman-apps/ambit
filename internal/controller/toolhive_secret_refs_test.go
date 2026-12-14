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
	"sort"
	"strings"
	"testing"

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
			"workload, add it to reviewedPodKindSpecFields here; then update the list", got, want)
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
					"Secret) in a workload or service account, check that policy 7 (ambit-toolhive-workload-secrets in "+
					"charts/ambit/templates/workload-accounts.yaml) sees it; then update the list here", kind, m["name"], got, want)
			}
		}
	}
}
