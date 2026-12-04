// RetentionSettings is the UI-editable retention policy (stored as a single row).

package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
)

// RetentionSettings is the stored retention policy. docs/retention.md describes each field.
type RetentionSettings struct {
	KeepN         int
	RecencyHours  int
	BranchKeepN   int
	BranchTTLDays int
	// DeletedBranchDays is how long a branch must stay gone from GitHub before the deleted-branch pass removes its builds.
	DeletedBranchDays int
}

// DefaultRetentionSettings is the policy before the row is seeded.
var DefaultRetentionSettings = RetentionSettings{KeepN: 10, RecencyHours: 24, BranchKeepN: 1, BranchTTLDays: 7, DeletedBranchDays: 30}

// GetRetentionSettings returns the current policy, falling back to built-in
// defaults if the row has not been seeded yet (e.g. the CLI running before any
// server start).
func (d *DB) GetRetentionSettings(ctx context.Context) (RetentionSettings, error) {
	row, err := d.q.GetRetentionSettings(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultRetentionSettings, nil
	}
	if err != nil {
		return RetentionSettings{}, fmt.Errorf("get retention settings: %w", err)
	}
	return RetentionSettings{
		KeepN:             int(row.KeepN),
		RecencyHours:      int(row.RecencyHours),
		BranchKeepN:       int(row.BranchKeepN),
		BranchTTLDays:     int(row.BranchTtlDays),
		DeletedBranchDays: int(row.DeletedBranchDays),
	}, nil
}

// SeedRetentionSettings inserts the initial policy row if absent (INSERT OR
// IGNORE), so a policy edited in the dashboard survives a restart.
func (d *DB) SeedRetentionSettings(ctx context.Context, s RetentionSettings) error {
	return d.q.SeedRetentionSettings(ctx, SeedRetentionSettingsParams{
		KeepN:             int64(s.KeepN),
		RecencyHours:      int64(s.RecencyHours),
		BranchKeepN:       int64(s.BranchKeepN),
		BranchTtlDays:     int64(s.BranchTTLDays),
		DeletedBranchDays: int64(s.DeletedBranchDays),
	})
}

// UpdateRetentionSettings persists a new policy (from the admin dashboard).
func (d *DB) UpdateRetentionSettings(ctx context.Context, s RetentionSettings) error {
	return d.q.UpdateRetentionSettings(ctx, UpdateRetentionSettingsParams{
		KeepN:             int64(s.KeepN),
		RecencyHours:      int64(s.RecencyHours),
		BranchKeepN:       int64(s.BranchKeepN),
		BranchTtlDays:     int64(s.BranchTTLDays),
		DeletedBranchDays: int64(s.DeletedBranchDays),
	})
}

type EvictionPolicy struct {
	KeepN           int64
	BranchKeepN     int64
	RecencyCutoff   time.Time
	BranchTTLCutoff time.Time
}

// sqliteDatetime formats t to match SQLite's datetime('now') text format
func sqliteDatetime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05")
}

// BlobRef is a content-addressed storage key paired with its recorded byte size.
type BlobRef struct {
	Key  string
	Size int64
}

// EvictReleases deletes the given releases. All of their child rows -- each
// release's artifacts, their packaged artifacts and download counts, and any oci
// tags pointing at them. In a single transaction, then determines which of their
// content-addressed blobs are no longer referenced by any surviving row.
//
// When commit is true the deletions are committed and the returned blobs are safe
// for the caller to delete from storage. When commit is false the transaction is
// rolled back -- a dry run that changes nothing -- and the returned blobs are
// exactly what eviction WOULD free.
func (d *DB) EvictReleases(ctx context.Context, releaseIDs []int64, commit bool) (freed []BlobRef, candidateCount int, err error) {
	if len(releaseIDs) == 0 {
		return nil, 0, nil
	}
	// A dry run changes nothing, so it keeps one transaction and reports the exact total.
	if !commit {
		freed, candidates, err := d.evictBatch(ctx, releaseIDs, false)
		return freed, len(candidates), err
	}

	// Each batch commits alone, so the writer connection is free between batches.
	seen := set.New[string]()
	for start := 0; start < len(releaseIDs); start += evictBatchSize {
		batch := releaseIDs[start:min(start+evictBatchSize, len(releaseIDs))]
		part, candidates, err := d.evictBatch(ctx, batch, true)
		for key := range candidates {
			seen.Add(key)
		}
		freed = append(freed, part...)
		if err != nil {
			return freed, seen.Len(), err
		}
	}
	sort.Slice(freed, func(i, j int) bool { return freed[i].Key < freed[j].Key })
	return freed, seen.Len(), nil
}

