// formula.go holds the formula code.

package brew

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/pkgfail"
	"github.com/wow-look-at-my/buildhost/internal/repackage"
)

type formulaMode int

const (
	// formulaLatest is the unversioned formula; missing digests are computed.
	formulaLatest formulaMode = iota
	// formulaVersioned is a name@version formula; missing digests are computed.
	formulaVersioned
	// formulaVersionedCached is a name@version formula built from cached digests; a missing one returns errDigestPending.
	formulaVersionedCached
	// formulaHistory is a past release's unversioned formula for the tap history.
	formulaHistory
	// formulaTap is the latest formula a tap refresh renders from cached digests; a missing one returns errDigestPending.
	formulaTap
)

var errDigestPending = errors.New("download digest not cached yet")

// brewVersion is the version string a formula declares, and the one a user
// types after "@".
func brewVersion(release db.Release) string {
	version := strings.TrimPrefix(release.Version, "v")
	if version == "" {
		version = fmt.Sprintf("%d", release.VersionNum)
	}
	return version
}

// formulaForRelease renders one formula. formula is its tap name, which sets the class name.
func (h *Handler) formulaForRelease(ctx context.Context, project db.Project, release db.Release, artifacts []db.PlatformArtifact, baseURL, formula string, names map[string]string, mode formulaMode) (*repackage.Output, error) {
	// A digit-leading project name can never be a loadable Homebrew formula
	if !repackage.BrewEligibleProjectName(project.Name) {
		return nil, db.ErrNotFound
	}
	version := brewVersion(release)
	className := repackage.BrewClassName(formula)
	if mode == formulaVersioned || mode == formulaVersionedCached {
		name, ok := repackage.BrewVersionedClassName(project.Name, version)
		if !ok {
			return nil, db.ErrNotFound
		}
		className = name
	}

	resources := make([]repackage.BrewResource, 0, len(artifacts))
	var kind string
	pending := false

	sort.SliceStable(artifacts, func(i, j int) bool {
		if artifacts[i].OS != artifacts[j].OS {
			return artifacts[i].OS < artifacts[j].OS
		}
		return artifacts[i].Arch < artifacts[j].Arch
	})

	for _, a := range artifacts {
		osName, archName, ok := brewPlatform(a.Artifact)
		if !ok {
			continue
		}
		if kind == "" {
			kind = string(a.Kind)
		}

		var sum string
		var err error
		switch mode {
		case formulaVersionedCached:
			sum, err = h.cachedPayloadSHA256(ctx, a)
			if errors.Is(err, errDigestPending) {
				h.queueDigestFill(project, release, a, baseURL)
			}
		case formulaHistory:
			sum, err = h.cachedPayloadSHA256(ctx, a)
			if errors.Is(err, errDigestPending) {
				h.queueDigestFill(project, release, a, baseURL)
				pending = true
				continue
			}
		case formulaTap:
			sum, err = h.cachedPayloadSHA256(ctx, a)
			if errors.Is(err, errDigestPending) {
				pending = true
				continue
			}
		default:
			sum, err = h.payloadSHA256(ctx, project, release, a, baseURL)
		}
		if err != nil {
			return nil, err
		}

		resources = append(resources, repackage.BrewResource{
			OS:     osName,
			Arch:   archName,
			URL:    brewDownloadURL(baseURL, project.Name, release.Version, a.OS, a.Arch),
			SHA256: sum,
		})
	}

	if pending {
		return nil, errDigestPending
	}
	if len(resources) == 0 {
		return nil, db.ErrNotFound
	}

	return repackage.RenderBrewFormula(repackage.BrewFormula{
		ClassName:   className,
		Name:        project.Name,
		Formula:     formula,
		Description: firstNonEmpty(project.Description, project.Name),
		Homepage:    firstNonEmpty(project.Homepage, baseURL),
		Version:     version,
		License:     firstNonEmpty(project.License, "MIT"),
		Kind:        kind,
		// A private project's formula downloads through the tap's token-aware
		Private:   project.IsPrivate,
		Versioned: mode == formulaVersioned || mode == formulaVersionedCached,
		// The project's packaging-agnostic create_service setting.
		Service:     project.CreateService,
		ServiceArgs: project.ServiceArgs,
		Depends:     formulaDepends(project, names),
		Resources:   resources,
	})
}

// formulaDepends names the tap formula of each project p depends on.
// names holds the tap's formula names. A project outside it keeps its folded name.
func formulaDepends(p db.Project, names map[string]string) []string {
	var deps []string
	for _, dep := range p.DependsOn() {
		name, ok := names[dep]
		if !ok {
			name = repackage.BrewFormulaName(dep)
		}
		deps = append(deps, name)
	}
	return deps
}

