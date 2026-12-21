// "auto" defers to the next level up: build -> project -> folder -> GitHub repo.

export interface BuildInfo {
    version: string;
    commit: string;
    commit_url: string;
    short_commit: string;
    date: string;
}

export interface SidebarData {
    build: BuildInfo;
    build_age: string;
    cpu_percent: string;
    disk_used: string;
    disk_total: string;
    problems: string[];
    package_failures: PackageFailure[];
}

// PackageFailure is a package an index left out because it failed to build.
export interface PackageFailure {
    index: string;
    project: string;
    target?: string;
    version: string;
    error: string;
    since: string;
    last: string;
    count: number;
}

export interface DashboardStats {
    project_count: number;
    release_count: number;
    artifact_count: number;
    total_storage_bytes: number;
    token_count: number;
    site_count: number;
}

export interface DashboardConfig {
    base_url: string;
    listen_addr: string;
    admin_listen_addr: string;
    data_dir: string;
    oidc_issuers: string[];
    oidc_orgs: string[];
    oidc_events: string[];
}

export interface RecentRelease {
    project_name: string;
    version: string;
    git_branch: string;
    published: boolean;
    created_at: string;
}

export interface DashboardData {
    services: ServiceURLs;
    stats: DashboardStats;
    recent: RecentRelease[];
    config: DashboardConfig;
    build: BuildInfo;
    uptime: string;
    cpu_percent: string;
    cpu_total: string;
}

// "auto" defers to the next level up: build -> project -> folder -> GitHub repo.
export type VisibilityMode = "auto" | "public" | "private";

export interface ProjectVisibility {
    mode: VisibilityMode;
    auto_private: boolean;
    folder_prefix: string;
    folder_mode: VisibilityMode;
    private: boolean;
}

export interface VisibilityFolder {
    prefix: string;
    mode: VisibilityMode;
    updated_at: string;
}

export interface ProjectSummary {
    id: number;
    name: string;
    description: string;
    versioning: string;
    is_private: boolean;
    release_count: number;
    artifact_count: number;
    created_at: string;
    visibility?: ProjectVisibility;
}

export interface Project {
    id: number;
    name: string;
    description: string;
    homepage: string;
    license: string;
    versioning: string;
    is_private: boolean;
    github_repo?: string;
    created_at: string;
    updated_at: string;
}

export interface ReleaseSummary {
    version: string;
    git_branch: string;
    git_commit: string;
    published: boolean;
    artifact_count: number;
    published_at: string;
    created_at: string;
}

export interface SiteInfo {
    branch: string;
    file_count: number;
    size: number;
    git_commit: string;
    is_public?: boolean;
    updated_at: string;
}

export interface ProjectData {
    services: ServiceURLs;
    project: Project;
    releases: ReleaseSummary[];
    sites: SiteInfo[];
    base_url: string;
    visibility?: ProjectVisibility;
    release_modes?: Record<string, VisibilityMode>;
    site_modes?: Record<string, VisibilityMode>;
    platform_lock_in?: boolean;
}

export interface Release {
    version: string;
    published: boolean;
    git_branch: string;
    git_commit: string;
    notes: string;
    published_at: string;
    created_at: string;
}

export interface PackageInfo {
    format: string;
    filename: string;
    size: number;
}

export interface Platform {
    os: string;
    arch: string;
}

export interface ArtifactDetail {
    os: string;
    arch: string;
    kind: string;
    filename: string;
    size: number;
    download_count: number;
    debug_storage_key: string;
    exe_format: string;
    platforms: Platform[];
    packages: PackageInfo[];
}

export interface ReleaseData {
    services: ServiceURLs;
    project: Project;
    release: Release;
    release_mode?: VisibilityMode;
    artifacts: ArtifactDetail[];
    total_downloads: number;
    total_size: number;
    base_url: string;
}

export interface RegistriesData {
    services: ServiceURLs;
    base_url: string;
    projects: ProjectSummary[];
}

export interface TokenInfo {
    id: number;
    name: string;
    token_prefix: string;
    is_global: boolean;
    project_name: string;
    scopes: string;
    is_expired: boolean;
    created_at: string;
    last_used_at: string | null;
    expires_at: string | null;
}

