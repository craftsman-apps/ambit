package validate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Issue #653: the console builds a pull request on the file at the head of the base branch. When the base moves before the
// pull request is merged, Git merges the two text changes and nobody checks the result against both intents. Each change is
// valid by itself; the merge result is not. This is why the configuration repository requires a check that runs
// `ambit validate` on the merge result (docs/install.md, "Protect the configuration repository").
const (
	ruleBase = `apiVersion: ambitproject.dev/v1alpha1
kind: AccessRule
metadata:
  name: eng-gpt
spec:
  groups:
  - eng
  models:
  - gpt
  users:
  - a@example.com
`
	// The console's pull request: the last explicit user is removed (the rule still has the group eng).
	ruleConsolePR = `apiVersion: ambitproject.dev/v1alpha1
kind: AccessRule
metadata:
  name: eng-gpt
spec:
  groups:
  - eng
  models:
  - gpt
`
	// A later commit on the base branch: the last group is removed (the rule still has the user).
	ruleLaterCommit = `apiVersion: ambitproject.dev/v1alpha1
kind: AccessRule
metadata:
  name: eng-gpt
spec:
  models:
  - gpt
  users:
  - a@example.com
`
)

func TestMergeResultOfTwoValidChangesIsRefused(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	if p := check(t, ruleConsolePR); len(p) != 0 {
		t.Fatalf("the console's change by itself must be valid: %v", p)
	}
	if p := check(t, ruleLaterCommit); len(p) != 0 {
		t.Fatalf("the later commit by itself must be valid: %v", p)
	}
	merged := textMerge(t, ruleBase, ruleConsolePR, ruleLaterCommit)
	problems := check(t, merged)
	if len(problems) == 0 || !strings.Contains(problems[0].String(), "set groups, users or allSignedIn: true") {
		t.Fatalf("the merge result has no audience and must be refused; got %v for\n%s", problems, merged)
	}
}

// textMerge is what Git does when it merges two branches that changed one file: a three-way merge of the text. It is clean when
// the changes do not touch the same lines, as the two deletions of the fixture do (the lines of models are between them).
func textMerge(t *testing.T, base, ours, theirs string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	b, o, th := write("base.yaml", base), write("ours.yaml", ours), write("theirs.yaml", theirs)
	out, err := exec.Command("git", "merge-file", "-p", o, b, th).Output()
	if err != nil {
		t.Fatalf("git merge-file: %v (the two changes must merge without a conflict)", err)
	}
	return string(out)
}
