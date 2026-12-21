// lockin.go holds PlatformLockIn.

package db

import (
	"context"
	"fmt"
)

// PlatformLockIn reports whether an admin approved the project to publish Go
// binaries that go-toolchain did not build.
func (d *DB) PlatformLockIn(ctx context.Context, projectID int64) (bool, error) {
	n, err := d.q.GetPlatformLockIn(ctx, projectID)
	if err != nil {
		return false, fmt.Errorf("get platform lock-in: %w", err)
	}
	return n > 0, nil
}

// SetPlatformLockIn records or withdraws the approval of PlatformLockIn.
func (d *DB) SetPlatformLockIn(ctx context.Context, projectID int64, approved bool) error {
	if approved {
		return d.q.ApprovePlatformLockIn(ctx, projectID)
	}
	return d.q.RevokePlatformLockIn(ctx, projectID)
}
