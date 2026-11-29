package pkgfail

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecordListClear(t *testing.T) {
	t.Serial("the failure table belongs to the process")
	Reset()
	t.Cleanup(Reset)

	Record("apt", "zeta", "linux/amd64", "2", errors.New("disk full"))
	Record("apt", "alpha", "linux/arm64", "1", errors.New("arm failed"))
	Record("apt", "alpha", "linux/amd64", "1", errors.New("first"))
	Record("apt", "alpha", "linux/amd64", "1", errors.New("second"))
	Record("brew", "alpha", "", "1", errors.New("brew failed"))

	got := List()
	require.Len(t, got, 4)
	assert.Equal(t, "apt", got[0].Index)
	assert.Equal(t, "alpha", got[0].Project)
	assert.Equal(t, "linux/amd64", got[0].Target)
	assert.Equal(t, "second", got[0].Error, "the newest error replaces the old one")
	assert.Equal(t, 2, got[0].Count)
	assert.False(t, got[0].Last.Before(got[0].Since))
	assert.Equal(t, "linux/arm64", got[1].Target)
	assert.Equal(t, "zeta", got[2].Project)
	assert.Equal(t, "brew", got[3].Index)

	Clear("apt", "alpha", "linux/amd64")
	got = List()
	require.Len(t, got, 3)
	assert.Equal(t, "linux/arm64", got[0].Target, "a clear of one platform keeps the other")
}
