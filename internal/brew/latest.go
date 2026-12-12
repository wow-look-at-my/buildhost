// latest.go builds the digests of each project's latest release off the tap refresh.

package brew

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/pkgfail"
	"github.com/wow-look-at-my/buildhost/internal/repackage"
)

// latestDigestSlots bounds how many latest-release digests build at once.
const latestDigestSlots = 2

// latestDigests holds one job per project whose latest release still lacks a
// digest.
type latestDigests struct {
	mu   sync.Mutex
	jobs map[int64]*latestJob
	sem  chan struct{}
}

type latestJob struct {
	want    latestWant
	running int64
	cancel  context.CancelFunc
	// done holds a channel per release a refresh waits for.
	done map[int64]chan struct{}
}

type latestWant struct {
	project   db.Project
	release   db.Release
	artifacts []db.PlatformArtifact
	baseURL   string
}

// wantLatestDigests makes sure the digests of release, the latest release of
// project, get built, and returns a channel. That channel closes when the
// job is done with that release.
func (h *Handler) wantLatestDigests(project db.Project, release db.Release, artifacts []db.PlatformArtifact, baseURL string) <-chan struct{} {
	l := &h.latest
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.jobs == nil {
		l.jobs = map[int64]*latestJob{}
		l.sem = make(chan struct{}, latestDigestSlots)
	}
	job := l.jobs[project.ID]
	if job == nil {
		job = &latestJob{done: map[int64]chan struct{}{}}
		l.jobs[project.ID] = job
		job.want = latestWant{project, release, artifacts, baseURL}
		go h.runLatestJob(project.ID, job)
	} else if job.want.release.ID != release.ID {
		job.want = latestWant{project, release, artifacts, baseURL}
		if job.running != release.ID && job.cancel != nil {
			job.cancel()
		}
	}
	ch := job.done[release.ID]
	if ch == nil {
		ch = make(chan struct{})
		job.done[release.ID] = ch
	}
	return ch
}

func (h *Handler) runLatestJob(projectID int64, job *latestJob) {
	l := &h.latest
	for {
		l.mu.Lock()
		want := job.want
		ctx, cancel := context.WithCancel(context.Background())
		job.running, job.cancel = want.release.ID, cancel
		l.mu.Unlock()

		err := h.buildLatestDigests(ctx, l.sem, want)
		superseded := ctx.Err() != nil
		cancel()
		switch {
		case err == nil:
			pkgfail.Clear("brew", want.project.Name, "")
		case !superseded:
			slog.Error("brew tap: latest release digest failed", "project", want.project.Name,
				"version", want.release.Version, "err", err)
			pkgfail.Record("brew", want.project.Name, "", want.release.Version, err)
		}

		l.mu.Lock()
		job.running, job.cancel = 0, nil
		if ch := job.done[want.release.ID]; ch != nil && job.want.release.ID == want.release.ID {
			close(ch)
			delete(job.done, want.release.ID)
		}
		// A refresh that waits for a release this job dropped renders it again and
		// keeps the formula.
		for id, ch := range job.done {
			if id != job.want.release.ID {
				close(ch)
				delete(job.done, id)
			}
		}
		finished := job.want.release.ID == want.release.ID
		if finished {
			delete(l.jobs, projectID)
		}
		l.mu.Unlock()

		if err == nil {
			// The live lineages hold the formula of this project.
			h.markTapLineagesStale()
		}
		if finished {
			return
		}
	}
}

// releasePublished starts the digests of a release that is now its project's
// latest. The first tap request after a publish then finds them built.
func (h *Handler) releasePublished(ctx context.Context, project db.Project, release db.Release) {
	if !repackage.BrewEligibleProjectName(project.Name) {
		return
	}
	ctx = context.WithoutCancel(ctx)
	latest, err := h.DB.GetLatestRelease(ctx, project.ID)
	if errors.Is(err, db.ErrNotFound) || (err == nil && latest.ID != release.ID) {
		return
	}
	var artifacts []db.PlatformArtifact
	if err == nil {
		artifacts, err = h.DB.ListArtifactsByPlatform(ctx, latest.ID)
	}
	if err != nil {
		slog.ErrorContext(ctx, "brew tap: the digests of a published release did not start", "project", project.Name,
			"version", release.Version, "err", err)
		return
	}
	h.wantLatestDigests(project, *latest, artifacts, "")
}

// awaitDigests waits until every channel closes, or until max passes.
func awaitDigests(waits []<-chan struct{}, max time.Duration) {
	if len(waits) == 0 {
		return
	}
	timer := time.NewTimer(max)
	defer timer.Stop()
	for _, ch := range waits {
		select {
		case <-ch:
		case <-timer.C:
			return
		}
	}
}

// buildLatestDigests builds the digest of every platform slot of want.
func (h *Handler) buildLatestDigests(ctx context.Context, sem chan struct{}, want latestWant) error {
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-sem }()
	for _, a := range want.artifacts {
		if _, _, ok := brewPlatform(a.Artifact); !ok {
			continue
		}
		_, err := h.cachedPayloadSHA256(ctx, a)
		if err == nil {
			continue
		}
		if !errors.Is(err, errDigestPending) {
			return err
		}
		if _, err := payloadGenerate(h, ctx, want.project, want.release, a, want.baseURL); err != nil {
			return err
		}
	}
	return nil
}
