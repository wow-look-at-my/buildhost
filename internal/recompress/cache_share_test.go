package recompress

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/buildhost/internal/diskusage"
)

// filesystemOf is a filesystem of that many bytes.
func filesystemOf(total uint64) func(string) (diskusage.Usage, error) {
	return func(string) (diskusage.Usage, error) {
		return diskusage.Usage{Total: total, Free: total}, nil
	}
}

// A cache bound larger than the filesystem let the cache fill it. Every other scratch write then failed.
func TestACacheLargerThanItsFilesystemIsHeldToItsShare(t *testing.T) {
	t.Serial()
	c, err := newCache(t.TempDir(), 1<<20, 100, time.Hour, filesystemOf(100))
	require.NoError(t, err)
	assert.Equal(t, int64(50), c.Limit())

	first := Key("blob-1", "t1", "br", false)
	second := Key("blob-2", "t1", "br", false)
	third := Key("blob-3", "t1", "br", false)
	for _, key := range []string{first, second, third} {
		insert(t, c, key, "twenty bytes of body.")
	}

	assert.LessOrEqual(t, c.Bytes(), int64(50), "the cache leaves the other half of the filesystem alone")
	_, kept := read(t, c, third)
	assert.True(t, kept, "the newest entry stays")
	_, old := read(t, c, first)
	assert.False(t, old, "the least recently used entry goes")
}

func TestAnEntryLargerThanTheShareIsTooLarge(t *testing.T) {
	t.Serial()
	c, err := newCache(t.TempDir(), 1<<20, 100, time.Hour, filesystemOf(20))
	require.NoError(t, err)

	f, err := c.Create()
	require.NoError(t, err)
	_, err = f.WriteString("more than ten bytes")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	defer os.Remove(f.Name())

	_, err = c.Insert(Key("blob-1", "t1", "br", false), f.Name())
	assert.ErrorIs(t, err, ErrTooLarge)
}

func TestAConfiguredBoundThatFitsStands(t *testing.T) {
	t.Serial()
	c, err := newCache(t.TempDir(), 64, 100, time.Hour, filesystemOf(1<<30))
	require.NoError(t, err)
	assert.Equal(t, int64(64), c.Limit())
}

// A new bound is measured against the filesystem as the first one was.
func TestSetBoundsHoldsANewBoundToTheShare(t *testing.T) {
	t.Serial()
	c, err := newCache(t.TempDir(), 10, 100, time.Hour, filesystemOf(100))
	require.NoError(t, err)
	require.Equal(t, int64(10), c.Limit())

	c.SetBounds(1<<20, 100, time.Hour)
	assert.Equal(t, int64(50), c.Limit())
}

func TestAFilesystemThatCannotBeMeasuredLeavesTheConfiguredBound(t *testing.T) {
	t.Serial()
	unmeasured := func(string) (diskusage.Usage, error) { return diskusage.Usage{}, errors.New("statfs failed") }
	c, err := newCache(t.TempDir(), 1<<20, 100, time.Hour, unmeasured)
	require.NoError(t, err)
	assert.Equal(t, int64(1<<20), c.Limit())
}

func TestNoBoundStaysNoBound(t *testing.T) {
	t.Serial()
	c, err := newCache(t.TempDir(), 0, 100, time.Hour, filesystemOf(100))
	require.NoError(t, err)
	assert.Equal(t, int64(0), c.Limit())
}
