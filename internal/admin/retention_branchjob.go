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

// branchJob is one run of the deleted-branch pass. Its methods implement
// retention.Progress.
type branchJob struct {
	mu         sync.Mutex
	id         int64
	enforce    bool
	state      string
	startedAt  time.Time
	finishedAt time.Time
	total      int
	requests   int
	asking     string
	checks     []retention.BranchCheck
	report     map[string]any
	err        string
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

func (j *branchJob) finish(report map[string]any, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.finishedAt = time.Now()
	j.asking = ""
	if err != nil {
		j.state, j.err = branchJobFailed, err.Error()
		return
	}
	j.state, j.report = branchJobDone, report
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
		"enforce":     j.enforce,
		"state":       j.state,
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
// deleted-branch pass in the background. Body {enforce: bool}: a preview
// unless enforce is true. Only one pass runs at a time.
func (s *Server) apiStartBranchJob(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enforce bool `json:"enforce"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRetentionBody)).Decode(&body); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if body.Enforce {
		if n := InflightWrites(); n > 0 {
			http.Error(w, fmt.Sprintf("%d write(s) in flight; retry when idle", n), http.StatusConflict)
			return
		}
	}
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
	job := &branchJob{id: s.branchJobSeq, enforce: body.Enforce, state: branchJobRunning, startedAt: time.Now()}
	s.branchJob = job
	s.branchJobMu.Unlock()

	// The job outlives the request that started it.
	ctx := context.WithoutCancel(r.Context())
	go s.runBranchJob(ctx, job, settings)

	w.WriteHeader(http.StatusAccepted)
	s.writeJSON(w, job.snapshot(0))
}

func (s *Server) runBranchJob(ctx context.Context, job *branchJob, settings db.RetentionSettings) {
	rep, err := retention.New(s.db, s.store, retention.ConfigFromSettings(settings, job.enforce)).WatchDeletedBranches(ctx, refChecker, job)
	if err != nil {
		slog.ErrorContext(ctx, "deleted-branch pass failed", "enforce", job.enforce, "err", err)
		job.finish(nil, err)
		return
	}
	if job.enforce {
		slog.Warn("deleted-branch builds removed via admin dashboard",
			"releases", rep.Releases(), "blobs_freed", rep.BlobsDeleted, "bytes_freed", rep.ReclaimableBytes)
	}
	out := reportJSON(rep)
	// Zero means the pass is off, which an empty branch list alone does not say.
	out["deleted_branch_days"] = settings.DeletedBranchDays
	job.finish(out, nil)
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