export interface SiteDetail {
    project_name: string;
    branch: string;
    file_count: number;
    size: number;
    git_commit: string;
    updated_at: string;
}

export interface SiteFile {
    path: string;
    size: number;
}

export interface SiteFilesData {
    services: ServiceURLs;
    project: Project;
    site: SiteInfo;
    files: SiteFile[];
}

export interface SitesData {
    services: ServiceURLs;
    sites: SiteDetail[];
    base_url: string;
}

export interface OIDCPolicy {
    issuer: string;
    subject_pattern: string;
    audience: string;
    project_name: string;
    scopes: string;
    created_at: string;
}

export interface AllArtifact {
    id: number;
    os: string;
    arch: string;
    kind: string;
    size: number;
    filename: string;
    exe_format: string;
    platforms: Platform[];
    created_at: string;
    version: string;
    git_branch: string;
    project_name: string;
    download_count: number;
}

export interface StorageProject {
    id: number;
    name: string;
    total_bytes: number;
    artifact_count: number;
    release_count: number;
}

export interface StorageData {
    projects: StorageProject[];
    total_bytes: number;
    stripped_bytes: number;
    debug_bytes: number;
    packaged_bytes: number;
    reclaimable_bytes: number;
    logical_bytes: number;
    physical_bytes: number;
    disk_bytes: number;
    disk_used: number;
    disk_total: number;
}

export interface NavItem {
    id: string;
    href: string;
    label: string;
    icon: string;
}

export interface ProjectGroupInfo {
    branches: number;
    total_size: number;
    total_files: number;
    last_updated: string;
}

// --- Retention (admin GET/PUT /api/retention, POST /api/retention/run) ---

export interface RetentionRelease {
    project_id: number;
    project_name: string;
    branch: string;
    version: string;
    reason: string;
}

export interface RetentionPreview {
    release_count: number;
    reclaimable_bytes: number;
    blobs: number;
    blobs_retained: number;
    releases: RetentionRelease[];
}

// One non-default branch the deleted-branch pass asked GitHub about
// (GET/POST /api/retention/deleted-branches). Only "deleted" builds go.
export interface RetentionBranch {
    project_name: string;
    github_repo: string;
    branch: string;
    state: "deleted" | "present" | "default" | "unknown";
    error: string;
    releases: number;
}

export interface DeletedBranchesReport extends RetentionPreview {
    // Zero means the pass is off.
    deleted_branch_days: number;
    enforced: boolean;
    branches: RetentionBranch[];
}

// The GitHub check of the deleted-branch pass, run as a background job
// (POST /api/retention/deleted-branches/jobs, GET .../jobs/current?since=N).
// It never deletes: POST /api/retention/deleted-branches/delete starts the delete, which also runs in the background.
export interface DeletedBranchJob {
    id: number;
    state: "running" | "done" | "failed";
    // True once a delete removed the builds this check found.
    deleted: boolean;
    started_at: string;
    finished_at: string;
    // Branches the pass checks, and how many it has answered.
    total: number;
    checked: number;
    requests: number;
    // The GitHub request the pass waits on, empty when none.
    asking: string;
    // Answers from index since on. next is the since value for the next poll.
    branches: RetentionBranch[];
    next: number;
    error: string;
    report?: DeletedBranchesReport;
    // The delete of the builds this check listed, absent until one starts. It runs after its request returns.
    delete?: {
        state: "running" | "done" | "failed";
        builds: number;
        started_at: string;
        finished_at: string;
        error: string;
        report?: DeletedBranchesReport;
    };
}

export interface RetentionData {
    keep_n: number;
    branch_keep_n: number;
    recency_hours: number;
    deleted_branch_days: number;
    sweeper_enabled: boolean;
    sweeper_enforce: boolean;
    preview: RetentionPreview;
}

// The inventory (GET /api/retention/inventory) is a debug dump: every stored
// file, and the reason retention keeps it. The page copies or downloads it
// verbatim, so only the fields the buttons report are named here.
export interface RetentionInventory {
    generated_at: string;
    totals: {
        files: number;
        bytes: number;
        blobs: number;
        blob_bytes: number;
        reclaimable_blobs: number;
        reclaimable_bytes: number;
        held_blobs: number;
        held_bytes: number;
        releases: number;
        evicted_releases: number;
        hold_mismatches: number;
    };
    by_hold: { name: string; files: number; bytes: number; blobs: number; blob_bytes: number }[];
    by_role: { name: string; files: number; bytes: number; blobs: number; blob_bytes: number }[];
    files: Record<string, unknown>[];
}

