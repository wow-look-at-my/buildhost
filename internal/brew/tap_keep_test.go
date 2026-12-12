package brew

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/pkgfail"
)

// lineageDir is the lineage getTap(h, "git.example.com", ...) refreshes.
func lineageDir(h *Handler) string {
	req := httptest.NewRequest("GET", "/brew/tap.git/info/refs", nil)
	req.Host = "git.example.com"
	return h.tapLineageDir(tapLineageKey(req))
}

// addBrokenRelease publishes a release whose digest cannot be built: its blob is gone.
func addBrokenRelease(t *testing.T, d *db.DB, proj *db.Project, version string, num int64) {
	t.Helper()
	ctx := context.Background()
	rel := &db.Release{ProjectID: proj.ID, Version: version, VersionNum: num, GitBranch: db.LatestBranch}
	require.NoError(t, d.CreateRelease(ctx, rel))
	require.NoError(t, d.PublishRelease(ctx, rel.ID))
	require.NoError(t, d.CreateArtifact(ctx, &db.Artifact{
		ReleaseID: rel.ID, OS: db.OSLinux, Arch: db.ArchAMD64,
		Kind: db.KindBinary, StorageKey: strings.Repeat("ef", 32), Size: 6, SHA256: strings.Repeat("ef", 32),
	}))
}

func formulaVersion(t *testing.T, dir, path string) string {
	t.Helper()
	data, ok := tipFile(dir, path)
	require.True(t, ok, "%s is not in the tip", path)
	_, rest, _ := strings.Cut(string(data), `version "`)
	v, _, _ := strings.Cut(rest, `"`)
	return v
}

// One project whose formula cannot be built keeps its last formula. Every
// other project still advances to its newest release.
func TestTapRefresh_ABrokenProjectHoldsNoOtherBack(t *testing.T) {
	t.Serial("it changes the tap TTL and the failure table")
	oldTTL := tapCacheTTL
	tapCacheTTL = 0
	t.Cleanup(func() { tapCacheTTL = oldTTL })
	pkgfail.Reset()
	t.Cleanup(pkgfail.Reset)

	h, d, store := setupTest(t)
	one, _, _ := seedBrewProject(t, d, store, "appone", "appone-binary")
	two, _, _ := seedBrewProject(t, d, store, "apptwo", "apptwo-binary")
	tapTip(t, h)
	dir := lineageDir(h)
	assert.Equal(t, "1.0.0", formulaVersion(t, dir, "Formula/apptwo.rb"))

	addRelease(t, d, store, one, "1.1.0", 1001000, db.LatestBranch, "appone-v11")
	addBrokenRelease(t, d, two, "1.1.0", 1001000)

	require.Equal(t, http.StatusOK, getTap(t, h, "git.example.com", "info/refs").Code)
	assert.Equal(t, "1.1.0", formulaVersion(t, dir, "Formula/appone.rb"), "a healthy project advances")
	assert.Equal(t, "1.0.0", formulaVersion(t, dir, "Formula/apptwo.rb"), "the broken project keeps its last formula")

	var latest *pkgfail.Failure
	for _, f := range pkgfail.List() {
		if f.Index == "brew" && f.Target == "" {
			latest = &f
		}
	}
	require.NotNil(t, latest, "the dashboard names the project the tap kept back")
	assert.Equal(t, "apptwo", latest.Project)
	assert.Equal(t, "1.1.0", latest.Version)
}

// A broken project with no formula yet is left out. The tap still builds.
func TestTap_ABrokenProjectWithNoFormulaIsLeftOut(t *testing.T) {
	t.Serial("it changes the failure table")
	pkgfail.Reset()
	t.Cleanup(pkgfail.Reset)
	h, d, store := setupTest(t)
	seedBrewProject(t, d, store, "appone", "appone-binary")
	broken := &db.Project{Name: "broken", Versioning: db.VersioningSemver}
	require.NoError(t, d.CreateProject(context.Background(), broken))
	addBrokenRelease(t, d, broken, "1.0.0", 1000000)

	files, err := h.buildTapFiles(tapRequest(false))
	require.NoError(t, err)
	assert.Contains(t, files, "Formula/appone.rb")
	assert.NotContains(t, files, "Formula/broken.rb")
	require.Len(t, pkgfail.List(), 1)
}

// A filler that drains marks the live lineages stale. A lineage whose last
// refresh failed keeps that error, so a slow refresh never hides it behind
// the tip.
func TestTapLineage_StaleMarkKeepsTheLastError(t *testing.T) {
	t.Serial("it changes the tap timings and the refresher")
	oldTTL, oldWait, oldRefresher := tapCacheTTL, tapRefreshWait, tapRefresher
	t.Cleanup(func() { tapCacheTTL, tapRefreshWait, tapRefresher = oldTTL, oldWait, oldRefresher })

	h, d, store := setupTest(t)
	seedBrewProject(t, d, store, "appone", "appone-binary")
	tapTip(t, h)

	tapCacheTTL = time.Hour
	tapRefreshWait = 10 * time.Millisecond
	var calls atomic.Int32
	slowFail := func(*Handler, *http.Request, string) error {
		calls.Add(1)
		time.Sleep(200 * time.Millisecond)
		return errors.New("refresh broken")
	}
	tapRefresher = slowFail

	h.markTapLineagesStale()
	assert.Equal(t, http.StatusOK, getTap(t, h, "git.example.com", "info/refs").Code, "a slow first refresh serves the tip")
	for calls.Load() == 1 && h.lineageErr() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	require.Error(t, h.lineageErr())

	h.markTapLineagesStale()
	assert.Equal(t, http.StatusInternalServerError, getTap(t, h, "git.example.com", "info/refs").Code,
		"the failure stays visible while the next refresh runs")
}

// lineageErr is the last refresh error of the only live lineage.
func (h *Handler) lineageErr() error {
	h.tapMu.Lock()
	defer h.tapMu.Unlock()
	for _, lin := range h.tapSnaps {
		return lin.err
	}
	return nil
}

func TestTipFile_MissingPathIsAbsent(t *testing.T) {
	t.Serial()
	h, d, store := setupTest(t)
	seedBrewProject(t, d, store, "appone", "appone-binary")
	tapTip(t, h)
	dir := lineageDir(h)
	_, ok := tipFile(dir, "Formula/nope.rb")
	assert.False(t, ok)
	_, ok = tipFile(dir, "Formula")
	assert.False(t, ok, "a tree is not a file")
	_, ok = tipFile(t.TempDir(), "Formula/appone.rb")
	assert.False(t, ok, "a lineage with no tip holds nothing")
}
