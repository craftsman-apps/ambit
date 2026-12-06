package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/validate"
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

// ErrBaseMoved means the base branch got a commit between the read of the file and the commit of the pull request.
var ErrBaseMoved = errors.New("the configuration repository changed while the pull request was prepared")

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
			return PullRequest{}, err
		}
		var manifest []byte
		if found {
			if manifest, err = g.mergeManifest(ctx, kind, name, before, after, raw); err != nil {
				return PullRequest{}, err
			}
		} else if manifest, err = Manifest(kind, name, labels, annotations, after); err != nil {
			return PullRequest{}, err
		}
		pr, err := g.propose(ctx, "update", kind, plural, name, by, manifest, &Basis{Content: raw, Found: found})
		if !errors.Is(err, ErrBaseMoved) {
			return pr, err
		}
	}
	return PullRequest{}, ErrBaseMoved
}

// mergeManifest is the file in Git with the request's change applied. The metadata stays as it is in the file.
func (g *GitOps) mergeManifest(ctx context.Context, kind, name string, before, after any, raw []byte) ([]byte, error) {
	obj, err := validate.Decode(raw)
	if err != nil {
		return nil, fmt.Errorf("the file of %s in Git is not valid YAML: %w", name, err)
	}
	v, err := validator()
	if err != nil {
		return nil, err
	}
	// Defaults are applied in place, as the API server does, so that a field the file leaves out compares with the live value.
	// Problems are not reported here: the merged manifest is validated before the pull request is opened.
	_, _ = v.Object(ctx, obj)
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
	spec := merge3(b, o, theirs, "spec", &conflicts)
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

// generic is x as plain JSON values (maps, lists, strings, float64, bool, nil).
func generic(x any) (any, error) {
	j, err := json.Marshal(x)
	if err != nil {
		return nil, err
	}
	var out any
	return out, json.Unmarshal(j, &out)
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

// same compares two values; a field that is not there, null, an empty map and an empty list are the same.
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
	}
	return x
}