// --- Project tree (the Projects page groups slash-namespaced names) ---

export interface TreeRow {
    kind: "folder" | "project";
    depth: number;
    name?: string;
    // path is a folder's full prefix, e.g. "owner/repo".
    path?: string;
    project?: ProjectSummary;
}

// --- Page registry ---

export interface Pages {
    dashboard(): void;
    projects(): void;
    project(name: string): void;
    release(name: string, version: string): void;
    registries(): void;
    tokens(): void;
    sites(): void;
    site(name: string): void;
    siteFiles(name: string, branch: string): void;
    oidc(): void;
    artifacts(): void;
    storage(): void;
    retention(): void;
    goproxy(): void;
    runFiles(): void;
    cache(): void;
    mirror(): void;
    duplicates(): void;
    github(): void;
    settings(): void;
}

// --- Projects split by a GitHub rename (admin GET /api/duplicates) ---

export interface DuplicateEntry {
    name: string;
    root: string;
    repo: string;
    releases: number;
}

export interface DuplicateGroup {
    repo_id: string;
    repo: string;
    projects: DuplicateEntry[];
}

export interface DuplicatesData {
    groups: DuplicateGroup[];
}

/** One BUILDHOST_* variable (admin GET /api/settings). A secret's value is always empty. */
export interface SettingRow {
    name: string;
    group: string;
    kind: "string" | "secret" | "pem" | "bool" | "duration" | "percent" | "bytes" | "int" | "list";
    default: string;
    description: string;
    env_only: boolean;
    value: string;
    set: boolean;
    source: "dashboard" | "environment" | "default";
    /** SHA-256 fingerprint of a stored key, as GitHub shows it. */
    fingerprint?: string;
    /** Why a stored value cannot work. */
    problem?: string;
}

/** The check of one value (admin POST /api/settings/{name}/validate). Nothing is stored. */
export interface SettingCheck {
    ok: boolean;
    /** Why a save of this value is refused. */
    error?: string;
    /** What does not work yet after a save of this value. */
    warning?: string;
}

export interface SettingsData {
    settings: SettingRow[];
    can_restart: boolean;
}

export interface GitHubCredentialData {
    source: "app" | "token" | "none";
    env_credential: boolean;
    secret_server: {
        configured: boolean;
        at?: string;
        ok: boolean;
        error?: string;
        applied?: string;
    };
    github_api: string;
    token_set: boolean;
    app_id_set: boolean;
    app_key_set: boolean;
    /** Why the configured App id and key cannot work, or "". */
    app_problem: string;
    /** Why the App's last installation token request failed, or "". */
    app_error: string;
}

export interface MergePlan {
    from: string;
    into: string;
    releases: { id: number; old_version: string; new_version: string }[];
    aliases: string[];
    sites: number;
    oci_tags: number;
    oci_blobs: number;
    tokens: number;
    policies: number;
    conflicts: string[];
    applicable: boolean;
    applied: boolean;
    snapshot?: string;
}

// --- Signed temporary download link (admin POST .../download-links) ---

export interface DownloadLink {
    url: string;
}

// serviceURLs(r) in internal/admin/admin.go: a single absolute base URL per
// service subdomain, derived per request.
export interface ServiceURLs {
    dl: string;
    apt: string;
    brew: string;
    npm: string;
    oci: string;
    sites: string;
    static: string;
}

// --- Go module proxy (GET /api/goproxy) ---

export interface GoproxyHealth {
    healthy: boolean;
    reason?: string;
    credential_configured: boolean;
    credential_kind: string;
    private_prefixes: string[] | null;
    upstream: string;
    readiness_module: string;
    probed: boolean;
    probe_version?: string;
    probe_error?: string;
    probe_error_kind?: string;
    checked_at: string;
}

export interface GoproxyModule {
    path: string;
    source: string;
    private: boolean;
    versions: number;
    bytes: number;
    last_error_kind: string;
    last_error: string;
    last_error_at?: string;
    last_success_at?: string;
    last_fetched_at?: string;
}

