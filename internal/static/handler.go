// handler.go holds the handler code.

package static

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/wow-look-at-my/buildhost/internal/auth"
	"github.com/wow-look-at-my/buildhost/internal/config"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/pack"
	"github.com/wow-look-at-my/buildhost/internal/recompress"
	"github.com/wow-look-at-my/buildhost/internal/repackage"
	"github.com/wow-look-at-my/buildhost/internal/scratch"
	"github.com/wow-look-at-my/buildhost/internal/storage"
)

var handler staticHandler

func init() {
	RegisterFmt(&rawFmt{})
	RegisterFmt(&symbolsFmt{})

	auth.OnReady(func() {
		handler.DB = auth.DB()
		handler.Store = auth.Store()
		handler.TmpDir = scratch.Root()
		handler.Shaper = sharedShaper()

		for _, format := range repackage.RegisteredFormats() {
			RegisterRepackageFmt(format)
		}
	})
	auth.ServiceHandleRaw("static", "GET /file", fileHandler(auth.RequireProjectFunc(parseRoute, handler.Serve)))
}

// fileHandler sends a ?mirror= request to its mirror source, and every other
// request through the project check to serveProject.
func fileHandler(serveProject http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("mirror") {
			serveMirror(w, r)
			return
		}
		serveProject(w, r)
	}
}

type route struct {
	project string
	version string
	os      string
	arch    string
	fmtStr  string
	debug   bool
	token   string
}

func (r route) ProjectName() string      { return r.project }
func (r route) Access() auth.AccessLevel { return auth.ReadAccess }

// AllowsPublicRead lets a valid signed download token (&token=) authorize this
func (r route) AllowsPublicRead(_ context.Context, _ *db.DB, project *db.Project) bool {
	if r.token == "" {
		return false
	}
	return auth.VerifyDownloadToken(r.token, project.Name, r.version, r.os, r.arch, r.fmtStr, r.debug)
}

// BuildVisibility applies the override of the release named by v.
func (r route) BuildVisibility(ctx context.Context, d *db.DB, project *db.Project) db.Visibility {
	if r.version == "" || r.version == "latest" {
		return db.VisibilityAuto
	}
	release, err := resolveVersion(ctx, d, project.ID, r.version)
	if err != nil {
		return db.VisibilityAuto
	}
	mode, err := d.ReleaseVisibility(ctx, release.ID)
	if err != nil {
		// Fail closed: an unknown override must not open a private build.
		return db.VisibilityPrivate
	}
	return mode
}

func parseRoute(r *http.Request) auth.RouteInfo {
	q := r.URL.Query()
	fmtStr := q.Get("fmt")
	if fmtStr == "" {
		fmtStr = "raw"
	}
	return route{
		project: q.Get("project"),
		version: q.Get("v"),
		os:      q.Get("os"),
		arch:    q.Get("arch"),
		fmtStr:  fmtStr,
		debug:   q.Get("debug") == "1",
		token:   q.Get("token"),
	}
}

type staticHandler struct {
	DB     *db.DB
	Store  storage.Storage
	TmpDir string
	Shaper *Shaper
}

// sharedShaper returns the process-wide download shaper, building it from the
// environment when nothing wired one first.
func sharedShaper() *Shaper {
	svc := recompress.Get()
	if svc == nil {
		cfg := config.Load()
		svc = recompress.NewFromSettings(recompress.ConfigFrom(cfg))
		recompress.Set(svc)
	}
	if !pack.Default().Available() {
		// Say it once, at startup.
		slog.Warn("no upx on PATH: downloads are served stripped and not packed")
	}
	return &Shaper{Cache: svc.Cache, Throttle: svc.Limiter, Limits: configuredPackLimits}
}

// configuredPackLimits reads the packer limits on each use, so a saved
// setting applies with no restart.
func configuredPackLimits() PackLimits {
	c := config.Current()
	return PackLimits{Wait: c.PackWait, Timeout: c.PackTimeout, Slots: c.PackConcurrency}
}

