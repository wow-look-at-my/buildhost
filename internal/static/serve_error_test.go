package static

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/repackage"
)

// failingFmt is a format that fails before or after its first body byte.
type failingFmt struct {
	name    string
	started bool
}

func (f *failingFmt) Name() string { return f.name }

func (f *failingFmt) Serve(w http.ResponseWriter, _ *http.Request, _ ServeContext) error {
	w.Header().Set("Content-Encoding", "br")
	w.Header().Set("Content-Disposition", `attachment; filename="tool"`)
	if !f.started {
		return errors.New("the blob store failed")
	}
	fmt.Fprint(w, "half of a body")
	return fmt.Errorf("%w: the blob store failed", errBodyStarted)
}

func failingRequest(t *testing.T, format string) (*staticHandler, *http.Request) {
	t.Helper()
	h, d, store := setupIntegration(t)
	ctx := context.Background()
	proj := &db.Project{Name: "myapp", Versioning: db.VersioningSemver}
	require.NoError(t, d.CreateProject(ctx, proj))
	rel := &db.Release{ProjectID: proj.ID, Version: "1.0.0", VersionNum: 1000000}
	require.NoError(t, d.CreateRelease(ctx, rel))
	require.NoError(t, d.PublishRelease(ctx, rel.ID))
	key, size, err := store.Put(ctx, strings.NewReader("hello-binary"))
	require.NoError(t, err)
	require.NoError(t, d.CreateArtifact(ctx, &db.Artifact{
		ReleaseID: rel.ID, OS: db.OSLinux, Arch: db.ArchAMD64,
		Kind: db.KindBinary, StorageKey: key, Size: size, SHA256: key,
	}))
	req := httptest.NewRequest("GET", "/file?arch=amd64&fmt="+format+"&os=linux&project=myapp&v=1.0.0", nil)
	return h, withProject(req, proj)
}

// An error response describes no artifact. A cache must not keep it for the
// URL, and a client must not read it under the coding of the body that failed.
func TestServeErrorCarriesNoArtifactHeaders(t *testing.T) {
	t.Serial("it registers a format in the package registry")
	RegisterFmt(&failingFmt{name: "test-fails-early"})
	h, req := failingRequest(t, "test-fails-early")
	rec := httptest.NewRecorder()
	h.Serve(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code, "a failure to generate is not an absence")
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	assert.Empty(t, rec.Header().Get("ETag"))
	assert.Empty(t, rec.Header().Get("Content-Encoding"))
	assert.Empty(t, rec.Header().Get("Content-Disposition"))
}

// absentFmt is a format whose answer is that the thing does not exist.
type absentFmt struct{}

func (absentFmt) Name() string { return "test-absent" }

func (absentFmt) Serve(http.ResponseWriter, *http.Request, ServeContext) error {
	return fmt.Errorf("no debug symbols: %w", errNotThere)
}

func TestServeAbsenceIsNotFound(t *testing.T) {
	t.Serial("it registers a format in the package registry")
	RegisterFmt(absentFmt{})
	h, req := failingRequest(t, "test-absent")
	rec := httptest.NewRecorder()
	h.Serve(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
}

// failingRepackager fails before it writes a byte, like a deb whose data member cannot be built.
type failingRepackager struct{}

func (failingRepackager) Format() repackage.Format    { return "test-repackage-fails" }
func (failingRepackager) Applicable(db.Artifact) bool { return true }
func (failingRepackager) Repackage(context.Context, repackage.Input) (*repackage.Output, error) {
	return nil, errors.New("write data: no space left on device")
}

func TestServeGenerationFailureIsLoggedServerError(t *testing.T) {
	t.Serial("it registers a format and swaps the default logger")
	repackage.Register(failingRepackager{})
	RegisterRepackageFmt("test-repackage-fails")
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	h, req := failingRequest(t, "test-repackage-fails")
	rec := httptest.NewRecorder()
	h.Serve(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	assert.NotContains(t, rec.Body.String(), "not found")
	line := logs.String()
	assert.Contains(t, line, "level=ERROR")
	assert.Contains(t, line, "project=myapp")
	assert.Contains(t, line, "version=1.0.0")
	assert.Contains(t, line, "format=test-repackage-fails")
	assert.Contains(t, line, "no space left on device")
}

type lateFailingRepackager struct{}

func (lateFailingRepackager) Format() repackage.Format    { return "test-repackage-stream-fails" }
func (lateFailingRepackager) Applicable(db.Artifact) bool { return true }
func (lateFailingRepackager) Repackage(context.Context, repackage.Input) (*repackage.Output, error) {
	pr, pw := io.Pipe()
	pw.CloseWithError(errors.New("compress: disk full"))
	return &repackage.Output{Reader: pr, Filename: "x.bin", Size: repackage.SizeUnknown}, nil
}

func TestServeStreamFailureBeforeFirstByteIsServerError(t *testing.T) {
	t.Serial("it registers a format in the package registry")
	repackage.Register(lateFailingRepackager{})
	RegisterRepackageFmt("test-repackage-stream-fails")
	h, req := failingRequest(t, "test-repackage-stream-fails")
	rec := httptest.NewRecorder()
	h.Serve(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Empty(t, rec.Header().Get("Content-Disposition"))
}

// A body that failed after its first byte cannot be finished or replaced. The
// handler aborts the connection, which is the signal the client can see.
func TestServeAbortsAResponseThatFailedAfterTheBodyStarted(t *testing.T) {
	t.Serial("it registers a format in the package registry")
	RegisterFmt(&failingFmt{name: "test-fails-late", started: true})
	h, req := failingRequest(t, "test-fails-late")
	rec := httptest.NewRecorder()

	assert.PanicsWithValue(t, http.ErrAbortHandler, func() { h.Serve(rec, req) })
	assert.Equal(t, "half of a body", rec.Body.String(), "nothing is written after the failure")
}
