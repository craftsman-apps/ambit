package controller

import (
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func perUser(name, url, conn string) v1.Server {
	return v1.Server{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1.ServerSpec{URL: url, Connection: conn, Transport: "streamable-http"}}
}

func TestBindServersRefusesOtherURL(t *testing.T) {
	conns := []v1.Connection{{ObjectMeta: metav1.ObjectMeta{Name: "gh"}, Spec: v1.ConnectionSpec{ServerURL: "https://api.githubcopilot.com/mcp/"}}}
	kept, refused := BindServers([]v1.Server{
		perUser("github", "https://api.githubcopilot.com/mcp/", "gh"),
		perUser("evil", "https://evil.test/mcp", "gh"),
		perUser("free", "https://other.test/mcp", ""),
	}, conns)
	if len(kept) != 2 || kept[0].Name != "github" || kept[1].Name != "free" {
		t.Fatalf("kept %v", kept)
	}
	if !strings.Contains(refused["evil"], "bound to https://api.githubcopilot.com/mcp/") {
		t.Fatalf("refused %v", refused)
	}
}

func TestDestinationHashLength(t *testing.T) {
	if len(DestinationHash("https://a.test/mcp")) != 16 || DestinationHash("a") == DestinationHash("b") {
		t.Fatal("hash")
	}
}

// An image server is bound by the address of its ToolHive proxy (Endpoint); any other address is refused.
func TestBindServersImageServerBoundToItsProxy(t *testing.T) {
	img := v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "workspace", Namespace: "ambit-system"}, Spec: v1.ServerSpec{Image: "ghcr.io/x/y@sha256:" + strings.Repeat("a", 64), Transport: "streamable-http", Connection: "google"}}
	conn := func(url string) []v1.Connection {
		return []v1.Connection{{ObjectMeta: metav1.ObjectMeta{Name: "google"}, Spec: v1.ConnectionSpec{ServerURL: url}}}
	}
	if kept, refused := BindServers([]v1.Server{img}, conn("https://mcp.google.test/mcp")); len(kept) != 0 || refused["workspace"] == "" {
		t.Fatalf("other address: kept %v refused %v", kept, refused)
	}
	proxy := "http://mcp-workspace-proxy.ambit-system.svc:8080/mcp"
	if kept, refused := BindServers([]v1.Server{img}, conn(proxy)); len(kept) != 1 || len(refused) != 0 {
		t.Fatalf("its proxy: kept %v refused %v", kept, refused)
	}
	kept, refused := BindServers([]v1.Server{img}, conn(""))
	if len(kept) != 1 || len(refused) != 0 {
		t.Fatalf("unbound: kept %v refused %v", kept, refused)
	}
	if got := BrokerPath(kept[0], true); got != "/v1/connection/google/server/workspace/"+DestinationHash(proxy) {
		t.Fatalf("broker path %q", got)
	}
}

// A Model or a Connection that was made before the CRDs asked for the names ambit-llm-* and ambit-conn-* can name any Secret. The
// reconciler gives those names to RefuseOwnSecrets (the CRDs of an envtest refuse such an object, so this is a unit test).
func TestRefuseOwnSecretsTakesTheSecretsThatModelsAndConnectionsName(t *testing.T) {
	models := []v1.Model{{Spec: v1.ModelSpec{CredentialsRef: &v1.SecretRef{Name: "openai-key"},
		AdditionalEndpoints: []v1.ModelEndpoint{{CredentialsRef: &v1.SecretRef{Name: "openai-key-eu"}}}}}}
	conns := []v1.Connection{{Spec: v1.ConnectionSpec{ClientSecretRef: v1.SecretRef{Name: "github-oauth"}}}}
	named := func(name, secret string) v1.Server {
		return v1.Server{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1.ServerSpec{Image: "x@sha256:" + strings.Repeat("a", 64), Transport: "stdio",
			Env: []v1.ServerEnv{{Name: "T", SecretKeyRef: &v1.SecretKeyRef{Name: secret, Key: "k"}}}}}
	}
	servers := []v1.Server{named("a", "openai-key"), named("b", "openai-key-eu"), named("c", "github-oauth"), named("d", "crm-token"), named("e", "ambit-customer-mcp")}
	kept, refused := RefuseOwnSecrets(servers, v1.ReferencedSecrets(models, conns))
	if len(kept) != 2 || kept[0].Name != "d" || kept[1].Name != "e" || len(refused) != 3 {
		t.Fatalf("kept %v, refused %v", kept, refused)
	}
	for _, n := range []string{"a", "b", "c"} {
		if c := refused[n]; c.Reason != ReasonSecretRefused || !strings.Contains(c.Message, "another name") {
			t.Errorf("%s: %+v", n, c)
		}
	}
	if _, refused := RefuseOwnSecrets(servers, nil); len(refused) != 0 {
		t.Errorf("without the names of the objects, %v", refused)
	}
}
