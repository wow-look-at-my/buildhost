-- name: GetRetentionSettings :one
SELECT keep_n, recency_hours, branch_keep_n, branch_ttl_days, deleted_branch_days FROM retention_settings WHERE id = 1;

-- name: SeedRetentionSettings :exec
INSERT OR IGNORE INTO retention_settings (id, keep_n, recency_hours, branch_keep_n, branch_ttl_days, deleted_branch_days) VALUES (1, ?, ?, ?, ?, ?);

-- name: UpdateRetentionSettings :exec
INSERT INTO retention_settings (id, keep_n, recency_hours, branch_keep_n, branch_ttl_days, deleted_branch_days, updated_at)
VALUES (1, ?, ?, ?, ?, ?, datetime('now'))
ON CONFLICT(id) DO UPDATE SET
    keep_n = excluded.keep_n,
    recency_hours = excluded.recency_hours,
    branch_keep_n = excluded.branch_keep_n,
    branch_ttl_days = excluded.branch_ttl_days,
    deleted_branch_days = excluded.deleted_branch_days,
    updated_at = datetime('now');

-- name: IsBlobReferenced :one
-- Global (un-scoped) generalization of BlobBelongsToProject: is this content
-- blob referenced by ANY row, in ANY project? Used by the GC sweep to decide
-- whether a freed candidate key is safe to delete from storage.
SELECT EXISTS(
    SELECT 1 FROM artifacts a
      WHERE a.storage_key = sqlc.arg(key) OR a.stripped_storage_key = sqlc.arg(key) OR a.debug_storage_key = sqlc.arg(key)
    UNION ALL SELECT 1 FROM packaged_artifacts pa WHERE pa.storage_key = sqlc.arg(key)
    UNION ALL SELECT 1 FROM sites s               WHERE s.storage_key = sqlc.arg(key)
    UNION ALL SELECT 1 FROM oci_blob_links obl    WHERE obl.storage_key = sqlc.arg(key)
    UNION ALL SELECT 1 FROM goproxy_versions gv   WHERE gv.zip_storage_key = sqlc.arg(key)
    UNION ALL SELECT 1 FROM run_files rf          WHERE rf.storage_key = sqlc.arg(key)
    UNION ALL SELECT 1 FROM cache_entries ce      WHERE ce.storage_key = sqlc.arg(key)
    UNION ALL SELECT 1 FROM mirror_blobs mb       WHERE mb.storage_key = sqlc.arg(key)
) AS referenced;

-- name: ListReleaseBlobKeys :many
-- Every (storage key, size) a release's artifacts (raw + stripped + debug) and
-- their packaged artifacts reference. Collected BEFORE the cascade delete so the
-- sweep can re-check each key for surviving references and attribute freed bytes.
SELECT a.storage_key AS k, a.size AS sz FROM artifacts a WHERE a.release_id = sqlc.arg(release_id) AND a.storage_key != ''
UNION
SELECT a.stripped_storage_key, a.stripped_size FROM artifacts a WHERE a.release_id = sqlc.arg(release_id) AND a.stripped_storage_key != ''
UNION
SELECT a.debug_storage_key, a.debug_size FROM artifacts a WHERE a.release_id = sqlc.arg(release_id) AND a.debug_storage_key != ''
UNION
SELECT pa.storage_key, pa.size FROM packaged_artifacts pa JOIN artifacts a ON pa.artifact_id = a.id
  WHERE a.release_id = sqlc.arg(release_id) AND pa.storage_key != '';

-- name: DeleteReleasePackagedArtifacts :exec
DELETE FROM packaged_artifacts WHERE artifact_id IN (SELECT id FROM artifacts WHERE release_id = ?);

-- name: DeleteReleaseDownloadEvents :exec
DELETE FROM download_events WHERE artifact_id IN (SELECT id FROM artifacts WHERE release_id = ?);

-- name: DeleteReleaseDownloadCounts :exec
DELETE FROM download_counts WHERE artifact_id IN (SELECT id FROM artifacts WHERE release_id = ?);

-- name: DeleteReleaseOCITags :exec
DELETE FROM oci_tags WHERE release_id = ?;

-- name: DeleteReleaseArtifacts :exec
DELETE FROM artifacts WHERE release_id = ?;