// dependsRenamed reports whether a dependency of p has a tap name other than its folded name.
func dependsRenamed(p db.Project, names map[string]string) bool {
	for _, dep := range p.DependsOn() {
		if name, ok := names[dep]; ok && name != repackage.BrewFormulaName(dep) {
			return true
		}
	}
	return false
}

// payloadSHA256 returns the hex sha256 of the bytes the formula's download URL
// decodes to: the binary itself, whatever transfer coding carried it.
func (h *Handler) payloadSHA256(ctx context.Context, project db.Project, release db.Release, a db.PlatformArtifact, baseURL string) (string, error) {
	cached, err := h.cachedPayloadSHA256(ctx, a)
	if !errors.Is(err, errDigestPending) {
		return cached, err
	}
	// Every caller that wants the digest of one artifact shares one build. The
	// platform slots of an APE share it too: they are one file.
	res := h.digests.Do(fmt.Sprintf("%d", a.ID), func() digestOutcome {
		if sum, err := h.cachedPayloadSHA256(ctx, a); !errors.Is(err, errDigestPending) {
			return digestOutcome{sum: sum, err: err}
		}
		sum, err := payloadGenerate(h, context.WithoutCancel(ctx), project, release, a, baseURL)
		return digestOutcome{sum: sum, err: err}
	})
	return res.sum, res.err
}

type digestOutcome struct {
	sum string
	err error
}

// payloadGenerate builds one digest. A test swaps it to control how long a digest takes.
var payloadGenerate = (*Handler).generatePayloadSHA256

// generatePayloadSHA256 hashes the binary the download URL serves and stores the digest.
func (h *Handler) generatePayloadSHA256(ctx context.Context, project db.Project, _ db.Release, a db.PlatformArtifact, _ string) (string, error) {
	rc, _, err := h.Gen.OpenPayload(ctx, a.Artifact)
	if err != nil {
		return "", fmt.Errorf("open artifact: %w", err)
	}
	hsh := sha256.New()
	// A cancelled context stops the hash.
	size, err := io.Copy(hsh, ctxReader{ctx, rc})
	rc.Close()
	if err != nil {
		return "", err
	}
	sum := fmt.Sprintf("%x", hsh.Sum(nil))

	// Best-effort cache fill: the digest above is already correct for this
	metaJSON, merr := json.Marshal(payloadMetadata{Transform: repackage.TransformVersion})
	if merr != nil {
		return sum, nil
	}
	for _, format := range digestCacheFormats(a) {
		if err := h.DB.CreatePackagedArtifact(ctx, a.ID, format, a.StorageKey, size, sum, project.Name, string(metaJSON)); err != nil {
			slog.Warn("cache brew digest", "artifact_id", a.ID, "err", err)
		}
	}
	return sum, nil
}

// digestCacheFormats names the rows that hold the digest of a: the row of its
// platform slot, then the row of the artifact. The binary names no platform,
// so every platform slot of the artifact has the same bytes.
func digestCacheFormats(a db.PlatformArtifact) []string {
	formats := []string{a.CacheFormat(repackage.PayloadFormat)}
	if a.CacheSuffix != "" {
		formats = append(formats, repackage.PayloadFormat)
	}
	return formats
}

// ctxReader stops a read once ctx ends.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// cachedPayloadSHA256 returns the cached digest payloadSHA256 would compute, or
// errDigestPending when there is none for the current TransformVersion. A
// platform slot with no row of its own takes the artifact's unsuffixed row.
func (h *Handler) cachedPayloadSHA256(ctx context.Context, a db.PlatformArtifact) (string, error) {
	for _, format := range digestCacheFormats(a) {
		_, _, cached, _, metadata, err := h.DB.GetPackagedArtifact(ctx, a.ID, format)
		if errors.Is(err, db.ErrNotFound) {
			continue
		}
		if err != nil {
			return "", err
		}
		if payloadMetadataTransform(metadata) == repackage.TransformVersion {
			return cached, nil
		}
	}
	return "", errDigestPending
}

type digestFill struct {
	project  db.Project
	release  db.Release
	artifact db.PlatformArtifact
	baseURL  string
}

