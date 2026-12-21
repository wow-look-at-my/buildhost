// apiSiteFiles lists the files of a single site branch.

package admin

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/wow-look-at-my/buildhost/internal/auth"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/diskusage"
	"github.com/wow-look-at-my/buildhost/internal/pkgfail"
	"github.com/wow-look-at-my/buildhost/internal/retention"
	"github.com/wow-look-at-my/buildhost/internal/sites"
)

func (s *Server) apiSidebar(w http.ResponseWriter, r *http.Request) {
	s.cpuMu.Lock()
	cpuPct := s.cpuPercent
	s.cpuMu.Unlock()

	resp := map[string]any{
		"build": map[string]any{
			"version":      s.build.Version,
			"commit":       s.build.Commit,
			"commit_url":   s.build.CommitURL(),
			"short_commit": s.build.ShortCommit(),
			"date":         s.build.Date,
		},
		"build_age":        s.buildAge(),
		"cpu_percent":      fmt.Sprintf("%.1f%%", cpuPct),
		"problems":         s.configProblems(),
		"package_failures": pkgfail.List(),
	}

	if du, err := diskusage.Get(s.conf().DataDir); err == nil && du.Total > 0 {
		resp["disk_used"] = humanSize(int64(du.Used))
		resp["disk_total"] = humanSize(int64(du.Total))
	}

	s.writeJSON(w, resp)
}

func (s *Server) apiDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	stats, err := s.db.GetDashboardStats(ctx)
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	recent, err := s.db.ListRecentReleases(ctx, 10)
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if recent == nil {
		recent = []db.RecentRelease{}
	}

	s.cpuMu.Lock()
	cpuPct := s.cpuPercent
	cpuTotal := s.cpuTotal
	s.cpuMu.Unlock()

	s.writeJSON(w, map[string]any{
		"stats":  stats,
		"recent": recent,
		"config": map[string]any{
			"base_url":          auth.RequestRootURL(r),
			"listen_addr":       s.conf().ListenAddr,
			"admin_listen_addr": s.conf().AdminListenAddr,
			"data_dir":          s.conf().DataDir,
			"oidc_issuers":      s.conf().OIDCIssuers,
			"oidc_orgs":         s.conf().OIDCOrgs,
			"oidc_events":       s.conf().OIDCEvents,
		},
		"services": serviceURLs(r),
		"build": map[string]any{
			"version":      s.build.Version,
			"commit":       s.build.Commit,
			"commit_url":   s.build.CommitURL(),
			"short_commit": s.build.ShortCommit(),
			"date":         s.build.Date,
		},
		"uptime":      formatDuration(time.Since(s.startTime)),
		"cpu_percent": fmt.Sprintf("%.1f%%", cpuPct),
		"cpu_total":   formatDuration(cpuTotal),
		"disk_bytes":  blobsDiskUsage(s.conf().DataDir + "/blobs"),
	})
}

func (s *Server) apiProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.db.ListProjectSummaries(r.Context())
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	vis, err := s.db.ListProjectVisibility(r.Context())
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	type projectRow struct {
		db.ProjectSummary
		Visibility db.ProjectVisibilityInfo `json:"visibility"`
	}
	out := make([]projectRow, len(projects))
	for i, p := range projects {
		out[i] = projectRow{ProjectSummary: p, Visibility: vis[p.ID]}
	}
	s.writeJSON(w, out)
}

func (s *Server) apiProject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name := r.PathValue("name")

	project, err := s.db.GetProject(ctx, name)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	releases, err := s.db.ListReleaseSummaries(ctx, project.ID)
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if releases == nil {
		releases = []db.ReleaseSummary{}
	}

	sites, err := s.db.ListSites(ctx, project.ID)
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	vis, err := s.db.ProjectVisibility(ctx, project)
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	releaseVis, err := s.db.ReleaseVisibilities(ctx, project.ID)
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	siteVis, err := s.db.SiteVisibilities(ctx, project.ID)
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	lockIn, err := s.db.PlatformLockIn(ctx, project.ID)
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	releaseModes := make(map[string]db.Visibility, len(releaseVis))
	for _, rel := range releases {
		if mode, ok := releaseVis[rel.ID]; ok {
			releaseModes[rel.Version] = mode
		}
	}

	s.writeJSON(w, map[string]any{
		"project":          project,
		"releases":         releases,
		"sites":            sites,
		"visibility":       vis,
		"release_modes":    releaseModes,
		"site_modes":       siteVis,
		"platform_lock_in": lockIn,
		"base_url":         auth.RequestRootURL(r),
		"services":         serviceURLs(r),
	})
}

