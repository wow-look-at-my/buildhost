package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/retention"
	"github.com/wow-look-at-my/go-containers/set"
)

type stubRefs struct {
	present set.Set[string]
	// gate, when set, holds the branch list until the test sends on it.
	gate chan struct{}
}

func (s stubRefs) Open(_ context.Context, repo string) (retention.RepoRefs, error) {
	if repo != "o/app" {
		return nil, errors.New("GitHub answered 404 for repository " + repo)
	}
	return s, nil
}

func (stubRefs) DefaultBranch() string { return "main" }

func (s stubRefs) Branches(context.Context) (set.Set[string], error) {
	if s.gate != nil {
		<-s.gate
	}
	names := set.Of("main")
	for _, name := range []string{"live", "gone"} {
		if s.present.Contains(name) {
			names.Add(name)
		}
	}
	return names, nil
}

// panicRefs fails the test on any GitHub call.
type panicRefs struct{}

func (panicRefs) Open(context.Context, string) (retention.RepoRefs, error) {
	panic("the delete asked GitHub")
}

func startBranchJob(t *testing.T, srv *Server) (int, map[string]any) {
	t.Helper()
	rec := serve(srv, "POST", "/api/retention/deleted-branches/jobs", nil)
	var out map[string]any
	if rec.Code == http.StatusAccepted {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	}
	return rec.Code, out
}

func deleteChecked(t *testing.T, srv *Server, jobID float64) (int, map[string]any) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"job_id": jobID})
	require.NoError(t, err)
	rec := serve(srv, "POST", "/api/retention/deleted-branches/delete", bytes.NewBuffer(body))
	var out map[string]any
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	}
	return rec.Code, out
}

func pollBranchJob(t *testing.T, srv *Server, since int) map[string]any {
	t.Helper()
	rec := serve(srv, "GET", "/api/retention/deleted-branches/jobs/current?since="+strconv.Itoa(since), nil)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// runBranchJob starts a check, waits for it to end, and returns its id and report.
func runBranchJob(t *testing.T, srv *Server) (float64, map[string]any) {
	t.Helper()
	code, _ := startBranchJob(t, srv)
	require.Equal(t, http.StatusAccepted, code)
	var snap map[string]any
	require.Eventually(t, func() bool {
		snap = pollBranchJob(t, srv, 0)
		return snap["state"] != branchJobRunning
	}, 10*time.Second, 5*time.Millisecond)
	require.Equal(t, branchJobDone, snap["state"], snap["error"])
	return snap["id"].(float64), snap["report"].(map[string]any)
}

func seedBranchProject(t *testing.T, database *db.DB) *db.Project {
	t.Helper()
	ctx := context.Background()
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
	return p
}

func TestAdminRetention_DeletedBranches(t *testing.T) {
	t.Serial()
	srv, database := newTestServer(t)
	ctx := context.Background()

	prev := refChecker
	refChecker = stubRefs{present: set.Of("live")}
	t.Cleanup(func() { refChecker = prev })

	rec := serve(srv, "GET", "/api/retention/deleted-branches/jobs/current", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code, "no pass has run yet")

	p := seedBranchProject(t, database)

	planID, plan := runBranchJob(t, srv)
	assert.Equal(t, false, plan["enforced"])
	assert.Equal(t, float64(1), plan["release_count"])
	require.Len(t, plan["branches"], 2)
	for _, b := range plan["branches"].([]any) {
		branch := b.(map[string]any)
		if branch["branch"] == "gone" {
			assert.Equal(t, "deleted", branch["state"])
		}
	}
	_, err := database.GetRelease(ctx, p.ID, "gone")
	require.NoError(t, err, "the check deletes nothing")
	assert.Equal(t, float64(30), plan["deleted_branch_days"])

	// A zero setting turns the pass off: the delete removes nothing.
	require.NoError(t, database.UpdateRetentionSettings(ctx, db.RetentionSettings{KeepN: 10, BranchKeepN: 1, RecencyHours: 24, DeletedBranchDays: 0}))
	offID, off := runBranchJob(t, srv)
	assert.Equal(t, float64(0), off["release_count"])
	assert.Equal(t, float64(0), off["deleted_branch_days"])
	code, _ := deleteChecked(t, srv, offID)
	require.Equal(t, http.StatusOK, code)
	_, err = database.GetRelease(ctx, p.ID, "gone")
	require.NoError(t, err, "an off pass deletes nothing")
	require.NoError(t, database.UpdateRetentionSettings(ctx, db.RetentionSettings{KeepN: 10, BranchKeepN: 1, RecencyHours: 24, DeletedBranchDays: 30}))

	code, _ = deleteChecked(t, srv, planID)
	assert.Equal(t, http.StatusConflict, code, "a delete acts only on the latest check")

	checkID, _ := runBranchJob(t, srv)
	atomic.AddInt64(&inflightWrites, 1)
	code, _ = deleteChecked(t, srv, checkID)
	atomic.AddInt64(&inflightWrites, -1)
	assert.Equal(t, http.StatusConflict, code)

	// The delete asks GitHub nothing.
	refChecker = panicRefs{}
	code, rep := deleteChecked(t, srv, checkID)
	require.Equal(t, http.StatusOK, code)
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

	code, _ = deleteChecked(t, srv, checkID)
	assert.Equal(t, http.StatusConflict, code, "a delete runs once per check")
}

// The pass runs after its request returns. The job names the repository it
// waits on, and a second pass cannot start beside it.
func TestAdminRetention_DeletedBranchJobIsLive(t *testing.T) {
	t.Serial()
	srv, database := newTestServer(t)

	gate := make(chan struct{})
	prev := refChecker
	refChecker = stubRefs{present: set.Of("live"), gate: gate}
	t.Cleanup(func() { refChecker = prev })
	seedBranchProject(t, database)

	code, started := startBranchJob(t, srv)
	require.Equal(t, http.StatusAccepted, code, "the start returns before GitHub answers")
	assert.Equal(t, branchJobRunning, started["state"])

	code, _ = startBranchJob(t, srv)
	assert.Equal(t, http.StatusConflict, code, "one pass at a time")

	var snap map[string]any
	require.Eventually(t, func() bool {
		snap = pollBranchJob(t, srv, 0)
		return snap["asking"] == "o/app"
	}, 10*time.Second, 5*time.Millisecond, "the job names the request it waits on")
	assert.Equal(t, branchJobRunning, snap["state"])
	assert.Equal(t, float64(2), snap["total"])
	assert.Equal(t, float64(0), snap["checked"], "no branch has an answer before the list loads")
	assert.Equal(t, float64(1), snap["requests"], "one repository answers for both branches")

	gate <- struct{}{}
	require.Eventually(t, func() bool {
		snap = pollBranchJob(t, srv, 1)
		return snap["state"] == branchJobDone
	}, 10*time.Second, 5*time.Millisecond)
	require.Len(t, snap["branches"], 1, "since skips the answers the caller holds")
	// The pass sorts branches by name, so "gone" is first and "live" is second.
	assert.Equal(t, "live", snap["branches"].([]any)[0].(map[string]any)["branch"])
	assert.NotEmpty(t, snap["finished_at"])
	assert.Equal(t, "", snap["asking"])
	require.Len(t, snap["report"].(map[string]any)["branches"], 2)

	rec := serve(srv, "GET", "/api/retention/deleted-branches/jobs/current?since=x", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}
