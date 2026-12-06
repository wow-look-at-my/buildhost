// RepoView reads one repository with one credential.

package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
)

var githubRefHTTPClient = &http.Client{Timeout: 10 * time.Second}

// RepoView reads one repository with one credential.
type RepoView struct {
	repoPath      string
	bearer        string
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
	v.defaultBranch = body.DefaultBranch
	return v, nil
}

// DefaultBranch is the repository's default branch on GitHub.
func (v *RepoView) DefaultBranch() string { return v.defaultBranch }

const branchPageSize = 100

// Branches lists every branch of the repository. An error means the list is
// not complete, so a caller must not read a missing name as a deleted branch.
func (v *RepoView) Branches(ctx context.Context) (set.Set[string], error) {
	names := set.New[string]()
	for page := 1; ; page++ {
		var items []struct {
			Name string `json:"name"`
		}
		path := fmt.Sprintf("/branches?per_page=%d&page=%d", branchPageSize, page)
		status, err := githubRefGet(ctx, v.bearer, v.repoPath, path, &items)
		if err != nil {
			return set.Set[string]{}, err
		}
		if status != http.StatusOK {
			return set.Set[string]{}, fmt.Errorf("GitHub answered %d for the branches of %s", status, v.repoPath)
		}
		for _, it := range items {
			if it.Name == "" {
				return set.Set[string]{}, fmt.Errorf("GitHub listed a branch with no name for %s", v.repoPath)
			}
			names.Add(it.Name)
		}
		if len(items) < branchPageSize {
			return names, nil
		}
	}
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
