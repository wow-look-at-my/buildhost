package sites

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/auth"
	"github.com/wow-look-at-my/buildhost/internal/config"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/storage"
)

// The route handler keeps no copy of the fetch domains from startup. A copy
// wins over the list in use, so a saved list then waits for a restart.
func TestRouteHandlerReadsFetchDomainsLive(t *testing.T) {
	t.Serial()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { d.Close() })
	store, err := storage.NewFilesystem(t.TempDir(), true)
	require.NoError(t, err)

	auth.Init(d, store, t.TempDir(), nil, nil, nil, []string{"startup.example"}, "", "", "", "", "")
	t.Cleanup(func() { auth.ApplyConfig(config.Config{}) })
	require.Equal(t, []string{"startup.example"}, auth.SiteFetchDomains())
	assert.Nil(t, handler.FetchDomains, "the startup list must not be copied into the handler")

	auth.ApplyConfig(config.Config{SiteFetchDomains: []string{"saved.example"}})
	assert.Equal(t, []string{"saved.example"}, auth.SiteFetchDomains())
	assert.Nil(t, handler.FetchDomains)
}
