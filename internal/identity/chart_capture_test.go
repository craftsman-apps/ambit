package identity

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func containerArgs(t *testing.T, docs []doc, deployment string) []string {
	t.Helper()
	d := find(t, docs, "Deployment", deployment)
	cs, _ := get(t, d, "spec", "template", "spec", "containers").([]any)
	var out []string
	for _, c := range cs {
		for _, a := range c.(map[string]any)["command"].([]any) {
			out = append(out, a.(string))
		}
	}
	return out
}

func hasArg(args []string, prefix string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, prefix) {
			return true
		}
	}
	return false
}

func consoleWindowVerbs(t *testing.T, docs []doc) []any {
	t.Helper()
	role := find(t, docs, "Role", "ambit-console")
	for _, r := range get(t, role, "rules").([]any) {
		rule := r.(map[string]any)
		res, _ := rule["resources"].([]any)
		if len(res) == 1 && res[0] == "capturewindows" {
			return rule["verbs"].([]any)
		}
	}
	t.Fatal("the console Role has no rule for capturewindows")
	return nil
}

// capture.enabled false (the default): no pod, no Service, no flag and no setting reaches a running component. A default install
// has two things for capture: the admission fences (windows and keys stay the console's alone while capture is off, so that nothing
// can be left behind for the day it is turned on) and the console's right to read windows and set their status (it stops the windows
// that were active when capture was turned off).
func TestCaptureOffChangesNothingRunning(t *testing.T) {
	docs := render(t)
	for _, d := range docs {
		name, _ := get(t, d, "metadata", "name").(string)
		switch d["kind"] {
		case "Role", "ValidatingAdmissionPolicy", "ValidatingAdmissionPolicyBinding":
			continue
		}
		if strings.Contains(name, "capture") {
			t.Errorf("%s %s is rendered with capture off", d["kind"], name)
		}
	}
	for _, name := range []string{"ambit-capture-writer", "ambit-capture-keys-writer", "ambit-capture-state-writer"} {
		find(t, docs, "ValidatingAdmissionPolicy", name)
		find(t, docs, "ValidatingAdmissionPolicyBinding", name)
	}
	if hasArg(containerArgs(t, docs, "ambit-controller"), "--capture") {
		t.Error("the controller gets a capture flag with capture off")
	}
	console := find(t, docs, "Deployment", "ambit-console")
	for _, c := range get(t, console, "spec", "template", "spec", "containers").([]any) {
		for _, e := range c.(map[string]any)["env"].([]any) {
			if strings.HasPrefix(e.(map[string]any)["name"].(string), "AMBIT_CAPTURE") {
				t.Errorf("the console gets %v with capture off", e)
			}
		}
	}
	// get, list, watch, and update (the expiry writes an annotation, also with capture off); never create
	if v := consoleWindowVerbs(t, docs); len(v) != 4 || slices.Contains(v, any("create")) {
		t.Errorf("the console may %v capture windows with capture off", v)
	}
}

func TestCaptureOnRendersTheFencesAndFlags(t *testing.T) {
	docs := render(t, "--set", "capture.enabled=true", "--set", "evidence.enabled=true", "--set", "capture.maxActiveWindows=4", "--set", "capture.maxItemBytes=64Ki")
	for _, name := range []string{"ambit-capture-writer", "ambit-capture-keys-writer", "ambit-capture-state-writer"} {
		find(t, docs, "ValidatingAdmissionPolicy", name)
		find(t, docs, "ValidatingAdmissionPolicyBinding", name)
	}
	args := containerArgs(t, docs, "ambit-controller")
	for _, want := range []string{"--capture-enabled=true", "--capture-max-active-windows=4", "--capture-max-item-bytes=64Ki", "--capture-service=ambit-capture"} {
		if !hasArg(args, want) {
			t.Errorf("controller args %v lack %s", args, want)
		}
	}
	if v := consoleWindowVerbs(t, docs); len(v) != 5 || !slices.Contains(v, any("create")) {
		t.Errorf("the console may %v capture windows with capture on", v)
	}
	// The console gets the item size of the receiver (the start form says it) and a memory limit for its Go heap: 80 % of the container's 128Mi.
	env := map[string]string{}
	var limit any
	for _, c := range get(t, find(t, docs, "Deployment", "ambit-console"), "spec", "template", "spec", "containers").([]any) {
		for _, e := range c.(map[string]any)["env"].([]any) {
			m := e.(map[string]any)
			env[m["name"].(string)], _ = m["value"].(string)
		}
		limit = get(t, c.(map[string]any), "resources", "limits", "memory")
	}
	if env["AMBIT_CAPTURE_MAX_ITEM_BYTES"] != "65536" || env["GOMEMLIMIT"] != "102MiB" || limit != "128Mi" {
		t.Errorf("the console has max item bytes %q, GOMEMLIMIT %q, memory limit %v", env["AMBIT_CAPTURE_MAX_ITEM_BYTES"], env["GOMEMLIMIT"], limit)
	}
	role := find(t, docs, "Role", "ambit-controller")
	found := false
	for _, r := range get(t, role, "rules").([]any) {
		if res, _ := r.(map[string]any)["resources"].([]any); len(res) == 1 && res[0] == "capturewindows" {
			found = true
			for _, v := range r.(map[string]any)["verbs"].([]any) {
				if v != "get" && v != "list" && v != "watch" {
					t.Errorf("the controller may %v capture windows: it only reads them", v)
				}
			}
		}
	}
	if !found {
		t.Error("the controller cannot read capture windows")
	}
}

func TestCaptureRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		set  []string
		want string
	}{
		"without evidence":  {[]string{"capture.enabled=true", "evidence.enabled=false"}, "capture.enabled needs evidence.enabled=true"},
		"11 active windows": {[]string{"capture.maxActiveWindows=11"}, "maxActiveWindows"},
		"bad item size":     {[]string{"capture.maxItemBytes=256K"}, "maxItemBytes"},
		"bad duration":      {[]string{"capture.maxWindow=7d"}, "maxWindow"},
		"minutes":           {[]string{"capture.maxWindow=30m"}, "maxWindow"},
		"huge item":         {[]string{"capture.maxItemBytes=16Mi"}, "capture.maxItemBytes must be from 1Ki to 8Mi"},
		"tiny window cap":   {[]string{"capture.maxBytesPerWindow=1Ki"}, "capture.maxBytesPerWindow must be from 1Mi to 1Ti"},
		"unknown value":     {[]string{"capture.everyone=true"}, "everyone"},
	} {
		args := []string{"template", "ambit", "../../charts/ambit", "-n", "ambit-system", "-f", "../../deploy/quickstart.yaml"}
		for _, s := range tc.set {
			args = append(args, "--set", s)
		}
		out, err := exec.Command("helm", args...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), tc.want) {
			t.Errorf("%s: helm said %v %q, want a refusal with %q", name, err, out, tc.want)
		}
	}
}

func captureOn(t *testing.T, extra ...string) []doc {
	t.Helper()
	return render(t, append([]string{"--set", "capture.enabled=true", "--set", "evidence.enabled=true"}, extra...)...)
}

