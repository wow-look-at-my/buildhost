// backfill.go fills the deb digest of each project's latest release off the request path.

package apt

import (
	"context"
	"errors"
	"log/slog"

	"github.com/wow-look-at-my/buildhost/internal/db"
)

// debArches lists each architecture a Packages index can name.
var debArches = []string{"amd64", "arm64", "i386", "armhf"}

// BackfillDigests computes, one at a time, every deb digest an index of the
// latest releases still lacks. The server runs it at start.
func BackfillDigests(ctx context.Context) error {
	return handler.backfillDigests(ctx)
}

func (h *Handler) backfillDigests(ctx context.Context) error {
	projects, err := h.DB.ListProjects(ctx)
	if err != nil {
		return err
	}
	for i := range projects {
		p := &projects[i]
		release, err := h.DB.GetLatestRelease(ctx, p.ID)
		if errors.Is(err, db.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		for _, arch := range debArches {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if _, err := h.packagesEntry(ctx, p, release, arch, "", "pool/"); err != nil {
				slog.Error("apt: deb digest backfill failed", "project", p.Name, "version", release.Version, "arch", arch, "err", err)
			}
		}
	}
	return nil
}
