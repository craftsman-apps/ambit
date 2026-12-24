package console

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GitHub opens pull requests in the configuration repository as a GitHub App. The App's key signs a
// 10-minute JWT, which is exchanged for an installation token limited to this one repository.
type GitHub struct {
	API        string // https://api.github.com, or https://<host>/api/v3 for GitHub Enterprise Server
	Repository string // owner/name
	Branch     string // base branch Argo CD watches
	AppID      string
	Key        *rsa.PrivateKey
	HTTP       *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time
}

// PullRequest is what the console shows after proposing a change.
type PullRequest struct {
	Number     int    `json:"number"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	Branch     string `json:"branch"`
	Author     string `json:"author,omitempty"`
	RequestUID string `json:"requestUID,omitempty"`
}

// ParseAppKey reads the App's PEM private key (PKCS#1, as GitHub issues it, or PKCS#8).
func ParseAppKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	b, _ := pem.Decode(pemBytes)
	if b == nil {
		return nil, errors.New("GitHub App key: no PEM block")
	}
	if k, err := x509.ParsePKCS1PrivateKey(b.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	if err != nil {
		return nil, fmt.Errorf("GitHub App key: %w", err)
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("GitHub App key: not an RSA key")
	}
	return rk, nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// appJWT authenticates as the App itself (RS256), valid for 9 minutes, backdated 60 s for clock drift.
func (g *GitHub) appJWT(now time.Time) (string, error) {
	header := b64([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{"iss": g.AppID, "iat": now.Add(-60 * time.Second).Unix(), "exp": now.Add(9 * time.Minute).Unix()})
	signing := header + "." + b64(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, g.Key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + b64(sig), nil
}

// installationToken returns a cached token, refreshed 5 minutes before GitHub's one-hour expiry.
func (g *GitHub) installationToken(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.token != "" && time.Until(g.expires) > 5*time.Minute {
		return g.token, nil
	}
	jwt, err := g.appJWT(time.Now())
	if err != nil {
		return "", err
	}
	var inst struct {
		ID int64 `json:"id"`
	}
	if err := g.call(ctx, "Bearer "+jwt, http.MethodGet, "/repos/"+g.Repository+"/installation", nil, &inst); err != nil {
		return "", fmt.Errorf("the GitHub App is not installed on %s: %w", g.Repository, err)
	}
	name := g.Repository[strings.Index(g.Repository, "/")+1:]
	body := map[string]any{"repositories": []string{name}, "permissions": map[string]string{"contents": "write", "pull_requests": "write"}}
	var tok struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := g.call(ctx, "Bearer "+jwt, http.MethodPost, "/app/installations/"+strconv.FormatInt(inst.ID, 10)+"/access_tokens", body, &tok); err != nil {
		return "", fmt.Errorf("GitHub installation token: %w", err)
	}
	g.token, g.expires = tok.Token, tok.ExpiresAt
	return g.token, nil
}

// apiError keeps GitHub's status so callers can tell "not found" from real failures.
type apiError struct {
	Status  int
	Message string
}

func (e *apiError) Error() string { return fmt.Sprintf("GitHub returned %d: %s", e.Status, e.Message) }

func isNotFound(err error) bool {
	var e *apiError
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

func (g *GitHub) call(ctx context.Context, auth, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(g.API, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := g.HTTP
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		var m struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &m)
		return &apiError{Status: resp.StatusCode, Message: m.Message}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (g *GitHub) api(ctx context.Context, method, path string, in, out any) error {
	tok, err := g.installationToken(ctx)
	if err != nil {
		return err
	}
	return g.call(ctx, "Bearer "+tok, method, path, in, out)
}

// FileChange is one file to write (Content set) or delete (Content nil) in the pull request.
type FileChange struct {
	Path    string
	Content []byte
	// MustBeNew makes the call fail with ErrAlreadyInRepo when the file exists: a create or add must not replace a merged
	// object that the cluster does not show yet (Argo CD has not synced it).
	MustBeNew bool
	// Basis, when set, is the file that Content was built from. The call fails with ErrBaseMoved when the file at the commit
	// that the branch starts from is another one (an update that is built on the file in Git, issue #611).
	Basis *Basis
}

// ErrBranchExists means the branch of a change exists already (another change of the same name in the same second).
var ErrBranchExists = errors.New("the branch already exists")

// ErrAlreadyInRepo means a create found the file already in the repository.
var ErrAlreadyInRepo = errors.New("the repository already has a file for this object")

// OpenPullRequest commits the change on a new branch off the base branch and opens a pull request.
// ponytail: one file per pull request, which is all the console proposes today; use the Git data
// API (trees) when a change needs several files in one commit.
func (g *GitHub) OpenPullRequest(ctx context.Context, branch, title, body string, f FileChange) (PullRequest, error) {
	repo := "/repos/" + g.Repository
	// The head of the base branch first, then the file at that commit: the branch starts at the commit the file was read from,
	// so a manifest that lands on the base branch in between cannot leave the branch and the file out of step (#526).
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := g.api(ctx, http.MethodGet, repo+"/git/ref/heads/"+url.PathEscape(g.Branch), nil, &ref); err != nil {
		return PullRequest{}, fmt.Errorf("read branch %s: %w", g.Branch, err)
	}
	var existing struct {
		SHA      string `json:"sha"`
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	contents := repo + "/contents/" + escapePath(f.Path)
	err := g.api(ctx, http.MethodGet, contents+"?ref="+url.QueryEscape(ref.Object.SHA), nil, &existing)
	if err != nil && !isNotFound(err) {
		return PullRequest{}, fmt.Errorf("read %s: %w", f.Path, err)
	}
	if f.MustBeNew && existing.SHA != "" {
		return PullRequest{}, fmt.Errorf("%s: %w", f.Path, ErrAlreadyInRepo)
	}
	if f.Basis != nil {
		var current []byte
		if existing.SHA != "" {
			if existing.Encoding != "base64" {
				return PullRequest{}, fmt.Errorf("read %s: unexpected encoding %q", f.Path, existing.Encoding)
			}
			var derr error
			if current, derr = base64.StdEncoding.DecodeString(strings.ReplaceAll(existing.Content, "\n", "")); derr != nil {
				return PullRequest{}, fmt.Errorf("read %s: %w", f.Path, derr)
			}
		}
		if (existing.SHA != "") != f.Basis.Found || !bytes.Equal(current, f.Basis.Content) {
			return PullRequest{}, fmt.Errorf("%s: %w", f.Path, ErrBaseMoved)
		}
	}
	if err := g.api(ctx, http.MethodPost, repo+"/git/refs", map[string]string{"ref": "refs/heads/" + branch, "sha": ref.Object.SHA}, nil); err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.Status == http.StatusUnprocessableEntity {
			return PullRequest{}, fmt.Errorf("create branch %s: %w", branch, ErrBranchExists)
		}
		return PullRequest{}, fmt.Errorf("create branch %s: %w", branch, err)
	}
	change := map[string]any{"message": title, "branch": branch}
	if existing.SHA != "" {
		change["sha"] = existing.SHA
	}
	if f.Content == nil {
		if existing.SHA == "" {
			return PullRequest{}, fmt.Errorf("%s is not in %s on %s; the object was not created through this repository", f.Path, g.Repository, g.Branch)
		}
		err = g.api(ctx, http.MethodDelete, contents, change, nil)
	} else {
		change["content"] = base64.StdEncoding.EncodeToString(f.Content)
		err = g.api(ctx, http.MethodPut, contents, change, nil)
	}
	if err != nil {
		return PullRequest{}, fmt.Errorf("commit %s: %w", f.Path, err)
	}
	var pr struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
	}
	if err := g.api(ctx, http.MethodPost, repo+"/pulls", map[string]string{"title": title, "head": branch, "base": g.Branch, "body": body}, &pr); err != nil {
		return PullRequest{}, fmt.Errorf("open pull request: %w", err)
	}
	return PullRequest{Number: pr.Number, URL: pr.HTMLURL, Title: title, Branch: branch}, nil
}

// ErrPullRequestClosed means the branch's pull request was closed without merging.
var ErrPullRequestClosed = errors.New("pull request closed")

// checkBranch accepts only branches the console creates: ambit/..., with no empty or ".." segment.
func checkBranch(branch string) error {
	rest, ok := strings.CutPrefix(branch, branchPrefix)
	if ok {
		for _, seg := range strings.Split(rest, "/") {
			if seg == "" || seg == ".." {
				ok = false
			}
		}
	}
	if !ok {
		return fmt.Errorf("branch %q is not a console branch (%s<name>)", branch, branchPrefix)
	}
	return nil
}

// OpenPullRequestFiles commits several files in one commit on a new branch and opens a pull request.
// It is safe to repeat for one branch: an existing branch is reused (no second commit) and an
// existing open or merged pull request for it is returned. A closed one is an error.
func (g *GitHub) OpenPullRequestFiles(ctx context.Context, branch, title, body string, files []FileChange) (PullRequest, error) {
	if err := checkBranch(branch); err != nil {
		return PullRequest{}, err
	}
	repo := "/repos/" + g.Repository
	st, found, err := g.PullRequestByBranch(ctx, branch)
	if err != nil {
		return PullRequest{}, err
	}
	if found && st.Closed {
		return PullRequest{}, fmt.Errorf("the pull request for %s was closed; use a new branch: %w", branch, ErrPullRequestClosed)
	}
	if found {
		return st.PullRequest, nil
	}
	err = g.api(ctx, http.MethodGet, repo+"/git/ref/heads/"+escapePath(branch), nil, nil)
	if err == nil {
		return g.openPull(ctx, branch, title, body) // a previous attempt made the branch
	}
	if !isNotFound(err) {
		return PullRequest{}, fmt.Errorf("read branch %s: %w", branch, err)
	}
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := g.api(ctx, http.MethodGet, repo+"/git/ref/heads/"+escapePath(g.Branch), nil, &ref); err != nil {
		return PullRequest{}, fmt.Errorf("read branch %s: %w", g.Branch, err)
	}
	// A new branch only: a retry (the branch exists, above) is not checked again, and its files stay as they were. A file
	// that is on the base branch already, merged and not yet applied by Argo CD, must not be replaced by the add. The files
	// are read at the commit that the new commit is built on, so a merge in between cannot slip past the check.
	for _, f := range files {
		if !f.MustBeNew {
			continue
		}
		var existing struct {
			SHA string `json:"sha"`
		}
		err := g.api(ctx, http.MethodGet, repo+"/contents/"+escapePath(f.Path)+"?ref="+url.QueryEscape(ref.Object.SHA), nil, &existing)
		if err != nil && !isNotFound(err) {
			return PullRequest{}, fmt.Errorf("read %s: %w", f.Path, err)
		}
		if existing.SHA != "" {
			return PullRequest{}, fmt.Errorf("%s: %w", f.Path, ErrAlreadyInRepo)
		}
	}
	var base struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := g.api(ctx, http.MethodGet, repo+"/git/commits/"+ref.Object.SHA, nil, &base); err != nil {
		return PullRequest{}, fmt.Errorf("read %s: %w", g.Branch, err)
	}
	entries := make([]map[string]any, 0, len(files))
	for _, f := range files {
		e := map[string]any{"path": f.Path, "mode": "100644", "type": "blob"}
		if f.Content == nil {
			e["sha"] = nil // delete
		} else {
			e["content"] = string(f.Content)
		}
		entries = append(entries, e)
	}
	var tree struct {
		SHA string `json:"sha"`
	}
	if err := g.api(ctx, http.MethodPost, repo+"/git/trees", map[string]any{"base_tree": base.Tree.SHA, "tree": entries}, &tree); err != nil {
		return PullRequest{}, fmt.Errorf("write files: %w", err)
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	if err := g.api(ctx, http.MethodPost, repo+"/git/commits", map[string]any{"message": title, "tree": tree.SHA, "parents": []string{ref.Object.SHA}}, &commit); err != nil {
		return PullRequest{}, fmt.Errorf("commit: %w", err)
	}
	if err := g.api(ctx, http.MethodPost, repo+"/git/refs", map[string]string{"ref": "refs/heads/" + branch, "sha": commit.SHA}, nil); err != nil {
		return PullRequest{}, fmt.Errorf("create branch %s: %w", branch, err)
	}
	return g.openPull(ctx, branch, title, body)
}

func (g *GitHub) openPull(ctx context.Context, branch, title, body string) (PullRequest, error) {
	var pr struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
	}
	if err := g.api(ctx, http.MethodPost, "/repos/"+g.Repository+"/pulls", map[string]string{"title": title, "head": branch, "base": g.Branch, "body": body}, &pr); err != nil {
		return PullRequest{}, fmt.Errorf("open pull request: %w", err)
	}
	return PullRequest{Number: pr.Number, URL: pr.HTMLURL, Title: title, Branch: branch}, nil
}

// DeleteBranch removes a branch the console created; a missing branch is not an error.
func (g *GitHub) DeleteBranch(ctx context.Context, branch string) error {
	if err := checkBranch(branch); err != nil {
		return err
	}
	err := g.api(ctx, http.MethodDelete, "/repos/"+g.Repository+"/git/refs/heads/"+escapePath(branch), nil, nil)
	var ae *apiError
	if isNotFound(err) || (errors.As(err, &ae) && ae.Status == http.StatusUnprocessableEntity) {
		return nil
	}
	return err
}

// PullRequestByBranch finds the console's pull request for a branch, open or not.
func (g *GitHub) PullRequestByBranch(ctx context.Context, branch string) (PullRequestState, bool, error) {
	if err := checkBranch(branch); err != nil {
		return PullRequestState{}, false, err
	}
	owner := strings.SplitN(g.Repository, "/", 2)[0]
	var prs []struct {
		Number int `json:"number"`
	}
	q := "/repos/" + g.Repository + "/pulls?state=all&per_page=5&head=" + url.QueryEscape(owner+":"+branch)
	if err := g.api(ctx, http.MethodGet, q, nil, &prs); err != nil {
		return PullRequestState{}, false, err
	}
	if len(prs) == 0 {
		return PullRequestState{}, false, nil
	}
	st, err := g.PullRequestState(ctx, prs[0].Number)
	return st, err == nil, err
}

// OpenPullRequests lists the console's open pull requests (branches named ambit/...), newest first.
// It reads every page (up to 1000 open pull requests): a name race must see an older pull request behind many newer ones.
func (g *GitHub) OpenPullRequests(ctx context.Context) ([]PullRequest, error) {
	out := []PullRequest{}
	for page := 1; page <= 10; page++ {
		var prs []struct {
			Number  int    `json:"number"`
			HTMLURL string `json:"html_url"`
			Title   string `json:"title"`
			Head    struct {
				Ref  string `json:"ref"`
				Repo *struct {
					ID int64 `json:"id"`
				} `json:"repo"` // null when the fork was deleted
			} `json:"head"`
			Base struct {
				Repo *struct {
					ID int64 `json:"id"`
				} `json:"repo"`
			} `json:"base"`
			Body string `json:"body"`
		}
		if err := g.api(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls?state=open&per_page=100&page=%d&base=%s", g.Repository, page, url.QueryEscape(g.Branch)), nil, &prs); err != nil {
			return nil, err
		}
		for _, p := range prs {
			// A pull request from a fork can have any branch name: only a branch of this repository is the console's. The
			// repositories are compared by their IDs, which a rename of the configuration repository does not change.
			if strings.HasPrefix(p.Head.Ref, branchPrefix) && p.Head.Repo != nil && p.Base.Repo != nil && p.Head.Repo.ID != 0 && p.Head.Repo.ID == p.Base.Repo.ID {
				out = append(out, PullRequest{Number: p.Number, URL: p.HTMLURL, Title: p.Title, Branch: p.Head.Ref, Author: requestedBy(p.Body), RequestUID: requestUIDFromBody(p.Body)})
			}
		}
		if len(prs) < 100 {
			break
		}
	}
	return out, nil
}

// ReadFile reads a file of the repository at a branch (or commit); found is false when the file is not there.
func (g *GitHub) ReadFile(ctx context.Context, ref, filePath string) (content []byte, found bool, err error) {
	var f struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := g.api(ctx, http.MethodGet, "/repos/"+g.Repository+"/contents/"+escapePath(filePath)+"?ref="+url.QueryEscape(ref), nil, &f); err != nil {
		if isNotFound(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read %s: %w", filePath, err)
	}
	if f.Encoding != "base64" {
		return nil, false, fmt.Errorf("read %s: unexpected encoding %q", filePath, f.Encoding)
	}
	b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
	return b, err == nil, err
}

// PullRequestState reads one pull request of the configuration repository.
func (g *GitHub) PullRequestState(ctx context.Context, number int) (PullRequestState, error) {
	var p struct {
		Number         int       `json:"number"`
		HTMLURL        string    `json:"html_url"`
		Title          string    `json:"title"`
		State          string    `json:"state"`
		Merged         bool      `json:"merged"`
		MergeCommitSHA string    `json:"merge_commit_sha"`
		MergedAt       time.Time `json:"merged_at"`
		Head           struct {
			Ref  string `json:"ref"`
			Repo *struct {
				ID int64 `json:"id"`
			} `json:"repo"` // null when the fork was deleted
		} `json:"head"`
		Base struct {
			Repo *struct {
				ID int64 `json:"id"`
			} `json:"repo"`
		} `json:"base"`
		Body string `json:"body"`
	}
	if err := g.api(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d", g.Repository, number), nil, &p); err != nil {
		return PullRequestState{}, err
	}
	if p.Head.Repo == nil || p.Base.Repo == nil || p.Head.Repo.ID == 0 || p.Head.Repo.ID != p.Base.Repo.ID { // the console never opens one from a fork
		p.Head.Ref = ""
	}
	st := PullRequestState{PullRequest: PullRequest{Number: p.Number, URL: p.HTMLURL, Title: p.Title, Branch: p.Head.Ref, Author: requestedBy(p.Body), RequestUID: requestUIDFromBody(p.Body)},
		Merged: p.Merged, Closed: p.State == "closed" && !p.Merged}
	if p.Merged {
		st.MergeCommit, st.MergedAt = p.MergeCommitSHA, p.MergedAt
	}
	return st, nil
}

// Contains compares commit with revision: "identical" or "ahead" means revision includes commit.
func (g *GitHub) Contains(ctx context.Context, commit, revision string) (bool, error) {
	var c struct {
		Status string `json:"status"`
	}
	if err := g.api(ctx, http.MethodGet, "/repos/"+g.Repository+"/compare/"+url.PathEscape(commit)+"..."+url.PathEscape(revision), nil, &c); err != nil {
		return false, err
	}
	return c.Status == "identical" || c.Status == "ahead", nil
}

const branchPrefix = "ambit/"

// requestedBy reads the "Requested by" line the console writes into every pull request body.
func requestedBy(body string) string {
	for _, line := range strings.Split(body, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "Requested by "); ok && len(strings.Fields(v)) > 0 {
			return strings.Fields(v)[0]
		}
	}
	return ""
}

// requestUIDFromBody reads the "Request UID" line that an approval's pull request body carries, above its YAML block.
func requestUIDFromBody(body string) string {
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "```") {
			break // the manifest starts here, and its text is what the requester wrote
		}
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "Request UID: "); ok && len(strings.Fields(v)) > 0 {
			return strings.Fields(v)[0]
		}
	}
	return ""
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}
