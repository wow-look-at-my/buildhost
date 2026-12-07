# Retention and garbage collection

`internal/retention/`. Extracted verbatim from CLAUDE.md. Paragraph breaks go at the existing topic boundaries. No wording changed. See also `docs/eviction-policies.md`, on why there is no repackage-cache eviction, and `docs/artifact-storage-records.md`, on how eviction retracts what it published.

Eviction policy and reference-counted garbage collection. Keeps the latest `BUILDHOST_RETENTION_KEEP_N` published releases on a project's default branch, the latest `branch_keep_n` on every other branch (the dashboard policy value. `BUILDHOST_RETENTION_BRANCH_KEEP_N` seeds it), and sweeps abandoned (unpublished) uploads, then deletes content-addressed blobs no longer referenced by anything (the global `db.IsBlobReferenced`, generalizing `BlobBelongsToProject`).

The whole eviction runs in one `db.EvictReleases` transaction. It is **rolled back for a dry-run and committed for an enforce**. Report-only and enforce therefore produce same exact results. A blob shared by several evicted releases is freed once. This is the single source of truth for the background sweeper (`cmd/buildhost/serve.go`), the `buildhost gc` CLI, and the **admin dashboard Retention page**.

The policy, keep-N, branch keep-N and the recency guard, is **DB-backed and UI-editable**. It is stored in the single-row `retention_settings` table. `SeedRetentionSettings` seeds it from the `BUILDHOST_RETENTION_*` env defaults on first start, with an INSERT OR IGNORE. The dashboard manages it after that. The sweeper and the CLI read it live on each run through `db.GetRetentionSettings` and `retention.ConfigFromSettings`.

The admin endpoints are. They expose the policy, a dry-run preview (`Plan`) and an on-demand enforce. An ENFORCING on-demand run 409s while writes are in flight. It uses the same `admin.InflightWrites` guard the background sweeper uses. As a result, it cannot free a blob a mid-flight hash-reference upload just validated. A report-only run is always allowed.

`keep_n=0` and `branch_keep_n=0` still keep each branch tip, because the keep-N query floors both at `max(..., 1)`.

**Report-only by default.** The background sweeper deletes only when `BUILDHOST_RETENTION_ENFORCE=true`. A manual dashboard or CLI run deletes when the operator confirms it with `--enforce` or the run button. Things are pinned and never evicted: each branch's latest published release, an oci-tagged release, a `kind=docker` release. This is anything newer than the recency guard. The shared `DeleteBlobIfUnreferenced` helper also fixes the sites delete and re-upload paths.

Those called `Store.Delete` unconditionally, which breaks a dedup-shared blob. The background sweeper is opt-in through `BUILDHOST_RETENTION_INTERVAL`, where 0 is off. It defers while writes are in flight (`admin.InflightWrites()`).

NOTE: there is no standalone repackage-cache eviction. A non-OCI format is regenerated per request and never stored. See `docs/eviction-policies.md`. A dedicated docker and OCI blob GC is deferred.

## Deleted branches

The Retention page has a **Deleted branches** card. It runs a separate pass in `internal/retention/deletedbranches.go`, in multiple steps. The GitHub check and the delete each run in the background, and the check never deletes.

- `POST /api/retention/deleted-branches/jobs` starts the check (`WatchPlanDeletedBranches`) as a background job. The check asks GitHub about every branch, which takes longer than the admin server's 30-second write timeout. The request returns at once. Only one check runs at a time. A second start gets 409.
- `GET /api/retention/deleted-branches/jobs/current?since=N` returns the latest check: its state, the branch total, the GitHub request it waits on, and the branch answers from index `N` on. The dashboard polls it each second, adds each answer as it arrives, and shows the full report when the state is `done`. A check outlives the page, so the page shows it again when it opens. The card's "Copy check (JSON)" and "Download check (JSON)" buttons export this endpoint's answer with `since=0`. The export is the whole check as the server holds it.
- `POST /api/retention/deleted-branches/delete` with `{"job_id": N}` starts the delete of the builds that finished check `N` listed (`DeleteBranchReleases`) and answers 202 at once. The delete runs in the background for the same reason the check does. The job reports it under `delete`: its state, the build count, and the report when the state is `done`. A check cannot start while a delete runs. The delete asks GitHub nothing and has the same in-flight guard. It acts only on the latest check, once per check, and skips a listed release that is already gone.

The check lists every release older than the recency guard on a branch other than its project's default, for projects with a `github_repo`. It then reads each repository and its full branch list from GitHub through the mirror (`auth.RepoView.Branches`).

`buildhost gc` does not run this pass: only the dashboard does, because the dashboard shows a preview first.

The rule is one line. A build goes when its repository answers, the branch list loads in full. The list does not hold the build's `git_branch`. The pass keeps no state and has no wait.

A repository that does not answer, or a branch list with a page that fails, gives every branch of that repository the state `unknown`. Its builds stay, and the row shows GitHub's error.

The policy switch is `deleted_branch_days`, set on the Retention page and seeded from `BUILDHOST_RETENTION_DELETED_BRANCH_DAYS`. A value of 0 turns the pass off. Any other value turns it on.

## A deleted version is never used again

A download URL of a published release is served as immutable. A cache can hold its bytes after retention deletes the release. `deleteReleaseRows` therefore writes the version of each published release it deletes to `retired_versions`. `NextVersionNum` counts those numbers, so an auto or next-patch version skips them. `db.CreateRelease` answers `ErrVersionRetired` for a named version that is retired, and the API reports it as a 409. An unpublished release served no download, so its version stays free.

A build records a branch name (`publishBranch` in `.github/actions/lib/branch.ts`). That is the `git_branch` input, else the head branch of a pull request, else the branch of a branch run. A tag run records no branch, so the pass never lists its builds.

One credential reads a repository and its branch list (`auth.OpenRepoView`).

Inside a deleted branch nothing is pinned: the tip, drafts, OCI tags and docker releases all go. Site deployments are out of scope, because a site stores a sanitized branch name that GitHub cannot confirm.

## The file inventory (why so little is reclaimable)

A reclaimable total says how much comes back. It never says what holds the rest. `GET /api/retention/inventory` on the admin port answers that. It returns one entry per stored file, plus the pins that keep it. The Retention page has a **Copy file inventory (JSON)** button and a **Download file inventory (JSON)** button. Both fetch this endpoint and hand you the whole document.

`retention.Inventory` builds it. It reads every table that references a blob. It emits one entry per reference. Each entry carries the storage key, sha256, size, timestamp, project, version, branch, platform, kind and filename. `refs` counts the rows that share that storage key.

A blob with multiple references therefore frees nothing until both releases go.

Each entry carries `holds`, every pin that applies, most permanent first, and `hold`, the first of them:

| hold | what pins the file |
| --- | --- |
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
