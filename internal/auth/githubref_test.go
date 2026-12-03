package auth

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func refStub(t *testing.T, found map[string]string) {
	t.Helper()
	withStubGitHub(t, "", func(w http.ResponseWriter, r *http.Request) {
		body, ok := found[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body)
	})
}

func TestGitHubRefPresent_Branch(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{"/repos/o/r/branches/feature/x": `{}`})
	present, err := GitHubRefPresent(context.Background(), "o/r", "feature/x")
	require.NoError(t, err)
	assert.True(t, present)
}

func TestGitHubRefPresent_Tag(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{"/repos/o/r/git/ref/tags/v1.2.3": `{}`})
	present, err := GitHubRefPresent(context.Background(), "o/r", "v1.2.3")
	require.NoError(t, err)
	assert.True(t, present, "a tag build must not read as a deleted branch")
}

func TestGitHubRefPresent_Gone(t *testing.T) {
	t.Serial()
	refStub(t, nil)
	present, err := GitHubRefPresent(context.Background(), "o/r", "feature/x")
	require.NoError(t, err)
	assert.False(t, present)
}

func TestGitHubRefPresent_PullRequest(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{
		"/repos/o/r/pulls/7": `{"state":"open"}`,
		"/repos/o/r/pulls/8": `{"state":"closed"}`,
	})
	open, err := GitHubRefPresent(context.Background(), "o/r", "7/merge")
	require.NoError(t, err)
	assert.True(t, open, "an open pull request keeps its builds")

	closed, err := GitHubRefPresent(context.Background(), "o/r", "8/merge")
	require.NoError(t, err)
	assert.False(t, closed)

	missing, err := GitHubRefPresent(context.Background(), "o/r", "9/merge")
	require.NoError(t, err)
	assert.False(t, missing)
}

func TestGitHubRefPresent_ErrorIsUnknown(t *testing.T) {
	t.Serial()
	withStubGitHub(t, "", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusForbidden)
	})
	_, err := GitHubRefPresent(context.Background(), "o/r", "feature/x")
	assert.Error(t, err, "a 403 must never read as a deleted branch")
}

func TestGitHubRepoDefaultBranch(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{"/repos/o/r": `{"default_branch":"trunk"}`})
	got, err := GitHubRepoDefaultBranch(context.Background(), "o/r")
	require.NoError(t, err)
	assert.Equal(t, "trunk", got)

	_, err = GitHubRepoDefaultBranch(context.Background(), "o/missing")
	assert.Error(t, err, "a repository GitHub does not answer for confirms nothing")
}

// A live branch can be named like a pull request ref.
func TestGitHubRefPresent_BranchNamedLikeAPullRequest(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{
		"/repos/o/r/pulls/7":          `{"state":"closed"}`,
		"/repos/o/r/branches/7/merge": `{}`,
		"/repos/o/r/branches/9/head":  `{}`,
	})
	closed, err := GitHubRefPresent(context.Background(), "o/r", "7/merge")
	require.NoError(t, err)
	assert.True(t, closed, "the branch exists although pull request 7 is closed")

	missing, err := GitHubRefPresent(context.Background(), "o/r", "9/head")
	require.NoError(t, err)
	assert.True(t, missing, "the branch exists although there is no pull request 9")
}

func TestOpenRepoView_ReportsTheRepositoryID(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{"/repos/o/r": `{"id":4242,"default_branch":"trunk"}`})
	v, err := OpenRepoView(context.Background(), "o/r")
	require.NoError(t, err)
	assert.Equal(t, "4242", v.RepoID())
	assert.Equal(t, "trunk", v.DefaultBranch())
}

// The credential that read the repository reads its refs too.
func TestRepoView_KeepsTheCredentialThatOpenedIt(t *testing.T) {
	t.Serial()
	seen := map[string]string{}
	withStubGitHub(t, "first", func(w http.ResponseWriter, r *http.Request) {
		seen[r.URL.Path] = r.Header.Get("Authorization")
		if r.URL.Path == "/repos/o/r" {
			fmt.Fprint(w, `{"id":1,"default_branch":"main"}`)
			return
		}
		http.NotFound(w, r)
	})
	v, err := OpenRepoView(context.Background(), "o/r")
	require.NoError(t, err)

	SetGitHubToken("second")
	_, err = v.RefPresent(context.Background(), "feature")
	require.NoError(t, err)
	assert.Equal(t, "Bearer first", seen["/repos/o/r"])
	assert.Equal(t, "Bearer first", seen["/repos/o/r/branches/feature"])
	assert.Equal(t, "Bearer first", seen["/repos/o/r/git/ref/tags/feature"])
}
