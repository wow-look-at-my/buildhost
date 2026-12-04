// releases_get_test.go holds the release read tests.

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/db"
)

func TestGetRelease_Success(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	ctx := context.Background()

	proj := &db.Project{Name: "relproj", Versioning: db.VersioningSemver}
	require.NoError(t, h.DB.CreateProject(ctx, proj))
	rel := &db.Release{ProjectID: proj.ID, Version: "2.0.0", VersionNum: 2000000}
	require.NoError(t, h.DB.CreateRelease(ctx, rel))

	req := httptest.NewRequest("GET", "/api/projects/relproj/releases/2.0.0", nil)
	req.SetPathValue("project", "relproj")
	req.SetPathValue("version", "2.0.0")
	req = withProjectRoute(req, proj)
	rec := httptest.NewRecorder()
	h.GetRelease(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	var got db.Release
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "2.0.0", got.Version)
}

// GetRelease must carry the release's artifacts. buildhost-publish-release
// falls back to re-reading the release. This happens when the publish
// response predates the artifacts field. A rolling deploy can serve that
// publish from an older container. So without this the fallback has nothing
// to recover, and a publish fails for the duration of someone else's deploy.
func TestGetRelease_ReturnsArtifacts(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	ctx := context.Background()

	proj := &db.Project{Name: "relartifacts", Versioning: db.VersioningSemver}
	require.NoError(t, h.DB.CreateProject(ctx, proj))
	rel := &db.Release{ProjectID: proj.ID, Version: "2.0.0", VersionNum: 2000000}
	require.NoError(t, h.DB.CreateRelease(ctx, rel))

	key, size, err := h.Store.Put(ctx, strings.NewReader("binary"))
	require.NoError(t, err)
	for _, arch := range []db.Arch{db.ArchAMD64, db.ArchARM64} {
		require.NoError(t, h.DB.CreateArtifact(ctx, &db.Artifact{
			ReleaseID: rel.ID, OS: db.OSLinux, Arch: arch,
			Kind: db.KindBinary, StorageKey: key, Size: size, SHA256: key,
		}))
	}

	req := httptest.NewRequest("GET", "/api/projects/relartifacts/releases/2.0.0", nil)
	req.SetPathValue("project", "relartifacts")
	req.SetPathValue("version", "2.0.0")
	req = withProjectRoute(req, proj)
	rec := httptest.NewRecorder()
	h.GetRelease(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var got struct {
		Version   string        `json:"version"`
		Artifacts []db.Artifact `json:"artifacts"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))

	// The embedded release keeps its pre-existing top-level fields.
	assert.Equal(t, "2.0.0", got.Version)

	require.Len(t, got.Artifacts, 2)
	for _, a := range got.Artifacts {
		assert.Equal(t, key, a.SHA256)
	}
}

func TestGetRelease_ReleaseNotFound(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	ctx := context.Background()

	proj := &db.Project{Name: "relproj2", Versioning: db.VersioningSemver}
	require.NoError(t, h.DB.CreateProject(ctx, proj))

	req := httptest.NewRequest("GET", "/api/projects/relproj2/releases/9.9.9", nil)
	req.SetPathValue("project", "relproj2")
	req.SetPathValue("version", "9.9.9")
	req = withProjectRoute(req, proj)
	rec := httptest.NewRecorder()
	h.GetRelease(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestGetRelease_Latest(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	ctx := context.Background()

	proj := &db.Project{Name: "latestproj", Versioning: db.VersioningAuto}
	require.NoError(t, h.DB.CreateProject(ctx, proj))

	older := &db.Release{ProjectID: proj.ID, Version: "1", VersionNum: 1, GitBranch: "master", GitCommit: "aaa111"}
	require.NoError(t, h.DB.CreateRelease(ctx, older))
	require.NoError(t, h.DB.PublishRelease(ctx, older.ID))
	newer := &db.Release{ProjectID: proj.ID, Version: "2", VersionNum: 2, GitBranch: "master", GitCommit: "bbb222"}
	require.NoError(t, h.DB.CreateRelease(ctx, newer))
	require.NoError(t, h.DB.PublishRelease(ctx, newer.ID))

	req := httptest.NewRequest("GET", "/api/projects/latestproj/releases/latest", nil)
	req.SetPathValue("project", "latestproj")
	req.SetPathValue("version", "latest")
	req = withProjectRoute(req, proj)
	rec := httptest.NewRecorder()
	h.GetRelease(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	var got db.Release
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "2", got.Version)
	assert.Equal(t, "bbb222", got.GitCommit)
	assert.True(t, got.Published)
}

func TestGetRelease_LatestNoPublishedReleases(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	ctx := context.Background()

	proj := &db.Project{Name: "latestempty", Versioning: db.VersioningAuto}
	require.NoError(t, h.DB.CreateProject(ctx, proj))

	// An unpublished release does not count as "latest".
	unpub := &db.Release{ProjectID: proj.ID, Version: "1", VersionNum: 1, GitBranch: "master"}
	require.NoError(t, h.DB.CreateRelease(ctx, unpub))

	req := httptest.NewRequest("GET", "/api/projects/latestempty/releases/latest", nil)
	req.SetPathValue("project", "latestempty")
	req.SetPathValue("version", "latest")
	req = withProjectRoute(req, proj)
	rec := httptest.NewRecorder()
	h.GetRelease(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// Note: GetRelease auth (private project, project not found) is tested via
// requireProject middleware in the auth package.

func TestListReleases_Success(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	ctx := context.Background()

	proj := &db.Project{Name: "listrel", Versioning: db.VersioningSemver}
	require.NoError(t, h.DB.CreateProject(ctx, proj))
	require.NoError(t, h.DB.CreateRelease(ctx, &db.Release{ProjectID: proj.ID, Version: "1.0.0", VersionNum: 1000000}))
	require.NoError(t, h.DB.CreateRelease(ctx, &db.Release{ProjectID: proj.ID, Version: "2.0.0", VersionNum: 2000000}))

	req := httptest.NewRequest("GET", "/api/projects/listrel/releases", nil)
	req.SetPathValue("project", "listrel")
	req = withProjectRoute(req, proj)
	rec := httptest.NewRecorder()
	h.ListReleases(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	var releases []db.Release
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &releases))
	assert.Equal(t, 2, len(releases))
}
