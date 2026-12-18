// Project names may contain multiple `/`-separated segments.

package api

// Project names may contain multiple `/`-separated segments. Each segment matches
//go:generate go run github.com/wow-look-at-my/go-regex-compiler/cmd/go-regex-compiler@latest --regex "^[a-z0-9][a-z0-9._-]*(?:/[a-z0-9][a-z0-9._-]*)*$" --func validProjectNameRegex --package api --output gen_project_name.go --match full
//go:generate gofmt -w gen_project_name.go

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/wow-look-at-my/buildhost/internal/auth"
	"github.com/wow-look-at-my/buildhost/internal/db"
)

func init() {
	auth.HandleRawPrimary("POST /api/v1/projects", handler.CreateProject)
	auth.HandleRawPrimary("GET /api/v1/projects", handler.ListProjects)
	auth.HandlePrimary("GET /api/v1/projects/{project}", parseRoute, handler.GetProject)
	auth.HandlePrimary("PATCH /api/v1/projects/{project}", parseRoute, handler.UpdateProjectSettings)
}

type createProjectRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Homepage    string `json:"homepage"`
	License     string `json:"license"`
	IsPrivate   bool   `json:"is_private"`
	Versioning  string `json:"versioning"`
}

// validProjectName enforces the structural regex (validProjectNameRegex, generated)
const maxProjectNameLen = 255

func validProjectName(s string) bool {
	return len(s) >= 1 && len(s) <= maxProjectNameLen && validProjectNameRegex(s)
}

func (h *Handler) CreateProject(w http.ResponseWriter, r *http.Request) {
	if h.requireWrite(w, r) == nil {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var req createProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.Name == "" {
		jsonError(w, http.StatusBadRequest, "name is required")
		return
	}
	if !validProjectName(req.Name) {
		jsonError(w, http.StatusBadRequest, "name must be 1-255 chars; each '/'-separated segment must match [a-z0-9][a-z0-9._-]*")
		return
	}
	if auth.ReservedProjectName(req.Name) {
		jsonError(w, http.StatusBadRequest, "the root of "+req.Name+" is a registry mirror prefix on oci.{domain}/v2/")
		return
	}

	versioning := db.Versioning(req.Versioning)
	if versioning == "" {
		versioning = db.VersioningAuto
	}
	if versioning != db.VersioningAuto && versioning != db.VersioningSemver {
		jsonError(w, http.StatusBadRequest, "versioning must be 'auto' or 'semver'")
		return
	}

	p := &db.Project{
		Name:        req.Name,
		Description: req.Description,
		Homepage:    req.Homepage,
		License:     req.License,
		IsPrivate:   req.IsPrivate,
		Versioning:  versioning,
	}

	if err := h.DB.CreateProject(r.Context(), p); err != nil {
		if errors.Is(err, db.ErrConflict) {
			jsonError(w, http.StatusConflict, "project already exists")
			return
		}
		jsonError(w, http.StatusInternalServerError, "failed to create project")
		return
	}

	jsonResponse(w, http.StatusCreated, p)
}

func (h *Handler) GetProject(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, http.StatusOK, auth.ProjectFrom(r.Context()))
}

// updateProjectRequest carries operator-set project settings. Every field is a
// pointer so an absent key leaves the setting unchanged (PATCH semantics).
type updateProjectRequest struct {
	CreateService *bool     `json:"create_service"`
	AptDepends    *string   `json:"apt_depends"`
	Depends       *[]string `json:"depends"`
	ServiceArgs   *[]string `json:"service_args"`
	InstallArgs   *[]string `json:"install_args"`
	RemoveArgs    *[]string `json:"remove_args"`
	// Versioning is decoded only to refuse it.
	Versioning json.RawMessage `json:"versioning"`
}

// UpdateProjectSettings PATCHes operator-set project settings. Auth rides the
// centralized requireProject middleware: PATCH is a write verb (parseRoute),
// so only a write-scoped token authorized for the project reaches here.
func (h *Handler) UpdateProjectSettings(w http.ResponseWriter, r *http.Request) {
	project := auth.ProjectFrom(r.Context())

	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var req updateProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.Versioning != nil {
		jsonError(w, http.StatusForbidden, "versioning is changed from the admin dashboard only")
		return
	}
	if req.AptDepends != nil {
		if err := db.ValidateAptDepends(*req.AptDepends); err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	lists := argLists{Service: req.ServiceArgs, Install: req.InstallArgs, Remove: req.RemoveArgs}
	if !validArgLists(w, lists) {
		return
	}

	if !h.applyDepends(w, r, project, req.Depends) {
		return
	}
	if !h.applyArgLists(w, r, project, lists) {
		return
	}
	if req.AptDepends != nil && *req.AptDepends != project.AptDepends {
		if err := h.DB.SetProjectAptDepends(r.Context(), project.ID, *req.AptDepends); err != nil {
			jsonError(w, http.StatusInternalServerError, "failed to update project")
			return
		}
		project.AptDepends = *req.AptDepends
	}

	if req.CreateService != nil && *req.CreateService != project.CreateService {
		if err := h.DB.SetProjectCreateService(r.Context(), project.ID, *req.CreateService); err != nil {
			jsonError(w, http.StatusInternalServerError, "failed to update project")
			return
		}
		project.CreateService = *req.CreateService
	}

	jsonResponse(w, http.StatusOK, project)
}

func (h *Handler) ListProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := h.DB.ListProjects(r.Context())
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "failed to list projects")
		return
	}

	t := auth.TokenFrom(r.Context())
	var visible []db.Project
	for _, p := range projects {
		if !p.IsPrivate {
			visible = append(visible, p)
		} else if t != nil && t.HasScope("read") && t.AuthorizedForProject(p.ID) {
			visible = append(visible, p)
		}
	}
	if visible == nil {
		visible = []db.Project{}
	}

	jsonResponse(w, http.StatusOK, visible)
}
