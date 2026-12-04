// serviceargs.go holds the service_args code.

package api

import (
	"net/http"
	"slices"

	"github.com/wow-look-at-my/buildhost/internal/db"
)

// The caller runs it before any write, so a refusal changes nothing.
func validServiceArgs(w http.ResponseWriter, args *[]string) bool {
	if args == nil {
		return true
	}
	if err := db.ValidateServiceArgs(*args); err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

// applyServiceArgs stores a declared service_args list. It writes the response and returns false on a failure.
func (h *Handler) applyServiceArgs(w http.ResponseWriter, r *http.Request, project *db.Project, args *[]string) bool {
	if args == nil || slices.Equal(*args, []string(project.ServiceArgs)) {
		return true
	}
	if err := h.DB.SetProjectServiceArgs(r.Context(), project.ID, *args); err != nil {
		jsonError(w, http.StatusInternalServerError, "failed to update project service_args")
		return false
	}
	project.ServiceArgs = db.ServiceArgs(slices.Clone(*args))
	return true
}