// The receiver: its pod is read-only and can read no Secret, its port takes the Gateway pods only, and the gateway checks its certificate
// against the chart's CA and the Service's host name (without sni the check uses the pod's IP address and the export fails).
func TestCaptureReceiverRender(t *testing.T) {
	docs := captureOn(t)
	d := find(t, docs, "Deployment", "ambit-capture")
	pod := get(t, d, "spec", "template", "spec").(map[string]any)
	c := pod["containers"].([]any)[0].(map[string]any)
	if cmd := c["command"].([]any); len(cmd) != 1 || cmd[0] != "/ambit-capture" {
		t.Errorf("command = %v", cmd)
	}
	sc := c["securityContext"].(map[string]any)
	if sc["readOnlyRootFilesystem"] != true || sc["allowPrivilegeEscalation"] != false || pod["securityContext"].(map[string]any)["runAsNonRoot"] != true {
		t.Errorf("the receiver pod is not locked down: %v", sc)
	}
	for _, v := range pod["volumes"].([]any) {
		if _, ok := v.(map[string]any)["emptyDir"]; ok {
			t.Error("the receiver has a writable volume: unmasked text must never reach a disk")
		}
	}
	for _, m := range c["volumeMounts"].([]any) {
		if m.(map[string]any)["readOnly"] != true {
			t.Errorf("mount %v is writable", m)
		}
	}
	env := map[string]any{}
	for _, e := range c["env"].([]any) {
		env[e.(map[string]any)["name"].(string)] = e
	}
	for _, name := range []string{"AMBIT_CAPTURE_TLS_CERT", "AMBIT_CAPTURE_TLS_KEY", "AMBIT_CLICKHOUSE_ADDR", "AMBIT_CLICKHOUSE_PASSWORD", "AMBIT_CAPTURE_MAX_ITEM_BYTES", "AMBIT_CAPTURE_MAX_BYTES_PER_WINDOW"} {
		if env[name] == nil {
			t.Errorf("the receiver has no %s", name)
		}
	}
	if u := env["AMBIT_CLICKHOUSE_USER"].(map[string]any)["value"]; u != "ambit_capture" {
		t.Errorf("the receiver connects as %v: it must not use the console's ClickHouse user", u)
	}
	if got := env["AMBIT_CAPTURE_MAX_ITEM_BYTES"].(map[string]any)["value"]; got != "262144" {
		t.Errorf("max item bytes = %v", got)
	}

	svc := find(t, docs, "Service", "ambit-capture")
	if p := get(t, svc, "spec", "ports").([]any)[0].(map[string]any)["port"]; p != float64(4317) {
		t.Errorf("service port = %v", p)
	}

	role := find(t, docs, "Role", "ambit-capture")
	var named []string
	for _, r := range get(t, role, "rules").([]any) {
		names, _ := r.(map[string]any)["resourceNames"].([]any)
		for _, n := range names {
			named = append(named, n.(string))
		}
	}
	// The receiver reads the window keys and the controller's list of the windows that capture (#928).
	if strings.Join(named, ",") != "ambit-capture-pubkeys,ambit-capture-state" {
		t.Errorf("the receiver may read the objects %v", named)
	}
	for _, r := range get(t, role, "rules").([]any) {
		for _, res := range r.(map[string]any)["resources"].([]any) {
			if res == "secrets" {
				t.Error("the receiver may read Secrets: the private keys are in Secrets")
			}
		}
		for _, v := range r.(map[string]any)["verbs"].([]any) {
			if v != "get" && v != "list" && v != "watch" {
				t.Errorf("the receiver may %v", v)
			}
		}
	}

	pol := find(t, docs, "AgentgatewayPolicy", "ambit-capture-tls")
	ref := get(t, pol, "spec", "targetRefs").([]any)[0].(map[string]any)
	if ref["kind"] != "Service" || ref["name"] != "ambit-capture" {
		t.Errorf("the TLS policy targets %v", ref)
	}
	tlsSpec := get(t, pol, "spec", "backend", "tls").(map[string]any)
	if tlsSpec["sni"] != "ambit-capture.ambit-system.svc.cluster.local" {
		t.Errorf("sni = %v", tlsSpec["sni"])
	}
	if ca := tlsSpec["caCertificateRefs"].([]any); len(ca) != 1 || ca[0].(map[string]any)["name"] != "ambit-capture-ca" {
		t.Errorf("caCertificateRefs = %v", ca)
	}
	// The gateway presents a client certificate (#787): the Secret the console makes.
	if m, ok := tlsSpec["mtlsCertificateRef"].([]any); !ok || len(m) != 1 || m[0].(map[string]any)["name"] != "ambit-capture-client" {
		t.Errorf("mtlsCertificateRef = %v", tlsSpec["mtlsCertificateRef"])
	}
	if got := env["AMBIT_CAPTURE_CLIENT_CA"].(map[string]any)["value"]; got != "/etc/ambit/capture-client-ca/ca.crt" {
		t.Errorf("the receiver is not told the CA of the gateway's certificate: %v", got)
	}
	var caVolume bool
	for _, v := range pod["volumes"].([]any) {
		if cm, ok := v.(map[string]any)["configMap"].(map[string]any); ok && cm["name"] == "ambit-capture-ca" {
			caVolume = true
		}
	}
	if !caVolume {
		t.Error("the CA ConfigMap is not mounted in ambit-capture")
	}
}

