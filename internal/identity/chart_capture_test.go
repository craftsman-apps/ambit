package identity

import (
	"os/exec"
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
	for _, name := range []string{"ambit-capture-writer", "ambit-capture-keys-writer"} {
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
	if v := consoleWindowVerbs(t, docs); len(v) != 3 {
		t.Errorf("the console may %v capture windows with capture off", v)
	}
}

func TestCaptureOnRendersTheFencesAndFlags(t *testing.T) {
	docs := render(t, "--set", "capture.enabled=true", "--set", "evidence.enabled=true", "--set", "capture.maxActiveWindows=4", "--set", "capture.maxItemBytes=64Ki")
	for _, name := range []string{"ambit-capture-writer", "ambit-capture-keys-writer"} {
		find(t, docs, "ValidatingAdmissionPolicy", name)
		find(t, docs, "ValidatingAdmissionPolicyBinding", name)
	}
	args := containerArgs(t, docs, "ambit-controller")
	for _, want := range []string{"--capture-enabled=true", "--capture-max-active-windows=4", "--capture-max-item-bytes=64Ki", "--capture-service=ambit-capture"} {
		if !hasArg(args, want) {
			t.Errorf("controller args %v lack %s", args, want)
		}
	}
	if v := consoleWindowVerbs(t, docs); len(v) != 4 {
		t.Errorf("the console may %v capture windows with capture on", v)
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
