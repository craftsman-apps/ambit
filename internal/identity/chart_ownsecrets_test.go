package identity

// The list of Ambit's own Secrets (api/v1alpha1/own_secrets.go, with the names that the chart passes in AMBIT_OWN_SECRETS) has to
// cover every Secret that the chart makes or names. A Server may not take a value from one of them (0.8.1, #877). These tests fail
// when someone adds a Secret to the chart without adding it to the list or to the helper "ambit.ownSecrets".

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// secretRefs collects the names of the Secrets that an object makes or points to.
func secretRefs(o any, add func(string)) {
	switch x := o.(type) {
	case map[string]any:
		for k, v := range x {
			m, isMap := v.(map[string]any)
			switch {
			case (k == "secretKeyRef" || k == "secretRef") && isMap:
				if n, ok := m["name"].(string); ok {
					add(n)
				}
			case k == "secretName":
				if n, ok := v.(string); ok {
					add(n)
				}
			case k == "secret" && isMap: // a volume or a projected source
				if n, ok := m["secretName"].(string); ok {
					add(n)
				} else if n, ok := m["name"].(string); ok {
					add(n)
				}
			case k == "certificateRefs":
				for _, r := range v.([]any) {
					if r, ok := r.(map[string]any); ok && (r["kind"] == nil || r["kind"] == "Secret") {
						add(r["name"].(string))
					}
				}
			case k == "resourceNames" && contains(x["resources"], "secrets"):
				for _, n := range v.([]any) {
					add(n.(string))
				}
			}
			secretRefs(v, add)
		}
	case []any:
		for _, v := range x {
			secretRefs(v, add)
		}
	}
}

func TestEveryChartSecretIsOnTheOwnSecretsList(t *testing.T) {
	values := []string{"-f", "../../test/frontdoor/values.yaml", "-f", "../../test/oauth/values.yaml"}
	renders := map[string][]string{
		// every feature that names a Secret, each with its own name (an external ClickHouse and Valkey)
		"all features": append(append([]string{}, values...), "-f", "../../test/ownsecrets/values.yaml"),
		// the bundled ClickHouse and Valkey, with capture
		"bundled databases": append(append([]string{}, values...), "--set", "capture.enabled=true"),
	}
	seen := map[string]bool{}
	for what, args := range renders {
		docs := render(t, args...)
		var configured string
		for _, name := range []string{"ambit-console", "ambit-controller"} {
			d := find(t, docs, "Deployment", name)
			var got string
			for _, c := range get(t, d, "spec", "template", "spec", "containers").([]any) {
				for _, e := range c.(map[string]any)["env"].([]any) {
					if e := e.(map[string]any); e["name"] == "AMBIT_OWN_SECRETS" {
						got, _ = e["value"].(string)
					}
				}
			}
			if name == "ambit-console" {
				configured = got
			} else if got != configured {
				t.Errorf("%s: the console has AMBIT_OWN_SECRETS=%q, the controller %q", what, configured, got)
			}
		}
		extra := v1.ParseOwnSecrets(configured)
		checkPolicyCopy(t, what, docs, extra)
		for _, d := range docs {
			if d["kind"] == "Secret" {
				secretRefs(map[string]any{"secretName": get(t, d, "metadata", "name")}, func(n string) { seen[n] = true; checkOwn(t, what, n, extra) })
			}
			secretRefs(d, func(n string) { seen[n] = true; checkOwn(t, what, n, extra) })
		}
	}
	// The walk must find something: a renamed field must not make the test pass without looking.
	for _, n := range []string{"ambit-dex-config", "ambit-console-keys", "ambit-capture-tls", "ambit-capture-clickhouse", "ambit-clickhouse", "ambit-router-credentials", "x-gateway-tls", "x-siem-token", "x-dex-env", "ambit-oauth-hydra"} {
		if !seen[n] {
			t.Errorf("the chart no longer shows the Secret %q to the test: update the test or the values in test/ownsecrets/values.yaml", n)
		}
	}
}

func checkOwn(t *testing.T, what, name string, extra []string) {
	t.Helper()
	if !v1.OwnSecretRefused(name, extra) {
		t.Errorf("%s: the chart makes or names the Secret %q, and neither api/v1alpha1/own_secrets.go nor the helper ambit.ownSecrets "+
			"(charts/ambit/templates/_ownsecrets.tpl) has it: a Server could take a value from it", what, name)
	}
}

func readValues(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(b, &m); err != nil {
		t.Fatal(path, err)
	}
	return m
}

