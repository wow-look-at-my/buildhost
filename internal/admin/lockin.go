// lockin.go holds apiSetPlatformLockIn.

package admin

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/wow-look-at-my/buildhost/internal/db"
)

// apiSetPlatformLockIn approves or withdraws a project's platform lock-in: the
// right to publish Go binaries that go-toolchain did not build.
func (s *Server) apiSetPlatformLockIn(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req struct {
		Approved *bool `json:"approved"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil || req.Approved == nil {
		http.Error(w, `want JSON {"approved": true|false}`, http.StatusBadRequest)
		return
	}
	project, err := s.db.GetProject(ctx, r.PathValue("name"))
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		slog.Error("admin set platform lock-in", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if err := s.db.SetPlatformLockIn(ctx, project.ID, *req.Approved); err != nil {
		slog.Error("admin set platform lock-in", "err", err, "project", project.Name)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	slog.Warn("project platform lock-in changed", "project", project.Name, "approved", *req.Approved)
	s.writeJSON(w, map[string]any{"name": project.Name, "platform_lock_in": *req.Approved})
}