-- name: RetireReleaseVersion :exec
-- Runs before the release row goes. Only a published release has served a
-- download, so only its version is retired.
INSERT OR IGNORE INTO retired_versions (project_id, version, version_num)
SELECT project_id, version, version_num FROM releases WHERE releases.id = ? AND published = 1;

-- name: CountRetiredVersion :one
SELECT COUNT(*) FROM retired_versions WHERE project_id = ? AND version = ?;

-- name: MarkRefKnown :exec
INSERT OR IGNORE INTO known_refs (project_id, git_branch) VALUES (?, ?);

-- name: CountKnownRef :one
SELECT COUNT(*) FROM known_refs WHERE project_id = ? AND git_branch = ?;

-- name: MarkRefAbsent :exec
-- Keeps the first time, so a later pass does not restart the wait.
INSERT OR IGNORE INTO absent_refs (project_id, git_branch, first_absent_at)
VALUES (sqlc.arg(project_id), sqlc.arg(git_branch), datetime(sqlc.arg(first_absent_at)));

-- name: GetRefAbsentSince :one
SELECT first_absent_at FROM absent_refs WHERE project_id = ? AND git_branch = ?;

-- name: ClearRefAbsent :exec
DELETE FROM absent_refs WHERE project_id = ? AND git_branch = ?;

-- name: DeleteReleaseRow :exec
DELETE FROM releases WHERE id = ?;

-- name: ListEvictableReleases :many
-- Published releases the policy evicts. The default branch keeps
-- max(keep_n, 1) releases, so its tip is always kept. Every other branch keeps
-- max(branch_keep_n, 1), and loses all of them once GitHub deleted the branch
-- before branch_ttl_cutoff. The project's newest published
-- release, anything newer than the recency cutoff, tagged releases and
-- pushed-docker releases (their blobs live in project-scoped oci_blob_links)
-- are never evicted. ListReleaseRetentionFacts and SumReclaimableBytes repeat
-- this predicate; the three must agree.
SELECT r.id, r.project_id, p.name AS project_name, r.git_branch, r.version, r.version_num
FROM releases r
JOIN projects p ON p.id = r.project_id
WHERE r.published = 1
  AND r.created_at < datetime(sqlc.arg(recency_cutoff))
  AND r.id NOT IN (SELECT release_id FROM oci_tags)
  AND r.id NOT IN (SELECT release_id FROM artifacts WHERE kind = 'docker')
  AND r.version_num < (SELECT MAX(r4.version_num) FROM releases r4 WHERE r4.project_id = r.project_id AND r4.published = 1)
  AND CASE WHEN r.git_branch = p.default_branch THEN
      (SELECT COUNT(*) FROM releases r2
        WHERE r2.project_id = r.project_id AND r2.git_branch = r.git_branch
          AND r2.published = 1 AND r2.version_num > r.version_num) >= max(sqlc.arg(keep_n), 1)
  ELSE
      (SELECT COUNT(*) FROM releases r2
        WHERE r2.project_id = r.project_id AND r2.git_branch = r.git_branch
          AND r2.published = 1 AND r2.version_num > r.version_num) >= max(sqlc.arg(branch_keep_n), 1)
      OR EXISTS (SELECT 1 FROM deleted_branches d
        WHERE d.project_id = r.project_id AND d.branch = r.git_branch
          AND d.deleted_at < datetime(sqlc.arg(branch_ttl_cutoff)))
  END
ORDER BY r.project_id, r.git_branch, r.version_num DESC;

-- name: ListDeletedBranchCandidates :many
-- Published releases old enough for the deleted-branch rule, carrying the repo
-- identity and default branch the caller needs to decide each one. This query
-- answers only the half SQLite can see; whether the branch still exists on the
-- origin repository is resolved from GitHub by the caller, which discards every
-- row whose branch is still there.
--
-- There is no tip exemption here, deliberately. A branch that is gone from the
-- remote has no tip to keep, and the point of the rule is that a dead branch's
-- builds age out completely instead of leaving its newest one behind forever.
-- Tagged releases and pushed-docker releases ARE excluded, for the same reasons
-- keep-N excludes them: an OCI tag pins its release, and docker blobs live in
-- project-scoped oci_blob_links that a release cascade does not reach.
SELECT r.id, r.project_id, p.name AS project_name, p.github_repo, p.default_branch,
       r.git_branch, r.version, r.version_num, r.created_at