export interface GoproxyEvent {
    at: string;
    module: string;
    version: string;
    endpoint: string;
    source: string;
    outcome: string;
    status: number;
    detail: string;
    duration: string;
}

export interface GoproxyState {
    health: GoproxyHealth;
    cache: { modules: number; versions: number; zips: number; bytes: number; failing_modules: number };
    traffic: {
        since_start: boolean;
        cache_hits: number;
        cache_misses: number;
        fetches: number;
        bytes_sent: number;
        errors: Record<string, number> | null;
    };
    modules: GoproxyModule[] | null;
    recent: GoproxyEvent[] | null;
}

export interface GoproxyData {
    enabled: boolean;
    state?: GoproxyState;
}

// --- Run files (admin GET /api/run-files) ---

export interface RunFile {
    name: string;
    size: number;
    sha256: string;
    created_at: string;
    reads: number;
    read_at: string | null;
}

export interface RunFilesRun {
    repo: string;
    run_id: string;
    created_at: string;
    used_at: string;
    checked_at: string | null;
    /** "unknown": GitHub could not report the run's status; check_error says why. */
    state: "live" | "ended" | "unknown";
    check_error?: string;
    ended_at: string | null;
    expires_at: string | null;
    bytes: number;
    reads: number;
    files: RunFile[];
}

/** One pass of the run files janitor (runfiles.Report). */
export interface RunFilesJanitor {
    at: string;
    duration_ms: number;
    deferred: boolean;
    checked: number;
    check_failures: number;
    last_check_error?: string;
    ended: number;
    deleted: number;
    pressure_deleted: number;
    freed_bytes: number;
    error?: string;
}

export interface RunFilesData {
    keep_seconds: number;
    check_interval_seconds: number;
    min_free_percent: number;
    total_bytes: number;
    disk_free?: number;
    disk_total?: number;
    disk_used?: number;
    runs: RunFilesRun[];
    janitor: RunFilesJanitor | null;
}

// --- CI cache (admin GET /api/cache) ---

export interface CacheEntryRow {
    repo: string;
    ref: string;
    key: string;
    size: number;
    sha256: string;
    created_at: string;
    used_at: string;
    reads: number;
    expires_at: string;
}

/** One pass of the cache janitor (cicache.Report). */
export interface CacheJanitor {
    at: string;
    duration_ms: number;
    deferred: boolean;
    entries: number;
    expired: number;
    pressure_deleted: number;
    freed_bytes: number;
    error?: string;
}

/** One blob or manifest the registry mirror holds. media_type is empty for a layer or a config. */
export interface MirrorBlobRow {
    upstream: string;
    digest: string;
    media_type: string;
    size: number;
    created_at: string;
    used_at: string;
    reads: number;
    expires_at: string;
}

/** The digest a tag named the last time its upstream answered. */
export interface MirrorTagRow {
    upstream: string;
    repository: string;
    tag: string;
    digest: string;
    media_type: string;
    checked_at: string;
}

/** The blob a GitHub release asset URL gave. */
export interface MirrorReleaseAssetRow {
    repository: string;
    tag: string;
    asset: string;
    digest: string;
    created_at: string;
}

/** One pass of the mirror janitor (mirror.Report). */
export interface MirrorJanitor {
    at: string;
    duration_ms: number;
    deferred: boolean;
    blobs: number;
    expired: number;
    pressure_deleted: number;
    freed_bytes: number;
    error?: string;
}

export interface MirrorData {
    keep_seconds: number;
    check_interval_seconds: number;
    tag_ttl_seconds: number;
    min_free_percent: number;
    total_bytes: number;
    disk_free?: number;
    disk_total?: number;
    disk_used?: number;
    upstreams: { service: string; remote: string; url: string }[];
    blobs: MirrorBlobRow[];
    tags: MirrorTagRow[];
    release_upstream: { service: string; remote: string; url: string };
    release_assets: MirrorReleaseAssetRow[];
    janitor: MirrorJanitor | null;
}

export interface CacheData {
    keep_seconds: number;
    check_interval_seconds: number;
    min_free_percent: number;
    total_bytes: number;
    disk_free?: number;
    disk_total?: number;
    disk_used?: number;
    entries: CacheEntryRow[];
    janitor: CacheJanitor | null;
}
