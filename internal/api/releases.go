// releases.go holds the releases code.

package api

//go:generate go run github.com/wow-look-at-my/go-regex-compiler/cmd/go-regex-compiler@latest --regex "^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,127}$" --func validVersion --package api --output gen_version.go --match full
//go:generate gofmt -w gen_version.go
//go:generate go run github.com/wow-look-at-my/go-regex-compiler/cmd/go-regex-compiler@latest --regex "^[a-zA-Z0-9._/-]{1,256}$" --func validGitBranch --package api --output gen_git_branch.go --match full
//go:generate gofmt -w gen_git_branch.go
//go:generate go run github.com/wow-look-at-my/go-regex-compiler/cmd/go-regex-compiler@latest --regex "^[a-fA-F0-9]{1,64}$" --func validGitCommit --package api --output gen_git_commit.go --match full
//go:generate gofmt -w gen_git_commit.go

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/buildhost/internal/auth"
	"github.com/wow-look-at-my/buildhost/internal/db"
)

func init() {
	auth.HandlePrimary("POST /api/v1/projects/{project}/releases", parseRoute, handler.CreateRelease)
	auth.HandlePrimary("GET /api/v1/projects/{project}/releases", parseRoute, handler.ListReleases)
	auth.HandlePrimary("GET /api/v1/projects/{project}/releases/{version}", parseRoute, handler.GetRelease)
}

type createReleaseRequest struct {
	Version   string `json:"version"`
	GitBranch string `json:"git_branch"`
	GitCommit string `json:"git_commit"`
	// DefaultBranch is the repo's default branch (e.g. GitHub's
	DefaultBranch string `json:"default_branch"`
	CreateService *bool  `json:"create_service"`
	// AptDepends declares the project's Debian Depends value. Absent leaves it untouched, and "" clears it.
	AptDepends *string `json:"apt_depends"`
	// Depends names the buildhost projects the project's packages depend on. Absent leaves it untouched, and [] clears it.
	Depends *[]string `json:"depends"`
	// ServiceArgs are the arguments the project's service runs its binary with. Absent leaves them untouched, and [] clears them.
	ServiceArgs *[]string `json:"service_args"`
	Notes       string    `json:"notes"`
	OciUser     string    `json:"oci_user"`
	// Draft keeps the release out of the project's public release stream: it
	Draft bool `json:"draft"`
}

