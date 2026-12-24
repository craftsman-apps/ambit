package console

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/validate"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

// A change to an object in GitOps mode is built on the file in Git, not on the live object (issue #611). The live object
// can be older than the file: a change was merged and Argo CD has not synced it yet. A manifest built from the live object
// would then undo that change in every field the request did not set.
//
// The merge is three-way, per field of spec: base is the live spec the request started from, ours is the spec the request
// made from it, theirs is the file in Git at the commit the pull request branches from.
//   - a field the request did not change comes from Git, so a merged change stays;
//   - a field the request changed is written, when Git still has the base value (or the same new value);
//   - a field that the request and Git both changed, to different values, is a conflict: no pull request is opened.
//
// A list is one value; two changes to the same list are a conflict.
//
// The fields of an access rule (who, which models, which servers) and of a budget (which group, which caps) belong together:
// a merge field by field can combine an audience of one change with the resources of another into a grant that nobody made.
// For these kinds the spec is one value: the request and Git must not both have changed it.
// ponytail: a plain per-field merge for other kinds; a kind whose fields belong together is added to atomicSpec.
var atomicSpec = map[string]bool{"AccessRule": true, "Budget": true}

// ErrBaseMoved means the base branch got a commit between the read of the file and the commit of the pull request.
var ErrBaseMoved = errors.New("the configuration repository changed while the pull request was prepared")

// ErrNotInGit means the object has no file in the repository: it was made outside Git, or its deletion is merged and not synced.
// Writing the live object back would bring a deleted object back.
var ErrNotInGit = errors.New("the repository has no file for this object")

// The fixed reasons of the refusals that the content of the file in Git causes (the refusal records of the console API).
const (
	reasonFileNotChangeable = "gitops-file-not-changeable"
	reasonMergedInvalid     = "gitops-merged-invalid"
)

// ErrGitRead means the file of the object could not be read from the repository.
var ErrGitRead = errors.New("could not read the file in the repository")

// GitDiffers is the refusal of a change that conflicts with a change in Git that is not applied to the cluster yet.
type GitDiffers struct {
	Name  string
	Paths []string
}

func (e *GitDiffers) Error() string {
	return fmt.Sprintf("the file of %s in Git has a different value for %s than the cluster, and this change sets it too (a change that is merged and not synced yet)", e.Name, strings.Join(e.Paths, ", "))
}

// Basis is the content of a file that a manifest was built from; a nil Content with Found false is a file that was not there.
type Basis struct {
	Content []byte
	Found   bool
}

// ProposeUpdate opens a pull request that changes one object from before to after (the specs the request read and made),
// on top of the file that is in Git now. Without a file in Git, the object is written as after.
func (g *GitOps) ProposeUpdate(ctx context.Context, kind, plural, name, by string, before, after any, labels, annotations map[string]string) (PullRequest, error) {
	for range 3 {
		raw, found, err := g.Repo.ReadFile(ctx, g.Branch, g.ObjectPath(plural, name))
		if err != nil {
			return PullRequest{}, fmt.Errorf("%w: %w", ErrGitRead, err)
		}
		if !found {
			return PullRequest{}, fmt.Errorf("%s: %w", g.ObjectPath(plural, name), ErrNotInGit)
		}
		manifest, err := g.mergeManifest(ctx, kind, name, before, after, raw)
		if err != nil {
			return PullRequest{}, err
		}
		pr, err := g.propose(ctx, "update", kind, plural, name, by, "", manifest, &Basis{Content: raw, Found: found})
		if !errors.Is(err, ErrBaseMoved) {
			return pr, err
		}
	}
	return PullRequest{}, ErrBaseMoved
}

// mergeManifest is the file in Git with the request's change applied. The metadata stays as it is in the file.
func (g *GitOps) mergeManifest(ctx context.Context, kind, name string, before, after any, raw []byte) ([]byte, error) {
	obj, err := decodeOneObject(raw)
	if err != nil {
		return nil, &InvalidChange{Reason: reasonFileNotChangeable, Problems: []string{"the file of " + name + " in Git cannot be changed by the console: " + err.Error()}}
	}
	if md, _ := obj["metadata"].(map[string]any); obj["apiVersion"] != v1.GroupVersion.String() || obj["kind"] != kind || md["name"] != name {
		return nil, &InvalidChange{Reason: reasonFileNotChangeable, Problems: []string{fmt.Sprintf("the file of %s in Git holds %v %v %v", name, obj["apiVersion"], obj["kind"], md["name"])}}
	}
	v, err := validator()
	if err != nil {
		return nil, err
	}
	// Defaults are applied in place, as the API server does, so that a field the file leaves out compares with the live value.
	// The other problems are reported when the merged manifest is validated before the pull request is opened. A field that this
	// version does not know is pruned here, and the merge would drop it from the file: the change is refused instead.
	problems, err := v.Object(ctx, obj)
	if err != nil {
		return nil, err
	}
	var unknown []string
	for _, p := range problems {
		if strings.HasPrefix(p, "unknown field") {
			unknown = append(unknown, p)
		}
	}
	if len(unknown) > 0 {
		return nil, &InvalidChange{Reason: reasonFileNotChangeable, Problems: append([]string{"the file of " + name + " in Git has fields that this version of the console does not know, so it cannot change the file safely"}, unknown...)}
	}
	theirs, err := generic(obj["spec"])
	if err != nil {
		return nil, err
	}
	b, err := generic(before)
	if err != nil {
		return nil, err
	}
	o, err := generic(after)
	if err != nil {
		return nil, err
	}
	var conflicts []string
	var spec any
	if atomicSpec[kind] {
		spec = mergeWhole(b, o, theirs, &conflicts)
	} else {
		spec = merge3(b, o, theirs, "spec", &conflicts)
	}
	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		return nil, &GitDiffers{Name: name, Paths: conflicts}
	}
	md, _ := obj["metadata"].(map[string]any)
	if md == nil {
		md = map[string]any{"name": name}
	}
	return yaml.Marshal(map[string]any{"apiVersion": v1.GroupVersion.String(), "kind": kind, "metadata": md, "spec": spec})
}