// evictBatchSize is how many releases one eviction transaction deletes.
var evictBatchSize = 25

// evictBatch deletes the releases in one transaction and answers the blobs nothing references afterwards, with every candidate blob it looked at.
func (d *DB) evictBatch(ctx context.Context, releaseIDs []int64, commit bool) (freed []BlobRef, candidates map[string]int64, err error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	q := New(tx)

	candidates = make(map[string]int64) // key -> max recorded size
	for _, id := range releaseIDs {
		rows, err := q.ListReleaseBlobKeys(ctx, id)
		if err != nil {
			return nil, nil, fmt.Errorf("collect blob keys for release %d: %w", id, err)
		}
		for _, row := range rows {
			if row.K == "" {
				continue
			}
			if row.Sz > candidates[row.K] {
				candidates[row.K] = row.Sz
			}
		}
		if err := deleteReleaseRows(ctx, q, id); err != nil {
			return nil, nil, err
		}
	}

	for key, size := range candidates {
		n, err := q.IsBlobReferenced(ctx, key)
		if err != nil {
			return nil, nil, fmt.Errorf("check blob references: %w", err)
		}
		if n == 0 {
			freed = append(freed, BlobRef{Key: key, Size: size})
		}
	}
	sort.Slice(freed, func(i, j int) bool { return freed[i].Key < freed[j].Key })

	if commit {
		if err := tx.Commit(); err != nil {
			return nil, nil, fmt.Errorf("commit: %w", err)
		}
	}
	// When commit is false the deferred Rollback discards every change.

	return freed, candidates, nil
}

func deleteReleaseRows(ctx context.Context, q *Queries, releaseID int64) error {
	if err := q.DeleteReleasePackagedArtifacts(ctx, releaseID); err != nil {
		return fmt.Errorf("delete packaged artifacts: %w", err)
	}
	if err := q.DeleteReleaseDownloadEvents(ctx, releaseID); err != nil {
		return fmt.Errorf("delete download events: %w", err)
	}
	if err := q.DeleteReleaseDownloadCounts(ctx, releaseID); err != nil {
		return fmt.Errorf("delete download counts: %w", err)
	}
	if err := q.DeleteReleaseOCITags(ctx, releaseID); err != nil {
		return fmt.Errorf("delete oci tags: %w", err)
	}
	if err := q.DeleteReleaseArtifactPlatforms(ctx, releaseID); err != nil {
		return fmt.Errorf("delete artifact platforms: %w", err)
	}
	if err := q.DeleteReleaseArtifacts(ctx, releaseID); err != nil {
		return fmt.Errorf("delete artifacts: %w", err)
	}
	if err := q.RetireReleaseVersion(ctx, releaseID); err != nil {
		return fmt.Errorf("retire version: %w", err)
	}
	if err := q.DeleteReleaseRow(ctx, releaseID); err != nil {
		return fmt.Errorf("delete release: %w", err)
	}
	return nil
}

func (d *DB) IsBlobReferenced(ctx context.Context, key string) (bool, error) {
	n, err := d.q.IsBlobReferenced(ctx, key)
	return n != 0, err
}

// ListEvictableReleases returns the published releases the policy evicts. A
// release pinned by an oci tag or a pushed-docker artifact is not returned.
func (d *DB) ListEvictableReleases(ctx context.Context, p EvictionPolicy) ([]ListEvictableReleasesRow, error) {
	return d.q.ListEvictableReleases(ctx, ListEvictableReleasesParams{
		RecencyCutoff:   sqliteDatetime(p.RecencyCutoff),
		KeepN:           p.KeepN,
		BranchKeepN:     p.BranchKeepN,
		BranchTtlCutoff: sqliteDatetime(p.BranchTTLCutoff),
	})
}

// A later call keeps the first time.
func (d *DB) RefAbsentSince(ctx context.Context, projectID int64, branch string, seenAt time.Time) (time.Time, error) {
	if err := d.q.MarkRefAbsent(ctx, MarkRefAbsentParams{
		ProjectID: projectID, GitBranch: branch, FirstAbsentAt: sqliteDatetime(seenAt),
	}); err != nil {
		return time.Time{}, fmt.Errorf("mark ref absent: %w", err)
	}
	since, err := d.q.GetRefAbsentSince(ctx, GetRefAbsentSinceParams{ProjectID: projectID, GitBranch: branch})
	if err != nil {
		return time.Time{}, fmt.Errorf("read ref absence: %w", err)
	}
	return since, nil
}

