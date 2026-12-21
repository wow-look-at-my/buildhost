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

// A merge keeps the approval when either project had it.
func TestProjectMerge_CarriesPlatformLockIn(t *testing.T) {
	t.Serial()
	for name, tc := range map[string]struct{ src, dst, want bool }{
		"neither":     {false, false, false},
		"source only": {true, false, true},
		"target only": {false, true, true},
		"both":        {true, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			d := openTestDB(t)
			ctx := context.Background()
			src := mergeProject(t, d, "old/name", "wow-look-at-my/old", testRepoID)
			dst := mergeProject(t, d, "name", "wow-look-at-my/name", testRepoID)
			require.NoError(t, d.SetPlatformLockIn(ctx, src.ID, tc.src))
			require.NoError(t, d.SetPlatformLockIn(ctx, dst.ID, tc.dst))

			plan, err := d.PlanProjectMerge(ctx, src.Name, dst.Name)
			require.NoError(t, err)
			require.True(t, plan.Applicable(), "conflicts: %v", plan.Conflicts)
			require.NoError(t, d.ApplyProjectMerge(ctx, plan))

			got, err := d.PlatformLockIn(ctx, dst.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			got, err = d.PlatformLockIn(ctx, src.ID)
			require.NoError(t, err)
			assert.False(t, got, "no row is left for the merged-away project")
		})
	}
}