// decodeOneObject reads the one object of a file. The documents are split as Argo CD and `ambit validate` split them
// (k8s.io/apimachinery's YAML reader: "--- # comment", CRLF line ends), so that a second object is never left out of the new
// file without being seen. A document without content (a comment) is not an object.
func decodeOneObject(raw []byte) (map[string]any, error) {
	rd := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(raw)))
	var found map[string]any
	for {
		doc, err := rd.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		obj, err := validate.Decode(doc)
		if err != nil {
			return nil, fmt.Errorf("not valid YAML: %w", err)
		}
		if len(obj) == 0 {
			continue
		}
		if found != nil {
			return nil, errors.New("the file holds more than one object; the console changes a file of one object")
		}
		found = obj
	}
	if found == nil {
		return nil, errors.New("the file holds no object")
	}
	return found, nil
}

// generic is x as plain JSON values (maps, lists, strings, json.Number, bool, nil); a number keeps all its digits.
func generic(x any) (any, error) {
	j, err := json.Marshal(x)
	if err != nil {
		return nil, err
	}
	var out any
	d := json.NewDecoder(bytes.NewReader(j))
	d.UseNumber()
	return out, d.Decode(&out)
}

// mergeWhole is merge3 for a spec that is one value: the request and Git must not both have changed it. The paths of the
// conflict are the top-level fields that Git changed, which the request's change cannot be combined with.
func mergeWhole(b, o, t any, bad *[]string) any {
	switch {
	case same(o, b):
		return t
	case same(t, b), same(t, o):
		return o
	}
	var changed []string
	tm, _ := t.(map[string]any)
	bm, _ := b.(map[string]any)
	for k := range union(bm, tm) {
		if !same(bm[k], tm[k]) {
			changed = append(changed, "spec."+k)
		}
	}
	if len(changed) == 0 {
		changed = []string{"spec"}
	}
	*bad = append(*bad, changed...)
	return o
}

// merge3 returns the merged value, nil for a field that is not there. Paths of the conflicts go to bad.
func merge3(b, o, t any, path string, bad *[]string) any {
	switch {
	case same(o, b):
		return t
	case same(t, b), same(t, o):
		return o
	}
	om, oOK := o.(map[string]any)
	tm, tOK := t.(map[string]any)
	bm, bOK := b.(map[string]any)
	if oOK && tOK && (bOK || b == nil) {
		out := map[string]any{}
		for k := range union(bm, om, tm) {
			if r := merge3(bm[k], om[k], tm[k], path+"."+k, bad); r != nil {
				out[k] = r
			}
		}
		return out
	}
	*bad = append(*bad, path)
	return o
}

func union(ms ...map[string]any) map[string]struct{} {
	out := map[string]struct{}{}
	for _, m := range ms {
		for k := range m {
			out[k] = struct{}{}
		}
	}
	return out
}

// A rule that this relies on: no field of Ambit's kinds means something else for false, "", 0 or an empty list than for a missing field
// (checked for AccessRule, Budget, Model and Connection). A new field that does must not be added without changing same().
// same compares two values; a field that is not there, null, false, "", 0, an empty map and an empty list are the same
// (the live object leaves out what is empty, and a file in Git can say it).
func same(a, b any) bool { return reflect.DeepEqual(prune(a), prune(b)) }

func prune(x any) any {
	switch v := x.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range v {
			if p := prune(e); p != nil {
				out[k] = p
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case []any:
		if len(v) == 0 {
			return nil
		}
		out := make([]any, len(v))
		for i, e := range v {
			if out[i] = prune(e); out[i] == nil {
				out[i] = map[string]any{} // an element keeps its place in the list
			}
		}
		return out
	case bool:
		if !v {
			return nil
		}
	case string:
		if v == "" {
			return nil
		}
	case json.Number:
		if f, err := v.Float64(); err == nil && f == 0 {
			return nil
		}
	}
	return x
}