func (h *staticHandler) Serve(w http.ResponseWriter, r *http.Request) {
	canonical := canonicalQuery(r.URL.Query())
	if canonical != r.URL.RawQuery {
		u := *r.URL
		u.RawQuery = canonical
		http.Redirect(w, r, u.String(), http.StatusMovedPermanently)
		return
	}

	q := r.URL.Query()
	version := q.Get("v")
	if version == "" || version == "latest" {
		http.Error(w, "v is required and must be a specific version", http.StatusBadRequest)
		return
	}

	osStr := q.Get("os")
	archStr := q.Get("arch")
	fmtStr := q.Get("fmt")
	if osStr == "" || archStr == "" {
		http.Error(w, "os and arch are required", http.StatusBadRequest)
		return
	}
	if fmtStr == "" {
		fmtStr = "raw"
	}

	f, ok := LookupFmt(fmtStr)
	if !ok {
		http.Error(w, "unsupported format", http.StatusBadRequest)
		return
	}

	project := auth.ProjectFrom(r.Context())

	release, err := resolveVersion(r.Context(), h.DB, project.ID, version)
	if errors.Is(err, db.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	sctx := ServeContext{
		Project:   *project,
		Release:   *release,
		Store:     h.Store,
		StaticURL: auth.DeriveServiceURL(r, "static"),
		BaseURL:   auth.RequestBaseURL(r),
		TmpDir:    h.TmpDir,
		Shaper:    h.Shaper,
	}

	if osStr != "any" && archStr != "any" {
		artifact, err := h.DB.GetArtifact(r.Context(), release.ID, osStr, archStr)
		if errors.Is(err, db.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		// Docker images are served only via the OCI endpoint; they have no bare
		// binary to download or repackage.
		if artifact.Kind.ServedViaDockerOnly() {
			http.NotFound(w, r)
			return
		}
		sctx.Artifact = *artifact
	}

	etag := computeETag(sctx, fmtStr)
	// A recompressed raw download carries its own entity tag, because Vary alone
	// does not stop a client replaying the identity tag onto a gzip response.
	if fmtStr == "raw" {
		w.Header().Set("Vary", "Accept-Encoding")
		variant := ""
		if q.Get("debug") == "1" {
			variant = variantDebug
		}
		etag = rawETag(sctx, Negotiate(r.Header.Get("Accept-Encoding")), variant)
	}
	if match := r.Header.Get("If-None-Match"); match == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	w.Header().Set("ETag", etag)
	if r.URL.Query().Get("token") != "" || auth.ReadIsPrivate(r.Context()) {
		// A token-gated (signed-link) fetch is private content: never let a shared
		w.Header().Set("Cache-Control", "private, no-store")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}

	if err := f.Serve(w, r, sctx); err != nil {
		// A chunked body that ends early looks complete. Abort the connection,
		// so the client sees the failure.
		if errors.Is(err, errBodyStarted) {
			panic(http.ErrAbortHandler)
		}
		if w.Header().Get("Content-Length") == "" {
			// The headers describe the artifact, not this error. A cache must not keep the error for the URL.
			for _, name := range []string{"ETag", "Content-Encoding", "Content-Disposition", "X-Debug-Symbols"} {
				w.Header().Del(name)
			}
			w.Header().Set("Cache-Control", "no-store")
			if errors.Is(err, errNotThere) {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			slog.ErrorContext(r.Context(), "a download failed to generate",
				"project", project.Name, "version", release.Version, "os", osStr, "arch", archStr, "format", fmtStr, "err", err)
			http.Error(w, "the download failed to generate", http.StatusInternalServerError)
		}
		return
	}

	// A concrete artifact's bytes were served -- record who fetched what.
	if sctx.Artifact.ID != 0 {
		h.recordDownload(r, sctx.Artifact.ID, fmtStr)
	}
}

// recordDownload appends a download-attribution row and bumps the aggregate
// counter for a served artifact. Best-effort: failures are logged, not
// propagated -- the bytes are already on the wire.
func (h *staticHandler) recordDownload(r *http.Request, artifactID int64, fmtStr string) {
	ctx := r.Context()
	if err := h.DB.IncrementDownloadCount(ctx, artifactID); err != nil {
		slog.WarnContext(ctx, "download count increment failed", "err", err, "artifact_id", artifactID)
	}
	if err := h.DB.RecordDownloadEvent(ctx, artifactID, fmtStr, clientIP(r), r.UserAgent(), downloadPrincipal(ctx)); err != nil {
		slog.WarnContext(ctx, "download event record failed", "err", err, "artifact_id", artifactID)
	}
}

// downloadPrincipal names the authenticated requester for the audit row: the
// signed-in user, else the API token (as "token:<name>"), else "" for an
// anonymous public download.
func downloadPrincipal(ctx context.Context) string {
	if user, ok := auth.UserFrom(ctx); ok && user != "" {
		return user
	}
	if tok := auth.TokenFrom(ctx); tok != nil {
		return "token:" + tok.Name
	}
	return ""
}

// clientIP is the address of the client, for the throttle and for download
// attribution.
func clientIP(r *http.Request) string {
	return clientIPBehind(r, config.Current().TrustedProxyHops)
}

func clientIPBehind(r *http.Request, hops int) string {
	var entries []string
	if hops > 0 {
		for _, line := range r.Header.Values("X-Forwarded-For") {
			for _, e := range strings.Split(line, ",") {
				if e = strings.TrimSpace(e); e != "" {
					entries = append(entries, e)
				}
			}
		}
	}
	if len(entries) > 0 {
		return entries[max(0, len(entries)-hops)]
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func computeETag(ctx ServeContext, fmtStr string) string {
	var source string
	if ctx.Artifact.StorageKey != "" {
		source = ctx.Artifact.StorageKey + "-" + fmtStr
	} else {
		source = ctx.Project.Name + "-" + ctx.Release.Version + "-" + fmtStr
	}
	h := sha256.Sum256([]byte(source))
	return fmt.Sprintf(`"%x"`, h[:8])
}

func resolveVersion(ctx context.Context, database *db.DB, projectID int64, version string) (*db.Release, error) {
	rel, err := database.GetRelease(ctx, projectID, version)
	if err == nil {
		return rel, nil
	}
	if !errors.Is(err, db.ErrNotFound) {
		return nil, err
	}

	trimmed := strings.TrimPrefix(version, "v")
	if trimmed != version {
		rel, err = database.GetRelease(ctx, projectID, trimmed)
		if err == nil {
			return rel, nil
		}
		if !errors.Is(err, db.ErrNotFound) {
			return nil, err
		}
	}

	if strings.HasSuffix(version, ".0.0") {
		rel, err = database.GetRelease(ctx, projectID, strings.TrimSuffix(version, ".0.0"))
		if err == nil {
			return rel, nil
		}
	}

	return nil, db.ErrNotFound
}
