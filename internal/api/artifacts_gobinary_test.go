package api

import (
	"context"
	"encoding/binary"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// goBinary is a fake Go binary: a container magic, padding, and a Go build
// info header with an inline version string.
func goBinary(magic, version string) string {
	h := make([]byte, 32)
	copy(h, "\xff Go buildinf:")
	h[14] = 8
	h[15] = 0x2
	h = binary.AppendUvarint(h, uint64(len(version)))
	h = append(h, version...)
	h = binary.AppendUvarint(h, 0)
	return magic + strings.Repeat("\x00", 700) + string(h) + strings.Repeat("\x00", 300)
}

const (
	stockGoELF = "\x7fELF\x02\x01\x01"
	forkGo     = "go1.27.0-cosmo.r999"
	stockGo    = "go1.24.2"
)

func artifactCount(t *testing.T, h *Handler, releaseID int64) int {
	t.Helper()
	rows, err := h.DB.ListArtifactsWithPlatforms(context.Background(), releaseID)
	require.NoError(t, err)
	return len(rows)
}

func TestUploadGoBinary_StockGoRefused(t *testing.T) {
	t.Serial()
	h, proj, rel := setupUploadTest(t, "stockgo")

	rec := doUpload(t, h, proj, "linux", "amd64", "", goBinary(stockGoELF, stockGo))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	msg := decodeError(t, rec)
	assert.Contains(t, msg, "Go binary not built by go-toolchain")
	assert.Contains(t, msg, stockGo)
	assert.Contains(t, msg, "approve project stockgo for platform lock-in on the admin dashboard")
	assert.Zero(t, artifactCount(t, h, rel.ID), "a refused upload records no artifact")

	rec = doAPEUpload(t, h, proj, "?platforms=linux/amd64", goBinary(stockGoELF, stockGo), nil)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Zero(t, artifactCount(t, h, rel.ID))
}

func TestUploadGoBinary_ForkNonAPERefused(t *testing.T) {
	t.Serial()
	h, proj, rel := setupUploadTest(t, "forkelf")

	rec := doUpload(t, h, proj, "linux", "amd64", "", goBinary(stockGoELF, forkGo))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, decodeError(t, rec), forkGo)
	assert.Zero(t, artifactCount(t, h, rel.ID))
}

func TestUploadGoBinary_UnreadableVersionRefused(t *testing.T) {
	t.Serial()
	h, proj, rel := setupUploadTest(t, "oldgo")

	old := "MZqFpD" + strings.Repeat("\x00", 700) + "\xff Go buildinf:\x08\x00" + strings.Repeat("\x00", 64)
	rec := doUpload(t, h, proj, "linux", "amd64", "", old)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, decodeError(t, rec), "Go version unreadable")
	assert.Zero(t, artifactCount(t, h, rel.ID))
}

func TestUploadGoBinary_ToolchainBuildsAccepted(t *testing.T) {
	t.Serial()
	h, proj, rel := setupUploadTest(t, "forkape")

	rec := doAPEUpload(t, h, proj, "?platforms="+apePlatformSpec, goBinary("MZqFpD", forkGo), nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = doUpload(t, h, proj, "wasm", "wasip1", "", goBinary("\x00asm\x01\x00\x00\x00", forkGo))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = doUpload(t, h, proj, "linux", "arm64", "", "not a go binary")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, 3, artifactCount(t, h, rel.ID))
}

func TestUploadGoBinary_ApprovedProjectAccepted(t *testing.T) {
	t.Serial()
	h, proj, rel := setupUploadTest(t, "lockedin")
	require.NoError(t, h.DB.SetPlatformLockIn(context.Background(), proj.ID, true))

	rec := doUpload(t, h, proj, "linux", "amd64", "", goBinary(stockGoELF, stockGo))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, 1, artifactCount(t, h, rel.ID))
}

// A hash-reference upload reads the stored blob, so the rule holds there too.
func TestUploadGoBinary_HashReference(t *testing.T) {
	t.Serial()
	h, proj, rel := setupUploadTest(t, "hashgo")
	ctx := context.Background()

	require.NoError(t, h.DB.SetPlatformLockIn(ctx, proj.ID, true))
	first := doUpload(t, h, proj, "linux", "amd64", "", goBinary(stockGoELF, stockGo))
	require.Equal(t, http.StatusCreated, first.Code, first.Body.String())
	sum := decodeArtifact(t, first).SHA256

	require.NoError(t, h.DB.SetPlatformLockIn(ctx, proj.ID, false))
	rec := doUpload(t, h, proj, "linux", "arm64", "?upload_sha256="+sum, "")
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, decodeError(t, rec), stockGo)
	assert.Equal(t, 1, artifactCount(t, h, rel.ID))

	rec = doAPEUpload(t, h, proj, "?platforms=darwin/arm64&upload_sha256="+sum, "", nil)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Equal(t, 1, artifactCount(t, h, rel.ID))

	require.NoError(t, h.DB.SetPlatformLockIn(ctx, proj.ID, true))
	rec = doUpload(t, h, proj, "linux", "arm64", "?upload_sha256="+sum, "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, 2, artifactCount(t, h, rel.ID))
}

func TestUploadGoBinary_HashReferenceToolchainBuild(t *testing.T) {
	t.Serial()
	h, proj, rel := setupUploadTest(t, "hashfork")

	first := doAPEUpload(t, h, proj, "?platforms=linux/amd64", goBinary("MZqFpD", forkGo), nil)
	require.Equal(t, http.StatusCreated, first.Code, first.Body.String())
	sum := decodeArtifact(t, first).SHA256

	rec := doAPEUpload(t, h, proj, "?platforms=darwin/arm64&upload_sha256="+sum, "", nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, 2, artifactCount(t, h, rel.ID))
}