FROM releases r
JOIN projects p ON p.id = r.project_id
WHERE r.published = 1
  AND r.created_at < datetime(sqlc.arg(age_cutoff))
  AND r.id NOT IN (SELECT release_id FROM oci_tags)
  AND r.id NOT IN (SELECT release_id FROM artifacts WHERE kind = 'docker')
ORDER BY p.name, r.git_branch, r.version_num DESC;

-- name: ListAbandonedReleases :many
-- Unpublished (partial/failed upload) releases older than the cutoff.
--
-- Drafts are deliberately excluded: an unpublished release used to mean only
-- "an upload that never finished", so sweeping them was safe. A draft is an
-- unpublished release its owner MEANT to keep (downloadable by exact version,
-- invisible to latest/brew/apt/npm/OCI), and deleting one because it got old
-- would be deleting the feature.
SELECT r.id, r.project_id, p.name AS project_name, r.git_branch, r.version
FROM releases r
JOIN projects p ON p.id = r.project_id
WHERE r.published = 0 AND r.draft = 0 AND r.created_at < datetime(sqlc.arg(cutoff));

-- name: SumReclaimableBytes :one
-- UPPER BOUND on bytes keep-N would free: the logical sizes of evictable releases'
-- artifacts (raw+stripped+debug) plus their packaged artifacts. Does not subtract
-- blobs still shared with surviving releases, so it overestimates; the gc CLI and
-- sweeper report the exact post-refcount figure.
WITH evictable AS (
    SELECT r.id FROM releases r
    JOIN projects p ON p.id = r.project_id
    WHERE r.published = 1
      AND r.created_at < datetime(sqlc.arg(recency_cutoff))
      AND r.id NOT IN (SELECT release_id FROM oci_tags)
      AND r.id NOT IN (SELECT release_id FROM artifacts WHERE kind = 'docker')
      AND r.version_num < (SELECT MAX(r4.version_num) FROM releases r4 WHERE r4.project_id = r.project_id AND r4.published = 1)
      AND CASE WHEN r.git_branch = p.default_branch THEN
          (SELECT COUNT(*) FROM releases r2
            WHERE r2.project_id = r.project_id AND r2.git_branch = r.git_branch
              AND r2.published = 1 AND r2.version_num > r.version_num) >= max(sqlc.arg(keep_n), 1)
      ELSE
          (SELECT COUNT(*) FROM releases r2
            WHERE r2.project_id = r.project_id AND r2.git_branch = r.git_branch
              AND r2.published = 1 AND r2.version_num > r.version_num) >= max(sqlc.arg(branch_keep_n), 1)
          OR EXISTS (SELECT 1 FROM deleted_branches d
            WHERE d.project_id = r.project_id AND d.branch = r.git_branch
              AND d.deleted_at < datetime(sqlc.arg(branch_ttl_cutoff)))
      END
)
SELECT CAST(
    COALESCE((SELECT SUM(a.size + a.stripped_size + a.debug_size)
              FROM artifacts a WHERE a.release_id IN (SELECT id FROM evictable)), 0)
  + COALESCE((SELECT SUM(pa.size) FROM packaged_artifacts pa
              JOIN artifacts a ON pa.artifact_id = a.id
              WHERE a.release_id IN (SELECT id FROM evictable)), 0)
AS INTEGER) AS reclaimable_bytes;

-- name: ListArtifactFiles :many
-- Every artifact row with the up to three blobs it references (raw, stripped,
-- debug) and the release/project context needed to explain why it is kept.
-- Feeds the retention inventory; the caller expands one row into one entry per
-- non-empty storage key.
SELECT a.id, a.release_id, a.os, a.arch, a.kind, a.filename, a.exe_format,
       a.storage_key, a.size, a.sha256,
       a.stripped_storage_key, a.stripped_size, a.stripped_sha256,
       a.debug_storage_key, a.debug_size,
       a.created_at,
       r.version, r.version_num, r.git_branch, r.published, r.draft,
       r.project_id, p.name AS project_name
FROM artifacts a
JOIN releases r ON r.id = a.release_id
JOIN projects p ON p.id = r.project_id
ORDER BY p.name, r.version_num, a.id;

