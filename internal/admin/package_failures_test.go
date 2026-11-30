package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/pkgfail"
)

// The banner on every page names a package an index left out, with its error.
func TestAPISidebarReportsPackageFailures(t *testing.T) {
	t.Serial("the failure table belongs to the process")
	pkgfail.Reset()
	t.Cleanup(pkgfail.Reset)
	srv, _ := newTestServer(t)
	pkgfail.Record("apt", "go-toolchain", "linux/amd64", "1919", errors.New("write data: no space left on device"))

	w := serve(srv, http.MethodGet, "/api/sidebar", nil)
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Failures []pkgfail.Failure `json:"package_failures"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Failures, 1)
	assert.Equal(t, "apt", resp.Failures[0].Index)
	assert.Equal(t, "go-toolchain", resp.Failures[0].Project)
	assert.Equal(t, "linux/amd64", resp.Failures[0].Target)
	assert.Equal(t, "1919", resp.Failures[0].Version)
	assert.Contains(t, resp.Failures[0].Error, "no space left on device")
}
