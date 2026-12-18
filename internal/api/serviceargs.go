// serviceargs.go holds the code of the argument lists of a project.

package api

import (
	"context"
	"net/http"
	"slices"

	"github.com/wow-look-at-my/buildhost/internal/db"
)

// argLists holds the argument lists a request declares. A nil list is absent and leaves the stored list.
type argLists struct {
	Service *[]string
	Install *[]string
	Remove  *[]string
}

// The caller runs it before any write, so a refusal changes nothing.
func validArgLists(w http.ResponseWriter, l argLists) bool {
	checks := []struct {
		args  *[]string
		check func([]string) error
	}{
		{l.Service, db.ValidateServiceArgs},
		{l.Install, db.ValidateInstallArgs},
		{l.Remove, db.ValidateRemoveArgs},
	}
	for _, c := range checks {
		if c.args == nil {
			continue
		}
		if err := c.check(*c.args); err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return false
		}
	}
	return true
}

// applyArgLists stores each declared argument list. It writes the response and returns false on a failure.
func (h *Handler) applyArgLists(w http.ResponseWriter, r *http.Request, project *db.Project, l argLists) bool {
	sets := []struct {
		field  string
		args   *[]string
		stored *db.ArgList
		set    func(context.Context, int64, []string) error
	}{
		{"service_args", l.Service, &project.ServiceArgs, h.DB.SetProjectServiceArgs},
		{"install_args", l.Install, &project.InstallArgs, h.DB.SetProjectInstallArgs},
		{"remove_args", l.Remove, &project.RemoveArgs, h.DB.SetProjectRemoveArgs},
	}
	for _, s := range sets {
		if s.args == nil || slices.Equal(*s.args, []string(*s.stored)) {
			continue
		}
		if err := s.set(r.Context(), project.ID, *s.args); err != nil {
			jsonError(w, http.StatusInternalServerError, "failed to update project "+s.field)
			return false
		}
		*s.stored = db.ArgList(slices.Clone(*s.args))
	}
	return true
}
