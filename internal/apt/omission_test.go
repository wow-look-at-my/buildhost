package apt

import (
	"context"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/pkgfail"
)

// seedBrokenProject adds a public project whose deb cannot be built: its blob is gone.
func seedBrokenProject(t *testing.T, d *db.DB, name string) *db.Project {
	t.Helper()
	ctx := context.Background()
	proj := &db.Project{Name: name, Versioning: db.VersioningSemver}
	require.NoError(t, d.CreateProject(ctx, proj))
	rel := &db.Release{ProjectID: proj.ID, Version: "1.0.0", VersionNum: 1000000, GitBranch: db.LatestBranch}
	require.NoError(t, d.CreateRelease(ctx, rel))
	require.NoError(t, d.PublishRelease(ctx, rel.ID))
	require.NoError(t, d.CreateArtifact(ctx, &db.Artifact{
		ReleaseID: rel.ID, OS: db.OSLinux, Arch: db.ArchAMD64,
		Kind: db.KindBinary, StorageKey: strings.Repeat("cd", 32), Size: 6, SHA256: strings.Repeat("cd", 32),
	}))
	return proj
}

// One project that cannot be packaged leaves the scope's index up for every other project.
func TestServePrivate_AFailingProjectIsLeftOut(t *testing.T) {
	t.Serial("the failure table belongs to the process")
	pkgfail.Reset()
	t.Cleanup(pkgfail.Reset)
	h, d, token := privateFixture(t)
	seedBrokenProject(t, d, "broken")

	rec := privateGet(t, h, d, "dists/stable/main/binary-amd64/Packages", token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := rec.Body.String()
	assert.Contains(t, body, "Package: pubapp\n")
	assert.Contains(t, body, "Package: secret-dep\n")
	assert.NotContains(t, body, "Package: broken\n")

	for _, sub := range []string{"dists/stable/Release", "dists/stable/InRelease", "dists/stable/Release.gpg"} {
		assert.Equal(t, http.StatusOK, privateGet(t, h, d, sub, token).Code, sub)
	}
	release := privateGet(t, h, d, "dists/stable/Release", token).Body.String()
	assert.Contains(t, release, " main/binary-amd64/Packages", "the Release hashes the index the scope serves")

	failures := pkgfail.List()
	require.Len(t, failures, 1)
	assert.Equal(t, "apt", failures[0].Index)
	assert.Equal(t, "broken", failures[0].Project)
	assert.Equal(t, "linux/amd64", failures[0].Target)
	assert.Equal(t, "1.0.0", failures[0].Version)
	assert.NotEmpty(t, failures[0].Error)
}

// The project's own repository still answers the failure: an empty index makes apt say "package not found".
func TestServePackages_OwnRepositoryOfAFailingProjectIsAnError(t *testing.T) {
	t.Serial("the failure table belongs to the process")
	pkgfail.Reset()
	t.Cleanup(pkgfail.Reset)
	h, d, _ := setupTest(t)
	proj := seedBrokenProject(t, d, "broken")

	assert.Equal(t, http.StatusInternalServerError, getPackages(t, h, "broken", proj).Code)
	require.Len(t, pkgfail.List(), 1)
}

// A project that builds again leaves the failure table.
func TestServePackages_SuccessClearsTheFailure(t *testing.T) {
	t.Serial("the failure table belongs to the process")
	pkgfail.Reset()
	t.Cleanup(pkgfail.Reset)
	h, d, store := setupTest(t)
	proj, _, _ := seedAptProject(t, d, store, "myapp", "bytes", false)
	pkgfail.Record("apt", "myapp", "linux/amd64", "1.2.3", assert.AnError)

	require.Equal(t, http.StatusOK, getPackages(t, h, "myapp", proj).Code)
	assert.Empty(t, pkgfail.List())
}

// Concurrent index requests for one deb build it once.
func TestDigestFlights_ShareOneGeneration(t *testing.T) {
	var f digestFlights
	var runs atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]digestResult, 8)
	wg.Add(1)
	go func() {
		defer wg.Done()
		results[0] = f.do("k", func() digestResult {
			runs.Add(1)
			close(started)
			<-release
			return digestResult{size: 42, sum: "abc"}
		})
	}()
	<-started
	for i := 1; i < len(results); i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = f.do("k", func() digestResult {
				runs.Add(1)
				return digestResult{}
			})
		}(i)
	}
	for {
		f.mu.Lock()
		waiting := f.calls["k"].waiters
		f.mu.Unlock()
		if waiting == len(results)-1 {
			break
		}
		runtime.Gosched()
	}
	close(release)
	wg.Wait()
	assert.Equal(t, int32(1), runs.Load())
	for _, r := range results {
		assert.Equal(t, digestResult{size: 42, sum: "abc"}, r)
	}
}
