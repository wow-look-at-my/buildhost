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

func TestCreateRelease_InstallRemoveArgsDeclaration(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	ctx := context.Background()

	proj := &db.Project{Name: "hooktool", Versioning: db.VersioningAuto}
	require.NoError(t, h.DB.CreateProject(ctx, proj))

	createRelease := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		got, err := h.DB.GetProject(ctx, "hooktool")
		require.NoError(t, err)
		req := httptest.NewRequest("POST", "/api/projects/hooktool/releases", strings.NewReader(body))
		req.SetPathValue("project", "hooktool")
		req = withProjectRoute(req, got)
		req = req.WithContext(writeToken(req.Context(), "read,write"))
		rec := httptest.NewRecorder()
		h.CreateRelease(rec, req)
		return rec
	}
	stored := func() (install, remove []string) {
		t.Helper()
		got, err := h.DB.GetProject(ctx, "hooktool")
		require.NoError(t, err)
		return got.InstallArgs, got.RemoveArgs
	}

	require.Equal(t, http.StatusCreated, createRelease(`{"git_branch":"main","install_args":["server","shield","--system"],"remove_args":["server","shield","--remove"]}`).Code)
	install, remove := stored()
	assert.Equal(t, []string{"server", "shield", "--system"}, install)
	assert.Equal(t, []string{"server", "shield", "--remove"}, remove)

	require.Equal(t, http.StatusCreated, createRelease(`{"git_branch":"main"}`).Code)
	install, remove = stored()
	assert.Equal(t, []string{"server", "shield", "--system"}, install, "an absent field leaves the stored list")
	assert.Equal(t, []string{"server", "shield", "--remove"}, remove, "an absent field leaves the stored list")

	for _, c := range []struct{ body, field string }{
		{`{"git_branch":"main","install_args":["x\ny"],"remove_args":[]}`, "install_args"},
		{`{"git_branch":"main","install_args":[],"remove_args":[""]}`, "remove_args"},
	} {
		rec := createRelease(c.body)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), c.field)
		install, remove = stored()
		assert.Equal(t, []string{"server", "shield", "--system"}, install, "a refused request changes nothing: %s", c.body)
		assert.Equal(t, []string{"server", "shield", "--remove"}, remove, "a refused request changes nothing: %s", c.body)
	}
	_, err := h.DB.GetRelease(ctx, proj.ID, "3")
	require.ErrorIs(t, err, db.ErrNotFound, "a refused publish creates no release")

	require.Equal(t, http.StatusCreated, createRelease(`{"git_branch":"main","install_args":[],"remove_args":[]}`).Code)
	install, remove = stored()
	assert.Empty(t, install, "an empty list clears it")
	assert.Empty(t, remove, "an empty list clears it")
}

func TestUpdateProjectSettings_InstallRemoveArgs(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	ctx := context.Background()

	proj := &db.Project{Name: "hookproj", Versioning: db.VersioningAuto}
	require.NoError(t, h.DB.CreateProject(ctx, proj))

	patch := func(body string) *httptest.ResponseRecorder {
		got, err := h.DB.GetProject(ctx, "hookproj")
		require.NoError(t, err)
		req := httptest.NewRequest("PATCH", "/api/v1/projects/hookproj", strings.NewReader(body))
		req.SetPathValue("project", "hookproj")
		req = withProjectRoute(req, got)
		rec := httptest.NewRecorder()
		h.UpdateProjectSettings(rec, req)
		return rec
	}
	stored := func() *db.Project {
		got, err := h.DB.GetProject(ctx, "hookproj")
		require.NoError(t, err)
		return got
	}

	rec := patch(`{"install_args":["server","it's"],"remove_args":["$HOME"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var p struct {
		InstallArgs []string `json:"install_args"`
		RemoveArgs  []string `json:"remove_args"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p))
	assert.Equal(t, []string{"server", "it's"}, p.InstallArgs)
	assert.Equal(t, []string{"$HOME"}, p.RemoveArgs)

	rec = patch(`{"service_args":["serve"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, db.ArgList{"server", "it's"}, stored().InstallArgs, "an absent field leaves the stored list")
	assert.Equal(t, db.ArgList{"$HOME"}, stored().RemoveArgs, "an absent field leaves the stored list")

	rec = patch(`{"service_args":[],"install_args":["a\u0000b"]}`)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "install_args[0]")
	assert.Equal(t, db.ArgList{"serve"}, stored().ServiceArgs, "a refused request changes nothing")

	rec = patch(`{"install_args":[],"remove_args":[]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"install_args":[]`)
	assert.Contains(t, rec.Body.String(), `"remove_args":[]`)
	assert.Empty(t, stored().InstallArgs, "an empty list clears it")
	assert.Empty(t, stored().RemoveArgs, "an empty list clears it")
}
