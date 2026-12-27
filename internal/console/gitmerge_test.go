package console

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// Issue #611: a change in GitOps mode is built on the file in Git, not on the live object.

func TestMerge3(t *testing.T) {
	type m = map[string]any
	tests := []struct {
		name        string
		b, o, t     any
		want        any
		wantBad     []string
		description string
	}{
		{name: "nothing changed by the request: Git wins", b: m{"a": "1"}, o: m{"a": "1"}, t: m{"a": "2"}, want: m{"a": "2"}},
		{name: "request changed a field Git did not", b: m{"a": "1", "b": "x"}, o: m{"a": "9", "b": "x"}, t: m{"a": "1", "b": "y"}, want: m{"a": "9", "b": "y"}},
		{name: "both set the same value", b: m{"a": "1"}, o: m{"a": "9"}, t: m{"a": "9"}, want: m{"a": "9"}},
		{name: "both changed the field differently", b: m{"a": "1"}, o: m{"a": "9"}, t: m{"a": "5"}, wantBad: []string{"spec.a"}},
		{name: "a field that Git added stays", b: m{"a": "1"}, o: m{"a": "9"}, t: m{"a": "1", "cached": "0.5"}, want: m{"a": "9", "cached": "0.5"}},
		{name: "a field that Git removed stays removed", b: m{"a": "1", "b": "x"}, o: m{"a": "9", "b": "x"}, t: m{"a": "1"}, want: m{"a": "9"}},
		{name: "request removes a field that Git changed", b: m{"p": m{"in": "1"}}, o: m{}, t: m{"p": m{"in": "2"}}, wantBad: []string{"spec.p"}},
		{name: "nested: different fields of one object merge", b: m{"p": m{"in": "1", "out": "2"}}, o: m{"p": m{"in": "9", "out": "2"}}, t: m{"p": m{"in": "1", "out": "3"}}, want: m{"p": m{"in": "9", "out": "3"}}},
		{name: "a list is one value: two changes conflict", b: m{"g": []any{"a"}}, o: m{"g": []any{"a", "b"}}, t: m{"g": []any{"a", "c"}}, wantBad: []string{"spec.g"}},
		{name: "a list that only the request changed", b: m{"g": []any{"a"}}, o: m{"g": []any{"a", "b"}}, t: m{"g": []any{"a"}}, want: m{"g": []any{"a", "b"}}},
		{name: "empty list and absent are the same", b: m{}, o: m{"g": []any{"a"}}, t: m{"g": []any{}}, want: m{"g": []any{"a"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var bad []string
			got := merge3(tc.b, tc.o, tc.t, "spec", &bad)
			if !reflect.DeepEqual(bad, tc.wantBad) {
				t.Fatalf("conflicts %v, want %v", bad, tc.wantBad)
			}
			if tc.wantBad == nil && !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// fileRepo is a configuration repository with files; like GitHub's, OpenPullRequest refuses a Basis that is not the file now.
type fileRepo struct {
	recordingRepo
	files   map[string]string
	reads   int
	onRead  func(reads int) // runs after a read: another change can be merged between the read and the commit
	opened  int
	refused int
}

func (r *fileRepo) ReadFile(_ context.Context, _, path string) ([]byte, bool, error) {
	r.reads++
	c, ok := r.files[path]
	defer func() {
		if r.onRead != nil {
			r.onRead(r.reads)
		}
	}()
	return []byte(c), ok, nil
}

func (r *fileRepo) OpenPullRequest(ctx context.Context, branch, title, body string, f FileChange) (PullRequest, error) {
	if f.Basis != nil {
		c, ok := r.files[f.Path]
		if ok != f.Basis.Found || !bytes.Equal([]byte(c), f.Basis.Content) {
			r.refused++
			return PullRequest{}, ErrBaseMoved
		}
	}
	r.opened++
	return r.recordingRepo.OpenPullRequest(ctx, branch, title, body, f)
}

const gitModel = `apiVersion: ambitproject.dev/v1alpha1
kind: Model
metadata:
  name: gpt
  labels:
    team: x
    only-in-git: "yes"
spec:
  provider: OpenAI
  model: gpt-4.1
  displayName: GPT
  credentialsRef:
    name: ambit-llm-openai
  price:
    inputPerMillionTokens: "2"
    outputPerMillionTokens: "8"
    cachedInputPerMillionTokens: "0.5"
`

func priceFixtureRepo(t *testing.T, repo PullRequester, livePrice *v1.ModelPrice) (http.Handler, *Auth) {
	t.Helper()
	h, a, _ := priceFixtureCat(t, repo, livePrice)
	return h, a
}

func priceFixtureCat(t *testing.T, repo PullRequester, livePrice *v1.ModelPrice) (http.Handler, *Auth, *Catalog) {
	t.Helper()
	_, c, a := serversFixture(t)
	_ = c.Create(t.Context(), &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gpt", Namespace: testNS, Labels: map[string]string{"team": "x"}},
		Spec: v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1", DisplayName: "GPT", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-openai"}, Price: livePrice}})
	cat := &Catalog{Client: c, Namespace: testNS, GitOps: &GitOps{Repo: repo, Repository: "acme/config", Branch: "main", Dir: "ambit"}}
	return NewServer(a, testSPA, LoginOptions{}, cat), a, cat
}

// The live Model has the price 2 / 8; Git has merged a cached-input price that Argo CD has not synced. A price edit that
// leaves the cached price out must not remove it, and must keep what else is in the file.
func TestPriceEditKeepsAChangeThatIsMergedAndNotSynced(t *testing.T) {
	repo := &fileRepo{files: map[string]string{"ambit/models/gpt.yaml": gitModel}}
	h, a := priceFixtureRepo(t, repo, &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8"})
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1.8", "outputPerMillionTokens": "7.2"})
	if r.Code != http.StatusAccepted || len(repo.files) != 1 || len(repo.recordingRepo.files) != 1 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	got := string(repo.recordingRepo.files[0].Content)
	for _, want := range []string{`cachedInputPerMillionTokens: "0.5"`, `inputPerMillionTokens: "1.8"`, `outputPerMillionTokens: "7.2"`, `only-in-git: "yes"`, "displayName: GPT"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
}

// Git changed the output price (merged, not synced) and the request sets it too: two changes of one field, so no pull request.
func TestPriceEditRefusesAFieldThatGitChangedToo(t *testing.T) {
	repo := &fileRepo{files: map[string]string{"ambit/models/gpt.yaml": strings.Replace(gitModel, `"8"`, `"9"`, 1)}}
	h, a := priceFixtureRepo(t, repo, &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8"})
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "2", "outputPerMillionTokens": "7.2"})
	if r.Code != http.StatusConflict || repo.opened != 0 || !strings.Contains(r.Body.String(), "spec.price.outputPerMillionTokens") {
		t.Fatalf("%d %s opened %d", r.Code, r.Body, repo.opened)
	}
}

// Removing the price when Git changed it: the request removes what Git changed, so no pull request.
func TestPriceRemoveRefusesAPriceThatGitChanged(t *testing.T) {
	repo := &fileRepo{files: map[string]string{"ambit/models/gpt.yaml": gitModel}}
	h, a := priceFixtureRepo(t, repo, &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8"})
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]bool{"remove": true})
	if r.Code != http.StatusConflict || repo.opened != 0 {
		t.Fatalf("%d %s opened %d", r.Code, r.Body, repo.opened)
	}
}

// A file that Git does not have is not written back from the live object: it may be a deletion that is merged and not pruned yet.
func TestPriceEditWithoutAFileInGitIsRefused(t *testing.T) {
	repo := &fileRepo{files: map[string]string{}}
	h, a := priceFixtureRepo(t, repo, nil)
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1", "outputPerMillionTokens": "4"})
	if r.Code != http.StatusConflict || repo.opened != 0 || !strings.Contains(r.Body.String(), "no file for gpt") {
		t.Fatalf("%d %s opened %d", r.Code, r.Body, repo.opened)
	}
}

// Another change lands on the base branch between the read of the file and the commit: the manifest is built again from the new file.
func TestProposeUpdateBuildsAgainWhenTheBaseMoves(t *testing.T) {
	path := "ambit/models/gpt.yaml"
	repo := &fileRepo{files: map[string]string{path: strings.Replace(gitModel, "    cachedInputPerMillionTokens: \"0.5\"\n", "", 1)}}
	repo.onRead = func(n int) {
		if n == 1 { // a merge that sets the cached price, after the first read
			repo.files[path] = gitModel
		}
	}
	h, a := priceFixtureRepo(t, repo, &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8"})
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1.8", "outputPerMillionTokens": "8"})
	if r.Code != http.StatusAccepted || repo.refused != 1 || repo.opened != 1 || !strings.Contains(string(repo.recordingRepo.files[0].Content), `cachedInputPerMillionTokens: "0.5"`) {
		t.Fatalf("%d %s refused %d opened %d", r.Code, r.Body, repo.refused, repo.opened)
	}
}

// A base that keeps moving ends in an answer to try again, not in a loop.
func TestProposeUpdateGivesUpWhenTheBaseKeepsMoving(t *testing.T) {
	path := "ambit/models/gpt.yaml"
	repo := &fileRepo{files: map[string]string{path: gitModel}}
	repo.onRead = func(n int) { repo.files[path] = gitModel + fmt.Sprintf("# %d\n", n) }
	h, a := priceFixtureRepo(t, repo, &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8"})
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1.8", "outputPerMillionTokens": "8"})
	if r.Code != http.StatusConflict || repo.opened != 0 || repo.reads != 3 {
		t.Fatalf("%d %s opened %d reads %d", r.Code, r.Body, repo.opened, repo.reads)
	}
}

// A field that the file leaves out gets its default, as in the cluster, so it is not seen as a change of Git.
func TestMergeManifestAppliesDefaultsToTheFile(t *testing.T) {
	g := &GitOps{Repo: &fileRepo{}, Branch: "main", Dir: "ambit"}
	raw := "apiVersion: ambitproject.dev/v1alpha1\nkind: Model\nmetadata:\n  name: gpt\nspec:\n  provider: OpenAI\n  model: gpt-4.1\n"
	before := v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1"}
	after := v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1", DisplayName: "GPT"}
	out, err := g.mergeManifest(t.Context(), "Model", "gpt", before, after, []byte(raw))
	if err != nil || !strings.Contains(string(out), "displayName: GPT") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestProposeUpdateReturnsTheConflictAsGitDiffers(t *testing.T) {
	repo := &fileRepo{files: map[string]string{"ambit/models/gpt.yaml": strings.Replace(gitModel, "GPT", "Other", 1)}}
	g := &GitOps{Repo: repo, Branch: "main", Dir: "ambit"}
	before := v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1", DisplayName: "GPT"}
	after := v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1", DisplayName: "Mine"}
	_, err := g.ProposeUpdate(t.Context(), "Model", "models", "gpt", "user10@example.com", before, after, nil, nil)
	var d *GitDiffers
	if !errors.As(err, &d) || len(d.Paths) != 1 || d.Paths[0] != "spec.displayName" {
		t.Fatalf("%v", err)
	}
}

// With GitHub's own client: the update is built on the file at the base commit, and a manifest built on another file is refused
// before a branch is made.
func TestGitHubUpdateIsBuiltOnTheFileAtTheBaseCommit(t *testing.T) {
	path := "ambit/models/gpt.yaml"
	gh, fake := githubFixture(t, map[string]string{path: gitModel})
	g := &GitOps{Repo: gh, Branch: "main", Dir: "ambit"}
	// the request read the price 2 / 8 without the cached price that Git has since got: it changes the output price only
	before := v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1", DisplayName: "GPT", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-openai"}, Price: &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8"}}
	after := *before.DeepCopy()
	after.Price.OutputPerMillionTokens = "7"
	if _, err := g.ProposeUpdate(t.Context(), "Model", "models", "gpt", "user10@example.com", before, after, nil, nil); err != nil {
		t.Fatal(err)
	}
	got := fake.fileCommits[path]
	if !strings.Contains(got, `cachedInputPerMillionTokens: "0.5"`) || !strings.Contains(got, `outputPerMillionTokens: "7"`) {
		t.Fatalf("committed %q", got)
	}
	n := len(fake.branches)
	manifest, _ := Manifest("Model", "gpt", nil, nil, after)
	_, err := g.propose(t.Context(), "update", "Model", "models", "gpt", "user10@example.com", "", manifest, &Basis{Content: []byte("an older file"), Found: true})
	if !errors.Is(err, ErrBaseMoved) || len(fake.branches) != n {
		t.Fatalf("err %v, branches %d -> %d", err, n, len(fake.branches))
	}
}

const gitRule = `apiVersion: ambitproject.dev/v1alpha1
kind: AccessRule
metadata:
  name: eng
spec:
  groups: [eng]
  models: [general, payroll]
`

func ruleUpdate(t *testing.T, file string, before, after v1.AccessRuleSpec) (*fileRepo, error) {
	t.Helper()
	repo := &fileRepo{files: map[string]string{"ambit/accessrules/eng.yaml": file}}
	g := &GitOps{Repo: repo, Branch: "main", Dir: "ambit"}
	_, err := g.ProposeUpdate(t.Context(), "AccessRule", "accessrules", "eng", "user10@example.com", before, after, nil, nil)
	return repo, err
}

// The audience of one change and the resources of another do not combine into a grant that nobody made: Git added the payroll
// model for Engineering; the request adds Contractors to the rule as it was, which had the general model only.
func TestAccessRuleChangesDoNotMergeFieldByField(t *testing.T) {
	before := v1.AccessRuleSpec{Groups: []string{"eng"}, Models: []string{"general"}}
	after := v1.AccessRuleSpec{Groups: []string{"eng", "contractors"}, Models: []string{"general"}}
	repo, err := ruleUpdate(t, gitRule, before, after)
	var d *GitDiffers
	if !errors.As(err, &d) || !reflect.DeepEqual(d.Paths, []string{"spec.models"}) || repo.opened != 0 {
		t.Fatalf("err %v opened %d", err, repo.opened)
	}
}

// A rule that only the request changed, and a rule that only Git changed, still go through.
func TestAccessRuleOnlyOneSideChanged(t *testing.T) {
	same := v1.AccessRuleSpec{Groups: []string{"eng"}, Models: []string{"general", "payroll"}}
	after := v1.AccessRuleSpec{Groups: []string{"eng", "ml"}, Models: []string{"general", "payroll"}}
	repo, err := ruleUpdate(t, gitRule, same, after)
	if err != nil || !strings.Contains(string(repo.recordingRepo.files[0].Content), "- ml") {
		t.Fatalf("%v", err)
	}
	// Git changed the models; the request changes nothing: the file stays as it is in Git
	old := v1.AccessRuleSpec{Groups: []string{"eng"}, Models: []string{"general"}}
	repo, err = ruleUpdate(t, gitRule, old, old)
	if err != nil || !strings.Contains(string(repo.recordingRepo.files[0].Content), "- payroll") {
		t.Fatalf("%v", err)
	}
}

// A budget's group and caps belong together: Git moved the budget to another group, and the request raises the cap shown for the old one.
func TestBudgetChangesDoNotMergeFieldByField(t *testing.T) {
	file := "apiVersion: ambitproject.dev/v1alpha1\nkind: Budget\nmetadata:\n  name: b\nspec:\n  group: prod\n  groupDollarsPerDay: \"100\"\n"
	repo := &fileRepo{files: map[string]string{"ambit/budgets/b.yaml": file}}
	g := &GitOps{Repo: repo, Branch: "main", Dir: "ambit"}
	before := v1.BudgetSpec{Group: "eng", GroupDollarsPerDay: "100"}
	after := v1.BudgetSpec{Group: "eng", GroupDollarsPerDay: "500"}
	_, err := g.ProposeUpdate(t.Context(), "Budget", "budgets", "b", "user10@example.com", before, after, nil, nil)
	var d *GitDiffers
	if !errors.As(err, &d) || repo.opened != 0 {
		t.Fatalf("err %v opened %d", err, repo.opened)
	}
}

// The file must be the object that the request names, one object, and with only fields that this version knows.
func TestMergeManifestRefusesFilesItCannotChangeSafely(t *testing.T) {
	g := &GitOps{Repo: &fileRepo{}, Branch: "main", Dir: "ambit"}
	spec := v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1"}
	head := "apiVersion: ambitproject.dev/v1alpha1\nkind: Model\nmetadata:\n  name: gpt\nspec:\n  provider: OpenAI\n  model: gpt-4.1\n"
	for name, raw := range map[string]string{
		"another name": strings.Replace(head, "name: gpt", "name: other", 1),
		"another kind": strings.Replace(head, "kind: Model", "kind: Budget", 1),
		"two objects":  head + "---\n" + head,
		"two objects, a comment after the separator": head + "--- # second\n" + head,
		"two objects, CRLF line ends":                strings.ReplaceAll(head+"---\n"+head, "\n", "\r\n"),
		"invalid YAML":                               "kind: [Model\nmetadata: {",
		"another apiVersion":                         strings.Replace(head, "v1alpha1", "v1beta9", 1),
		"a field not known":                          head + "  futureField: true\n",
	} {
		_, err := g.mergeManifest(t.Context(), "Model", "gpt", spec, spec, []byte(raw))
		var inv *InvalidChange
		if !errors.As(err, &inv) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := g.mergeManifest(t.Context(), "Model", "gpt", spec, spec, []byte("# a comment\n---\n"+head)); err != nil {
		t.Fatalf("a leading separator and a comment: %v", err)
	}
}

// A number keeps all its digits; false, "" and 0 in the file are the same as a field that the live object leaves out.
func TestMerge3NumbersAndEmptyValues(t *testing.T) {
	big := json.Number("9007199254740995")
	var bad []string
	got := merge3(map[string]any{"cap": big}, map[string]any{"cap": big, "x": "1"}, map[string]any{"cap": big, "x": ""}, "spec", &bad)
	if len(bad) != 0 || !reflect.DeepEqual(got, map[string]any{"cap": big, "x": "1"}) {
		t.Fatalf("%v %v", got, bad)
	}
	if !same(json.Number("9007199254740995"), json.Number("9007199254740995")) || same(json.Number("9007199254740995"), json.Number("9007199254740996")) {
		t.Fatal("numbers compared by value in float64")
	}
	if !same(map[string]any{"all": false, "s": []any{map[string]any{"name": "a", "arguments": []any{}}}}, map[string]any{"s": []any{map[string]any{"name": "a"}}}) {
		t.Fatal("empty values differ")
	}
}

// The file of one object with CRLF line ends and a separator with a comment is a file of one object, and is changed.
func TestMergeManifestAcceptsOneObjectWithCRLFAndASeparatorComment(t *testing.T) {
	g := &GitOps{Repo: &fileRepo{}, Branch: "main", Dir: "ambit"}
	spec := v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1"}
	head := "--- # the model\napiVersion: ambitproject.dev/v1alpha1\nkind: Model\nmetadata:\n  name: gpt\nspec:\n  provider: OpenAI\n  model: gpt-4.1\n---\n# nothing else\n"
	if _, err := g.mergeManifest(t.Context(), "Model", "gpt", spec, spec, []byte(strings.ReplaceAll(head, "\n", "\r\n"))); err != nil {
		t.Fatal(err)
	}
}

// Issue #611 review: every refused change is recorded with a fixed reason. A conflict with Git is one.
func TestGitConflictRefusalIsRecorded(t *testing.T) {
	repo := &fileRepo{files: map[string]string{"ambit/models/gpt.yaml": strings.Replace(gitModel, `"8"`, `"9"`, 1)}}
	h, a, cat := priceFixtureCat(t, repo, &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8"})
	sink := sinkFor(t, cat)
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "2", "outputPerMillionTokens": "7.2"})
	if r.Code != http.StatusConflict {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	wantRefusal(t, sink, map[string]string{"ambit.kind": "refusal", "ambit.refusal.area": "console-api", "ambit.refusal": "gitops-conflict",
		"ambit.actor": "user10@example.com", "ambit.actor.role": "admin", "ambit.refusal.route": "PUT /api/models/{name}/price", "ambit.refusal.status": "409"})
}

func TestGitFileMissingAndUnchangeableRefusalsAreRecorded(t *testing.T) {
	for _, c := range []struct {
		name, file, reason string
		code               int
	}{
		{"no file", "", "gitops-not-in-git", http.StatusConflict},
		{"two objects", gitModel + "---\n" + gitModel, "gitops-file-not-changeable", http.StatusBadRequest},
		{"invalid YAML", "kind: [Model\n", "gitops-file-not-changeable", http.StatusBadRequest},
	} {
		repo := &fileRepo{files: map[string]string{}}
		if c.file != "" {
			repo.files["ambit/models/gpt.yaml"] = c.file
		}
		h, a, cat := priceFixtureCat(t, repo, nil)
		sink := sinkFor(t, cat)
		r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1", "outputPerMillionTokens": "4"})
		if r.Code != c.code || repo.opened != 0 {
			t.Fatalf("%s: %d %s opened %d", c.name, r.Code, r.Body, repo.opened)
		}
		wantRefusal(t, sink, map[string]string{"ambit.refusal": c.reason, "ambit.refusal.status": itoa(c.code)})
	}
}

// The file in Git holds a value that the cluster refuses (not a field that this version does not know): the merged manifest fails the
// final validation, and that 400 is recorded because Git's content causes it.
func TestMergedManifestRefusedBecauseOfTheFileIsRecorded(t *testing.T) {
	repo := &fileRepo{files: map[string]string{"ambit/models/gpt.yaml": strings.Replace(gitModel, "provider: OpenAI", "provider: NotAProvider", 1)}}
	h, a, cat := priceFixtureCat(t, repo, &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8", CachedInputPerMillionTokens: "0.5"})
	sink := sinkFor(t, cat)
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1", "outputPerMillionTokens": "4"})
	if r.Code != http.StatusBadRequest || repo.opened != 0 || !strings.Contains(r.Body.String(), "provider") {
		t.Fatalf("%d %s opened %d", r.Code, r.Body, repo.opened)
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal": "gitops-merged-invalid", "ambit.refusal.status": "400", "ambit.actor": "user10@example.com"})
}

// A repository that cannot be read is a failure of the Git host (502), recorded under its own reason.
type failingRead struct{ fileRepo }

func (failingRead) ReadFile(context.Context, string, string) ([]byte, bool, error) {
	return nil, false, errors.New("github: 500")
}

func TestGitReadErrorIsRecordedAndNothingIsOpened(t *testing.T) {
	repo := &failingRead{}
	h, a, cat := priceFixtureCat(t, repo, nil)
	sink := sinkFor(t, cat)
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1", "outputPerMillionTokens": "4"})
	if r.Code != http.StatusBadGateway || len(repo.recordingRepo.files) != 0 || !strings.Contains(r.Body.String(), "could not read the file") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal": "gitops-read-failed", "ambit.refusal.status": "502"})
}

// A base that keeps moving is refused and recorded.
func TestGitBaseMovedRefusalIsRecorded(t *testing.T) {
	repo := &fileRepo{files: map[string]string{"ambit/models/gpt.yaml": gitModel}}
	repo.onRead = func(n int) { repo.files["ambit/models/gpt.yaml"] = gitModel + fmt.Sprintf("# moved %d\n", n) }
	h, a, cat := priceFixtureCat(t, repo, &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8"})
	sink := sinkFor(t, cat)
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1", "outputPerMillionTokens": "4"})
	if r.Code != http.StatusConflict || repo.opened != 0 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal": "gitops-base-moved", "ambit.refusal.status": "409"})
}

// HTTP level, a Budget in GitOps mode, with a file in Git. A Budget is changed as a whole: the file that equals the live object is
// changed; a file that differs from it (a change that is merged and not synced) is a conflict, recorded, with no pull request.
func TestBudgetEditOnAFileInGit(t *testing.T) {
	const same = "apiVersion: ambitproject.dev/v1alpha1\nkind: Budget\nmetadata:\n  name: eng-a\nspec:\n  group: eng.a\n  userRequestsPerDay: 5\n"
	for _, c := range []struct {
		name, file   string
		code, opened int
	}{
		{"file equals the live object", same, http.StatusAccepted, 1},
		{"file has a merged change", strings.Replace(same, "5", "9", 1), http.StatusConflict, 0},
	} {
		_, cl, a := serversFixture(t)
		repo := &recordingRepo{existing: map[string]string{"ambit/budgets/eng-a.yaml": c.file}}
		cat := &Catalog{Client: cl, Namespace: testNS, GitOps: &GitOps{Repo: repo, Repository: "acme/config", Branch: "main", Dir: "ambit"}}
		h := NewServer(a, testSPA, LoginOptions{}, cat)
		sink := sinkFor(t, cat)
		if err := cl.Create(t.Context(), &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng-a", Namespace: testNS},
			Spec: v1.BudgetSpec{Group: "eng.a", UserRequestsPerDay: ptr.To[int64](5)}}); err != nil {
			t.Fatal(err)
		}
		r := do(t, h, "PUT", "/api/budgets/eng-a", user(a, "user10@example.com", RoleAdmin), BudgetInput{Group: "eng.a", UserRequestsPerDay: ptr.To[int64](7), Version: budgetV(t, cl, "eng-a")})
		if r.Code != c.code || len(repo.files) != c.opened {
			t.Fatalf("%s: %d %s, %d files", c.name, r.Code, r.Body, len(repo.files))
		}
		if c.opened == 1 && !strings.Contains(string(repo.files[0].Content), "userRequestsPerDay: 7") {
			t.Fatalf("%s: %s", c.name, repo.files[0].Content)
		}
		if c.opened == 0 {
			wantRefusal(t, sink, map[string]string{"ambit.refusal": "gitops-conflict", "ambit.refusal.route": "PUT /api/budgets/{name}"})
		}
	}
}
