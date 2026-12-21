package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlatformLockIn(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	p := &Project{Name: "locked", Versioning: VersioningAuto}
	require.NoError(t, d.CreateProject(ctx, p))

	got, err := d.PlatformLockIn(ctx, p.ID)
	require.NoError(t, err)
	assert.False(t, got, "a new project is not approved")

	for range 2 {
		require.NoError(t, d.SetPlatformLockIn(ctx, p.ID, true))
		got, err = d.PlatformLockIn(ctx, p.ID)
		require.NoError(t, err)
		assert.True(t, got)
	}

	require.NoError(t, d.SetPlatformLockIn(ctx, p.ID, false))
	got, err = d.PlatformLockIn(ctx, p.ID)
	require.NoError(t, err)
	assert.False(t, got)
}
