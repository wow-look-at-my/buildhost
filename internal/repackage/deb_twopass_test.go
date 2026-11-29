package repackage

import (
	"bytes"
	"context"
	"io"
	"math/rand"
	"path/filepath"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/db"
)

// readOnly hides every method of r but Read, so the deb cannot seek it.
type readOnly struct{ r io.Reader }

func (o readOnly) Read(p []byte) (int, error) { return o.r.Read(p) }

// largeAPE is an APE-shaped payload of n bytes that compresses about as well as a binary.
func largeAPE(n int) []byte {
	b := make([]byte, n)
	rng := rand.New(rand.NewSource(1))
	for i := range b {
		if i%3 == 0 {
			b[i] = byte(rng.Intn(256))
		} else {
			b[i] = byte(i / 512)
		}
	}
	copy(b, apeMagic)
	return b
}

func twoPassInput(payload, second []byte, tmpDir string) Input {
	return Input{
		Project:  db.Project{Name: "go-toolchain"},
		Release:  db.Release{Version: "1919", VersionNum: 1919},
		Artifact: db.Artifact{OS: db.OSLinux, Arch: db.ArchAMD64, Kind: db.KindBinary},
		Reader:   readOnly{iotest.HalfReader(bytes.NewReader(payload))},
		Size:     int64(len(payload)),
		Reopen: func() (io.ReadCloser, int64, error) {
			return io.NopCloser(readOnly{iotest.OneByteReader(bytes.NewReader(second))}), int64(len(second)), nil
		},
		TmpDir: tmpDir,
	}
}

// A deb is built with no scratch space at all: the scratch root here does not
// exist. Each pass reads the artifact in different chunk sizes, and the
// member's length still matches its ar header.
func TestDeb_NeedsNoScratchSpace(t *testing.T) {
	payload := largeAPE(2 << 20)
	missing := filepath.Join(t.TempDir(), "no-such-scratch-root")
	out, err := (&Deb{}).Repackage(context.Background(), twoPassInput(payload, payload, missing))
	require.NoError(t, err)
	blob, err := io.ReadAll(out.Reader)
	require.NoError(t, err)
	require.NoError(t, out.Reader.Close())

	members := readArMembers(t, blob)
	entries := tarGzEntries(t, members["data.tar.gz"])
	assert.Equal(t, string(payload), entries["./usr/lib/go-toolchain/go-toolchain"])
	assert.Contains(t, entries, "./usr/bin/go-toolchain", "an APE still gets its launcher")
	seekable := twoPassInput(payload, payload, missing)
	seekable.Reader = bytes.NewReader(payload)
	seekable.Reopen = nil
	one, err := (&Deb{}).Repackage(context.Background(), seekable)
	require.NoError(t, err)
	want, err := io.ReadAll(one.Reader)
	require.NoError(t, err)
	assert.Equal(t, want, blob, "readers that return other chunk sizes build the same bytes")
}

// A second pass that compresses to another length cannot be sent under the
// header the first pass wrote. The stream fails rather than ends short.
func TestDeb_SecondPassOfAnotherLengthFails(t *testing.T) {
	payload := largeAPE(256 << 10)
	other := make([]byte, len(payload))
	copy(other, apeMagic)
	out, err := (&Deb{}).Repackage(context.Background(), twoPassInput(payload, other, t.TempDir()))
	require.NoError(t, err)
	_, err = io.ReadAll(out.Reader)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the header says")
}

func TestDeb_ReopenOfAnotherSizeFails(t *testing.T) {
	payload := largeAPE(4096)
	_, err := (&Deb{}).Repackage(context.Background(), twoPassInput(payload, payload[:100], t.TempDir()))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "changed length")
}

func TestDeb_UnseekableInputWithoutReopenFails(t *testing.T) {
	payload := largeAPE(4096)
	in := twoPassInput(payload, payload, t.TempDir())
	in.Reopen = nil
	_, err := (&Deb{}).Repackage(context.Background(), in)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot seek")
}

// A cancelled request stops the first pass.
func TestDeb_CancelledContextStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := (&Deb{}).Repackage(ctx, twoPassInput(largeAPE(4096), nil, t.TempDir()))
	require.ErrorIs(t, err, context.Canceled)
}
