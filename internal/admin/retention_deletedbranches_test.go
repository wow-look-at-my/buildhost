package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/buildhost/internal/auth"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/retention"
	"github.com/wow-look-at-my/go-containers/set"
)

type stubRefs struct{ present set.Set[string] }

func (s stubRefs) Open(_ context.Context, repo string) (retention.RepoRefs, error) {
	if repo != "o/app" {
		return nil, errors.New("GitHub answered 404 for repository " + repo)
	}
	return s, nil
}

func (stubRefs) RepoID() string        { return "" }
func (stubRefs) DefaultBranch() string { return "main" }

func (s stubRefs) Ref(_ context.Context, name string) (auth.RefStatus, error) {
	return auth.RefStatus{Present: s.present.Contains(name)}, nil
}

func TestAdminRetention_DeletedBranches(t *testing.T) {
	t.Serial()
	srv, database := newTestServer(t)
	ctx := context.Background()

	prev := refChecker
	refChecker = stubRefs{present: set.Of("live")}
	t.Cleanup(func() { refChecker = prev })

	p := &db.Project{Name: "app", Versioning: db.VersioningAuto, GithubRepo: "o/app"}
	require.NoError(t, database.CreateProject(ctx, p))
	require.NoError(t, database.SetProjectDefaultBranch(ctx, p.ID, "main"))
	for i, branch := range []string{"main", "live", "gone"} {
		r := &db.Release{ProjectID: p.ID, Version: branch, VersionNum: int64(i + 1), GitBranch: branch}
		require.NoError(t, database.CreateRelease(ctx, r))
		require.NoError(t, database.PublishRelease(ctx, r.ID))
	}
	_, err := database.DB.ExecContext(ctx, "UPDATE releases SET created_at = datetime('now', '-40 days')")
	require.NoError(t, err)

	// A deletion needs proof that the branch existed in the repository.
	require.NoError(t, database.MarkRefKnown(ctx, p.ID, "gone"))

	// The first check finds the branch gone and starts the wait. It lists nothing to delete.
	rec := serve(srv, "GET", "/api/retention/deleted-branches", nil)
	require.Equal(t, 200, rec.Code)
	var first map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &first))
	assert.Equal(t, float64(0), first["release_count"])
	for _, b := range first["branches"].([]any) {
		branch := b.(map[string]any)
		if branch["branch"] == "gone" {
			assert.Equal(t, "absent", branch["state"])
			assert.NotEmpty(t, branch["absent_since"])
			assert.NotEmpty(t, branch["delete_after"])
		}
	}
	rec = serve(srv, "POST", "/api/retention/deleted-branches", nil)
	require.Equal(t, 200, rec.Code)
	_, err = database.GetRelease(ctx, p.ID, "gone")
	require.NoError(t, err, "a delete inside the wait removes nothing")

	_, err = database.DB.ExecContext(ctx, "UPDATE absent_refs SET first_absent_at = datetime('now', '-40 days')")
	require.NoError(t, err)

	rec = serve(srv, "GET", "/api/retention/deleted-branches", nil)
	require.Equal(t, 200, rec.Code)
	var plan map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &plan))
	assert.Equal(t, false, plan["enforced"])
	assert.Equal(t, float64(1), plan["release_count"])
	require.Len(t, plan["branches"], 2)
	_, err = database.GetRelease(ctx, p.ID, "gone")
	require.NoError(t, err, "the preview deletes nothing")
	assert.Equal(t, float64(30), plan["deleted_branch_days"])

	// A zero window turns the pass off: the delete removes nothing.
	require.NoError(t, database.UpdateRetentionSettings(ctx, db.RetentionSettings{KeepN: 10, RecencyHours: 24, BranchKeepN: 1, BranchTTLDays: 7, DeletedBranchDays: 0}))
	rec = serve(srv, "POST", "/api/retention/deleted-branches", nil)
	require.Equal(t, 200, rec.Code)
	var off map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &off))
	assert.Equal(t, float64(0), off["release_count"])
	assert.Equal(t, float64(0), off["deleted_branch_days"])
	_, err = database.GetRelease(ctx, p.ID, "gone")
	require.NoError(t, err, "an off pass deletes nothing")
	require.NoError(t, database.UpdateRetentionSettings(ctx, db.RetentionSettings{KeepN: 10, RecencyHours: 24, BranchKeepN: 1, BranchTTLDays: 7, DeletedBranchDays: 30}))

	atomic.AddInt64(&inflightWrites, 1)
	rec = serve(srv, "POST", "/api/retention/deleted-branches", nil)
	atomic.AddInt64(&inflightWrites, -1)
	assert.Equal(t, http.StatusConflict, rec.Code)

	rec = serve(srv, "POST", "/api/retention/deleted-branches", nil)
	require.Equal(t, 200, rec.Code)
	var rep map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rep))
	assert.Equal(t, true, rep["enforced"])
	releases := rep["releases"].([]any)
	require.Len(t, releases, 1)
	assert.Equal(t, "deleted-branch", releases[0].(map[string]any)["reason"])

	_, err = database.GetRelease(ctx, p.ID, "gone")
	assert.ErrorIs(t, err, db.ErrNotFound)
	for _, v := range []string{"main", "live"} {
		_, err = database.GetRelease(ctx, p.ID, v)
		assert.NoError(t, err, "%s must stay", v)
	}
}
