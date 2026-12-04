// defaultMaxUploadSize caps a single REST artifact upload (PUT .../artifacts).

package config

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// defaultMaxUploadSize caps a single REST artifact upload (PUT .../artifacts).
	defaultMaxUploadSize int64 = 2 << 30
	defaultMaxBlobSize   int64 = 10 << 30
	// defaultMaxDirectUploadSize is the size the server ADVERTISES (via
	defaultMaxDirectUploadSize int64 = 95 << 20
	// defaultUploadSessionTTL is how long an in-progress chunked upload session
	defaultUploadSessionTTL = 24 * time.Hour
)

// MaxUploadSize is the cap for a single REST artifact upload, overridable via
func MaxUploadSize() int64 { return envBytes("BUILDHOST_MAX_UPLOAD_SIZE", defaultMaxUploadSize) }

// MaxBlobSize is the cap for a single OCI blob pushed to the registry endpoint,
func MaxBlobSize() int64 { return envBytes("BUILDHOST_MAX_BLOB_SIZE", defaultMaxBlobSize) }

// MaxDirectUploadSize is the advertised safe size for a single direct upload
func MaxDirectUploadSize() int64 {
	return envBytes("BUILDHOST_MAX_DIRECT_UPLOAD_SIZE", defaultMaxDirectUploadSize)
}

// UploadSessionTTL is how long an idle chunked upload session lives before it
func UploadSessionTTL() time.Duration {
	return envDuration("BUILDHOST_UPLOAD_SESSION_TTL", defaultUploadSessionTTL)
}

// envDuration parses a Go duration (e.g. "1h", "30m", "720h") from an env var,
// falling back to def on empty or invalid input.
func envDuration(name string, def time.Duration) time.Duration {
	return durationOr(Getenv(name), def)
}

// durationOr parses v as a Go duration. It returns def for an empty or invalid v.
func durationOr(v string, def time.Duration) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return def
	}
	return d
}