func mergeValues(dst, src map[string]any) {
	for k, v := range src {
		if s, ok := v.(map[string]any); ok {
			if d, ok := dst[k].(map[string]any); ok {
				mergeValues(d, s)
				continue
			}
		}
		dst[k] = v
	}
}

// secretValues lists the paths of the values that name a Secret: a key with "secret" in its name whose value is a name, or a map with a name.
func secretValues(o map[string]any, prefix string, out *[]string) {
	for k, v := range o {
		path := prefix + k
		switch x := v.(type) {
		case string:
			if strings.Contains(strings.ToLower(k), "secret") {
				*out = append(*out, path)
			}
		case map[string]any:
			if _, ok := x["name"]; ok && strings.Contains(strings.ToLower(k), "secret") {
				*out = append(*out, path+".name")
			} else {
				secretValues(x, path+".", out)
			}
		}
	}
}

func lookup(o map[string]any, path string) string {
	var cur any = o
	for _, k := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = m[k]
	}
	s, _ := cur.(string)
	return s
}

// A value that names a Secret and is not set in test/ownsecrets/values.yaml (or the OAuth and front door values) is not tested by the
// test above: a new one must be set there, with its own name.
func TestEveryValueThatNamesASecretIsSetInTheTestValues(t *testing.T) {
	defaults := readValues(t, "../../charts/ambit/values.yaml")
	delete(defaults, "agentgateway") // subcharts: their Secrets are not Ambit's to list
	delete(defaults, "toolhive-operator")
	var paths []string
	secretValues(defaults, "", &paths)
	if len(paths) < 15 {
		t.Fatalf("found only %d values that name a Secret: %v", len(paths), paths)
	}
	set := readValues(t, "../../deploy/quickstart.yaml")
	for _, f := range []string{"../../test/frontdoor/values.yaml", "../../test/oauth/values.yaml", "../../test/ownsecrets/values.yaml"} {
		mergeValues(set, readValues(t, f))
	}
	sort.Strings(paths)
	for _, p := range paths {
		if lookup(set, p) == "" {
			t.Errorf("the value %s names a Secret and is not set in test/ownsecrets/values.yaml: add it there with its own name, and to "+
				"the helper ambit.ownSecrets in charts/ambit/templates/_ownsecrets.tpl", p)
		}
	}
}

// The admission policies ambit-mcpserver-proxy-accounts (a StatefulSet of a server proxy) and ambit-toolhive-workload-secrets (the workloads
// that the ToolHive operator and the proxies write) refuse a workload that uses a Secret of Ambit's, also when the MCPServer does not
// exist yet. Each holds its own copy of the list (rendered from the same Helm variables): the fixed names and prefixes of api/v1alpha1/own_secrets.go, and
// the names of AMBIT_OWN_SECRETS.
func checkPolicyCopy(t *testing.T, what string, docs []map[string]any, extra []string) {
	t.Helper()
	for _, name := range []string{"ambit-mcpserver-proxy-accounts", "ambit-toolhive-workload-secrets"} {
		checkOnePolicyCopy(t, what, name, docs, extra)
	}
}

func checkOnePolicyCopy(t *testing.T, what, name string, docs []map[string]any, extra []string) {
	t.Helper()
	pol := find(t, docs, "ValidatingAdmissionPolicy", name)
	var gotNames, gotPrefixes []string
	for _, v := range get(t, pol, "spec", "variables").([]any) {
		v := v.(map[string]any)
		switch v["name"] {
		case "ownNames":
			if err := json.Unmarshal([]byte(v["expression"].(string)), &gotNames); err != nil {
				t.Fatal(err)
			}
		case "ownPrefixes":
			if err := json.Unmarshal([]byte(v["expression"].(string)), &gotPrefixes); err != nil {
				t.Fatal(err)
			}
		}
	}
	names, prefixes := v1.OwnSecretLists()
	wantNames := append(names, extra...)
	sort.Strings(wantNames)
	sort.Strings(gotNames)
	sort.Strings(prefixes)
	sort.Strings(gotPrefixes)
	if strings.Join(gotNames, ",") != strings.Join(wantNames, ",") {
		t.Errorf("%s: the policy %s (charts/ambit/templates/workload-accounts.yaml, $ownNames) has the names %v, "+
			"and api/v1alpha1/own_secrets.go with AMBIT_OWN_SECRETS has %v", what, name, gotNames, wantNames)
	}
	if strings.Join(gotPrefixes, ",") != strings.Join(prefixes, ",") {
		t.Errorf("%s: the policy %s (charts/ambit/templates/workload-accounts.yaml, $ownPrefixes) has the prefixes "+
			"%v, and api/v1alpha1/own_secrets.go has %v", what, name, gotPrefixes, prefixes)
	}
}
