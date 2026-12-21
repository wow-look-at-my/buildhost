package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/buildhost/internal/db"
)

func TestAdminSetPlatformLockIn(t *testing.T) {
	t.Serial()
	srv, d := newTestServer(t)
	ctx := context.Background()

	p := &db.Project{Name: "lockproj", Versioning: db.VersioningAuto}
	require.NoError(t, d.CreateProject(ctx, p))

	lockIn := func() bool {
		t.Helper()
		rec := serve(srv, "GET", "/api/projects/lockproj", nil)
		require.Equal(t, 200, rec.Code, rec.Body.String())
		var body struct {
			PlatformLockIn bool `json:"platform_lock_in"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		return body.PlatformLockIn
	}
	assert.False(t, lockIn(), "a project starts without the approval")

	for _, bad := range []string{`{}`, `{"approved":"yes"}`, `not json`} {
		rec := serve(srv, "PUT", "/api/projects/lockproj/platform-lock-in", bytes.NewBufferString(bad))
		assert.Equal(t, 400, rec.Code, bad)
	}
	rec := serve(srv, "PUT", "/api/projects/missing/platform-lock-in", bytes.NewBufferString(`{"approved":true}`))
	assert.Equal(t, 404, rec.Code)

	rec = serve(srv, "PUT", "/api/projects/lockproj/platform-lock-in", bytes.NewBufferString(`{"approved":true}`))
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.True(t, lockIn())
	got, err := d.PlatformLockIn(ctx, p.ID)
	require.NoError(t, err)
	assert.True(t, got)

	rec = serve(srv, "PUT", "/api/projects/lockproj/platform-lock-in", bytes.NewBufferString(`{"approved":false}`))
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.False(t, lockIn())
}

// A slash-named project reaches the route spelled raw and escaped.
func TestAdminSetPlatformLockIn_SlashName(t *testing.T) {
	t.Serial()
	srv, d := newTestServer(t)
	ctx := context.Background()

	p := &db.Project{Name: "org/tool", Versioning: db.VersioningAuto}
	require.NoError(t, d.CreateProject(ctx, p))

	for path, want := range map[string]bool{
		"/api/projects/org/tool/platform-lock-in":   true,
		"/api/projects/org%2Ftool/platform-lock-in": false,
	} {
		body := `{"approved":false}`
		if want {
			body = `{"approved":true}`
		}
		rec := serve(srv, "PUT", path, bytes.NewBufferString(body))
		require.Equal(t, 200, rec.Code, path+": "+rec.Body.String())
		got, err := d.PlatformLockIn(ctx, p.ID)
		require.NoError(t, err)
		assert.Equal(t, want, got, path)
	}
}
