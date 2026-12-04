// prRefName matches the ref name a pull_request build records: "<number>/merge".

package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var githubRefHTTPClient = &http.Client{Timeout: 10 * time.Second}

// prRefName matches the ref name a pull_request build records: "<number>/merge".
var prRefName = regexp.MustCompile(`^([0-9]+)/(merge|head)$`)

// RepoView reads one repository with one credential.
type RepoView struct {
	repoPath      string
	bearer        string
	id            string
	defaultBranch string
}

// OpenRepoView reads repoPath from GitHub. An error means GitHub did not answer
// for the repository, and nothing about its refs is known.
func OpenRepoView(ctx context.Context, repoPath string) (*RepoView, error) {
	if !validRepoPath(repoPath) {
		return nil, fmt.Errorf("invalid repository %q", repoPath)
	}
	owner, repo, _ := strings.Cut(repoPath, "/")
	v := &RepoView{repoPath: repoPath, bearer: bearerForRepo(ctx, owner, repo)}
	var body struct {
		ID            int64  `json:"id"`
		DefaultBranch string `json:"default_branch"`
	}
	status, err := githubRefGet(ctx, v.bearer, repoPath, "", &body)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("GitHub answered %d for repository %s", status, repoPath)
	}
	if !validRefName(body.DefaultBranch) {
		return nil, fmt.Errorf("GitHub reported no valid default branch for %s", repoPath)
	}
	if body.ID != 0 {
		v.id = strconv.FormatInt(body.ID, 10)
	}
	v.defaultBranch = body.DefaultBranch
	return v, nil
}

// RepoID is GitHub's id for the repository. It is empty when GitHub sent none.
func (v *RepoView) RepoID() string { return v.id }

// DefaultBranch is the repository's default branch on GitHub.
func (v *RepoView) DefaultBranch() string { return v.defaultBranch }

// RefPresent reports whether name still exists on the repository.
func (v *RepoView) RefPresent(ctx context.Context, name string) (bool, error) {
	st, _, err := v.lookup(ctx, name)
	return st.Present, err
}

// RefStatus is what GitHub knows about one ref name of a repository.
type RefStatus struct {
	Present bool
	// Existed is true when GitHub's own history proves the ref was in this repository.
	Existed bool
	// GoneSince is when GitHub recorded the ref gone. It is zero when GitHub gives no time.
	GoneSince time.Time
}

// Ref answers whether name exists on the repository, and for a name that does
// not, what GitHub's history says about it. A closed pull request proves its
// ref existed and gives the close time.
func (v *RepoView) Ref(ctx context.Context, name string) (RefStatus, error) {
	st, fromPR, err := v.lookup(ctx, name)
	if err != nil || st.Present || fromPR {
		return st, err
	}
	return v.branchHistory(ctx, name)
}

// lookup answers from the live refs and from the pull request a "<pr>/merge"
// name stands for. fromPR is true when the pull request settled the history.
func (v *RepoView) lookup(ctx context.Context, name string) (st RefStatus, fromPR bool, err error) {
	if !validRefName(name) || strings.Contains(name, "..") {
		return st, false, fmt.Errorf("invalid ref name %q", name)
	}
	if m := prRefName.FindStringSubmatch(name); m != nil {
		var pr struct {
			State    string    `json:"state"`
			ClosedAt time.Time `json:"closed_at"`
		}
		status, err := githubRefGet(ctx, v.bearer, v.repoPath, "/pulls/"+m[1], &pr)
		if err != nil {
			return st, false, err
		}
		switch {
		case status == http.StatusNotFound:
		case status != http.StatusOK:
			return st, false, fmt.Errorf("GitHub answered %d for pull request %s#%s", status, v.repoPath, m[1])
		case pr.State == "":
			return st, false, fmt.Errorf("GitHub reported no state for pull request %s#%s", v.repoPath, m[1])
		case pr.State == "open":
			return RefStatus{Present: true}, false, nil
		default:
			st, fromPR = RefStatus{Existed: true, GoneSince: pr.ClosedAt}, true
		}
		// A branch or a tag can carry the same name, so the lookups below still run.
	}
	for _, path := range []string{"/branches/" + name, "/git/ref/tags/" + name} {
		status, err := githubRefGet(ctx, v.bearer, v.repoPath, path, nil)
		if err != nil {
			return RefStatus{}, false, err
		}
		if status == http.StatusOK {
			return RefStatus{Present: true}, false, nil
		}
		if status != http.StatusNotFound {
			return RefStatus{}, false, fmt.Errorf("GitHub answered %d for %s%s", status, v.repoPath, path)
		}
	}
	return st, fromPR, nil
}

// branchHistory reads the newest entry of the repository's activity log for the
// branch. Any entry proves the branch existed. A deletion entry gives the time.
func (v *RepoView) branchHistory(ctx context.Context, name string) (RefStatus, error) {
	var entries []struct {
		ActivityType string    `json:"activity_type"`
		Timestamp    time.Time `json:"timestamp"`
	}
	path := "/activity?ref=refs/heads/" + name + "&per_page=1"
	status, err := githubRefGet(ctx, v.bearer, v.repoPath, path, &entries)
	if err != nil {
		return RefStatus{}, err
	}
	// GitHub answers an empty list for a name with no history, so any other status is no answer.
	if status != http.StatusOK {
		return RefStatus{}, fmt.Errorf("GitHub answered %d for the activity of %s branch %s", status, v.repoPath, name)
	}
	if len(entries) == 0 {
		return RefStatus{}, nil
	}
	st := RefStatus{Existed: true}
	if entries[0].ActivityType == "branch_deletion" {
		st.GoneSince = entries[0].Timestamp
	}
	return st, nil
}

// GitHubRepoDefaultBranch asks GitHub for the default branch of repoPath. It
// does not cache.
func GitHubRepoDefaultBranch(ctx context.Context, repoPath string) (string, error) {
	v, err := OpenRepoView(ctx, repoPath)
	if err != nil {
		return "", err
	}
	return v.defaultBranch, nil
}

// GitHubRefPresent reports whether name still exists on repoPath. It does not
// read the repository first, so a caller that deletes on the answer must use
// OpenRepoView.
func GitHubRefPresent(ctx context.Context, repoPath, name string) (bool, error) {
	if !validRepoPath(repoPath) {
		return false, fmt.Errorf("invalid repository %q", repoPath)
	}
	owner, repo, _ := strings.Cut(repoPath, "/")
	v := &RepoView{repoPath: repoPath, bearer: bearerForRepo(ctx, owner, repo)}
	return v.RefPresent(ctx, name)
}

// It returns the status for the caller to classify.
func githubRefGet(ctx context.Context, bearer, repoPath, path string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, gitHubAPIBase+"/repos/"+repoPath+path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "buildhost")
	req.Header.Set("Accept", "application/vnd.github+json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := githubRefHTTPClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK && out != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
			return 0, fmt.Errorf("decode %s%s: %w", repoPath, path, err)
		}
	}
	return resp.StatusCode, nil
}
