# CI cache

A cache entry is a directory a job of a GitHub Actions run saves under a key, for jobs of later runs to restore. It replaces `actions/cache`, whose repository quota evicts an entry while runs still need it. `buildhost-cache-save` packs a directory as a zstd-compressed tar with `buildhost archive`, as the hand-off does, and stores it. `buildhost-cache-restore` restores it. A run file (`docs/run-files.md`) is the other half: it carries a directory between the jobs of one run, and goes when the run ends.

```yaml
- uses: wow-look-at-my/buildhost/.github/actions/buildhost-cache-restore@lkgb
  with:
    path: pkg/obj/go-build
    key: dist-bootstrap-${{ runner.os }}-${{ github.sha }}
    restore-keys: dist-bootstrap-${{ runner.os }}-
- run: ./make.bash
- uses: wow-look-at-my/buildhost/.github/actions/buildhost-cache-save@lkgb
  with:
    path: pkg/obj/go-build
    key: dist-bootstrap-${{ runner.os }}-${{ github.sha }}
```

## Contract

- An entry belongs to a repository. The repository id and the saving `ref` come from the caller's verified OIDC token. Every branch and pull request reads and writes the same repository-wide cache. The `ref` is provenance, not a scope.
- A restore tries the exact key first, then each restore key as a prefix, newest first, over every entry of the repository. A prefix takes the newest entry it matches.
- A key is content-addressed by its inputs, so the same key names the same build inputs on any branch. It is written once per repository. A save of a key the repository holds stores nothing and reports so. The server answers such a save with 409.
- `cache-hit` is `true` only for an exact match. `cache-matched-key` names the entry restored. A miss leaves `path` as it is, unless `fail-on-cache-miss: true`.
- `path` names files and directories, one per line. A relative path is from the workspace. A leading `~` is the home directory. Name refuses a glob or a `!` exclusion. A save leaves out a path that does not exist, with a warning, and fails when none exists.
- An entry restores to the paths it was saved from. A restore names the same paths as its save. When every path is inside the workspace, the entry holds them relative to it, and a runner with another workspace directory restores them there. Otherwise the entry holds them from the filesystem root, and every path must be on one drive.

## Authentication

The job's OIDC token, minted with the server URL as its audience, with `permissions: id-token: write`. The request names its repository as `repository`. A request that names another repository than its token is refused with 403. A token with no `ref` claim is refused.

## Endpoints

- `GET /api/v1/cache?repository=&key=&restore_keys=...` answers the entry a restore reads: `{"key", "ref", "size", "sha256", "exact", "scopes"}`. `scopes` names the repository-wide scope searched. A miss is 404. An outage is a miss too. That outage is with a warning that names the error: a 5xx, 408 or 429, a dropped connection, a lookup slower than 60s. Otherwise, that outage is a download that stalls past its retries or loses its entry. The restore action reports a miss for that answer. The run then builds without the cache, like `actions/cache`. `fail-on-cache-miss: true` fails on an outage as on any miss. A refusal (401, 403), any other status, or a body that is not the cache's answer fails the step with the status and body.
- `GET /api/v1/cache/{key}?repository=&ref=` serves the entry the repository holds. The `ref` query is accepted for older clients and ignored. It honors `Range` and carries `X-Content-SHA256`.
- `PUT /api/v1/cache/{key}?repository=` stores the body for the caller's repository, or a finished upload session through `upload_session`. It answers 201, or 409 when the repository holds the key.
- The same `PUT` with an empty body, `upload_sha256` and no `upload_session` is a hash reference. The action sends one when the answer to its finalize did not arrive. It stores nothing. It answers 201 with the entry when the key holds those bytes, 409 when the key holds other bytes, and 404 when the key is free.
- The action compares the size and the sha256 in a 201 with the archive it sent. A difference fails the save.

A key is 1 to 512 of `[A-Za-z0-9._-]`.

## Eviction

`internal/cicache` runs a janitor every few minutes, on every server. It is not opt-in.

- It deletes an entry no restore used for `BUILDHOST_CACHE_KEEP`. The default is `168h`. A restore moves the entry's last use to now.
- While free disk on the data directory is below `BUILDHOST_CACHE_MIN_FREE_PERCENT` (default `15`), it deletes the least recently used entries until free disk is back above it. `0` turns this off.
- Disk pressure never deletes an entry saved or restored within the last many hours (`cicache.PressureGrace`). A later job of a live run can still restore it. When only such entries are left and disk stays low, the janitor keeps them, logs an error, and counts them as `pressure_kept` in its report.
- The cache floor sits above the run files floor (`BUILDHOST_RUN_FILES_MIN_FREE_PERCENT`, default `10`). A cache entry therefore goes before a hand-off that a live run still waits for.
- It waits while writes are in flight. It cannot delete a blob an upload stored again.

There is no per-repository quota. Disk is the only bound.

The admin dashboard's **CI Cache** page (`GET /api/cache` on the admin port) lists every entry: repository, ref, key, size, last use, restores, and when the janitor deletes it.

A malformed `BUILDHOST_CACHE_KEEP` or `BUILDHOST_CACHE_MIN_FREE_PERCENT` fails startup.
