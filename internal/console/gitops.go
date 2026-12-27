package console

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"sync"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/validate"
	"sigs.k8s.io/yaml"
)

// In GitOps mode the API server does not see a change until it is merged, so the console runs the
// same checks first (the ones `ambit validate` runs in the pull request).
var validator = sync.OnceValues(validate.New)

// InvalidChange is a change the cluster would refuse; the console answers 400 instead of opening a pull request.
type InvalidChange struct {
	Problems []string
	// Reason is set when the cause is the content of the file in Git, not the person's input: the refusal is then recorded
	// under this fixed reason (see writeProposed). Empty: the person's mistake in a form, not recorded.
	Reason string
}

func (e *InvalidChange) Error() string {
	return "the cluster would refuse this: " + strings.Join(e.Problems, "; ")
}

// PullRequester is the Git host; *GitHub implements it.
type PullRequester interface {
	OpenPullRequest(ctx context.Context, branch, title, body string, f FileChange) (PullRequest, error)
	OpenPullRequests(ctx context.Context) ([]PullRequest, error)
	PullRequestState(ctx context.Context, number int) (PullRequestState, error)
	OpenPullRequestFiles(ctx context.Context, branch, title, body string, files []FileChange) (PullRequest, error)
	PullRequestByBranch(ctx context.Context, branch string) (PullRequestState, bool, error)
	DeleteBranch(ctx context.Context, branch string) error
	// ReadFile reads a file at a branch or commit; found is false when it is not there.
	ReadFile(ctx context.Context, ref, path string) (content []byte, found bool, err error)
	// Contains reports whether revision includes commit (revision is commit or a descendant of it).
	Contains(ctx context.Context, commit, revision string) (bool, error)
}

// PullRequestState is where a pull request is: open, merged (with its merge commit) or closed unmerged.
type PullRequestState struct {
	PullRequest
	Merged      bool      `json:"merged"`
	Closed      bool      `json:"closed"`
	MergeCommit string    `json:"mergeCommit,omitempty"`
	MergedAt    time.Time `json:"mergedAt,omitzero"`
}

// GitOps turns console changes into pull requests against the configuration repository that Argo CD
// (or Flux) syncs. Each Ambit object lives at <Dir>/<plural>/<name>.yaml.
type GitOps struct {
	Repo       PullRequester
	Repository string // owner/name, shown in the console
	Branch     string
	Dir        string
}

// ObjectPath is where an object lives in the repository, e.g. ambit/accessrules/eng-time.yaml.
func (g *GitOps) ObjectPath(plural, name string) string {
	return path.Join(g.Dir, plural, name+".yaml")
}

// Manifest renders the object as it should appear in Git: no namespace (the Argo CD Application sets
// it), no status, no server-set metadata.
func Manifest(kind, name string, labels, annotations map[string]string, spec any) ([]byte, error) {
	md := map[string]any{"name": name}
	if len(labels) > 0 {
		md["labels"] = labels
	}
	if len(annotations) > 0 {
		md["annotations"] = annotations
	}
	return yaml.Marshal(map[string]any{"apiVersion": v1.GroupVersion.String(), "kind": kind, "metadata": md, "spec": spec})
}

// Propose opens a pull request that writes (manifest set) or deletes (manifest nil) one object.
func (g *GitOps) Propose(ctx context.Context, verb, kind, plural, name, by string, manifest []byte) (PullRequest, error) {
	return g.propose(ctx, verb, kind, plural, name, by, "", manifest, nil)
}

// ProposeForRequest opens a pull request for an approved ServerRequest. The body carries the request's UID, so a lost
// answer is found only for the same request object, not for another request that reuses its name.
func (g *GitOps) ProposeForRequest(ctx context.Context, verb, kind, plural, name, by, requestUID string, manifest []byte) (PullRequest, error) {
	return g.propose(ctx, verb, kind, plural, name, by, requestUID, manifest, nil)
}