// queueDigestFill schedules payloadSHA256 for an artifact on the handler's one
// background filler. An artifact already queued or in progress is skipped.
func (h *Handler) queueDigestFill(project db.Project, release db.Release, a db.PlatformArtifact, baseURL string) {
	h.fillMu.Lock()
	defer h.fillMu.Unlock()
	// An APE has one artifact row with a digest per platform slot, so the slot is part of the key.
	key := fillKey(a)
	if h.filling[key] {
		return
	}
	if h.filling == nil {
		h.filling = map[string]bool{}
	}
	h.filling[key] = true
	h.fillWG.Add(1)
	h.fillQueue = append(h.fillQueue, digestFill{project: project, release: release, artifact: a, baseURL: baseURL})
	if !h.fillRunning {
		h.fillRunning = true
		go h.fillDigests()
	}
}

func (h *Handler) fillDigests() {
	for {
		h.fillMu.Lock()
		if len(h.fillQueue) == 0 {
			h.fillRunning = false
			h.fillMu.Unlock()
			return
		}
		job := h.fillQueue[0]
		h.fillQueue = h.fillQueue[1:]
		h.fillMu.Unlock()

		target := "release " + job.release.Version
		if _, err := h.payloadSHA256(context.Background(), job.project, job.release, job.artifact, job.baseURL); err != nil {
			slog.Error("fill brew digest", "project", job.project.Name, "version", job.release.Version, "artifact_id", job.artifact.ID, "err", err)
			pkgfail.Record("brew", job.project.Name, target, job.release.Version, err)
		} else {
			pkgfail.Clear("brew", job.project.Name, target)
		}

		h.fillMu.Lock()
		delete(h.filling, fillKey(job.artifact))
		drained := len(h.fillQueue) == 0
		if drained {
			h.fillRunning = false
		}
		h.fillMu.Unlock()

		if drained {
			// The live lineages were built without these releases.
			h.markTapLineagesStale()
		}
		h.fillWG.Done()
		if drained {
			return
		}
	}
}

func fillKey(a db.PlatformArtifact) string {
	return fmt.Sprintf("%d\x00%s", a.ID, a.CacheSuffix)
}

// markTapLineagesStale makes the next request of each live lineage refresh
// it.
func (h *Handler) markTapLineagesStale() {
	h.tapMu.Lock()
	for _, lin := range h.tapSnaps {
		lin.builtAt = time.Time{}
	}
	h.tapMu.Unlock()
}

// BackfillHistoryDigests queues every uncached digest the tap history
// needs on the served handler's background filler.
func BackfillHistoryDigests(ctx context.Context) error {
	return handler.backfillHistoryDigests(ctx)
}

func (h *Handler) backfillHistoryDigests(ctx context.Context) error {
	projects, err := h.DB.ListProjects(ctx)
	if err != nil {
		return err
	}
	for _, project := range projects {
		if !repackage.BrewEligibleProjectName(project.Name) {
			continue
		}
		releases, err := h.DB.ListPublishedReleasesOnDefaultBranch(ctx, project.ID)
		if err != nil {
			return err
		}
		for _, release := range releases {
			artifacts, err := h.DB.ListArtifactsByPlatform(ctx, release.ID)
			if err != nil {
				return err
			}
			for _, a := range artifacts {
				if _, _, ok := brewPlatform(a.Artifact); !ok {
					continue
				}
				_, err := h.cachedPayloadSHA256(ctx, a)
				if errors.Is(err, errDigestPending) {
					h.queueDigestFill(project, release, a, "")
					continue
				}
				if err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func brewPlatform(a db.Artifact) (string, string, bool) {
	if a.Kind == db.KindAssets || a.Kind.ServedViaDockerOnly() {
		return "", "", false
	}

	osName := ""
	switch a.OS {
	case db.OSDarwin:
		osName = "macos"
	case db.OSLinux:
		osName = "linux"
	default:
		return "", "", false
	}

	archName := ""
	switch a.Arch {
	case db.ArchAMD64:
		archName = "intel"
	case db.ArchARM64:
		archName = "arm"
	default:
		return "", "", false
	}

	return osName, archName, true
}

func brewDownloadURL(baseURL, project, version string, osName db.OS, arch db.Arch) string {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return ""
	}
	q := url.Values{}
	q.Set("arch", string(arch))
	q.Set("coding", repackage.BrewDownloadCoding)
	q.Set("fmt", repackage.PayloadFormat)
	q.Set("os", string(osName))
	q.Set("v", version)
	return u.Scheme + "://dl." + u.Host + "/" + project + "?" + q.Encode()
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// payloadMetadata records which transformation pipeline a cached digest
type payloadMetadata struct {
	Transform string `json:"transform"`
}

func payloadMetadataTransform(metadata string) string {
	var m payloadMetadata
	if err := json.Unmarshal([]byte(metadata), &m); err != nil {
		return ""
	}
	return m.Transform
}
