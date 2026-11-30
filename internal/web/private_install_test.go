package web_test

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/config"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/server"
	"github.com/wow-look-at-my/buildhost/internal/storage"
)

// privateEnv serves one private nested project with a binary release.
func privateEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	database, err := db.Open(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { database.Close() })
	store, err := storage.NewFilesystem(t.TempDir(), true)
	require.NoError(t, err)
	ts := httptest.NewServer(server.New(config.Config{ListenAddr: ":0", DataDir: dir, DBPath: dbPath}, database, store).Handler())
	t.Cleanup(ts.Close)
	token, _, err := database.CreateToken(context.Background(), "reader", nil, "read")
	require.NoError(t, err)

	ctx := context.Background()
	p := &db.Project{Name: "simple-llm-harness/slh", IsPrivate: true, Versioning: db.VersioningAuto}
	require.NoError(t, database.CreateProject(ctx, p))
	require.NoError(t, database.SetProjectVisibility(ctx, p.ID, true))
	rel := &db.Release{ProjectID: p.ID, Version: "279", VersionNum: 279, GitBranch: "master"}
	require.NoError(t, database.CreateRelease(ctx, rel))
	require.NoError(t, database.CreateArtifact(ctx, &db.Artifact{
		ReleaseID: rel.ID, OS: db.OSLinux, Arch: db.ArchAMD64, Kind: db.KindBinary,
		StorageKey: strings.Repeat("e", 64), Size: 2048, SHA256: strings.Repeat("f", 64), Filename: "slh",
	}))
	require.NoError(t, database.PublishRelease(ctx, rel.ID))
	return &env{ts: ts, token: token}
}

// A viewer who can read a private project sees how to install it. This covers
// the authenticated tap under the formula's real name, and a token on every
// command.
func TestProjectPage_PrivateProjectShowsAuthenticatedInstalls(t *testing.T) {
	t.Serial()
	e := privateEnv(t)
	host := strings.TrimPrefix(e.ts.URL, "http://")

	resp, raw := e.get(t, "/projects/simple-llm-harness/slh", true)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body := html.UnescapeString(raw)

	assert.Contains(t, body, "This project is private.")
	brew := "http://brew." + host
	assert.Contains(t, body, `brew trust "`+brew+`/private/tap.git"`)
	assert.Contains(t, body, `git config --global "http.`+brew+`/private/.extraHeader" "Authorization: Basic $(printf 'x:%s' "$TOKEN" | base64 | tr -d '\n')"`)
	assert.Contains(t, body, `brew tap --custom-remote pazer/build "`+brew+`/private/tap.git"`)
	assert.Contains(t, body, "brew install pazer/build/simple-llm-harness</code>", "the sole nested formula installs under its root's name")
	assert.NotContains(t, body, "brew tap pazer/build "+brew+"/tap.git", "the public tap does not list a private project")

	assert.Contains(t, body, `curl -fsSL -H "Authorization: Bearer $TOKEN" http://apt.`+host+`/simple-llm-harness/slh/install.sh`)
	assert.Contains(t, body, `sudo BUILDHOST_TOKEN="$TOKEN" sh`)
	assert.Contains(t, body, "sudo apt-get install simple-llm-harness-slh")
	assert.Contains(t, body, `npm config set "//npm.`+host+`/:_authToken" "$TOKEN"`)
	assert.Contains(t, body, `curl -fLO -H "Authorization: Bearer $TOKEN"`)
	assert.Contains(t, body, "docker login oci."+host+" -u x --password-stdin")
}

// An anonymous viewer learns nothing about a private project.
func TestProjectPage_PrivateProjectIsHiddenFromAnonymous(t *testing.T) {
	t.Serial()
	e := privateEnv(t)
	resp, body := e.get(t, "/projects/simple-llm-harness/slh", false)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	assert.NotContains(t, body, "simple-llm-harness")
	_, home := e.get(t, "/", false)
	assert.NotContains(t, home, "simple-llm-harness")
}
