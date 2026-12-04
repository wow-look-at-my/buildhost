CREATE TABLE projects (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL DEFAULT '',
    homepage    TEXT NOT NULL DEFAULT '',
    license     TEXT NOT NULL DEFAULT '',
    is_private  INTEGER NOT NULL DEFAULT 0,
    versioning  TEXT NOT NULL DEFAULT 'auto',
    github_repo TEXT NOT NULL DEFAULT '',
    github_owner_id TEXT NOT NULL DEFAULT '',
    github_repo_id TEXT NOT NULL DEFAULT '',
    default_branch TEXT NOT NULL DEFAULT 'master',
    create_service INTEGER NOT NULL DEFAULT 0,
    apt_depends TEXT NOT NULL DEFAULT '',
    depends     TEXT NOT NULL DEFAULT '',
    service_args TEXT NOT NULL DEFAULT '[]',
    created_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    updated_at  DATETIME NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE releases (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id   INTEGER NOT NULL REFERENCES projects(id),
    version      TEXT NOT NULL,
    version_num  INTEGER NOT NULL,
    git_branch   TEXT NOT NULL DEFAULT '',
    git_commit   TEXT NOT NULL DEFAULT '',
    notes        TEXT NOT NULL DEFAULT '',
    oci_user     TEXT NOT NULL DEFAULT '',
    published    INTEGER NOT NULL DEFAULT 0,
    draft        INTEGER NOT NULL DEFAULT 0,
    created_at   DATETIME NOT NULL DEFAULT (datetime('now')),
    published_at DATETIME,
    UNIQUE(project_id, version)
);

CREATE TABLE artifacts (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    release_id            INTEGER NOT NULL REFERENCES releases(id),
    os                    TEXT NOT NULL,
    arch                  TEXT NOT NULL,
    kind                  TEXT NOT NULL DEFAULT 'binary',
    storage_key           TEXT NOT NULL,
    size                  INTEGER NOT NULL,
    sha256                TEXT NOT NULL,
    stripped_storage_key  TEXT NOT NULL DEFAULT '',
    stripped_size         INTEGER NOT NULL DEFAULT 0,
    stripped_sha256       TEXT NOT NULL DEFAULT '',
    debug_storage_key     TEXT NOT NULL DEFAULT '',
    debug_size            INTEGER NOT NULL DEFAULT 0,
    filename              TEXT NOT NULL DEFAULT '',
    exe_format            TEXT NOT NULL DEFAULT '',
    created_at            DATETIME NOT NULL DEFAULT (datetime('now')),
    UNIQUE(release_id, os, arch, kind)
);

CREATE TABLE artifact_platforms (
    artifact_id INTEGER NOT NULL REFERENCES artifacts(id),
    release_id  INTEGER NOT NULL REFERENCES releases(id),
    kind        TEXT NOT NULL,
    os          TEXT NOT NULL,
    arch        TEXT NOT NULL,
    ordinal     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (artifact_id, os, arch)
);
CREATE UNIQUE INDEX idx_artifact_platforms_slot ON artifact_platforms(release_id, kind, os, arch);

CREATE TABLE packaged_artifacts (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    artifact_id  INTEGER NOT NULL REFERENCES artifacts(id),
    format       TEXT NOT NULL,
    storage_key  TEXT NOT NULL,
    size         INTEGER NOT NULL,
    sha256       TEXT NOT NULL,
    filename     TEXT NOT NULL DEFAULT '',
    metadata     TEXT NOT NULL DEFAULT '{}',
    created_at   DATETIME NOT NULL DEFAULT (datetime('now')),
    UNIQUE(artifact_id, format)
);

CREATE TABLE api_tokens (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    name         TEXT NOT NULL,
    token_hash   TEXT NOT NULL UNIQUE,
    token_prefix TEXT NOT NULL,
    project_id   INTEGER REFERENCES projects(id),
    scopes       TEXT NOT NULL DEFAULT 'read,write',
    expires_at   DATETIME,
    created_at   DATETIME NOT NULL DEFAULT (datetime('now')),
    last_used_at DATETIME
);

CREATE TABLE oidc_policies (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    issuer          TEXT NOT NULL,
    subject_pattern TEXT NOT NULL,
    audience        TEXT NOT NULL DEFAULT '',
    project_id      INTEGER REFERENCES projects(id),
    scopes          TEXT NOT NULL DEFAULT 'read,write',
    created_at      DATETIME NOT NULL DEFAULT (datetime('now')),
    UNIQUE(issuer, subject_pattern)
);

CREATE TABLE download_counts (
    artifact_id INTEGER PRIMARY KEY REFERENCES artifacts(id),
    count       INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE download_events (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    artifact_id INTEGER NOT NULL REFERENCES artifacts(id),
    fmt         TEXT NOT NULL DEFAULT 'raw',
    client_ip   TEXT NOT NULL DEFAULT '',
    user_agent  TEXT NOT NULL DEFAULT '',
    principal   TEXT NOT NULL DEFAULT '',
    created_at  DATETIME NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_download_events_artifact ON download_events(artifact_id);
CREATE INDEX IF NOT EXISTS idx_download_events_created  ON download_events(created_at DESC);

CREATE TABLE sites (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id  INTEGER NOT NULL REFERENCES projects(id),
    branch      TEXT NOT NULL,
    storage_key TEXT NOT NULL,
    size        INTEGER NOT NULL,
    sha256      TEXT NOT NULL,
    file_count  INTEGER NOT NULL DEFAULT 0,
    git_commit  TEXT NOT NULL DEFAULT '',
    is_public   INTEGER NOT NULL DEFAULT 0,
    created_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    updated_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    UNIQUE(project_id, branch)
);

CREATE TABLE oci_blob_links (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id  INTEGER NOT NULL REFERENCES projects(id),
    storage_key TEXT NOT NULL,
    media_type  TEXT NOT NULL DEFAULT '',
    size        INTEGER NOT NULL DEFAULT 0,
    is_manifest INTEGER NOT NULL DEFAULT 0,
    created_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    UNIQUE(project_id, storage_key)
);

CREATE TABLE oci_tags (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id      INTEGER NOT NULL REFERENCES projects(id),
    tag             TEXT NOT NULL,
    manifest_digest TEXT NOT NULL,
    release_id      INTEGER NOT NULL REFERENCES releases(id),
    updated_at      DATETIME NOT NULL DEFAULT (datetime('now')),
    UNIQUE(project_id, tag)
);

-- Every name a project answered to before a rename (mirrored from
-- migrations/018_project_aliases.sql). A project name is a public contract, so
-- an old dl/apt/brew/npm URL keeps resolving after the name follows its repo.
CREATE TABLE project_aliases (
    name       TEXT PRIMARY KEY,
    project_id INTEGER NOT NULL REFERENCES projects(id),
    created_at DATETIME NOT NULL DEFAULT (datetime('now'))
);

CREATE INDEX IF NOT EXISTS idx_project_aliases_project ON project_aliases(project_id);
CREATE INDEX IF NOT EXISTS idx_projects_github_repo_id ON projects(github_repo_id);

CREATE TABLE retention_settings (
    id            INTEGER PRIMARY KEY CHECK (id = 1),
    keep_n        INTEGER NOT NULL DEFAULT 10,
    recency_hours INTEGER NOT NULL DEFAULT 24,
    branch_keep_n   INTEGER NOT NULL DEFAULT 1,
    branch_ttl_days INTEGER NOT NULL DEFAULT 7,
    deleted_branch_days INTEGER NOT NULL DEFAULT 30,
    updated_at    DATETIME NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE deleted_branches (
    project_id INTEGER NOT NULL REFERENCES projects(id),
    branch     TEXT NOT NULL,
    deleted_at DATETIME NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (project_id, branch)
);

CREATE TABLE absent_refs (
    project_id      INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    git_branch      TEXT NOT NULL,
    first_absent_at DATETIME NOT NULL,
    PRIMARY KEY (project_id, git_branch)
);

CREATE TABLE known_refs (
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    git_branch TEXT NOT NULL,
    known_at   DATETIME NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (project_id, git_branch)
);

CREATE TABLE retired_versions (
    project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    version     TEXT NOT NULL,
    version_num INTEGER NOT NULL,
    retired_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (project_id, version)
);

CREATE TABLE server_settings (
    name       TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at DATETIME NOT NULL DEFAULT (datetime('now'))
);

-- Retention/GC indexes (mirrored from migrations/009_retention_indexes.sql).
CREATE INDEX IF NOT EXISTS idx_releases_project_branch_version ON releases(project_id, git_branch, version_num DESC);
CREATE INDEX IF NOT EXISTS idx_artifacts_storage_key  ON artifacts(storage_key);
CREATE INDEX IF NOT EXISTS idx_artifacts_stripped_key ON artifacts(stripped_storage_key);
CREATE INDEX IF NOT EXISTS idx_artifacts_debug_key    ON artifacts(debug_storage_key);
CREATE INDEX IF NOT EXISTS idx_packaged_storage_key   ON packaged_artifacts(storage_key);
CREATE INDEX IF NOT EXISTS idx_oci_blob_links_skey    ON oci_blob_links(storage_key);

-- Go module proxy cache (mirrored from migrations/017_goproxy.sql). Cached
-- upstream modules are NOT projects/releases -- see that migration for why.
CREATE TABLE goproxy_modules (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    module_path     TEXT NOT NULL UNIQUE,
    source          TEXT NOT NULL DEFAULT 'github',
    last_error_kind TEXT NOT NULL DEFAULT '',
    last_error      TEXT NOT NULL DEFAULT '',
    last_error_at   DATETIME,
    last_success_at DATETIME,
    created_at      DATETIME NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE goproxy_versions (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    module_id       INTEGER NOT NULL REFERENCES goproxy_modules(id) ON DELETE CASCADE,
    version         TEXT NOT NULL,
    commit_sha      TEXT NOT NULL DEFAULT '',
    committed_at    DATETIME,
    go_mod          TEXT NOT NULL DEFAULT '',
    zip_storage_key TEXT NOT NULL DEFAULT '',
    zip_size        INTEGER NOT NULL DEFAULT 0,
    fetched_at      DATETIME NOT NULL DEFAULT (datetime('now')),
    UNIQUE(module_id, version)
);

CREATE INDEX IF NOT EXISTS idx_goproxy_versions_module ON goproxy_versions(module_id);
CREATE INDEX IF NOT EXISTS idx_goproxy_versions_key    ON goproxy_versions(zip_storage_key);

-- Run locks (mirrored from migrations/019_run_locks.sql).
CREATE TABLE run_locks (
    repo_id     TEXT NOT NULL,
    run_id      TEXT NOT NULL,
    run_attempt TEXT NOT NULL,
    name        TEXT NOT NULL,
    value       TEXT NOT NULL,
    created_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (repo_id, run_id, run_attempt, name)
);

CREATE INDEX IF NOT EXISTS idx_run_locks_created ON run_locks(created_at);

-- Visibility overrides (mirrored from migrations/020_visibility_overrides.sql).
CREATE TABLE visibility_folders (
    prefix     TEXT PRIMARY KEY,
    mode       TEXT NOT NULL CHECK (mode IN ('public', 'private')),
    updated_at DATETIME NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE project_visibility (
    project_id   INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    mode         TEXT NOT NULL DEFAULT 'auto' CHECK (mode IN ('auto', 'public', 'private')),
    auto_private INTEGER NOT NULL,
    updated_at   DATETIME NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE release_visibility (
    release_id INTEGER PRIMARY KEY REFERENCES releases(id) ON DELETE CASCADE,
    mode       TEXT NOT NULL CHECK (mode IN ('public', 'private')),
    updated_at DATETIME NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE site_visibility (
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    branch     TEXT NOT NULL,
    mode       TEXT NOT NULL CHECK (mode IN ('public', 'private')),
    updated_at DATETIME NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (project_id, branch)
);

-- Run files (mirrored from migrations/022_run_files.sql).
CREATE TABLE run_storage_runs (
    repo_id    TEXT NOT NULL,
    run_id     TEXT NOT NULL,
    repo_path  TEXT NOT NULL,
    created_at DATETIME NOT NULL DEFAULT (datetime('now')),
    used_at    DATETIME NOT NULL DEFAULT (datetime('now')),
    checked_at DATETIME,
    ended_at   DATETIME,
    PRIMARY KEY (repo_id, run_id)
);

CREATE TABLE run_files (
    repo_id     TEXT NOT NULL,
    run_id      TEXT NOT NULL,
    name        TEXT NOT NULL,
    storage_key TEXT NOT NULL,
    size        INTEGER NOT NULL,
    created_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    reads       INTEGER NOT NULL DEFAULT 0,
    read_at     DATETIME,
    PRIMARY KEY (repo_id, run_id, name)
);

CREATE INDEX IF NOT EXISTS idx_run_files_storage_key ON run_files(storage_key);

-- Cache entries (mirrored from migrations/024_cache_entries.sql).
CREATE TABLE cache_entries (
    repo_id     TEXT NOT NULL,
    ref         TEXT NOT NULL,
    key         TEXT NOT NULL,
    repo_path   TEXT NOT NULL,
    storage_key TEXT NOT NULL,
    size        INTEGER NOT NULL,
    created_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    used_at     DATETIME NOT NULL DEFAULT (datetime('now')),
    reads       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (repo_id, ref, key)
);

CREATE INDEX IF NOT EXISTS idx_cache_entries_storage_key ON cache_entries(storage_key);
CREATE INDEX IF NOT EXISTS idx_cache_entries_used_at ON cache_entries(used_at);

-- Registry mirror (mirrored from migrations/025_registry_mirror.sql).
CREATE TABLE mirror_blobs (
    upstream    TEXT NOT NULL,
    digest      TEXT NOT NULL,
    media_type  TEXT NOT NULL DEFAULT '',
    storage_key TEXT NOT NULL,
    size        INTEGER NOT NULL,
    created_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    used_at     DATETIME NOT NULL DEFAULT (datetime('now')),
    reads       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (upstream, digest)
);

CREATE INDEX IF NOT EXISTS idx_mirror_blobs_storage_key ON mirror_blobs(storage_key);
CREATE INDEX IF NOT EXISTS idx_mirror_blobs_used_at ON mirror_blobs(used_at);

CREATE TABLE mirror_tags (
    upstream    TEXT NOT NULL,
    repository  TEXT NOT NULL,
    tag         TEXT NOT NULL,
    digest      TEXT NOT NULL,
    media_type  TEXT NOT NULL,
    checked_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (upstream, repository, tag)
);

-- The blob each GitHub release asset URL gave. The bytes are a row in mirror_blobs.
CREATE TABLE mirror_release_assets (
    upstream    TEXT NOT NULL,
    repository  TEXT NOT NULL,
    tag         TEXT NOT NULL,
    asset       TEXT NOT NULL,
    digest      TEXT NOT NULL,
    created_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (upstream, repository, tag, asset)
);

CREATE INDEX IF NOT EXISTS idx_mirror_release_assets_digest ON mirror_release_assets(upstream, digest);