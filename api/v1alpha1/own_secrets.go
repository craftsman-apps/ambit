package v1alpha1

import (
	"slices"
	"strings"
)

// The Secrets that Ambit itself makes or uses in its namespace. An MCP server's environment (spec.env[].secretKeyRef) may not take a
// value from one of them: the server is an image that someone else wrote, and these Secrets hold Ambit's own keys, passwords and
// certificates. The names that an admin sets in the chart's values (database passwords, certificate Secrets and so on) are not here:
// the chart passes them to the console and the controller in AMBIT_OWN_SECRETS, and OwnSecretRefused takes them as `configured`.
// internal/identity/chart_ownsecrets_test.go renders the chart with every feature on and fails when a Secret that the chart makes or
// names is matched by neither this list nor that variable.
var (
	ownSecretNames = []string{
		"ambit-console-keys", "ambit-initial-admin", "ambit-clickhouse", "ambit-valkey", "ambit-router-credentials", "ambit-dex-config",
		"ambit-otel-collector-token", "ambit-otel-collector-clickhouse", // the collector's bearer token, and its ClickHouse user's password
		"kgateway-xds-cert",                             // agentgateway's certificate for its control plane
		"ambit-session-key", "ambit-public-session-key", // agentgateway's MCP session keys (the gateway controller makes them)
	}
	ownSecretPrefixes = []string{
		"ambit-capture-", // the CA key, the client certificate, the keys of the windows, the receiver's certificate and its database password
		"ambit-conn-",    // the client secrets of the apps (Connections)
		"ambit-llm-",     // the keys of the models
		"ambit-key-",     // personal and agent keys
		"ambit-sso-",     // the client secrets of the sign-in connectors
		"sh.helm.release.v1.",
	}
)

// OwnSecretLists returns the fixed names and prefixes of the list above. The chart's admission policies ambit-mcpserver-proxy-accounts
// and ambit-toolhive-workload-secrets hold a copy; internal/identity/chart_ownsecrets_test.go compares the copy with these lists.
func OwnSecretLists() (names, prefixes []string) {
	return slices.Clone(ownSecretNames), slices.Clone(ownSecretPrefixes)
}

// OwnSecretRefused reports whether a Secret name is one of Ambit's own: on the list above, or one of the names that the install's
// values give to Ambit's Secrets (configured).
func OwnSecretRefused(name string, configured []string) bool {
	return slices.Contains(ownSecretNames, name) || slices.Contains(configured, name) ||
		slices.ContainsFunc(ownSecretPrefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}

// ServerOwnSecret returns the first environment variable of a Server (or ServerRequest) that takes its value from one of Ambit's own
// Secrets: the variable and the Secret name. The Secret's value is never read.
func ServerOwnSecret(spec ServerSpec, configured []string) (variable, secret string, found bool) {
	for _, e := range spec.Env {
		if e.SecretKeyRef != nil && OwnSecretRefused(e.SecretKeyRef.Name, configured) {
			return e.Name, e.SecretKeyRef.Name, true
		}
	}
	return "", "", false
}

// ParseOwnSecrets reads AMBIT_OWN_SECRETS: names separated by commas.
func ParseOwnSecrets(s string) []string {
	var out []string
	for _, n := range strings.Split(s, ",") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// ReferencedSecrets are the Secrets that Ambit's own objects name: the credentials of Models and of their additional endpoints, and
// the client secrets of Connections. They hold provider keys and app client secrets that an image must never get. The CRDs ask for
// the names ambit-llm-* and ambit-conn-* (so the prefixes above cover them); an object that was made before that rule can name
// another Secret, and this list covers it. Pass the result as part of `configured` to OwnSecretRefused and ServerOwnSecret.
func ReferencedSecrets(models []Model, conns []Connection) []string {
	var out []string
	add := func(r *SecretRef) {
		if r != nil && r.Name != "" {
			out = append(out, r.Name)
		}
	}
	for _, m := range models {
		add(m.Spec.CredentialsRef)
		for _, e := range m.Spec.AdditionalEndpoints {
			add(e.CredentialsRef)
		}
	}
	for _, c := range conns {
		add(&c.Spec.ClientSecretRef)
	}
	return out
}
