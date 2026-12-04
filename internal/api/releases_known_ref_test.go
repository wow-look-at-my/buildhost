package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/buildhost/internal/auth"
	"github.com/wow-look-at-my/buildhost/internal/db"
)

func TestRefNamesBranch(t *testing.T) {
	assert.True(t, refNamesBranch("refs/heads/feature/x", "feature/x"))
	assert.True(t, refNamesBranch("refs/tags/v1.2.3", "v1.2.3"))
	assert.True(t, refNamesBranch("refs/pull/7/merge", "7/merge"))
	assert.False(t, refNamesBranch("refs/pull/7/merge", "feature/x"), "a fork's branch name is not the run's ref")
	assert.False(t, refNamesBranch("refs/heads/main", "nightly"))
	assert.False(t, refNamesBranch("refs/heads/main", ""))
	assert.False(t, refNamesBranch("", "main"))
}

// The deleted-branch pass deletes only for a ref that buildhost has proof of.
// The proof at publish is the run's own token: its repository is the
// project's and its ref is the git_branch names.
func TestCreateRelease_RecordsTheRefTheTokenProves(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	ctx := context.Background()

	proj := &db.Project{Name: "knownref", Versioning: db.VersioningAuto, GithubRepo: "o/knownref", GithubRepoID: "111"}
	require.NoError(t, h.DB.CreateProject(ctx, proj))

	create := func(branch string, repo *auth.OIDCRepoIdentity) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/projects/knownref/releases", strings.NewReader(jsonDoc(t, map[string]any{"git_branch": branch})))
		req.SetPathValue("project", "knownref")
		req = withProjectRoute(req, proj)
		rctx := writeToken(req.Context(), "read,write")
		if repo != nil {
			rctx = auth.WithOIDCRepo(rctx, *repo)
		}
		rec := httptest.NewRecorder()
		h.CreateRelease(rec, req.WithContext(rctx))
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	}
	known := func(branch string) bool {
		t.Helper()
		ok, err := h.DB.IsRefKnown(ctx, proj.ID, branch)
		require.NoError(t, err)
		return ok
	}

	create("feature/x", &auth.OIDCRepoIdentity{RepoPath: "o/knownref", RepoID: "111", Ref: "refs/heads/feature/x"})
	assert.True(t, known("feature/x"), "the token of the project's repository names this branch")

	create("7/merge", &auth.OIDCRepoIdentity{RepoPath: "o/knownref", RepoID: "111", Ref: "refs/pull/7/merge"})
	assert.True(t, known("7/merge"))

	create("fork-branch", &auth.OIDCRepoIdentity{RepoPath: "o/knownref", RepoID: "111", Ref: "refs/pull/8/merge"})
	assert.False(t, known("fork-branch"), "the label is not the ref the run is for")

	create("nightly", &auth.OIDCRepoIdentity{RepoPath: "o/knownref", RepoID: "111", Ref: "refs/heads/main"})
	assert.False(t, known("nightly"), "a channel name is not a ref")

	create("elsewhere", &auth.OIDCRepoIdentity{RepoPath: "o/other", RepoID: "999", Ref: "refs/heads/elsewhere"})
	assert.False(t, known("elsewhere"), "the ref belongs to another repository")

	create("by-token", nil)
	assert.False(t, known("by-token"), "a stored token proves no ref")
}
