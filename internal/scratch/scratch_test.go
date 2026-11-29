package scratch

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The default root is the server's own directory under TMPDIR, and not TMPDIR
// itself. Another program's file is then never inside the root.
func TestRootIsADirectoryUnderTmpdir(t *testing.T) {
	t.Serial()
	t.Cleanup(func() { _ = Configure("") })
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	require.NoError(t, Configure(""))
	assert.Equal(t, filepath.Join(tmp, DefaultDirName), Root())
	info, err := os.Stat(Root())
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
}

func TestRootOverrideWins(t *testing.T) {
	t.Serial()
	t.Cleanup(func() { _ = Configure("") })
	t.Setenv("TMPDIR", t.TempDir())
	override := filepath.Join(t.TempDir(), "scratch")
	require.NoError(t, Configure(override))
	assert.Equal(t, override, Root())
}

// A root that cannot exist stops the server at startup.
func TestConfigureFailsOnAnUnusableRoot(t *testing.T) {
	t.Serial()
	t.Cleanup(func() { _ = Configure("") })
	file := filepath.Join(t.TempDir(), "a-file")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
	assert.Error(t, Configure(filepath.Join(file, "below-a-file")))
	assert.Error(t, Configure(file))
}

func TestDirCreatesTheSubdirectory(t *testing.T) {
	t.Serial()
	t.Cleanup(func() { _ = Configure("") })
	require.NoError(t, Configure(t.TempDir()))

	dir, err := Dir("buildhost-tools")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(Root(), "buildhost-tools"), dir)
	info, err := os.Stat(dir)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

func writeAt(t *testing.T, path string, when time.Time) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
	require.NoError(t, os.Chtimes(path, when, when))
}

// The sweep removes scratch this server creates and nothing else. An upload
// spool, a file with an unknown name and a file inside the stale age all
// survive.
func TestJanitorReclaimsOnlyOrphanedScratch(t *testing.T) {
	t.Serial()
	root := t.TempDir()
	legacy := t.TempDir()
	cache := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)

	scratchNames := []string{"strip-input-abc", "stripped-abc", "debug-abc", "packed-abc", "verify-abc"}
	for _, name := range scratchNames {
		writeAt(t, filepath.Join(root, name), old)
	}
	writeAt(t, filepath.Join(root, "recent-unknown"), time.Now())
	writeAt(t, filepath.Join(root, "old-unknown"), old)
	writeAt(t, filepath.Join(legacy, "strip-input-legacy"), old)
	writeAt(t, filepath.Join(legacy, "debug-legacy"), old)

	spoolDir := filepath.Join(legacy, "uploads")
	require.NoError(t, os.MkdirAll(spoolDir, 0o755))
	writeAt(t, filepath.Join(spoolDir, "session-1"), old)
	ociDir := filepath.Join(legacy, "oci-uploads")
	require.NoError(t, os.MkdirAll(ociDir, 0o755))
	writeAt(t, filepath.Join(ociDir, "upload-1"), old)

	entry := filepath.Join(cache, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	writeAt(t, entry, old)
	partial := filepath.Join(cache, "incoming-123")
	writeAt(t, partial, old)
	fresh := filepath.Join(cache, "incoming-456")
	writeAt(t, fresh, time.Now())

	jan := &Janitor{Root: root, LegacyDir: legacy, CacheDir: cache, StaleAge: time.Hour}
	rep := jan.Run()
	assert.Equal(t, 8, rep.Files, "five in the root, two in the legacy dir, one unfinished cache entry")
	assert.Positive(t, rep.Bytes)

	for _, name := range scratchNames {
		_, err := os.Stat(filepath.Join(root, name))
		assert.True(t, os.IsNotExist(err), "%s must be gone", name)
	}
	_, err := os.Stat(filepath.Join(root, "old-unknown"))
	assert.NoError(t, err, "a name this server does not create is not its file")
	for _, name := range []string{"strip-input-legacy", "debug-legacy"} {
		_, err := os.Stat(filepath.Join(legacy, name))
		assert.True(t, os.IsNotExist(err), "%s must be gone", name)
	}
	_, err = os.Stat(filepath.Join(spoolDir, "session-1"))
	assert.NoError(t, err, "an upload session spool is durable")
	_, err = os.Stat(filepath.Join(ociDir, "upload-1"))
	assert.NoError(t, err, "an OCI upload spool is durable")
	_, err = os.Stat(filepath.Join(root, "recent-unknown"))
	assert.NoError(t, err, "a file inside the stale age is not orphaned")
	_, err = os.Stat(fresh)
	assert.NoError(t, err, "an unfinished cache entry inside the stale age is in use")
	_, err = os.Stat(partial)
	assert.True(t, os.IsNotExist(err), "an old unfinished cache entry is reclaimed")
	_, err = os.Stat(entry)
	assert.NoError(t, err, "the cache owns the lifetime of a finished entry")
}

// A goproxy source tree left by a crash is a whole directory of bytes.
func TestJanitorRemovesOrphanedScratchDirectories(t *testing.T) {
	t.Serial()
	root := t.TempDir()
	src := filepath.Join(root, "goproxy-src-123")
	require.NoError(t, os.MkdirAll(src, 0o755))
	writeAt(t, filepath.Join(src, "go.mod"), time.Now().Add(-3*time.Hour))
	require.NoError(t, os.Chtimes(src, time.Now().Add(-3*time.Hour), time.Now().Add(-3*time.Hour)))

	jan := &Janitor{Root: root, StaleAge: time.Hour}
	rep := jan.Run()
	assert.Equal(t, 1, rep.Dirs)
	_, err := os.Stat(src)
	assert.True(t, os.IsNotExist(err))
}

func TestJanitorToleratesMissingDirectories(t *testing.T) {
	t.Serial()
	jan := &Janitor{
		Root:      filepath.Join(t.TempDir(), "absent"),
		LegacyDir: filepath.Join(t.TempDir(), "absent"),
		CacheDir:  filepath.Join(t.TempDir(), "absent"),
		StaleAge:  time.Hour,
	}
	assert.Equal(t, SweepReport{}, jan.Run())
}
