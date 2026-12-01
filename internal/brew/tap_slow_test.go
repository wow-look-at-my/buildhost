package brew

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/db"
)

// digestGate holds the tar.gz digests of the gated releases until the gate opens or the caller gives up.
type digestGate struct {
	mu    sync.Mutex
	open  chan struct{}
	gated map[string]bool
	calls map[string]int
}

func newDigestGate(t *testing.T, gated ...string) *digestGate {
	g := &digestGate{open: make(chan struct{}), gated: map[string]bool{}, calls: map[string]int{}}
	for _, k := range gated {
		g.gated[k] = true
	}
	old := tapGenerateSwap(g.generate)
	var once sync.Once
	t.Cleanup(func() {
		once.Do(func() { close(g.open) })
		tapGenerateSwap(old)
	})
	return g
}

func tapGenerateSwap(f func(*Handler, context.Context, db.Project, db.Release, db.PlatformArtifact, string) (string, error)) func(*Handler, context.Context, db.Project, db.Release, db.PlatformArtifact, string) (string, error) {
	old := tarGZGenerate
	tarGZGenerate = f
	return old
}

func (g *digestGate) generate(h *Handler, ctx context.Context, p db.Project, r db.Release, a db.PlatformArtifact, base string) (string, error) {
	key := p.Name + "@" + r.Version
	g.mu.Lock()
	g.calls[key]++
	gated := g.gated[key]
	g.mu.Unlock()
	if gated {
		select {
		case <-g.open:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return h.generateTarGZSHA256(ctx, p, r, a, base)
}

func (g *digestGate) count(key string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[key]
}

// awaitVersion asks for the tap until path names version, for at most a few seconds.
func awaitVersion(t *testing.T, h *Handler, path, version string) bool {
	t.Helper()
	dir := lineageDir(h)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		require.Equal(t, http.StatusOK, getTap(t, h, "git.example.com", "info/refs").Code)
		if data, ok := tipFile(dir, path); ok && versionOf(data) == version {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func versionOf(data []byte) string {
	_, rest, _ := strings.Cut(string(data), `version "`)
	v, _, _ := strings.Cut(rest, `"`)
	return v
}

func fastTapTimings(t *testing.T) {
	oldTTL, oldWait, oldDigest := tapCacheTTL, tapRefreshWait, tapDigestWait
	tapCacheTTL, tapRefreshWait, tapDigestWait = 0, 20*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { tapCacheTTL, tapRefreshWait, tapDigestWait = oldTTL, oldWait, oldDigest })
}

// A project whose digest takes long never holds another project's new release out of the tap.
func TestTapRefresh_ASlowDigestHoldsNoOtherProjectBack(t *testing.T) {
	t.Serial("it swaps the digest builder and the tap timings")
	fastTapTimings(t)
	h, d, store := setupTest(t)
	a, _, _ := seedBrewProject(t, d, store, "appa", "appa-binary")
	b, _, _ := seedBrewProject(t, d, store, "appb", "appb-binary")
	tapTip(t, h)

	gate := newDigestGate(t, "appa@1.1.0")
	addRelease(t, d, store, a, "1.1.0", 1001000, db.LatestBranch, "appa-v11")
	addRelease(t, d, store, b, "1.1.0", 1001000, db.LatestBranch, "appb-v11")

	assert.True(t, awaitVersion(t, h, "Formula/appb.rb", "1.1.0"), "appb advances while the digest of appa runs")
	data, ok := tipFile(lineageDir(h), "Formula/appa.rb")
	require.True(t, ok, "appa keeps its formula while its digest runs")
	assert.Equal(t, "1.0.0", versionOf(data))
	assert.Equal(t, 1, gate.count("appa@1.1.0"))
}

// A publish builds the digest itself, so the first tap request after it names the new release.
func TestTapRefresh_APublishBuildsTheDigestBeforeAnyTapRequest(t *testing.T) {
	t.Serial("it swaps the digest builder and the tap timings")
	fastTapTimings(t)
	h, d, store := setupTest(t)
	a, _, _ := seedBrewProject(t, d, store, "appa", "appa-binary")
	tapTip(t, h)

	// A digest slower than tapDigestWait: a refresh that starts it keeps the last formula.
	old := tapGenerateSwap(func(h *Handler, ctx context.Context, p db.Project, r db.Release, pa db.PlatformArtifact, base string) (string, error) {
		time.Sleep(4 * tapDigestWait)
		return h.generateTarGZSHA256(ctx, p, r, pa, base)
	})
	t.Cleanup(func() { tapGenerateSwap(old) })

	rel := addRelease(t, d, store, a, "1.1.0", 1001000, db.LatestBranch, "appa-v11")
	h.releasePublished(context.Background(), *a, *rel)
	require.Eventually(t, func() bool {
		h.latest.mu.Lock()
		defer h.latest.mu.Unlock()
		return len(h.latest.jobs) == 0
	}, 5*time.Second, 5*time.Millisecond, "the publish starts the digest job and it ends")

	require.Equal(t, http.StatusOK, getTap(t, h, "git.example.com", "info/refs").Code)
	data, ok := tipFile(lineageDir(h), "Formula/appa.rb")
	require.True(t, ok)
	assert.Equal(t, "1.1.0", versionOf(data), "one tap request after the publish names the new release")
}

// A publish on another branch is not the project's latest, so it starts no digest.
func TestReleasePublished_ABranchReleaseStartsNoDigest(t *testing.T) {
	t.Serial("it swaps the digest builder")
	h, d, store := setupTest(t)
	a, _, _ := seedBrewProject(t, d, store, "appa", "appa-binary")
	gate := newDigestGate(t)

	rel := addRelease(t, d, store, a, "1.1.0", 1001000, "feature", "appa-feature")
	h.releasePublished(context.Background(), *a, *rel)

	h.latest.mu.Lock()
	jobs := len(h.latest.jobs)
	h.latest.mu.Unlock()
	assert.Zero(t, jobs)
	assert.Zero(t, gate.count("appa@1.1.0"))
}

// Releases published during one digest do not queue behind it: the newest one supersedes the rest.
func TestTapRefresh_ANewerReleaseSupersedesAnUnfinishedDigest(t *testing.T) {
	t.Serial("it swaps the digest builder and the tap timings")
	fastTapTimings(t)
	h, d, store := setupTest(t)
	a, _, _ := seedBrewProject(t, d, store, "appa", "appa-binary")
	tapTip(t, h)

	newDigestGate(t, "appa@1.1.0", "appa@1.2.0")
	addRelease(t, d, store, a, "1.1.0", 1001000, db.LatestBranch, "appa-v11")
	require.Equal(t, http.StatusOK, getTap(t, h, "git.example.com", "info/refs").Code)
	addRelease(t, d, store, a, "1.2.0", 1002000, db.LatestBranch, "appa-v12")
	addRelease(t, d, store, a, "1.3.0", 1003000, db.LatestBranch, "appa-v13")

	assert.True(t, awaitVersion(t, h, "Formula/appa.rb", "1.3.0"),
		"appa lands on its newest release while the digests of the older ones still wait")
}

// The tar.gz of an APE is the same bytes on every platform it covers, so it is hashed once.
func TestTapRefresh_AnAPEIsHashedOnceForAllItsPlatforms(t *testing.T) {
	t.Serial("it swaps the digest builder and the tap timings")
	fastTapTimings(t)
	h, d, store := setupTest(t)
	ctx := context.Background()
	proj := &db.Project{Name: "apetool", Versioning: db.VersioningSemver}
	require.NoError(t, d.CreateProject(ctx, proj))
	rel := &db.Release{ProjectID: proj.ID, Version: "1.0.0", VersionNum: 1000000, GitBranch: db.LatestBranch}
	require.NoError(t, d.CreateRelease(ctx, rel))
	require.NoError(t, d.PublishRelease(ctx, rel.ID))
	body := "MZqFpD='ape'\nexit 0\n"
	key, size, err := store.Put(ctx, strings.NewReader(body))
	require.NoError(t, err)
	require.NoError(t, d.CreateMultiPlatformArtifact(ctx, &db.Artifact{
		ReleaseID: rel.ID, OS: db.OSLinux, Arch: db.ArchAMD64, Kind: db.KindBinary,
		StorageKey: key, Size: size, SHA256: key, ExeFormat: "ape",
	}, []db.Platform{{OS: db.OSLinux, Arch: db.ArchAMD64}, {OS: db.OSDarwin, Arch: db.ArchARM64}, {OS: db.OSLinux, Arch: db.ArchARM64}}))

	gate := newDigestGate(t)
	require.True(t, awaitVersion(t, h, "Formula/apetool.rb", "1.0.0"))
	assert.Equal(t, 1, gate.count("apetool@1.0.0"), "one digest serves every platform slot")
}