func TestCaptureNetworkPolicyAdmitsOnlyGatewayPods(t *testing.T) {
	for name, tc := range map[string]struct {
		extra []string
		want  []any
	}{"one Gateway": {nil, []any{"ambit"}}, "front door": {[]string{"--set", "frontDoor.enabled=true", "--set", "frontDoor.host=mcp.example.com", "--set", "frontDoor.tls.certificateSecret=tls", "--set", "limits.enabled=true", "--set", "apiKeys.enabled=true", "--set", "mcp.enabled=true", "--set", "protection.enabled=true"}, []any{"ambit", "ambit-public"}}} {
		np := find(t, captureOn(t, tc.extra...), "NetworkPolicy", "ambit-capture")
		var grpcRules int
		for _, r := range get(t, np, "spec", "ingress").([]any) {
			rule := r.(map[string]any)
			for _, p := range rule["ports"].([]any) {
				if p.(map[string]any)["port"] != float64(4317) {
					continue
				}
				grpcRules++
				from := rule["from"].([]any)
				if len(from) != 1 {
					t.Fatalf("%s: 4317 has %d sources", name, len(from))
				}
				sel := from[0].(map[string]any)["podSelector"].(map[string]any)
				if _, ok := sel["matchLabels"]; ok || len(sel["matchExpressions"].([]any)) != 1 {
					t.Fatalf("%s: selector %v", name, sel)
				}
				e := sel["matchExpressions"].([]any)[0].(map[string]any)
				if e["key"] != "gateway.networking.k8s.io/gateway-name" || e["operator"] != "In" || len(e["values"].([]any)) != len(tc.want) {
					t.Errorf("%s: selector %v, want the Gateways %v", name, e, tc.want)
				}
				for i, v := range tc.want {
					if e["values"].([]any)[i] != v {
						t.Errorf("%s: values %v", name, e["values"])
					}
				}
			}
		}
		if grpcRules != 1 {
			t.Errorf("%s: %d rules admit 4317", name, grpcRules)
		}
	}
}

// The bundled ClickHouse gets one more user, with the INSERT right on the content table only.
func TestCaptureReceiverUserCanOnlyInsert(t *testing.T) {
	cm := find(t, captureOn(t), "ConfigMap", "ambit-clickhouse-config")
	xml, _ := get(t, cm, "data").(map[string]any)["ambit-capture-user.xml"].(string)
	if !strings.Contains(xml, "<ambit_capture>") || !strings.Contains(xml, `from_env="AMBIT_CAPTURE_CLICKHOUSE_PASSWORD"`) {
		t.Fatalf("no receiver user in:\n%s", xml)
	}
	var grants []string
	for _, l := range strings.Split(xml, "\n") {
		if strings.Contains(l, "<query>") {
			grants = append(grants, strings.TrimSpace(l))
		}
	}
	if len(grants) != 1 || grants[0] != "<query>GRANT INSERT ON otel.ambit_capture_v1</query>" {
		t.Errorf("grants = %v", grants)
	}
	if strings.Contains(xml, "SELECT") && !strings.Contains(xml, "cannot read") {
		t.Error("the receiver user may select")
	}
	off := find(t, render(t, "--set", "evidence.enabled=true"), "ConfigMap", "ambit-clickhouse-config")
	if _, ok := get(t, off, "data").(map[string]any)["ambit-capture-user.xml"]; ok {
		t.Error("the receiver user is configured with capture off")
	}
}

func TestCaptureExternalClickHouseNeedsItsOwnUser(t *testing.T) {
	base := []string{"template", "ambit", "../../charts/ambit", "-n", "ambit-system", "-f", "../../deploy/quickstart.yaml", "--set", "capture.enabled=true", "--set", "evidence.enabled=true",
		"--set", "evidence.clickhouse.external.host=ch.example.com", "--set", "evidence.clickhouse.external.passwordSecret=chpw"}
	out, err := exec.Command("helm", base...).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "capture.clickhouse.passwordSecret") {
		t.Fatalf("helm said %v %q", err, out)
	}
	d := find(t, render(t, append(base[7:], "--set", "capture.clickhouse.passwordSecret=capw")...), "Deployment", "ambit-capture")
	for _, e := range get(t, d, "spec", "template", "spec").(map[string]any)["containers"].([]any)[0].(map[string]any)["env"].([]any) {
		m := e.(map[string]any)
		if m["name"] == "AMBIT_CLICKHOUSE_PASSWORD" && get(t, m, "valueFrom", "secretKeyRef", "name") != "capw" {
			t.Errorf("password from %v", m)
		}
	}
}

// Review requirement 4: the chart makes no ConfigMap of public keys, Secret of private keys or ConfigMap of window keys. The console makes
// them when a window starts; a Helm-made copy would be replaced or removed by every upgrade (or would hold keys in the release).
func TestCaptureChartMakesNoKeys(t *testing.T) {
	for _, docs := range [][]doc{captureOn(t), render(t)} {
		for _, d := range docs {
			name, _ := get(t, d, "metadata", "name").(string)
			if d["kind"] != "ConfigMap" && d["kind"] != "Secret" {
				continue
			}
			if name == "ambit-capture-pubkeys" || strings.HasPrefix(name, "ambit-capture-keys-") {
				t.Errorf("the chart makes %s/%s", d["kind"], name)
			}
		}
	}
}
