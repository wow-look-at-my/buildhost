// push_dberror_test.go holds the push tests that run against a closed database.

package oci

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/buildhost/internal/db"
)

func TestPush_ManifestDBError(t *testing.T) {
	t.Serial()
	h, d, _ := setupTest(t)
	proj := &db.Project{Name: "ollama", Versioning: db.VersioningAuto}
	require.NoError(t, d.CreateProject(t.Context(), proj))

	manifestBytes, _ := pushImage(t, h, proj, "linux", "amd64")
	d.Close() // break the DB before the manifest is recorded

	rec := putManifest(t, h, proj, "v1", mediaImageManifest, manifestBytes)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestServeManifest_TagDBError(t *testing.T) {
	t.Serial()
	h, d, _ := setupTest(t)
	proj := &db.Project{Name: "ollama", Versioning: db.VersioningAuto}
	require.NoError(t, d.CreateProject(t.Context(), proj))
	d.Close() // a tag lookup now fails with a real error, not "not found"

	got := getManifest(t, h, proj, "sometag")
	assert.Equal(t, http.StatusInternalServerError, got.Code)
}

func TestLinkReferencedBlob_DBError(t *testing.T) {
	t.Serial()
	h, d, _ := setupTest(t)
	proj := &db.Project{Name: "ollama", Versioning: db.VersioningAuto}
	require.NoError(t, d.CreateProject(t.Context(), proj))
	d.Close()

	_, err := h.linkReferencedBlob(t.Context(), proj.ID, descriptor{Digest: digestOf([]byte("x"))}, false)
	assert.Error(t, err)
}
