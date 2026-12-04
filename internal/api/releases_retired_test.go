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

// A download URL of a published release is served as immutable. Retention can
// delete the release, and its version must still never name another build.
func TestCreateRelease_NeverReusesADeletedVersion(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	ctx := context.Background()

	proj := &db.Project{Name: "retired", Versioning: db.VersioningAuto}
	require.NoError(t, h.DB.CreateProject(ctx, proj))

	create := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/projects/retired/releases", strings.NewReader(body))
		req.SetPathValue("project", "retired")
		req = withProjectRoute(req, proj)
		req = req.WithContext(writeToken(req.Context(), "read,write"))
		rec := httptest.NewRecorder()
		h.CreateRelease(rec, req)
		return rec
	}

	rec := create(`{}`)
	require.Equal(t, http.StatusCreated, rec.Code)
	var first db.Release
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &first))
	require.Equal(t, "1", first.Version)
	require.NoError(t, h.DB.PublishRelease(ctx, first.ID))

	_, _, err := h.DB.EvictReleases(ctx, []int64{first.ID}, true)
	require.NoError(t, err)

	rec = create(`{}`)
	require.Equal(t, http.StatusCreated, rec.Code)
	var next db.Release
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &next))
	assert.Equal(t, "2", next.Version, "the project has no release left, and the number is still not given out again")

	rec = create(`{"version":"1"}`)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "never used again")
}