// MarkRefKnown records proof that the ref existed in the project's repository.
func (d *DB) MarkRefKnown(ctx context.Context, projectID int64, branch string) error {
	return d.q.MarkRefKnown(ctx, MarkRefKnownParams{ProjectID: projectID, GitBranch: branch})
}

// IsRefKnown reports whether buildhost has proof that the ref existed.
func (d *DB) IsRefKnown(ctx context.Context, projectID int64, branch string) (bool, error) {
	n, err := d.q.CountKnownRef(ctx, CountKnownRefParams{ProjectID: projectID, GitBranch: branch})
	return n != 0, err
}

// ClearRefAbsent forgets an absence, for a branch GitHub holds again.
func (d *DB) ClearRefAbsent(ctx context.Context, projectID int64, branch string) error {
	return d.q.ClearRefAbsent(ctx, ClearRefAbsentParams{ProjectID: projectID, GitBranch: branch})
}

// ListDeletedBranchCandidates returns published releases older than ageCutoff
// that are not pinned by an oci tag or a pushed-docker artifact.
func (d *DB) ListDeletedBranchCandidates(ctx context.Context, ageCutoff time.Time) ([]ListDeletedBranchCandidatesRow, error) {
	return d.q.ListDeletedBranchCandidates(ctx, sqliteDatetime(ageCutoff))
}

// ListAbandonedReleases returns unpublished (partial/failed upload) releases
// older than the cutoff.
func (d *DB) ListAbandonedReleases(ctx context.Context, cutoff time.Time) ([]ListAbandonedReleasesRow, error) {
	return d.q.ListAbandonedReleases(ctx, sqliteDatetime(cutoff))
}

// ListNonDefaultBranchReleases returns the releases older than the cutoff on a
// branch other than their project's default, for projects linked to GitHub.
func (d *DB) ListNonDefaultBranchReleases(ctx context.Context, cutoff time.Time) ([]ListNonDefaultBranchReleasesRow, error) {
	return d.q.ListNonDefaultBranchReleases(ctx, sqliteDatetime(cutoff))
}

// SumReclaimableBytes returns an upper bound on the logical bytes keep-N eviction
// would free (it does not subtract blobs shared with surviving releases). For the
// admin dashboard estimate; the gc CLI and sweeper report the exact figure.
func (d *DB) SumReclaimableBytes(ctx context.Context, p EvictionPolicy) (int64, error) {
	return d.q.SumReclaimableBytes(ctx, SumReclaimableBytesParams{
		RecencyCutoff:   sqliteDatetime(p.RecencyCutoff),
		KeepN:           p.KeepN,
		BranchKeepN:     p.BranchKeepN,
		BranchTtlCutoff: sqliteDatetime(p.BranchTTLCutoff),
	})
}

func (d *DB) ListArtifactFiles(ctx context.Context) ([]ListArtifactFilesRow, error) {
	return d.q.ListArtifactFiles(ctx)
}

// ListPackagedFiles returns every stored repackaged artifact with its context.
func (d *DB) ListPackagedFiles(ctx context.Context) ([]ListPackagedFilesRow, error) {
	return d.q.ListPackagedFiles(ctx)
}

// ListOCIBlobFiles returns every project-scoped OCI blob link.
func (d *DB) ListOCIBlobFiles(ctx context.Context) ([]ListOCIBlobFilesRow, error) {
	return d.q.ListOCIBlobFiles(ctx)
}

// ListGoproxyBlobFiles returns every cached Go module zip.
func (d *DB) ListGoproxyBlobFiles(ctx context.Context) ([]ListGoproxyBlobFilesRow, error) {
	return d.q.ListGoproxyBlobFiles(ctx)
}

// ListMirrorBlobFiles returns every blob the registry mirror holds.
func (d *DB) ListMirrorBlobFiles(ctx context.Context) ([]ListMirrorBlobFilesRow, error) {
	return d.q.ListMirrorBlobFiles(ctx)
}

// ListReleaseRetentionFacts returns, for every release, the facts the eviction
func (d *DB) ListReleaseRetentionFacts(ctx context.Context, branchTTLCutoff time.Time) ([]ListReleaseRetentionFactsRow, error) {
	return d.q.ListReleaseRetentionFacts(ctx, sqliteDatetime(branchTTLCutoff))
}