// propose is Propose; basis, when set, is the file that the manifest was built from: the pull request is refused with
// ErrBaseMoved when the file in the base branch is another one at the commit the branch starts from.
func (g *GitOps) propose(ctx context.Context, verb, kind, plural, name, by, requestUID string, manifest []byte, basis *Basis) (PullRequest, error) {
	if manifest != nil {
		v, err := validator()
		if err != nil {
			return PullRequest{}, err
		}
		obj, err := validate.Decode(manifest)
		if err != nil {
			return PullRequest{}, err
		}
		if problems, err := v.Object(ctx, obj); err != nil || len(problems) > 0 {
			inv := &InvalidChange{Problems: problems}
			if basis != nil && basis.Found {
				// The input was checked before; what is left to refuse is the file in Git, or the merge of it with this change.
				inv.Reason = reasonMergedInvalid
			}
			return PullRequest{}, inv
		}
	}
	title := fmt.Sprintf("Ambit: %s %s %s", verb, humanKind(kind), name)
	var b strings.Builder
	fmt.Fprintf(&b, "Requested by %s in the Ambit console.\n", by)
	if requestUID != "" {
		fmt.Fprintf(&b, "Request UID: %s\n", requestUID)
	}
	b.WriteString("\n")
	if manifest != nil {
		fmt.Fprintf(&b, "```yaml\n%s```\n\n", manifest)
	} else {
		fmt.Fprintf(&b, "Deletes `%s`.\n\n", g.ObjectPath(plural, name))
	}
	b.WriteString("Merging this pull request applies the change; Argo CD syncs it to the cluster. Review it like any other change.\n")
	branch := fmt.Sprintf("%s%s-%s-%s-%d", branchPrefix, verb, strings.ToLower(kind), name, time.Now().UnixNano())
	adds := verb == "create" || verb == "add"
	pr, err := g.Repo.OpenPullRequest(ctx, branch, title, b.String(), FileChange{Path: g.ObjectPath(plural, name), Content: manifest, MustBeNew: adds, Basis: basis})
	if err != nil {
		if adds && errors.Is(err, ErrBranchExists) {
			return PullRequest{}, ErrNameRace
		}
		return PullRequest{}, err
	}
	if adds {
		// Two adds of one name in different seconds have different branches and both pass MustBeNew: the older pull request stays.
		prefix := fmt.Sprintf("%s%s-%s-%s-", branchPrefix, verb, strings.ToLower(kind), name)
		if err := g.dropIfNotFirst(ctx, pr, func(b string) bool {
			return isUnixSuffix(strings.TrimPrefix(b, prefix), b != strings.TrimPrefix(b, prefix))
		}); err != nil {
			return PullRequest{}, err
		}
	}
	return pr, nil
}

