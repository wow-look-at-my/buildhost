package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/buildhost/internal/retention"
)

func TestAdminRetention_GetDefaults(t *testing.T) {
	t.Serial()
	srv, _ := newTestServer(t)

	rec := serve(srv, "GET", "/api/retention", nil)
	require.Equal(t, 200, rec.Code)

	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, float64(10), got["keep_n"])
	assert.Equal(t, float64(24), got["recency_hours"])
	assert.Equal(t, false, got["sweeper_enabled"])
	require.NotNil(t, got["preview"])
	preview := got["preview"].(map[string]any)
	assert.Contains(t, preview, "reclaimable_bytes")
	assert.Contains(t, preview, "releases")
}

func TestAdminRetention_Update(t *testing.T) {
	t.Serial()
	srv, _ := newTestServer(t)

	rec := serve(srv, "PUT", "/api/retention", bytes.NewBufferString(`{"keep_n":3,"recency_hours":6}`))
	require.Equal(t, 200, rec.Code)

	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, float64(3), got["keep_n"])
	assert.Equal(t, float64(6), got["recency_hours"])

	// Persisted across requests.
	rec = serve(srv, "GET", "/api/retention", nil)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, float64(3), got["keep_n"])
	assert.Equal(t, float64(30), got["deleted_branch_days"], "an omitted window keeps the stored one")

	rec = serve(srv, "PUT", "/api/retention", bytes.NewBufferString(`{"keep_n":3,"recency_hours":6,"deleted_branch_days":7}`))
	require.Equal(t, 200, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, float64(7), got["deleted_branch_days"])

	rec = serve(srv, "PUT", "/api/retention", bytes.NewBufferString(`{"keep_n":3,"recency_hours":6,"deleted_branch_days":-1}`))
	assert.Equal(t, 400, rec.Code)
}

func TestAdminRetention_UpdateValidation(t *testing.T) {
	t.Serial()
	srv, _ := newTestServer(t)

	for _, body := range []string{
		`{"keep_n":-1,"recency_hours":6}`,     // negative keep_n
		`{"keep_n":3,"recency_hours":-1}`,     // negative recency
		`{"keep_n":200000,"recency_hours":6}`, // keep_n too large
		`{"recency_hours":6}`,                 // missing keep_n
		`{"keep_n":3}`,                        // missing recency_hours
		`not json`,                            // malformed
	} {
		rec := serve(srv, "PUT", "/api/retention", bytes.NewBufferString(body))
		assert.Equal(t, 400, rec.Code, "expected 400 for body %q", body)
	}
}

// An enforcing on-demand run defers while writes are in flight (like the
// background sweeper). It could otherwise free a blob a mid-flight write --
// e.g. a hash-reference upload that passed its existence check -- is about to
// reference. Report-only runs mutate nothing and stay allowed.
func TestAdminRetention_RunEnforceDefersOnInflightWrites(t *testing.T) {
	t.Serial()
	srv, _ := newTestServer(t)

	atomic.AddInt64(&inflightWrites, 1)
	defer atomic.AddInt64(&inflightWrites, -1)

	rec := serve(srv, "POST", "/api/retention/run", bytes.NewBufferString(`{"enforce":true}`))
	assert.Equal(t, http.StatusConflict, rec.Code)

	rec = serve(srv, "POST", "/api/retention/run", bytes.NewBufferString(`{"enforce":false}`))
	assert.Equal(t, 200, rec.Code, "report-only runs are not deferred")
}

func TestAdminRetention_Run(t *testing.T) {
	t.Serial()
	srv, database := newTestServer(t)
	seedData(t, database)

	rec := serve(srv, "POST", "/api/retention/run", bytes.NewBufferString(`{"enforce":false}`))
	require.Equal(t, 200, rec.Code)

	var rep map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rep))
	assert.Equal(t, false, rep["enforced"])
	assert.Contains(t, rep, "reclaimable_bytes")
	assert.Contains(t, rep, "release_count")
}

// The inventory endpoint answers the question the reclaimable number cannot:
// which files hold the storage. Every seeded file must appear, with the reason
// retention keeps it.
func TestAdminRetention_Inventory(t *testing.T) {
	t.Serial()
	srv, database := newTestServer(t)
	seedData(t, database)

	rec := serve(srv, "GET", "/api/retention/inventory", nil)
	require.Equal(t, 200, rec.Code)

	var inv retention.Inventory
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &inv))

	assert.Equal(t, 1, inv.Totals.Files)
	assert.Equal(t, 1, inv.Totals.Releases)
	assert.Equal(t, 0, inv.Totals.HoldMismatches)
	assert.Equal(t, 10, inv.Policy.KeepN)

	require.Len(t, inv.Files, 1)
	f := inv.Files[0]
	assert.Equal(t, "abc123", f.StorageKey)
	assert.Equal(t, "deadbeef", f.SHA256)
	assert.Equal(t, retention.RoleArtifact, f.Role)
	assert.Equal(t, int64(2048), f.Size)
	assert.Equal(t, "testproject", f.Project)
	assert.Equal(t, "1.0.0", f.Version)
	assert.Equal(t, "main", f.Branch)
	assert.Equal(t, "linux", f.OS)
	assert.Equal(t, "amd64", f.Arch)
	assert.False(t, f.Reclaimable)
	// The only release on its branch, and seconds old: both pins apply.
	assert.Equal(t, []string{retention.HoldBranchTip, retention.HoldRecency}, f.Holds)

	require.Len(t, inv.ByRole, 1)
	assert.Equal(t, retention.RoleArtifact, inv.ByRole[0].Name)
	assert.Equal(t, int64(2048), inv.ByHold[0].Bytes)
}
