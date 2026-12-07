package db

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func retProject(t *testing.T, d *DB, name string) *Project {
	t.Helper()
	p := &Project{Name: name, Versioning: VersioningAuto}
	require.NoError(t, d.CreateProject(context.Background(), p))
	return p
}

func retRelease(t *testing.T, d *DB, projectID int64, version string, num int64, branch string) *Release {
	t.Helper()
	r := &Release{ProjectID: projectID, Version: version, VersionNum: num, GitBranch: branch}
	require.NoError(t, d.CreateRelease(context.Background(), r))
	require.NoError(t, d.PublishRelease(context.Background(), r.ID))
	return r
}

func retArtifact(t *testing.T, d *DB, releaseID int64, key string, size int64) *Artifact {
	t.Helper()
	a := &Artifact{ReleaseID: releaseID, OS: OSLinux, Arch: ArchAMD64, Kind: KindBinary, StorageKey: key, Size: size, SHA256: key, Filename: "bin"}
	require.NoError(t, d.CreateArtifact(context.Background(), a))
	return a
}

func keysOf(refs []BlobRef) []string {
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		out = append(out, r.Key)
	}
	return out
}

func TestListEvictableReleases_KeepNPerBranch(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	p := retProject(t, d, "proj")
	for i := 1; i <= 5; i++ {
		retRelease(t, d, p.ID, fmt.Sprintf("v%d", i), int64(i), "main")
	}
	retRelease(t, d, p.ID, "dev-1", 6, "dev")
	retRelease(t, d, p.ID, "dev-2", 7, "dev")

	future := time.Now().Add(48 * time.Hour)
	got, err := d.ListEvictableReleases(ctx, EvictionPolicy{KeepN: 2, BranchKeepN: 2, RecencyCutoff: future})
	require.NoError(t, err)

	var versions []string
	for _, r := range got {
		versions = append(versions, r.Version)
	}
	assert.ElementsMatch(t, []string{"v1", "v2", "v3"}, versions)

	// A cutoff in the past excludes everything (recency guard): all rows are fresh.
	got, err = d.ListEvictableReleases(ctx, EvictionPolicy{KeepN: 2, BranchKeepN: 2, RecencyCutoff: time.Now().Add(-time.Hour)})
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestListEvictableReleases_BranchKeepN(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	p := retProject(t, d, "proj")
	require.NoError(t, d.SetProjectDefaultBranch(ctx, p.ID, "main"))
	for i := 1; i <= 3; i++ {
		retRelease(t, d, p.ID, fmt.Sprintf("v%d", i), int64(i), "main")
	}
	for i := 1; i <= 3; i++ {
		retRelease(t, d, p.ID, fmt.Sprintf("dev-%d", i), int64(10+i), "dev")
	}
	future := time.Now().Add(48 * time.Hour)

	// The default branch keeps releases, every other branch only its tip.
	got, err := d.ListEvictableReleases(ctx, EvictionPolicy{KeepN: 2, BranchKeepN: 1, RecencyCutoff: future})
	require.NoError(t, err)
	var versions []string
	for _, r := range got {
		versions = append(versions, r.Version)
	}
	assert.ElementsMatch(t, []string{"v1", "dev-1", "dev-2"}, versions)

	// Raising the branch count keeps the rest of the branch as well.
	got, err = d.ListEvictableReleases(ctx, EvictionPolicy{KeepN: 2, BranchKeepN: 3, RecencyCutoff: future})
	require.NoError(t, err)
	versions = versions[:0]
	for _, r := range got {
		versions = append(versions, r.Version)
	}
	assert.ElementsMatch(t, []string{"v1"}, versions)
}

func TestListEvictableReleases_KeepZeroStillKeepsTip(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	p := retProject(t, d, "proj")
	retRelease(t, d, p.ID, "v1", 1, "main")
	retRelease(t, d, p.ID, "v2", 2, "main")
	retRelease(t, d, p.ID, "v3", 3, "main")
	future := time.Now().Add(48 * time.Hour)

	got, err := d.ListEvictableReleases(ctx, EvictionPolicy{KeepN: 0, BranchKeepN: 0, RecencyCutoff: future})
	require.NoError(t, err)
	var versions []string
	for _, r := range got {
		versions = append(versions, r.Version)
	}
	assert.ElementsMatch(t, []string{"v1", "v2"}, versions)
	assert.NotContains(t, versions, "v3")
}

func TestListEvictableReleases_Pins(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	p := retProject(t, d, "proj")
	r1 := retRelease(t, d, p.ID, "v1", 1, "main")
	r2 := retRelease(t, d, p.ID, "v2", 2, "main")
	retRelease(t, d, p.ID, "v3", 3, "main")
	retRelease(t, d, p.ID, "v4", 4, "main")
	future := time.Now().Add(48 * time.Hour)

	got, err := d.ListEvictableReleases(ctx, EvictionPolicy{KeepN: 2, BranchKeepN: 2, RecencyCutoff: future})
	require.NoError(t, err)
	assert.Len(t, got, 2)

	// Pin v1 with a tag and make v2 a docker build -> both excluded.
	require.NoError(t, d.SetOCITag(ctx, p.ID, "latest", "sha256:abc", r1.ID))
	require.NoError(t, d.CreateArtifact(ctx, &Artifact{
		ReleaseID: r2.ID, OS: OSLinux, Arch: ArchAMD64, Kind: KindDocker, StorageKey: "dockerkey", Size: 1, SHA256: "x",
	}))
	got, err = d.ListEvictableReleases(ctx, EvictionPolicy{KeepN: 2, BranchKeepN: 2, RecencyCutoff: future})
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestEvictReleases_SharedBlobAndCascade(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	p := retProject(t, d, "proj")
	r1 := retRelease(t, d, p.ID, "v1", 1, "main")
	r2 := retRelease(t, d, p.ID, "v2", 2, "main")

	a1 := retArtifact(t, d, r1.ID, "shared", 100)
	require.NoError(t, d.UpdateArtifactStripped(ctx, a1.ID, "strip1", 50, "s1", "dbg1", 30))
	require.NoError(t, d.CreatePackagedArtifact(ctx, a1.ID, "deb", "pkg1", 70, "p1", "f.deb", "{}"))
	require.NoError(t, d.IncrementDownloadCount(ctx, a1.ID))
	// A download event references the artifact. Eviction must delete it, or the foreign key refuses the artifact delete.
	require.NoError(t, d.RecordDownloadEvent(ctx, a1.ID, "raw", "203.0.113.7", "curl/8.5.0", ""))
	require.NoError(t, d.SetOCITag(ctx, p.ID, "v1tag", "sha256:x", r1.ID))

	// r2 shares the "shared" blob (identical content, deduplicated).
	retArtifact(t, d, r2.ID, "shared", 100)

	freed, candidates, err := d.EvictReleases(ctx, []int64{r1.ID}, true)
	require.NoError(t, err)
	assert.Equal(t, 4, candidates) // shared, strip1, dbg1, pkg1
	keys := keysOf(freed)
	assert.NotContains(t, keys, "shared") // still referenced by r2
	assert.ElementsMatch(t, []string{"strip1", "dbg1", "pkg1"}, keys)

	// r1 and all its child rows are gone; r2 untouched.
	_, err = d.GetRelease(ctx, p.ID, "v1")
	assert.ErrorIs(t, err, ErrNotFound)
	_, err = d.GetRelease(ctx, p.ID, "v2")
	assert.NoError(t, err)
	_, err = d.GetOCITag(ctx, p.ID, "v1tag")
	assert.ErrorIs(t, err, ErrNotFound)

	// Evicting r2 now frees the shared blob.
	freed2, _, err := d.EvictReleases(ctx, []int64{r2.ID}, true)
	require.NoError(t, err)
	assert.Contains(t, keysOf(freed2), "shared")
}

func TestEvictReleases_DryRunChangesNothing(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	p := retProject(t, d, "proj")
	r := retRelease(t, d, p.ID, "v1", 1, "main")
	retArtifact(t, d, r.ID, "k1", 100)

	freed, candidates, err := d.EvictReleases(ctx, []int64{r.ID}, false)
	require.NoError(t, err)
	assert.Equal(t, 1, candidates)
	assert.Equal(t, []string{"k1"}, keysOf(freed)) // would free

	// Rolled back: the release is still there.
	_, err = d.GetRelease(ctx, p.ID, "v1")
	assert.NoError(t, err)
}

// The version of a deleted published release is never given to another
// release. An unpublished release served no download, so its version is free.
func TestEvictReleases_RetiresThePublishedVersion(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	p := createTestProject(t, d)

	ids := map[string]int64{}
	for i, v := range []string{"1", "2", "3"} {
		r := &Release{ProjectID: p.ID, Version: v, VersionNum: int64(i + 1), GitBranch: "feature"}
		require.NoError(t, d.CreateRelease(ctx, r))
		if v != "3" {
			require.NoError(t, d.PublishRelease(ctx, r.ID))
		}
		ids[v] = r.ID
	}

	retired := func() int {
		var n int
		require.NoError(t, d.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM retired_versions").Scan(&n))
		return n
	}

	_, _, err := d.EvictReleases(ctx, []int64{ids["2"], ids["3"]}, false)
	require.NoError(t, err)
	assert.Zero(t, retired(), "a dry run retires nothing")

	_, _, err = d.EvictReleases(ctx, []int64{ids["2"], ids["3"]}, true)
	require.NoError(t, err)
	assert.Equal(t, 1, retired(), "only the published release retires its version")

	next, err := d.NextVersionNum(ctx, p.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(3), next, "the number of the deleted published release is skipped")

	err = d.CreateRelease(ctx, &Release{ProjectID: p.ID, Version: "2", VersionNum: 2})
	assert.ErrorIs(t, err, ErrVersionRetired)
	assert.ErrorIs(t, err, ErrConflict)

	assert.NoError(t, d.CreateRelease(ctx, &Release{ProjectID: p.ID, Version: "3", VersionNum: 3}),
		"the unpublished release's version is free")
}

func TestEvictReleases_Empty(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	freed, candidates, err := d.EvictReleases(context.Background(), nil, true)
	require.NoError(t, err)
	assert.Empty(t, freed)
	assert.Equal(t, 0, candidates)
}

func TestIsBlobReferenced_AllColumns(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	p := retProject(t, d, "proj")
	r := retRelease(t, d, p.ID, "v1", 1, "main")

	ref, err := d.IsBlobReferenced(ctx, "absent")
	require.NoError(t, err)
	assert.False(t, ref)

	a := retArtifact(t, d, r.ID, "akey", 10)
	require.NoError(t, d.UpdateArtifactStripped(ctx, a.ID, "skey", 5, "s", "dkey", 3))
	require.NoError(t, d.CreatePackagedArtifact(ctx, a.ID, "deb", "pkey", 7, "p", "f", "{}"))
	require.NoError(t, d.LinkOCIBlob(ctx, p.ID, "ocikey", "", 9, false))
	_, err = d.UpsertSite(ctx, &Site{ProjectID: p.ID, Branch: "main", StorageKey: "sitekey", Size: 11, SHA256: "s"})
	require.NoError(t, err)

	// A cached Go module zip is a reference too. It hangs off no project and no
	modID, err := d.GoproxyModuleID(ctx, "github.com/o/r", "github")
	require.NoError(t, err)
	require.NoError(t, d.PutGoproxyCached(ctx, modID, &GoproxyCached{
		Version: "v1.0.0", ZipKey: "gomodkey", ZipSize: 13,
	}))

	for _, key := range []string{"akey", "skey", "dkey", "pkey", "ocikey", "sitekey", "gomodkey"} {
		ref, err := d.IsBlobReferenced(ctx, key)
		require.NoError(t, err)
		assert.True(t, ref, "expected %s referenced", key)
	}
}

func TestSumReclaimableBytes(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	p := retProject(t, d, "proj")
	for i := 1; i <= 5; i++ {
		r := retRelease(t, d, p.ID, fmt.Sprintf("v%d", i), int64(i), "main")
		a := retArtifact(t, d, r.ID, fmt.Sprintf("k%d", i), 100)
		require.NoError(t, d.UpdateArtifactStripped(ctx, a.ID, fmt.Sprintf("s%d", i), 10, "x", fmt.Sprintf("d%d", i), 5))
		require.NoError(t, d.CreatePackagedArtifact(ctx, a.ID, "deb", fmt.Sprintf("p%d", i), 20, "x", "f", "{}"))
	}
	future := time.Now().Add(48 * time.Hour)
	sum, err := d.SumReclaimableBytes(ctx, EvictionPolicy{KeepN: 2, BranchKeepN: 2, RecencyCutoff: future})
	require.NoError(t, err)
	assert.Equal(t, int64(405), sum)
}

func TestRetentionSettings(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()

	// Defaults when unseeded.
	s, err := d.GetRetentionSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, 10, s.KeepN)
	assert.Equal(t, 1, s.BranchKeepN)
	assert.Equal(t, 24, s.RecencyHours)
	assert.Equal(t, 30, s.DeletedBranchDays)

	require.NoError(t, d.SeedRetentionSettings(ctx, RetentionSettings{KeepN: 5, BranchKeepN: 2, RecencyHours: 12, DeletedBranchDays: 45}))
	require.NoError(t, d.SeedRetentionSettings(ctx, RetentionSettings{KeepN: 99, BranchKeepN: 99, RecencyHours: 99, DeletedBranchDays: 99}))
	s, err = d.GetRetentionSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, 5, s.KeepN)
	assert.Equal(t, 2, s.BranchKeepN)
	assert.Equal(t, 12, s.RecencyHours)
	assert.Equal(t, 45, s.DeletedBranchDays)

	// Update overwrites.
	require.NoError(t, d.UpdateRetentionSettings(ctx, RetentionSettings{KeepN: 20, BranchKeepN: 4, RecencyHours: 48, DeletedBranchDays: 60}))
	s, err = d.GetRetentionSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, 20, s.KeepN)
	assert.Equal(t, 4, s.BranchKeepN)
	assert.Equal(t, 48, s.RecencyHours)
	assert.Equal(t, 60, s.DeletedBranchDays)
}

func TestUpdateRetentionSettings_UpsertsWhenUnseeded(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	// No prior seed: the update must insert the row (upsert), not no-op.
	require.NoError(t, d.UpdateRetentionSettings(ctx, RetentionSettings{KeepN: 3, BranchKeepN: 1, RecencyHours: 6, DeletedBranchDays: 9}))
	s, err := d.GetRetentionSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, 3, s.KeepN)
	assert.Equal(t, 6, s.RecencyHours)
	assert.Equal(t, 9, s.DeletedBranchDays)
}

func TestListAbandonedReleases(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	p := retProject(t, d, "proj")

	unpub := &Release{ProjectID: p.ID, Version: "u1", VersionNum: 1, GitBranch: "main"}
	require.NoError(t, d.CreateRelease(ctx, unpub))
	retRelease(t, d, p.ID, "v1", 2, "main") // published

	future := time.Now().Add(48 * time.Hour)
	got, err := d.ListAbandonedReleases(ctx, future)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "u1", got[0].Version)

	// Fresh unpublished release is protected by an earlier cutoff.
	got, err = d.ListAbandonedReleases(ctx, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Empty(t, got)
}
