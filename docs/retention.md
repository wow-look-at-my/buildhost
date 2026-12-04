# Retention and garbage collection

`internal/retention/`. Extracted verbatim from CLAUDE.md. Paragraph breaks go at the existing topic boundaries. No wording changed. See also `docs/eviction-policies.md`, on why there is no repackage-cache eviction, and `docs/artifact-storage-records.md`, on how eviction retracts what it published.

Eviction policy and reference-counted garbage collection. It keeps the latest `keep_n` published releases on a project's default branch, and the latest `branch_keep_n` (default 1) on every other branch. It sweeps abandoned (unpublished) uploads. It then deletes content-addressed blobs no longer referenced by anything (the global `db.IsBlobReferenced`, generalizing `BlobBelongsToProject`).

## Deleted branches

A branch deleted on GitHub keeps its releases for `branch_ttl_days` (default 7) after the deletion. After that, every release on it is evicted, tip included. `deleted_branches` records when buildhost learned of the deletion. paths write it:

- The GitHub `delete` webhook records the branch on every project whose `github_repo` matches the payload's `repository.full_name`. The `create` webhook clears the record.
- `retention.SyncDeletedBranches` runs before every gc run (sweeper, `buildhost gc`, the dashboard run button). It lists each repo's branches through the GitHub API and records every release branch GitHub no longer has. It clears a record when the branch exists again. A repo it cannot list changes nothing and is reported as an error. A branch deleted before the sync first saw it gets that first sync as its deletion time.

A project with no `github_repo` never records a deletion, so its branches keep `branch_keep_n` releases indefinitely. The default branch is never marked deleted, and the project's newest published release is never evicted.

The whole eviction runs in one `db.EvictReleases` transaction. It is **rolled back for a dry-run and committed for an enforce**. Report-only and enforce therefore produce same exact results. A blob shared by several evicted releases is freed once. This is the single source of truth for the background sweeper (`cmd/buildhost/serve.go`), the `buildhost gc` CLI, and the **admin dashboard Retention page**.

The policy (keep-N, branch keep-N, the deleted-branch TTL and the recency guard) is **DB-backed and UI-editable**. It is stored in the single-row `retention_settings` table. `SeedRetentionSettings` seeds it from the `BUILDHOST_RETENTION_*` env defaults on first start, with an INSERT OR IGNORE. The dashboard manages it after that. The sweeper and the CLI read it live on each run through `db.GetRetentionSettings` and `retention.ConfigFromSettings`.

The admin endpoints are. They expose the policy, a dry-run preview (`Plan`) and an on-demand enforce. An ENFORCING on-demand run 409s while writes are in flight. It uses the same `admin.InflightWrites` guard the background sweeper uses. As a result, it cannot free a blob a mid-flight hash-reference upload just validated. A report-only run is always allowed.

`keep_n=0` and `branch_keep_n=0` still keep each branch tip, because the keep-N query floors both at `max(keep_n, 1)`. Only a branch deleted on GitHub for longer than the TTL loses its tip.

**Report-only by default.** The background sweeper deletes only when `BUILDHOST_RETENTION_ENFORCE=true`. A manual dashboard or CLI run deletes when the operator confirms it with `--enforce` or the run button. Things are pinned and never evicted: each branch's latest published release, an oci-tagged release, a `kind=docker` release. This is anything newer than the recency guard. Every other branch keeps `branch_keep_n` releases.

The shared `DeleteBlobIfUnreferenced` helper also fixes the sites delete and re-upload paths.

Those called `Store.Delete` unconditionally, which breaks a dedup-shared blob. The background sweeper is opt-in through `BUILDHOST_RETENTION_INTERVAL`, where 0 is off. It defers while writes are in flight (`admin.InflightWrites()`).

NOTE: there is no standalone repackage-cache eviction. A non-OCI format is regenerated per request and never stored. See `docs/eviction-policies.md`. A dedicated docker and OCI blob GC is deferred.

## Deleted branches

The Retention page has a **Deleted branches** card. It runs a separate pass in `internal/retention/deletedbranches.go`, in multiple steps. Only the GitHub check runs in the background, and it never deletes.

- `POST /api/retention/deleted-branches/jobs` starts the check (`WatchPlanDeletedBranches`) as a background job. The check asks GitHub about every branch, which takes longer than the admin server's 30-second write timeout. The request returns at once. Only one check runs at a time. A second start gets 409.
- `GET /api/retention/deleted-branches/jobs/current?since=N` returns the latest check: its state, the branch total, the GitHub request it waits on, and the branch answers from index `N` on. The dashboard polls it each second, adds each answer as it arrives, and shows the full report when the state is `done`. A check outlives the page, so the page shows it again when it opens.
- `POST /api/retention/deleted-branches/delete` with `{"job_id": N}` deletes, in that request, the builds that finished check `N` listed (`DeleteBranchReleases`). It asks GitHub nothing and has the same in-flight guard. It acts only on the latest check, once per check, and skips a listed release that is already gone.

The check lists every release older than the recency guard on a branch other than its project's default, for projects with a `github_repo`. It then asks GitHub about each branch through the mirror.

`buildhost gc` does not run this pass: only the dashboard does, because the dashboard shows a preview first.