// isUnixSuffix reports whether s is only digits (the timestamp that ends a console branch name); ok is false when the prefix did not match.
func isUnixSuffix(s string, ok bool) bool {
	if !ok || s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ErrNameRace means another open pull request of the console adds the same object and was opened first.
var ErrNameRace = errors.New("another pull request adds an object of this name")

// nameRace is ErrNameRace with the pull request that stays.
type nameRace struct{ Winner PullRequest }

func (nameRace) Error() string        { return ErrNameRace.Error() }
func (nameRace) Is(target error) bool { return target == ErrNameRace }

// dropIfNotFirst is for an add that two people can make at the same moment: when pr was opened, an older open pull request
// (a lower number) of the console may add the same object (same says so from the branch). Then pr is the second one: its branch
// is deleted, which closes it, and the error is a nameRace (ErrNameRace). The older one stays, whichever of the two looks first.
// pr is open when this runs, so a failure to list or to delete is logged and is not an error of the caller: Git refuses the second
// merge anyway (the two files conflict), and a retry would only open a third pull request.
func (g *GitOps) dropIfNotFirst(ctx context.Context, pr PullRequest, same func(branch string) bool) error {
	prs, err := g.Repo.OpenPullRequests(ctx)
	if err != nil {
		slog.Error("name race: could not list the open pull requests; the new pull request stays open", "pull_request", pr.Number, "err", err)
		return nil
	}
	for _, o := range prs {
		if o.Number < pr.Number && o.Branch != pr.Branch && same(o.Branch) {
			if err := g.Repo.DeleteBranch(context.WithoutCancel(ctx), pr.Branch); err != nil {
				slog.Error("name race: the branch of the newer pull request was not removed; both stay open", "pull_request", pr.Number, "older", o.Number, "err", err)
				return nil
			}
			return nameRace{Winner: o}
		}
	}
	return nil
}

// ErrProposalForOtherRequest means an open pull request for the same kind, name and person belongs to another request.
var ErrProposalForOtherRequest = errors.New("an open pull request belongs to another request")

// FindProposed returns the open pull request that ProposeForRequest made for this verb, kind, name and request UID on
// behalf of by, or nil when there is none. It is for a Propose whose answer was lost: the pull request may be there. A
// pull request of another person's approval (its body names another person) or of another request with the same name
// (its body has another or no request UID) is refused with ErrProposalForOtherRequest.
func (g *GitOps) FindProposed(ctx context.Context, verb, kind, name, by, requestUID string) (*PullRequest, error) {
	prs, err := g.Repo.OpenPullRequests(ctx)
	if err != nil {
		return nil, err
	}
	prefix := fmt.Sprintf("%s%s-%s-%s-", branchPrefix, verb, strings.ToLower(kind), name)
	var other *PullRequest
	for _, pr := range prs {
		// What follows the name is the time and nothing else: "a" must not find the pull request of "a-b".
		if rest, ok := strings.CutPrefix(pr.Branch, prefix); ok && rest != "" && strings.Trim(rest, "0123456789") == "" && strings.EqualFold(pr.Author, by) {
			if requestUID != "" && pr.RequestUID == requestUID {
				return &pr, nil
			}
			if other == nil {
				other = &pr
			}
		}
	}
	if other != nil {
		return nil, fmt.Errorf("%w: %s", ErrProposalForOtherRequest, other.URL)
	}
	return nil, nil
}

// ProposedObject is one manifest of a multi-object change.
type ProposedObject struct {
	Kind, Plural, Name string
	Manifest           []byte
}

// ProposeObjects opens one pull request, one commit, for several objects (e.g. an app and its server).
// The caller must use a branch unique to one change (Task 13 uses one per operation ID): an existing
// branch is reused as it is, and its content is not compared with objs. A new branch is refused with ErrAlreadyInRepo
// when any of the files is on the base branch already: this is for adds, not for changes.
func (g *GitOps) ProposeObjects(ctx context.Context, branch, title, by string, objs []ProposedObject) (PullRequest, error) {
	v, err := validator()
	if err != nil {
		return PullRequest{}, err
	}
	var files []FileChange
	var b strings.Builder
	fmt.Fprintf(&b, "Requested by %s in the Ambit console.\n\n", by)
	for _, o := range objs {
		obj, err := validate.Decode(o.Manifest)
		if err != nil {
			return PullRequest{}, err
		}
		if problems, err := v.Object(ctx, obj); err != nil || len(problems) > 0 {
			return PullRequest{}, &InvalidChange{Problems: problems}
		}
		files = append(files, FileChange{Path: g.ObjectPath(o.Plural, o.Name), Content: o.Manifest, MustBeNew: true})
		fmt.Fprintf(&b, "```yaml\n%s```\n\n", o.Manifest)
	}
	b.WriteString("Merging this pull request applies the change; Argo CD syncs it to the cluster. Review it like any other change.\n")
	return g.Repo.OpenPullRequestFiles(ctx, branch, title, b.String(), files)
}

func humanKind(kind string) string {
	switch kind {
	case "AccessRule":
		return "access rule"
	case "Server":
		return "MCP server"
	}
	return strings.ToLower(kind)
}