func (s *Server) apiRelease(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name := r.PathValue("name")
	version := r.PathValue("version")

	project, err := s.db.GetProject(ctx, name)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	release, err := s.db.GetRelease(ctx, project.ID, version)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	rows, pkgs, err := s.db.ListArtifactDetails(ctx, release.ID)
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	totalDownloads, err := s.db.GetTotalDownloads(ctx, release.ID)
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	type artifactView struct {
		db.ListArtifactDetailsWithDownloadsRow
		Packages  []db.ListPackagedFormatsRow `json:"packages"`
		Platforms []db.Platform               `json:"platforms"`
	}
	artifacts := make([]artifactView, len(rows))
	var totalSize int64
	for i, a := range rows {
		platforms, err := s.db.ArtifactPlatforms(ctx, a.ID)
		if err != nil {
			slog.Error("admin api error", "err", err, "path", r.URL.Path)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		artifacts[i] = artifactView{ListArtifactDetailsWithDownloadsRow: a, Packages: pkgs[i], Platforms: platforms}
		totalSize += a.Size
	}

	releaseMode, err := s.db.ReleaseVisibility(ctx, release.ID)
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	s.writeJSON(w, map[string]any{
		"project":         project,
		"release":         release,
		"release_mode":    releaseMode,
		"artifacts":       artifacts,
		"total_downloads": totalDownloads,
		"total_size":      totalSize,
		"base_url":        auth.RequestRootURL(r),
		"services":        serviceURLs(r),
	})
}

func (s *Server) apiRegistries(w http.ResponseWriter, r *http.Request) {
	projects, err := s.db.ListProjectSummaries(r.Context())
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if projects == nil {
		projects = []db.ProjectSummary{}
	}

	s.writeJSON(w, map[string]any{
		"base_url": auth.RequestRootURL(r),
		"services": serviceURLs(r),
		"projects": projects,
	})
}

func (s *Server) apiSites(w http.ResponseWriter, r *http.Request) {
	sites, err := s.db.ListSiteDetails(r.Context())
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if sites == nil {
		sites = []db.SiteDetail{}
	}
	s.writeJSON(w, map[string]any{
		"sites":    sites,
		"base_url": auth.RequestRootURL(r),
		"services": serviceURLs(r),
	})
}

// apiSiteFiles lists the files of a single site branch. The branch is a
// query parameter because a branch name can hold a slash.
func (s *Server) apiSiteFiles(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	branch := r.URL.Query().Get("branch")
	if branch == "" {
		http.Error(w, "missing branch query parameter", http.StatusBadRequest)
		return
	}

	project, err := s.db.GetProject(ctx, r.PathValue("name"))
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	site, err := s.db.GetSite(ctx, project.ID, branch)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	files, err := sites.ListFiles(ctx, s.store, site.StorageKey)
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	s.writeJSON(w, map[string]any{
		"project":  project,
		"site":     site,
		"files":    files,
		"services": serviceURLs(r),
	})
}

func (s *Server) apiOIDC(w http.ResponseWriter, r *http.Request) {
	policies, err := s.db.ListOIDCPolicyDetails(r.Context())
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if policies == nil {
		policies = []db.OIDCPolicyDetail{}
	}
	s.writeJSON(w, policies)
}

func (s *Server) apiArtifacts(w http.ResponseWriter, r *http.Request) {
	artifacts, err := s.db.ListAllArtifactsWithPlatforms(r.Context())
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if artifacts == nil {
		artifacts = []db.AllArtifactWithPlatforms{}
	}
	s.writeJSON(w, artifacts)
}

func (s *Server) apiStorage(w http.ResponseWriter, r *http.Request) {
	breakdown, err := s.db.GetStorageBreakdown(r.Context())
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if breakdown == nil {
		breakdown = []db.StorageBreakdown{}
	}

	stats, err := s.db.GetDashboardStats(r.Context())
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	resp := map[string]any{
		"projects":       breakdown,
		"logical_bytes":  stats.LogicalBytes,
		"physical_bytes": stats.PhysicalBytes,
		"total_bytes":    stats.TotalStorageBytes,
		"stripped_bytes": stats.StrippedBytes,
		"debug_bytes":    stats.DebugBytes,
		"packaged_bytes": stats.PackagedBytes,
		"disk_bytes":     blobsDiskUsage(s.conf().DataDir + "/blobs"),
	}

	// Upper-bound estimate of what keep-N eviction would free (does not subtract
	settings, err := s.db.GetRetentionSettings(r.Context())
	if err == nil {
		policy := retention.ConfigFromSettings(settings, false).Policy(time.Now())
		var reclaimable int64
		if reclaimable, err = s.db.SumReclaimableBytes(r.Context(), policy); err == nil {
			resp["reclaimable_bytes"] = reclaimable
		}
	}
	if err != nil {
		slog.Error("admin api error", "err", err, "path", r.URL.Path)
	}

	if du, err := diskusage.Get(s.conf().DataDir); err == nil && du.Total > 0 {
		resp["disk_used"] = du.Used
		resp["disk_total"] = du.Total
	}

	s.writeJSON(w, resp)
}
