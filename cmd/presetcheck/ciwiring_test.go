package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

const (
	firstEntryBase = "2222222222222222222222222222222222222222" // testdata/events/merge_group.json
	stepName       = "Preset versions bumped"
)

// presetBase runs .github/scripts/preset-base.sh the way the workflow step does.
func presetBase(t *testing.T, event, baseRef, sha string) (string, error) {
	t.Helper()
	cmd := exec.Command("../../.github/scripts/preset-base.sh")
	cmd.Env = append(os.Environ(), "EVENT_NAME="+event, "BASE_REF="+baseRef, "MERGE_GROUP_BASE_SHA="+sha)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func TestPresetBase(t *testing.T) {
	later := strings.Repeat("a", 40) // a later entry is built on the entry ahead
	for _, c := range []struct{ name, event, baseRef, sha, want string }{
		{"pull request", "pull_request", "main", "", "origin/main"},
		{"pull request to another branch", "pull_request", "release-0.7", "", "origin/release-0.7"},
		{"first queue entry", "merge_group", "", firstEntryBase, firstEntryBase},
		{"later queue entry", "merge_group", "", later, later},
		{"queue without a base sha", "merge_group", "", "", ""},
		{"queue with a branch name instead of a sha", "merge_group", "", "main", ""},
		{"pull request without a base", "pull_request", "", "", ""},
		{"other event", "push", "main", "", ""},
	} {
		got, err := presetBase(t, c.event, c.baseRef, c.sha)
		if (err != nil) != (c.want == "") || got != c.want {
			t.Errorf("%s: got %q err %v, want %q", c.name, got, err, c.want)
		}
	}
}

type ciStep struct {
	Name string            `json:"name"`
	If   string            `json:"if"`
	Env  map[string]string `json:"env"`
	Run  string            `json:"run"`
}

// TestWorkflowWiring reads the real step of ci.yml and replays it for one event fixture per event type: it must run
// for both, and the --base it passes must be the pull request's base branch, or the queue's base sha.
func TestWorkflowWiring(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []ciStep `json:"steps"`
		} `json:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	var step *ciStep
	for _, s := range wf.Jobs["build"].Steps {
		if s.Name == stepName {
			step = &s
		}
	}
	if step == nil {
		t.Fatalf("no step %q in the build job", stepName)
	}
	if !strings.Contains(step.Run, "lockcheck --base") || !strings.Contains(step.Run, ".github/scripts/preset-base.sh") {
		t.Fatalf("the step does not take --base from preset-base.sh: %s", step.Run)
	}
	for _, c := range []struct{ fixture, want string }{
		{"pull_request", "origin/main"},
		{"merge_group", firstEntryBase},
	} {
		var fx struct {
			EventName string         `json:"event_name"`
			BaseRef   string         `json:"base_ref"`
			Event     map[string]any `json:"event"`
		}
		b, err := os.ReadFile("testdata/events/" + c.fixture + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &fx); err != nil {
			t.Fatal(err)
		}
		eval := func(expr string) string { // the only expressions the step uses
			switch strings.TrimSpace(strings.Trim(strings.TrimSpace(expr), "${}")) {
			case "github.event_name":
				return fx.EventName
			case "github.base_ref":
				return fx.BaseRef
			case "github.event.merge_group.base_sha":
				mg, _ := fx.Event["merge_group"].(map[string]any)
				s, _ := mg["base_sha"].(string)
				return s
			}
			t.Fatalf("%s: the test cannot evaluate %q; extend it", c.fixture, expr)
			return ""
		}
		runs := false // `if` is a list of `github.event_name == 'x'` joined by ||
		for _, term := range strings.Split(step.If, "||") {
			name, want, ok := strings.Cut(term, "==")
			if !ok || strings.TrimSpace(name) != "github.event_name" {
				t.Fatalf("the test cannot evaluate the condition %q; extend it", step.If)
			}
			runs = runs || eval(name) == strings.Trim(strings.TrimSpace(want), "'")
		}
		if !runs {
			t.Errorf("%s: the step is skipped", c.fixture)
			continue
		}
		cmd := exec.Command("../../.github/scripts/preset-base.sh")
		cmd.Env = os.Environ()
		for k, v := range step.Env {
			cmd.Env = append(cmd.Env, k+"="+eval(v))
		}
		out, err := cmd.Output()
		if got := strings.TrimSpace(string(out)); err != nil || got != c.want {
			t.Errorf("%s: --base is %q (err %v), want %q", c.fixture, got, err, c.want)
		}
	}
}
