package console

import (
	"net/http"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func envRequest(name, secret string) *v1.ServerRequest {
	return &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: name + "-abc", Namespace: testNS},
		Spec: v1.ServerRequestSpec{ServerName: name, RequestedBy: "user01@example.com", Server: v1.ServerSpec{Image: echoDigest, Transport: "stdio",
			Env: []v1.ServerEnv{{Name: "API_TOKEN", SecretKeyRef: &v1.SecretKeyRef{Name: secret, Key: "token"}}}}}}
}

// A request whose environment takes a value from one of Ambit's own Secrets is refused at approval, with the field env: for each
// Secret that Ambit makes, for each prefix, and for a name that the install's values give to a Secret. A normal Secret passes,
// also one that starts with "ambit-" and is not on the list.
func TestApprovalRefusesAnEnvFromAmbitsOwnSecrets(t *testing.T) {
	h, c, a := serversFixtureOwn(t, []string{"acme-hydra-system"})
	user11 := user(a, "user11@example.com", RoleApprover)
	for i, tc := range []struct {
		secret  string
		refused bool
	}{
		{"ambit-console-keys", true}, {"ambit-initial-admin", true}, {"ambit-clickhouse", true}, {"ambit-valkey", true}, {"ambit-otel-collector-token", true}, {"ambit-otel-collector-clickhouse", true}, {"ambit-router-credentials", true},
		{"ambit-dex-config", true}, {"kgateway-xds-cert", true},
		{"ambit-capture-ca-key", true}, {"ambit-capture-client", true}, {"ambit-capture-keys-w1a2b3", true},
		{"ambit-conn-github", true}, {"ambit-llm-openrouter", true}, {"ambit-key-3f9a", true}, {"ambit-sso-okta", true},
		{"sh.helm.release.v1.ambit.v2", true},
		{"acme-hydra-system", true}, // set in the values
		{"crm-token", false}, {"ambit-customer-mcp", false},
	} {
		name := "srv" + string(rune('a'+i))
		q := envRequest(name, tc.secret)
		if err := c.Create(t.Context(), q); err != nil {
			t.Fatal(err)
		}
		r := do(t, h, "POST", "/api/server-requests/"+q.Name+"/approve", user11, DecisionInput{UID: string(q.UID)})
		var srv v1.Server
		exists := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: name}, &srv) == nil
		if !tc.refused {
			if r.Code != 200 || !exists {
				t.Errorf("%s: approve %d %s, server exists %v", tc.secret, r.Code, r.Body, exists)
			}
			continue
		}
		body := decodeAs[map[string]string](t, r.Body.String())
		if r.Code != http.StatusBadRequest || body["field"] != "env" || !strings.Contains(body["error"], tc.secret) || !strings.Contains(body["error"], "another name") {
			t.Errorf("%s: approve %d %s, want a refusal for the field env that names the Secret and says what to do", tc.secret, r.Code, r.Body)
		}
		if exists {
			t.Errorf("%s: the server was created", tc.secret)
		}
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(q), q); err != nil || q.Status.Decision != "" {
			t.Errorf("%s: the refused request has a decision: %v %+v", tc.secret, err, q.Status)
		}
	}
	// Without the values' name, that name is a normal Secret (the console is told the names by the chart).
	h2, c2, a2 := serversFixtureOwn(t, nil)
	q := envRequest("plain", "acme-hydra-system")
	if err := c2.Create(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	if r := do(t, h2, "POST", "/api/server-requests/"+q.Name+"/approve", user(a2, "user11@example.com", RoleApprover), DecisionInput{UID: string(q.UID)}); r.Code != 200 {
		t.Errorf("a Secret that is not on the list: %d %s", r.Code, r.Body)
	}
}

// The refusal is recorded like the other refusals of an approval: who, and why. The Secret's name is in the reason; no value is read.
func TestRefusedOwnSecretApprovalIsRecorded(t *testing.T) {
	h, c, a, sink := appAuditFixture(t, nil)
	user11 := user(a, "user11@example.com", RoleApprover)
	q := envRequest("crm", "ambit-capture-ca-key")
	if err := c.Create(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	if r := do(t, h, "POST", "/api/server-requests/"+q.Name+"/approve", user11, DecisionInput{UID: string(q.UID)}); r.Code != http.StatusBadRequest {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	got := sink.last()
	if got["ambit.app.action"] != "approve-refused" || got["ambit.actor"] != "user11@example.com" || got["mcp.target"] != "crm" ||
		!strings.Contains(got["ambit.app.refused_reason"], "ambit-capture-ca-key") || got["@severity"] != "WARN" {
		t.Errorf("record of the refusal: %v", got)
	}
}

// The Secrets that a Model, one of its endpoints or a Connection names are Ambit's own, whatever their names (objects made before the
// CRDs asked for ambit-llm-* and ambit-conn-* can have any name).
func TestApprovalRefusesTheSecretsOfModelsAndConnections(t *testing.T) {
	h, c, a := serversFixtureOwn(t, nil)
	ctx := t.Context()
	for _, o := range []client.Object{
		&v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gpt", Namespace: testNS}, Spec: v1.ModelSpec{CredentialsRef: &v1.SecretRef{Name: "openai-key"},
			AdditionalEndpoints: []v1.ModelEndpoint{{CredentialsRef: &v1.SecretRef{Name: "openai-key-eu"}}}}},
		&v1.Connection{ObjectMeta: metav1.ObjectMeta{Name: "gh", Namespace: testNS}, Spec: v1.ConnectionSpec{ClientSecretRef: v1.SecretRef{Name: "github-oauth"}}},
	} {
		if err := c.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	user11 := user(a, "user11@example.com", RoleApprover)
	for i, tc := range []struct {
		secret  string
		refused bool
	}{{"openai-key", true}, {"openai-key-eu", true}, {"github-oauth", true}, {"crm-token", false}} {
		name := "mc" + string(rune('a'+i))
		q := envRequest(name, tc.secret)
		if err := c.Create(ctx, q); err != nil {
			t.Fatal(err)
		}
		r := do(t, h, "POST", "/api/server-requests/"+q.Name+"/approve", user11, DecisionInput{UID: string(q.UID)})
		if tc.refused {
			if body := decodeAs[map[string]string](t, r.Body.String()); r.Code != http.StatusBadRequest || body["field"] != "env" || !strings.Contains(body["error"], tc.secret) {
				t.Errorf("%s: approve %d %s, want a refusal for the field env", tc.secret, r.Code, r.Body)
			}
		} else if r.Code != 200 {
			t.Errorf("%s: approve %d %s", tc.secret, r.Code, r.Body)
		}
	}
}