The builds of a gone branch go only after the branch stayed gone for the deleted-branch window. The wait counts from the time GitHub recorded the deletion. `auth.RepoView.Ref` reads that time from the repository's activity log, or from `closed_at` for a pull request ref. A branch that went before buildhost had this pass therefore goes at the first delete, when the window passed since GitHub's time. When GitHub gives no time, the first pass that finds the branch gone records the time in `absent_refs`, and a preview counts as a pass. The builds then go when a later pass finds the branch still gone and the window passed since that time.

A pass that finds the branch again removes the record, so a branch that was deleted and pushed again starts a new wait. The window is `deleted_branch_days` in the policy, set on the Retention page and seeded from `BUILDHOST_RETENTION_DELETED_BRANCH_DAYS`.

A window of 0 turns the pass off.

A release's `git_branch` is a free label. A publisher can record a fork's branch, a channel name or a commit there, and GitHub has none of them. The pass therefore deletes only for a name in `known_refs`, which holds each ref buildhost has proof of. A publish adds the name when its own OIDC token comes from the project's repository and names that ref (`refNamesBranch` in `internal/api/releases.go`). A pass adds the name when it finds the ref on GitHub. A pass also adds the name when GitHub's history proves it.

This covers any entry for the branch in the repository's activity log, or a closed pull request for a pull request ref. That history is the proof for a branch that went before buildhost recorded anything. Any other name that is gone gets the state `unverified`, and its builds stay. A deleted tag has no history on GitHub. It stays `unverified` unless a publish or an earlier pass proved it.

A release published before this table existed has no proof until a pass finds its branch on GitHub.

## A deleted version is never used again

A download URL of a published release is served as immutable. A cache can hold its bytes after retention deletes the release. `deleteReleaseRows` therefore writes the version of each published release it deletes to `retired_versions`. `NextVersionNum` counts those numbers, so an auto or next-patch version skips them. `db.CreateRelease` answers `ErrVersionRetired` for a named version that is retired, and the API reports it as a 409. An unpublished release served no download, so its version stays free.

A build records `GITHUB_REF_NAME`. A branch name can also be a tag or `<pr>/merge`. A release goes only when GitHub answered for the repository, the name is not its live default branch. GitHub answered 404 for a branch and a tag of that name. A `<pr>/merge` name goes when its pull request is closed or missing, and no branch or tag carries that name. Any other answer marks the branch `unknown` and keeps it.

One credential reads a repository and all of its refs (`auth.OpenRepoView`). GitHub answers 404 for a private repository that a credential cannot read, so a second credential turns that 404 into a deleted branch. The pass also compares GitHub's repository id with the `github_repo_id` the project records. A different id means another repository holds the name now, and every branch of that project stays `unknown`.

Inside a deleted branch nothing is pinned: the tip, drafts, OCI tags and docker releases all go. Site deployments are out of scope, because a site stores a sanitized branch name that GitHub cannot confirm.

## The file inventory (why so little is reclaimable)

A reclaimable total says how much comes back. It never says what holds the rest. `GET /api/retention/inventory` on the admin port answers that. It returns one entry per stored file, plus the pins that keep it. The Retention page has a **Copy file inventory (JSON)** button and a **Download file inventory (JSON)** button. Both fetch this endpoint and hand you the whole document.

`retention.Inventory` builds it. It reads every table that references a blob. It emits one entry per reference. Each entry carries the storage key, sha256, size, timestamp, project, version, branch, platform, kind and filename. `refs` counts the rows that share that storage key.

A blob with multiple references therefore frees nothing until both releases go.

Each entry carries `holds`, every pin that applies, most permanent first, and `hold`, the first of them:

| hold | what pins the file |
| --- | --- |
| `project-newest` | the project's newest published release |
| `deleted-branch-ttl` | its branch was deleted on GitHub, inside the TTL |
| `branch-tip` | the newest published release on its branch |
| `keep-n` | inside the keep-N window on its branch |
| `recency-guard` | created after the recency cutoff |
| `oci-tag` | an OCI tag points at the release |
| `docker` | a pushed-docker release |
| `draft` | a deliberate draft, never swept |
| `shared-blob` | the release goes, another row still references the bytes |
| `run-file` | a CI run's hand-off, which `internal/runfiles` deletes after the run (`docs/run-files.md`) |
| `cache` | a CI cache entry, which `internal/cicache` evicts when unused or under disk pressure (`docs/cache.md`) |

An empty `hold` with `reclaimable: true` means the current policy frees the blob now. `by_hold` groups the whole server by that reason, biggest first. The top row is the answer to why the reclaimable number is small. `by_role` groups by which table holds the reference.

Sizes are the sizes the database records. They are the logical bytes, not the compressed bytes on disk. `bytes` counts every entry. A shared blob therefore counts once per reference. `blob_bytes` counts each storage key once.

The plan stays the source of truth. `hold` comes from the same facts the eviction queries decide on (`ListReleaseRetentionFacts`). An entry whose derived reason disagrees with the plan is reported as `unknown` and counted in `totals.hold_mismatches`. It is not printed as fact. A non-zero count there means this explanation drifted from `ListEvictableReleases`.