-- name: ListPackagedFiles :many
-- Every stored repackaged artifact (the OCI layers; other formats stream and
-- are never stored) with its artifact, release and project context.
SELECT pa.id, pa.artifact_id, pa.format, pa.storage_key, pa.size, pa.sha256,
       pa.filename, pa.created_at,
       a.release_id, a.os, a.arch, a.kind,
       r.version, r.version_num, r.git_branch, r.published, r.draft,
       r.project_id, p.name AS project_name
FROM packaged_artifacts pa
JOIN artifacts a ON a.id = pa.artifact_id
JOIN releases r ON r.id = a.release_id
JOIN projects p ON p.id = r.project_id
ORDER BY p.name, r.version_num, pa.id;

-- name: ListOCIBlobFiles :many
-- Every project-scoped OCI blob link. These are not release-scoped, so release
-- eviction never frees them.
SELECT obl.id, obl.project_id, p.name AS project_name, obl.storage_key,
       obl.media_type, obl.size, obl.is_manifest, obl.created_at
FROM oci_blob_links obl
JOIN projects p ON p.id = obl.project_id
ORDER BY p.name, obl.id;

-- name: ListGoproxyBlobFiles :many
-- Every cached Go module zip. Cached upstream modules are not projects, so
-- release eviction never frees them either.
SELECT gv.id, gm.module_path, gv.version, gv.zip_storage_key, gv.zip_size, gv.fetched_at
FROM goproxy_versions gv
JOIN goproxy_modules gm ON gm.id = gv.module_id
WHERE gv.zip_storage_key != ''
ORDER BY gm.module_path, gv.version;

-- name: ListMirrorBlobFiles :many
-- Every blob the registry mirror holds. Mirrored content is not a project, so
-- release eviction never frees it.
SELECT upstream, digest, media_type, storage_key, size, created_at
FROM mirror_blobs
ORDER BY upstream, digest;

-- name: ListReleaseRetentionFacts :many
-- One row per release with the facts the keep-N and abandoned queries decide on:
-- how many newer published releases share its branch, whether that branch is the
-- default one or has expired, whether it is the project's newest release,
-- whether an OCI tag or a docker artifact pins it, and its published/draft
-- state. The inventory turns these into a per-file hold reason, so an operator
-- can see WHY a release is kept instead of only that it is.
SELECT r.id, r.project_id, p.name AS project_name, r.version, r.version_num,
       r.git_branch, r.published, r.draft, r.created_at,
       (SELECT COUNT(*) FROM releases r2
         WHERE r2.project_id = r.project_id
           AND r2.git_branch = r.git_branch
           AND r2.published = 1
           AND r2.version_num > r.version_num) AS newer_published_on_branch,
       CAST(r.git_branch = p.default_branch AS INTEGER) AS on_default_branch,
       CAST(EXISTS (SELECT 1 FROM deleted_branches d
         WHERE d.project_id = r.project_id AND d.branch = r.git_branch
           AND d.deleted_at < datetime(sqlc.arg(branch_ttl_cutoff))) AS INTEGER) AS branch_expired,
       CAST(EXISTS (SELECT 1 FROM deleted_branches d
         WHERE d.project_id = r.project_id AND d.branch = r.git_branch) AS INTEGER) AS branch_deleted,
       CAST(r.version_num = COALESCE((SELECT MAX(r4.version_num) FROM releases r4
         WHERE r4.project_id = r.project_id AND r4.published = 1), -1) AS INTEGER) AS project_newest,
       (SELECT COUNT(*) FROM oci_tags t WHERE t.release_id = r.id) AS oci_tag_count,
       (SELECT COUNT(*) FROM artifacts a WHERE a.release_id = r.id AND a.kind = 'docker') AS docker_artifact_count
FROM releases r
JOIN projects p ON p.id = r.project_id
ORDER BY p.name, r.version_num;

-- name: ListNonDefaultBranchReleases :many
-- Every release, published or not, on a branch other than its project's
-- default, older than the cutoff, for a project linked to a GitHub repo. The
-- deleted-branch sweep asks GitHub which of these branches are gone.
SELECT r.id, r.project_id, p.name AS project_name, p.github_repo, p.default_branch,
       r.git_branch, r.version
FROM releases r
JOIN projects p ON p.id = r.project_id
WHERE r.git_branch != ''
  AND r.git_branch != p.default_branch
  AND p.github_repo != ''
  AND r.created_at < datetime(sqlc.arg(cutoff))
ORDER BY p.name, r.git_branch, r.version_num DESC;
