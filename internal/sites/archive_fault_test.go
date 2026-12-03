package sites

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errDiskFull is what a full scratch disk answers.
var errDiskFull = errors.New("no space left on device")

// fullDisk is a file that takes a few bytes and then has no room.
type fullDisk struct {
	room int
}

func (f *fullDisk) Write(p []byte) (int, error) {
	if len(p) > f.room {
		n := f.room
		f.room = 0
		return n, errDiskFull
	}
	f.room -= len(p)
	return len(p), nil
}

func (f *fullDisk) Seek(int64, int) (int64, error) { return 0, nil }

// tarOf is a plain tar of the files.
func tarOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, body := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}))
		_, err := tw.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	return buf.Bytes()
}

// A scratch file that cannot be written is the server's failure. The tar was sound, and the caller is not told
// that its archive is invalid.
func TestAFullScratchDiskIsAServerErrorNotAnInvalidArchive(t *testing.T) {
	raw := tarOf(t, map[string]string{"index.html": "<h1>hello</h1>", "shot.png": "not really a picture"})

	_, _, validErr, storeErr := archiveTar(&fullDisk{room: 8}, func(out io.Writer) (int, error) {
		return validateTar(io.TeeReader(bytes.NewReader(raw), out))
	})

	require.NoError(t, validErr, "the tar is not at fault")
	require.Error(t, storeErr)
	assert.ErrorIs(t, storeErr, errDiskFull, "the error names what the disk said")
}

// A tar the server refuses is the caller's, and the error says which rule refused it.
func TestARefusedTarIsTheCallersErrorAndNamesTheRule(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: "link", Linkname: "index.html", Typeflag: tar.TypeSymlink}))
	require.NoError(t, tw.Close())

	f, err := os.CreateTemp(t.TempDir(), "archive-*")
	require.NoError(t, err)
	defer f.Close()
	_, _, validErr, storeErr := archiveTar(f, func(out io.Writer) (int, error) {
		return validateTar(io.TeeReader(bytes.NewReader(buf.Bytes()), out))
	})

	require.NoError(t, storeErr)
	require.Error(t, validErr)
	assert.Contains(t, validErr.Error(), "unsupported entry type")
}

// The publish log is where a caller reads why its archive was refused, so the answer carries the reason.
func TestUpload_ARefusedArchiveSaysWhy(t *testing.T) {
	t.Serial()
	h, d, _ := setupTest(t)
	proj := seedProject(t, d, "mysite")

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: "link", Linkname: "index.html", Typeflag: tar.TypeSymlink}))
	require.NoError(t, tw.Close())
	require.NoError(t, gw.Close())

	req := httptest.NewRequest("PUT", "/sites/mysite/branch/main", bytes.NewReader(buf.Bytes()))
	req = withRoute(req, proj, route{project: "mysite", branch: "main", write: true})
	rec := httptest.NewRecorder()
	h.Upload(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	var doc struct {
		Error string `json:"error"`
	}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&doc))
	assert.Contains(t, doc.Error, "invalid archive: ")
	assert.Contains(t, doc.Error, "unsupported entry type")
	assert.Contains(t, doc.Error, "link")
}
