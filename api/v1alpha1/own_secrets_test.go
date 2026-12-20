package v1alpha1

import "testing"

func TestOwnSecretRefused(t *testing.T) {
	configured := []string{"acme-hydra-system", "acme-clickhouse-password"}
	for _, name := range []string{
		"ambit-console-keys", "ambit-initial-admin", "ambit-clickhouse", "ambit-valkey", "ambit-otel-collector-token", "ambit-otel-collector-clickhouse", "ambit-router-credentials", "ambit-dex-config", "kgateway-xds-cert", "ambit-session-key", "ambit-public-session-key",
		"ambit-capture-ca-key", "ambit-capture-client", "ambit-capture-keys-w1a2b3", "ambit-capture-tls", "ambit-capture-clickhouse",
		"ambit-conn-github", "ambit-llm-openrouter", "ambit-key-3f9a", "ambit-key-owner-ab12", "ambit-sso-okta",
		"sh.helm.release.v1.ambit.v3", "acme-hydra-system", "acme-clickhouse-password",
	} {
		if !OwnSecretRefused(name, configured) {
			t.Errorf("%q is one of Ambit's own Secrets and is not refused", name)
		}
	}
	for _, name := range []string{"ambit-customer-mcp", "crm-token", "github-pat", "ambit", "my-ambit-capture-x", "acme-hydra-system2"} {
		if OwnSecretRefused(name, configured) {
			t.Errorf("%q is a normal MCP Secret and is refused", name)
		}
	}
	if OwnSecretRefused("acme-hydra-system", nil) {
		t.Error("a name from the values is refused without the values")
	}
}

func TestServerOwnSecret(t *testing.T) {
	spec := ServerSpec{Env: []ServerEnv{
		{Name: "LOG", Value: "ambit-console-keys"}, // a value, not a Secret
		{Name: "TOKEN", SecretKeyRef: &SecretKeyRef{Name: "crm-token", Key: "t"}},
		{Name: "KEY", SecretKeyRef: &SecretKeyRef{Name: "ambit-console-keys", Key: "signing"}},
	}}
	if v, s, ok := ServerOwnSecret(spec, nil); !ok || v != "KEY" || s != "ambit-console-keys" {
		t.Fatalf("got %q %q %v", v, s, ok)
	}
	spec.Env = spec.Env[:2]
	if _, _, ok := ServerOwnSecret(spec, nil); ok {
		t.Fatal("a normal Secret is refused")
	}
}

func TestParseOwnSecrets(t *testing.T) {
	if got := ParseOwnSecrets(" a,b,,c , "); len(got) != 3 || got[0] != "a" || got[2] != "c" {
		t.Fatalf("got %q", got)
	}
	if got := ParseOwnSecrets(""); len(got) != 0 {
		t.Fatalf("got %q", got)
	}
}

func TestReferencedSecrets(t *testing.T) {
	models := []Model{
		{Spec: ModelSpec{CredentialsRef: &SecretRef{Name: "openai-key"}, AdditionalEndpoints: []ModelEndpoint{{CredentialsRef: &SecretRef{Name: "openai-key-eu"}}, {}}}},
		{Spec: ModelSpec{}}, // no credentials (cloud identity)
	}
	conns := []Connection{{Spec: ConnectionSpec{ClientSecretRef: SecretRef{Name: "github-oauth"}}}}
	got := ReferencedSecrets(models, conns)
	if len(got) != 3 || got[0] != "openai-key" || got[1] != "openai-key-eu" || got[2] != "github-oauth" {
		t.Fatalf("got %q", got)
	}
	if !OwnSecretRefused("github-oauth", got) || OwnSecretRefused("github-oauth", nil) {
		t.Error("the names are refused only when they are passed")
	}
}
