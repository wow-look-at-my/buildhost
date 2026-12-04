// releases.go holds the releases code.

package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// LatestBranch is the default value of projects.default_branch (see
const LatestBranch = "master"

// ErrVersionRetired answers a create for the version of a published release that retention deleted.
var ErrVersionRetired = fmt.Errorf("the version was deleted and is never used again: %w", ErrConflict)

func (d *DB) CreateRelease(ctx context.Context, r *Release) error {
	retired, err := d.q.CountRetiredVersion(ctx, CountRetiredVersionParams{ProjectID: r.ProjectID, Version: r.Version})
	if err != nil {
		return fmt.Errorf("check retired version: %w", err)
	}
	if retired != 0 {
		return fmt.Errorf("release %s: %w", r.Version, ErrVersionRetired)
	}
	res, err := d.q.InsertRelease(ctx, InsertReleaseParams{
		ProjectID:  r.ProjectID,
		Version:    r.Version,
		VersionNum: r.VersionNum,
		GitBranch:  r.GitBranch,
		GitCommit:  r.GitCommit,
		Notes:      r.Notes,
		OciUser:    r.OciUser,
		Draft:      r.Draft,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("release %s: %w", r.Version, ErrConflict)
		}
		return fmt.Errorf("insert release: %w", err)
	}
	id, _ := res.LastInsertId()
	r.ID = id
	return nil
}

// NextVersionNum answers the number after the highest one in the project's number line.
// For an auto project that line spans its family, the repo project and each "<repo>/<child>" auto project.
func (d *DB) NextVersionNum(ctx context.Context, projectID int64) (int64, error) {
	maxNum, err := d.q.GetMaxVersionNum(ctx, projectID)
	if err != nil {
		return 0, fmt.Errorf("max version_num: %w", err)
	}
	if maxNum == 0 {
		return 1, nil
	}
	return maxNum + 1, nil
}

func (d *DB) GetRelease(ctx context.Context, projectID int64, version string) (*Release, error) {
	row, err := d.q.GetReleaseByProjectAndVersion(ctx, GetReleaseByProjectAndVersionParams{
		ProjectID: projectID,
		Version:   version,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get release: %w", err)
	}
	return &row, nil
}

// GetLatestRelease resolves the apex "latest" release (no version, no explicit
// branch). The newest published release on the project's default branch
// (projects.default_branch, default "master"), so a push to a feature branch
// cannot hijack "latest". A project whose default branch has no published
func (d *DB) GetLatestRelease(ctx context.Context, projectID int64) (*Release, error) {
	row, err := d.q.GetLatestPublishedReleaseOnDefaultBranch(ctx, projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get latest release: %w", err)
	}
	return &row, nil
}

func (d *DB) GetLatestReleaseByBranch(ctx context.Context, projectID int64, branch string) (*Release, error) {
	row, err := d.q.GetLatestPublishedReleaseByBranch(ctx, GetLatestPublishedReleaseByBranchParams{
		ProjectID: projectID,
		GitBranch: branch,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get latest release by branch: %w", err)
	}
	return &row, nil
}

// ListPublishedReleasesOnDefaultBranch returns every published release on the
// project's default branch, newest first: the set GetLatestRelease picks from.
func (d *DB) ListPublishedReleasesOnDefaultBranch(ctx context.Context, projectID int64) ([]Release, error) {
	return d.q.ListPublishedReleasesOnDefaultBranch(ctx, projectID)
}

func (d *DB) ListReleases(ctx context.Context, projectID int64) ([]Release, error) {
	return d.q.ListReleasesByProject(ctx, projectID)
}

func (d *DB) PublishRelease(ctx context.Context, releaseID int64) error {
	return d.q.PublishRelease(ctx, releaseID)
}
