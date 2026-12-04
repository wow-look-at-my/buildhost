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

func TestCreateRelease_ServiceArgsDeclaration(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	ctx := context.Background()

	proj := &db.Project{Name: "svctool", Versioning: db.VersioningAuto}
	require.NoError(t, h.DB.CreateProject(ctx, proj))

	createRelease := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		got, err := h.DB.GetProject(ctx, "svctool")
		require.NoError(t, err)
		req := httptest.NewRequest("POST", "/api/projects/svctool/releases", strings.NewReader(body))
		req.SetPathValue("project", "svctool")
		req = withProjectRoute(req, got)
		req = req.WithContext(writeToken(req.Context(), "read,write"))
		rec := httptest.NewRecorder()
		h.CreateRelease(rec, req)
		return rec
	}
	args := func() []string {
		t.Helper()
		got, err := h.DB.GetProject(ctx, "svctool")
		require.NoError(t, err)
		return got.ServiceArgs
	}

	require.Equal(t, http.StatusCreated, createRelease(`{"git_branch":"main","service_args":["serve","--config","/a b"]}`).Code)
	assert.Equal(t, []string{"serve", "--config", "/a b"}, args())

	require.Equal(t, http.StatusCreated, createRelease(`{"git_branch":"main"}`).Code)
	assert.Equal(t, []string{"serve", "--config", "/a b"}, args(), "an absent field leaves the stored list")

	rec := createRelease(`{"git_branch":"main","service_args":["serve","x\ny"]}`)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "service_args")
	assert.Equal(t, []string{"serve", "--config", "/a b"}, args(), "a refused list changes nothing")
	_, err := h.DB.GetRelease(ctx, proj.ID, "3")
	require.ErrorIs(t, err, db.ErrNotFound, "a refused publish creates no release")

	require.Equal(t, http.StatusCreated, createRelease(`{"git_branch":"main","service_args":[]}`).Code)
	assert.Empty(t, args(), "an empty list clears it")
}

func TestUpdateProjectSettings_ServiceArgs(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	ctx := context.Background()

	proj := &db.Project{Name: "svcproj", Versioning: db.VersioningAuto}
	require.NoError(t, h.DB.CreateProject(ctx, proj))

	patch := func(body string) *httptest.ResponseRecorder {
		got, err := h.DB.GetProject(ctx, "svcproj")
		require.NoError(t, err)
		req := httptest.NewRequest("PATCH", "/api/v1/projects/svcproj", strings.NewReader(body))
		req.SetPathValue("project", "svcproj")
		req = withProjectRoute(req, got)
		rec := httptest.NewRecorder()
		h.UpdateProjectSettings(rec, req)
		return rec
	}
	stored := func() []string {
		got, err := h.DB.GetProject(ctx, "svcproj")
		require.NoError(t, err)
		return got.ServiceArgs
	}

	rec := patch(`{"service_args":["serve","100%","$HOME"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var p struct {
		ServiceArgs []string `json:"service_args"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p))
	assert.Equal(t, []string{"serve", "100%", "$HOME"}, p.ServiceArgs)

	rec = patch(`{"create_service":true}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"serve", "100%", "$HOME"}, stored(), "an absent field leaves the stored list")

	for _, body := range []string{`{"service_args":[""],"create_service":false}`, `{"service_args":["a\u0000b"],"create_service":false}`, `{"service_args":["\tx"],"create_service":false}`} {
		rec = patch(body)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
		got, err := h.DB.GetProject(ctx, "svcproj")
		require.NoError(t, err)
		assert.Equal(t, []string{"serve", "100%", "$HOME"}, []string(got.ServiceArgs), "a refused request changes nothing: %s", body)
		assert.True(t, got.CreateService, "a refused request changes nothing: %s", body)
	}

	rec = patch(`{"service_args":[]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"service_args":[]`)
	assert.Empty(t, stored(), "an empty list clears it")
}