// envBytes parses a byte size from an env var, accepting a plain integer or an
// integer with a single-letter binary suffix (K, M, G, T).
func envBytes(name string, def int64) int64 {
	v := strings.TrimSpace(Getenv(name))
	if v == "" {
		return def
	}
	n, err := ParseByteSize(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

// ParseByteSize parses a byte size: a plain non-negative integer, or an
// integer with a single-letter binary suffix (K, M, G, T), e.g. "64M".
// Shared by the env-var config above and the CLI's --chunk-size flag.
func ParseByteSize(s string) (int64, error) {
	v := strings.TrimSpace(s)
	if v == "" {
		return 0, fmt.Errorf("empty size")
	}
	mult := int64(1)
	switch v[len(v)-1] {
	case 'k', 'K':
		mult = 1 << 10
	case 'm', 'M':
		mult = 1 << 20
	case 'g', 'G':
		mult = 1 << 30
	case 't', 'T':
		mult = 1 << 40
	}
	if mult != 1 {
		v = strings.TrimSpace(v[:len(v)-1])
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	if n > math.MaxInt64/mult {
		return 0, fmt.Errorf("size %q overflows", s)
	}
	return n * mult, nil
}

// MaxRetentionDeletedBranchDays is the largest deleted-branch window, in days.
const MaxRetentionDeletedBranchDays = 36500

type Config struct {
	ListenAddr          string
	AdminListenAddr     string
	DataDir             string
	DBPath              string
	StorageCompress     bool
	OIDCIssuers         []string
	OIDCOrgs            []string
	OIDCEvents          []string
	GitHubWebhookSecret string
	// GitHub App credentials for buildhost's own REST lookups (resolving a repo's
	GitHubAppID         string
	GitHubAppPrivateKey string
	GitHubToken         string
	// SecretServerToken is the secret-server machine token the GitHub credential comes from.
	SecretServerToken string
	OTELEndpoint      string
	SiteFetchDomains  []string

	// SiteDomain is an optional dedicated domain for project static sites.
	SiteDomain string
	// PrimaryDomain is the apex the GitHub OAuth callback is registered on (e.g. "pazer.build").
	PrimaryDomain string

	// Sign in with GitHub (browser login for private resources). When the client
	GitHubClientID     string
	GitHubClientSecret string

	// Retention / garbage collection. Report-only by default: nothing is deleted
	RetentionKeepN        int // published releases kept on a project's default branch
	RetentionBranchKeepN  int // published releases kept on every other branch
	RetentionBranchTTL    int
	RetentionInterval     time.Duration
	RetentionRecencyGuard time.Duration // never evict releases newer than this
	RetentionEnforce      bool          // actually delete; false = report-only
	// RetentionDeletedBranchDays seeds the stored deleted-branch window, in days; the dashboard owns the value after that.
	RetentionDeletedBranchDays int

	// Run files: how long a run's files outlive the run, and the free disk share below which ended runs go sooner.
	RunFilesKeep           time.Duration
	RunFilesMinFreePercent float64

	// Cache: how long an entry nothing restores is kept.
	CacheKeep           time.Duration
	CacheMinFreePercent float64

	// TempDir is the scratch root for request-path temp files. Empty means the buildhost directory under TMPDIR.
	TempDir string

	// PackWait is how long a download waits for the packer. PackTimeout stops one pack.
	PackWait        time.Duration
	PackTimeout     time.Duration
	PackConcurrency int

	// TrustedProxyHops is how many proxies in front of the server append to X-Forwarded-For.
	TrustedProxyHops int

	// Download-time transfer encoding.
	RecompressCacheLimit int64
	RecompressEntryLimit int
	RecompressTTL        time.Duration
	ScratchAge           time.Duration

	// RecompressPerIP is how many on-the-fly recompressions one client IP may start per RecompressWindow.
	RecompressPerIP       int
	RecompressWindow      time.Duration
	RecompressLoadCeiling float64

	// Registry mirror: how long a blob nothing reads is kept.
	MirrorKeep           time.Duration
	MirrorMinFreePercent float64

	settingsErr error
}

// resolvePEM returns PEM contents from a config value that is either the PEM
// itself (contains a BEGIN marker) or a path to a PEM file. Inline PEM passed
func resolvePEM(v string) string {
	if strings.Contains(v, "-----BEGIN") {
		return rewrapPEM(unescapePEMNewlines(v))
	}
	if b, err := os.ReadFile(v); err == nil {
		return rewrapPEM(string(b))
	}
	return v
}

// unescapePEMNewlines turns the literal "\n" / "\r\n" escape sequences a
// multi-line secret picks up when squeezed through an environment variable back
func unescapePEMNewlines(v string) string {
	if strings.Contains(v, "\n") {
		return v
	}
	v = strings.ReplaceAll(v, `\r\n`, "\n")
	v = strings.ReplaceAll(v, `\n`, "\n")
	return v
}

// PrimaryDomainAny is the explicit opt-in value for BUILDHOST_PRIMARY_DOMAIN that keeps the server fully host-agnostic.
const PrimaryDomainAny = "*"

// normalizeDomain canonicalizes a configured domain name: trimmed,
// lowercased, with a leading "*." or "."
func normalizeDomain(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == PrimaryDomainAny {
		return v
	}
	v = strings.TrimPrefix(v, "*.")
	return strings.Trim(v, ".")
}

// Validate reports a configuration that cannot serve correctly, so the process
// exits at startup instead of degrading silently at request time.
func (c Config) Validate() error {
	if c.PrimaryDomain == "" {
		return fmt.Errorf("BUILDHOST_PRIMARY_DOMAIN is required: set it to the apex " +
			"that owns the web UI, /api/v1 and the GitHub OAuth callback (e.g. " +
			"\"example.com\"), or to \"" + PrimaryDomainAny + "\" to serve every " +
			"Host (the historical host-agnostic behavior)")
	}
	return c.settingsErr
}

// GitHubAppProblem says why the GitHub App credential cannot work, or returns "".
// It is not a Validate error: the server must stay up so that the dashboard can fix it.
func (c Config) GitHubAppProblem() string {
	id, key := c.GitHubAppID != "", c.GitHubAppPrivateKey != ""
	switch {
	case id && !key:
		return "BUILDHOST_GITHUB_APP_ID is set but BUILDHOST_GITHUB_APP_PRIVATE_KEY is empty: set both, or clear both"
	case key && !id:
		return "BUILDHOST_GITHUB_APP_PRIVATE_KEY is set but BUILDHOST_GITHUB_APP_ID is empty: set both, or clear both"
	case id && key:
		if _, err := ParseGitHubAppKey(c.GitHubAppPrivateKey); err != nil {
			return "BUILDHOST_GITHUB_APP_PRIVATE_KEY: " + err.Error()
		}
	}
	return ""
}

// HasGitHubApp reports a GitHub App credential that can work.
func (c Config) HasGitHubApp() bool {
	return c.GitHubAppID != "" && c.GitHubAppProblem() == ""
}

// loadSettings reads the run file, cache and download-transform settings. A
// value that is set and does not parse is an error for Validate, not a quiet
// return to the default.
func (c *Config) loadSettings(get func(string) string) {
	for _, err := range []error{
		strictDuration(get, "BUILDHOST_RUN_FILES_KEEP", "24h", &c.RunFilesKeep),
		strictPercent(get, "BUILDHOST_RUN_FILES_MIN_FREE_PERCENT", &c.RunFilesMinFreePercent),
		strictDuration(get, "BUILDHOST_CACHE_KEEP", "168h", &c.CacheKeep),
		strictPercent(get, "BUILDHOST_CACHE_MIN_FREE_PERCENT", &c.CacheMinFreePercent),
		strictBytes(get, "BUILDHOST_RECOMPRESS_CACHE_SIZE", &c.RecompressCacheLimit),
		strictInt(get, "BUILDHOST_RECOMPRESS_CACHE_ENTRIES", &c.RecompressEntryLimit),
		strictDuration(get, "BUILDHOST_RECOMPRESS_CACHE_KEEP", "168h", &c.RecompressTTL),
		strictDuration(get, "BUILDHOST_TEMP_STALE_AGE", "1h", &c.ScratchAge),
		strictInt(get, "BUILDHOST_RECOMPRESS_PER_IP", &c.RecompressPerIP),
		strictDuration(get, "BUILDHOST_RECOMPRESS_WINDOW", "1m", &c.RecompressWindow),
		strictFloat(get, "BUILDHOST_RECOMPRESS_LOAD_CEILING", &c.RecompressLoadCeiling),
		strictDuration(get, "BUILDHOST_PACK_WAIT", "30s", &c.PackWait),
		strictDuration(get, "BUILDHOST_PACK_TIMEOUT", "10m", &c.PackTimeout),
		strictInt(get, "BUILDHOST_PACK_CONCURRENCY", &c.PackConcurrency),
		strictInt(get, "BUILDHOST_TRUSTED_PROXY_HOPS", &c.TrustedProxyHops),
		strictDuration(get, "BUILDHOST_MIRROR_KEEP", "168h", &c.MirrorKeep),
		strictPercent(get, "BUILDHOST_MIRROR_MIN_FREE_PERCENT", &c.MirrorMinFreePercent),
	} {
		if err != nil && c.settingsErr == nil {
			c.settingsErr = err
		}
	}
}

// strictBytes sets dst from a byte-size variable (a plain integer or a K/M/G/T
// suffix) when it is set.
func strictBytes(get func(string) string, name string, dst *int64) error {
	v := strings.TrimSpace(get(name))
	if v == "" {
		return nil
	}
	n, err := ParseByteSize(v)
	if err != nil || n <= 0 {
		return fmt.Errorf("%s=%q: want a positive byte size, such as 512M", name, v)
	}
	*dst = n
	return nil
}

// strictInt sets dst from the variable name when it is set.
func strictInt(get func(string) string, name string, dst *int) error {
	v := strings.TrimSpace(get(name))
	if v == "" {
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return fmt.Errorf("%s=%q: want a non-negative integer", name, v)
	}
	*dst = n
	return nil
}

// strictFloat sets dst from the variable name when it is set.
func strictFloat(get func(string) string, name string, dst *float64) error {
	v := strings.TrimSpace(get(name))
	if v == "" {
		return nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 {
		return fmt.Errorf("%s=%q: want a non-negative number, such as 1.0", name, v)
	}
	*dst = f
	return nil
}

// strictDuration sets dst from the variable name when it is set.
func strictDuration(get func(string) string, name, example string, dst *time.Duration) error {
	v := strings.TrimSpace(get(name))
	if v == "" {
		return nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return fmt.Errorf("%s=%q: want a non-negative Go duration, such as %s", name, v, example)
	}
	*dst = d
	return nil
}

// strictPercent sets dst from the variable name when it is set.
func strictPercent(get func(string) string, name string, dst *float64) error {
	v := strings.TrimSpace(get(name))
	if v == "" {
		return nil
	}
	p, err := strconv.ParseFloat(v, 64)
	if err != nil || p < 0 || p >= 100 {
		return fmt.Errorf("%s=%q: want a number from 0 up to 100", name, v)
	}
	*dst = p
	return nil
}

// Load reads the configuration from the dashboard values, then the environment.
func Load() Config { return loadWith(LookupEnv) }

func loadWith(lk func(name string) (string, bool)) Config {
	get := func(name string) string {
		v, _ := lk(name)
		return v
	}
	c := Config{
		ListenAddr:      ":8080",
		AdminListenAddr: ":9090",
		DataDir:         "./data",
		DBPath:          "./data/buildhost.db",
		StorageCompress: true,
		OIDCIssuers:     []string{"https://token.actions.githubusercontent.com"},

		RetentionKeepN:             10,
		RetentionBranchKeepN:       1,
		RetentionBranchTTL:         7,
		RetentionDeletedBranchDays: 30,
		RetentionInterval:          0,
		RetentionRecencyGuard:      24 * time.Hour,
		RetentionEnforce:           false,

		RunFilesKeep:           24 * time.Hour,
		RunFilesMinFreePercent: 10,
		CacheKeep:              7 * 24 * time.Hour,
		CacheMinFreePercent:    15,

		RecompressCacheLimit:  512 << 20,
		RecompressEntryLimit:  512,
		RecompressTTL:         7 * 24 * time.Hour,
		ScratchAge:            time.Hour,
		RecompressPerIP:       20,
		RecompressWindow:      time.Minute,
		RecompressLoadCeiling: 1,
		PackWait:              30 * time.Second,
		PackTimeout:           10 * time.Minute,
		PackConcurrency:       2,
		TrustedProxyHops:      2,

		MirrorKeep:           7 * 24 * time.Hour,
		MirrorMinFreePercent: 15,
	}
	c.loadSettings(get)
	c.TempDir = strings.TrimSpace(get("BUILDHOST_TEMP_DIR"))
	if v := get("BUILDHOST_LISTEN_ADDR"); v != "" {
		c.ListenAddr = v
	}
	if v := get("BUILDHOST_DATA_DIR"); v != "" {
		c.DataDir = v
	}
	if v := get("BUILDHOST_DB_PATH"); v != "" {
		c.DBPath = v
	}
	// Empty is a decision, not an absence: serve reads it as "no admin server".
	if v, ok := lk("BUILDHOST_ADMIN_LISTEN_ADDR"); ok {
		c.AdminListenAddr = v
	}
	if v := get("BUILDHOST_STORAGE_COMPRESS"); v == "false" || v == "0" {
		c.StorageCompress = false
	}
	if v := get("BUILDHOST_OIDC_ISSUERS"); v != "" {
		c.OIDCIssuers = nil
		for _, iss := range strings.Split(v, ",") {
			if iss = strings.TrimSpace(iss); iss != "" {
				c.OIDCIssuers = append(c.OIDCIssuers, iss)
			}
		}
	}
	if v := get("BUILDHOST_OIDC_ORGS"); v != "" {
		for _, org := range strings.Split(v, ",") {
			if org = strings.TrimSpace(org); org != "" {
				c.OIDCOrgs = append(c.OIDCOrgs, org)
			}
		}
	}
	if v := get("BUILDHOST_OIDC_EVENTS"); v != "" {
		for _, ev := range strings.Split(v, ",") {
			if ev = strings.TrimSpace(ev); ev != "" {
				c.OIDCEvents = append(c.OIDCEvents, ev)
			}
		}
	}
	if len(c.OIDCEvents) == 0 {
		// workflow_dispatch is in the default set because GitHub only lets users
		c.OIDCEvents = []string{"push", "pull_request", "workflow_dispatch"}
	}
	if v := get("BUILDHOST_GITHUB_WEBHOOK_SECRET"); v != "" {
		c.GitHubWebhookSecret = v
	}
	if v := get("BUILDHOST_GITHUB_CLIENT_ID"); v != "" {
		c.GitHubClientID = v
	}
	if v := get("BUILDHOST_GITHUB_CLIENT_SECRET"); v != "" {
		c.GitHubClientSecret = v
	}
	if v := strings.TrimSpace(get("BUILDHOST_GITHUB_TOKEN")); v != "" {
		c.GitHubToken = v
	}
	if v := strings.TrimSpace(get("BUILDHOST_GITHUB_APP_ID")); v != "" {
		c.GitHubAppID = v
	}
	if v := strings.TrimSpace(get("BUILDHOST_GITHUB_APP_PRIVATE_KEY")); v != "" {
		c.GitHubAppPrivateKey = resolvePEM(v)
	}
	if v := strings.TrimSpace(get("BUILDHOST_SECRET_SERVER_TOKEN")); v != "" {
		c.SecretServerToken = v
	}
	if v := get("BUILDHOST_OTEL_ENDPOINT"); v != "" {
		c.OTELEndpoint = v
	}
	if v := get("BUILDHOST_SITE_FETCH_DOMAINS"); v != "" {
		for _, d := range strings.Split(v, ",") {
			if d = strings.TrimSpace(d); d != "" {
				c.SiteFetchDomains = append(c.SiteFetchDomains, d)
			}
		}
	}
	if v := get("BUILDHOST_SITE_DOMAIN"); v != "" {
		c.SiteDomain = normalizeDomain(v)
	}
	if v := get("BUILDHOST_PRIMARY_DOMAIN"); v != "" {
		c.PrimaryDomain = normalizeDomain(v)
	}
	if v := get("BUILDHOST_RETENTION_KEEP_N"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.RetentionKeepN = n
		}
	}
	if v := get("BUILDHOST_RETENTION_BRANCH_KEEP_N"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.RetentionBranchKeepN = n
		}
	}
	if v := get("BUILDHOST_RETENTION_BRANCH_TTL_DAYS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.RetentionBranchTTL = n
		}
	}
	if v := get("BUILDHOST_RETENTION_DELETED_BRANCH_DAYS"); v != "" {
		// The Retention page has the same bound. A larger value overflows the window to a short one.
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= MaxRetentionDeletedBranchDays {
			c.RetentionDeletedBranchDays = n
		}
	}
	c.RetentionInterval = durationOr(get("BUILDHOST_RETENTION_INTERVAL"), c.RetentionInterval)
	c.RetentionRecencyGuard = durationOr(get("BUILDHOST_RETENTION_RECENCY_GUARD"), c.RetentionRecencyGuard)
	if v := get("BUILDHOST_RETENTION_ENFORCE"); v == "true" || v == "1" {
		c.RetentionEnforce = true
	}
	if v := get("BUILDHOST_OTEL_ENDPOINT"); v != "" {
		c.OTELEndpoint = v
	}
	return c
}