func (h *Handler) CreateRelease(w http.ResponseWriter, r *http.Request) {
	project := auth.ProjectFrom(r.Context())

	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var req createReleaseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	var version string
	var versionNum int64
	// picked is true when the server chose the number, which a concurrent create can take first.
	picked := false

	if project.Versioning == db.VersioningAuto {
		nextNum, err := h.DB.NextVersionNum(r.Context(), project.ID)
		if err != nil {
			jsonError(w, http.StatusInternalServerError, "failed to determine next version")
			return
		}
		versionNum = nextNum
		version = fmt.Sprintf("%d", nextNum)
		picked = true
		if req.Version != "" {
			num, err := strconv.ParseInt(req.Version, 10, 64)
			if err == nil {
				versionNum = num
				version = req.Version
				picked = false
			}
		}
	} else if req.Version == "" {
		// A publisher that names no version gets the patch after the latest release.
		nextNum, err := h.DB.NextVersionNum(r.Context(), project.ID)
		if err != nil {
			jsonError(w, http.StatusInternalServerError, "failed to determine next version")
			return
		}
		versionNum = nextNum
		version = numToSemver(nextNum)
	} else {
		version = strings.TrimPrefix(req.Version, "v")
		if !validVersion(version) {
			jsonError(w, http.StatusBadRequest, "invalid version string")
			return
		}
		versionNum = semverToNum(version)
	}

	if req.GitBranch != "" && !validGitBranch(req.GitBranch) {
		jsonError(w, http.StatusBadRequest, "invalid git_branch")
		return
	}
	if req.DefaultBranch != "" && !validGitBranch(req.DefaultBranch) {
		jsonError(w, http.StatusBadRequest, "invalid default_branch")
		return
	}
	if req.GitCommit != "" && !validGitCommit(req.GitCommit) {
		jsonError(w, http.StatusBadRequest, "invalid git_commit")
		return
	}
	if len(req.Notes) > 65536 {
		jsonError(w, http.StatusBadRequest, "notes too long")
		return
	}
	if req.OciUser != "" && !validOCIUser(req.OciUser) {
		jsonError(w, http.StatusBadRequest, "invalid oci_user")
		return
	}
	if req.AptDepends != nil {
		if err := db.ValidateAptDepends(*req.AptDepends); err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if !validServiceArgs(w, req.ServiceArgs) {
		return
	}

	// A failed write fails the publish, because a release without its declared Depends installs broken.
	if !h.applyDepends(w, r, project, req.Depends) {
		return
	}
	if !h.applyServiceArgs(w, r, project, req.ServiceArgs) {
		return
	}
	if req.AptDepends != nil && *req.AptDepends != project.AptDepends {
		if err := h.DB.SetProjectAptDepends(r.Context(), project.ID, *req.AptDepends); err != nil {
			jsonError(w, http.StatusInternalServerError, "failed to update project apt_depends")
			return
		}
	}

	// Assert the declared create_service setting on EVERY publish attempt --
	if req.CreateService != nil && *req.CreateService != project.CreateService {
		if err := h.DB.SetProjectCreateService(r.Context(), project.ID, *req.CreateService); err != nil {
			slog.WarnContext(r.Context(), "failed to update project create_service",
				"project", project.Name, "create_service", *req.CreateService, "err", err)
		}
	}

	rel := &db.Release{
		ProjectID:  project.ID,
		Version:    version,
		VersionNum: versionNum,
		GitBranch:  req.GitBranch,
		GitCommit:  req.GitCommit,
		Notes:      req.Notes,
		OciUser:    req.OciUser,
		Draft:      req.Draft,
	}

	err := h.DB.CreateRelease(r.Context(), rel)
	// A number the server picked can go to a concurrent create in the same family. That is a race, not a conflict, so pick again.
	for picked && errors.Is(err, db.ErrConflict) && r.Context().Err() == nil {
		nextNum, nerr := h.DB.NextVersionNum(r.Context(), project.ID)
		if nerr != nil {
			jsonError(w, http.StatusInternalServerError, "failed to determine next version")
			return
		}
		// Each try takes a higher number, so a version string held under a lower version_num cannot loop the request.
		rel.VersionNum = max(nextNum, rel.VersionNum+1)
		rel.Version = fmt.Sprintf("%d", rel.VersionNum)
		err = h.DB.CreateRelease(r.Context(), rel)
	}
	if err != nil {
		if errors.Is(err, db.ErrVersionRetired) {
			jsonError(w, http.StatusConflict, "version "+rel.Version+" belonged to a release that retention deleted, and a version is never used again")
			return
		}
		if errors.Is(err, db.ErrConflict) {
			jsonError(w, http.StatusConflict, "release already exists")
			return
		}
		jsonError(w, http.StatusInternalServerError, "failed to create release")
		return
	}

	// Record the repo's default branch so the apex "latest" tracks it. The
	// publisher (already write-authorized for this project) is authoritative;
	// every publish reasserts it, so it self-corrects. Best-effort: a failure
	// here must not fail an already-created release.
	if req.DefaultBranch != "" && req.DefaultBranch != project.DefaultBranch {
		if err := h.DB.SetProjectDefaultBranch(r.Context(), project.ID, req.DefaultBranch); err != nil {
			slog.WarnContext(r.Context(), "failed to update project default branch",
				"project", project.Name, "default_branch", req.DefaultBranch, "err", err)
		}
	}

	// The run's own token is the proof that git_branch names a ref of the project's repository.
	if repo := auth.OIDCRepoFrom(r.Context()); refNamesBranch(repo.Ref, req.GitBranch) &&
		repo.RepoID != "" && repo.RepoID == project.GithubRepoID {
		if err := h.DB.MarkRefKnown(r.Context(), project.ID, req.GitBranch); err != nil {
			slog.ErrorContext(r.Context(), "failed to record the release's ref; the deleted-branch pass will keep its builds",
				"project", project.Name, "git_branch", req.GitBranch, "err", err)
		}
	}

	jsonResponse(w, http.StatusCreated, rel)
}

// refNamesBranch reports whether the full git ref of a run is the ref that the
// short name branch stands for. This covers a branch, a tag, or a pull request
// ref.
func refNamesBranch(ref, branch string) bool {
	if branch == "" {
		return false
	}
	for _, prefix := range []string{"refs/heads/", "refs/tags/", "refs/pull/"} {
		if ref == prefix+branch {
			return true
		}
	}
	return false
}

func (h *Handler) GetRelease(w http.ResponseWriter, r *http.Request) {
	project := auth.ProjectFrom(r.Context())
	rt := routeFrom(r.Context())

	// "latest" (and the empty spec) resolve to the apex latest release, mirroring
	var rel *db.Release
	if rt.version == "" || rt.version == "latest" {
		rel = h.getLatestRelease(w, r, project.ID)
	} else {
		rel = h.getRelease(w, r, project.ID, rt.version)
	}
	if rel == nil {
		return
	}

	artifacts, err := h.DB.ListArtifactsWithPlatforms(r.Context(), rel.ID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "failed to list artifacts")
		return
	}

	jsonResponse(w, http.StatusOK, publishedRelease{Release: *rel, Artifacts: artifacts})
}

func (h *Handler) ListReleases(w http.ResponseWriter, r *http.Request) {
	project := auth.ProjectFrom(r.Context())

	releases, err := h.DB.ListReleases(r.Context(), project.ID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "failed to list releases")
		return
	}
	if releases == nil {
		releases = []db.Release{}
	}

	jsonResponse(w, http.StatusOK, releases)
}

func semverToNum(v string) int64 {
	parts := strings.SplitN(v, "-", 2)
	v = parts[0]

	segments := strings.Split(v, ".")
	var num int64
	for i, s := range segments {
		if i >= 3 {
			break
		}
		n, _ := strconv.ParseInt(s, 10, 64)
		if n < 0 {
			n = 0
		}
		switch i {
		case 0:
			num += n * 1_000_000
		case 1:
			num += n * 1_000
		case 2:
			num += n
		}
	}
	return num
}

// numToSemver is the inverse of semverToNum for a version with no pre-release part.
func numToSemver(num int64) string {
	return fmt.Sprintf("%d.%d.%d", num/1_000_000, num/1_000%1_000, num%1_000)
}

// validOCIUser reports whether s is a valid run-as user for a synthesized OCI image:
// "uid", "uid:gid", "user", or "user:group". Each component is either a numeric id
func validOCIUser(s string) bool {
	user, group, hasGroup := strings.Cut(s, ":")
	if !validUserComponent(user) {
		return false
	}
	return !hasGroup || validUserComponent(group)
}

func validUserComponent(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	allDigits := true
	for _, r := range s {
		if r < '0' || r > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return len(s) <= 10
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '_':
			// allowed in any position
		case (r >= '0' && r <= '9') || r == '-':
			if i == 0 {
				return false // a name may not start with a digit or hyphen
			}
		default:
			return false
		}
	}
	return true
}
