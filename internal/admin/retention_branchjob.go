// The deleted-branch pass asks GitHub about every branch, which takes longer
// than a request may stay open. The dashboard starts it as a job and polls it.

package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/retention"
)

const (
	branchJobRunning = "running"
	branchJobDone    = "done"
	branchJobFailed  = "failed"
)

// branchJob is one GitHub check of the deleted-branch pass. Its methods
// implement retention.Progress.
type branchJob struct {
	mu         sync.Mutex
	id         int64
	state      string
	startedAt  time.Time
	finishedAt time.Time
	total      int
	requests   int
	asking     string
	checks     []retention.BranchCheck
	report     map[string]any
	err        string
	// deletable is what the check found deletable. A delete takes it once.
	deletable []retention.ReleaseRef
	deleted   bool
}

func (j *branchJob) Total(n int) {
	j.mu.Lock()
	j.total = n
	j.mu.Unlock()
}

func (j *branchJob) Asking(what string) {
	j.mu.Lock()
	j.requests++
	j.asking = what
	j.mu.Unlock()
}

func (j *branchJob) Checked(c retention.BranchCheck) {
	j.mu.Lock()
	j.checks = append(j.checks, c)
	j.mu.Unlock()
}

func (j *branchJob) finish(report map[string]any, deletable []retention.ReleaseRef, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.finishedAt = time.Now()
	j.asking = ""
	if err != nil {
		j.state, j.err = branchJobFailed, err.Error()
		return
	}
	j.state, j.report, j.deletable = branchJobDone, report, deletable
}

// takeDeletable gives the builds a finished check found deletable, one time.
func (j *branchJob) takeDeletable() ([]retention.ReleaseRef, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	switch {
	case j.state == branchJobRunning:
		return nil, fmt.Errorf("the check is still running")
	case j.state == branchJobFailed:
		return nil, fmt.Errorf("the check failed: check the branches again")
	case j.deleted:
		return nil, fmt.Errorf("the builds of this check are already deleted: check the branches again")
	}
	j.deleted = true
	refs := j.deletable
	j.deletable = nil
	return refs, nil
}

// snapshot returns the job with the branch answers from index since on. The
// "next" field is the since value for the next poll.
func (j *branchJob) snapshot(since int) map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	if since < 0 || since > len(j.checks) {
		since = len(j.checks)
	}
	out := map[string]any{
		"id":          j.id,
		"state":       j.state,
		"deleted":     j.deleted,
		"started_at":  rfc3339OrEmpty(j.startedAt),
		"finished_at": rfc3339OrEmpty(j.finishedAt),
		"total":       j.total,
		"checked":     len(j.checks),
		"requests":    j.requests,
		"asking":      j.asking,
		"branches":    branchChecksJSON(j.checks[since:]),
		"next":        len(j.checks),
		"error":       j.err,
	}
	if j.report != nil {
		out["report"] = j.report
	}
	return out
}

// apiStartBranchJob (POST /api/retention/deleted-branches/jobs) starts the
// GitHub check of the deleted-branch pass in the background. The job never
// deletes. Only one check runs at a time.
func (s *Server) apiStartBranchJob(w http.ResponseWriter, r *http.Request) {
	settings, err := s.db.GetRetentionSettings(r.Context())
	if err != nil {
		s.retentionError(w, r, err)
		return
	}

	s.branchJobMu.Lock()
	if cur := s.branchJob; cur != nil {
		cur.mu.Lock()
		running := cur.state == branchJobRunning
		cur.mu.Unlock()
		if running {
			s.branchJobMu.Unlock()
			http.Error(w, "a deleted-branch pass is already running", http.StatusConflict)
			return
		}
	}
	s.branchJobSeq++
	job := &branchJob{id: s.branchJobSeq, state: branchJobRunning, startedAt: time.Now()}
	s.branchJob = job
	s.branchJobMu.Unlock()

	// The job outlives the request that started it.
	ctx := context.WithoutCancel(r.Context())
	go s.runBranchJob(ctx, job, settings)

	w.WriteHeader(http.StatusAccepted)
	s.writeJSON(w, job.snapshot(0))
}

func (s *Server) runBranchJob(ctx context.Context, job *branchJob, settings db.RetentionSettings) {
	rep, err := retention.New(s.db, s.store, retention.ConfigFromSettings(settings, false)).WatchPlanDeletedBranches(ctx, refChecker, job)
	if err != nil {
		slog.ErrorContext(ctx, "deleted-branch check failed", "err", err)
		job.finish(nil, nil, err)
		return
	}
	out := reportJSON(rep)
	// Zero means the pass is off, which an empty branch list alone does not say.
	out["deleted_branch_days"] = settings.DeletedBranchDays
	job.finish(out, rep.DeletedBranchReleases, nil)
}

// apiDeleteCheckedBranches (POST /api/retention/deleted-branches/delete)
// deletes the builds that a finished check listed, in this request, and asks
// GitHub nothing. Body {job_id}: the check the operator looked at. A delete
// runs once per check.
func (s *Server) apiDeleteCheckedBranches(w http.ResponseWriter, r *http.Request) {
	var body struct {
		JobID int64 `json:"job_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRetentionBody)).Decode(&body); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if n := InflightWrites(); n > 0 {
		http.Error(w, fmt.Sprintf("%d write(s) in flight; retry when idle", n), http.StatusConflict)
		return
	}
	s.branchJobMu.Lock()
	job := s.branchJob
	s.branchJobMu.Unlock()
	if job == nil || job.id != body.JobID {
		http.Error(w, "that check is not the latest one: check the branches again", http.StatusConflict)
		return
	}
	refs, err := job.takeDeletable()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	settings, err := s.db.GetRetentionSettings(r.Context())
	if err != nil {
		s.retentionError(w, r, err)
		return
	}
	rep, err := retention.New(s.db, s.store, retention.ConfigFromSettings(settings, true)).DeleteBranchReleases(r.Context(), refs)
	if err != nil {
		s.retentionError(w, r, err)
		return
	}
	slog.Warn("deleted-branch builds removed via admin dashboard",
		"check", job.id, "releases", rep.Releases(), "blobs_freed", rep.BlobsDeleted, "bytes_freed", rep.ReclaimableBytes)
	out := reportJSON(rep)
	out["deleted_branch_days"] = settings.DeletedBranchDays
	s.writeJSON(w, out)
}

// apiBranchJob (GET /api/retention/deleted-branches/jobs/current?since=N)
// returns the latest pass, with the branch answers from index N on.
func (s *Server) apiBranchJob(w http.ResponseWriter, r *http.Request) {
	since := 0
	if v := r.URL.Query().Get("since"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			http.Error(w, "since must be a whole number", http.StatusBadRequest)
			return
		}
		since = n
	}
	s.branchJobMu.Lock()
	job := s.branchJob
	s.branchJobMu.Unlock()
	if job == nil {
		http.Error(w, "no deleted-branch pass has run since the server started", http.StatusNotFound)
		return
	}
	s.writeJSON(w, job.snapshot(since))
}
