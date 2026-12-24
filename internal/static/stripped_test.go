package static

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/repackage"
)

func (f *rawFixture) getStripped(t *testing.T, shaper *Shaper, accept string) *httptest.ResponseRecorder {
	t.Helper()
	return f.getStrippedQuery(t, shaper, "fmt=stripped", accept)
}

func (f *rawFixture) getStrippedQuery(t *testing.T, shaper *Shaper, rawQuery, accept string) *httptest.ResponseRecorder {
	t.Helper()
	ctx := ServeContext{
		Project:  db.Project{Name: "ns/fixture"},
		Artifact: f.artifact,
		Store:    f.store,
		TmpDir:   f.tmp,
		Shaper:   shaper,
	}
	req := httptest.NewRequest("GET", "/file?"+rawQuery, nil)
	if accept != "" {
		req.Header.Set("Accept-Encoding", accept)
	}
	rec := httptest.NewRecorder()
	require.NoError(t, (&strippedFmt{}).Serve(rec, req, ctx), "serve")
	return rec
}

// packageBytes reads the bytes every package format carries for the artifact.
func (f *rawFixture) packageBytes(t *testing.T) []byte {
	t.Helper()
	rc, _, err := repackage.OpenArtifactStream(context.Background(), f.store, f.artifact, f.tmp)
	require.NoError(t, err)
	defer rc.Close()
	data, err := io.ReadAll(rc)
	require.NoError(t, err)
	return data
}

// A checksum names this download, so its bytes are fixed: the stripped ELF,
// and never the packed one the raw format serves.
func TestStrippedELFIsStrippedAndNeverPacked(t *testing.T) {
	t.Serial()
	f := newRawFixture(t, buildELFFixture(t))
	sh := newTestShaper(t)

	rec := f.getStripped(t, sh, "")
	assert.Empty(t, rec.Header().Get("Content-Encoding"))
	assert.Equal(t, "Accept-Encoding", rec.Header().Get("Vary"))
	assert.Equal(t, strconv.Itoa(rec.Body.Len()), rec.Header().Get("Content-Length"))
	assert.Equal(t, `attachment; filename="ns/fixture"`, rec.Header().Get("Content-Disposition"))

	body := rec.Body.Bytes()
	assert.Equal(t, f.packageBytes(t), body, "the download is the binary a package carries")
	assert.True(t, bytes.HasPrefix(body, []byte("\x7fELF")))
	assert.Less(t, len(body), len(f.upload), "the fixture must lose its debug sections")
	assert.NotContains(t, string(body), "UPX!")

	assert.Equal(t, body, f.getStripped(t, sh, "").Body.Bytes(), "a repeat serves the same bytes")
}

// Every coding of the URL decodes to the bytes identity serves.
func TestStrippedEveryCodingDecodesToTheSameBytes(t *testing.T) {
	t.Serial()
	f := newRawFixture(t, buildELFFixture(t))
	sh := newTestShaper(t)
	identity := f.getStripped(t, sh, "").Body.Bytes()

	for _, enc := range []coding{codingZstd, codingBr, codingGzip} {
		for _, pass := range []string{"generated", "cached"} {
			rec := f.getStripped(t, sh, string(enc))
			require.Equal(t, string(enc), rec.Header().Get("Content-Encoding"), pass)
			decoded, err := decodeAll(enc, rec.Body.Bytes())
			require.NoError(t, err, pass)
			assert.Equal(t, identity, decoded, "%s, %s", enc, pass)
			assert.Less(t, rec.Body.Len(), len(identity), "%s must be smaller on the wire", enc)
		}
	}
	assert.Len(t, cacheFiles(t, sh.Cache.Dir()), 3, "one cached variant per coding")
}

// The raw format keeps the packed binary under the same storage key. A coded
// variant of one format must never answer the other.
func TestStrippedAndRawDoNotShareCachedVariants(t *testing.T) {
	t.Serial()
	requireUPX(t)
	f := newRawFixture(t, buildELFFixture(t))
	sh := newTestShaper(t)

	packed := f.get(t, sh, "", "", "").Body.Bytes()
	rawGzip := decodeGzip(t, f.get(t, sh, "gzip", "", "").Body.Bytes())
	require.Equal(t, packed, rawGzip)

	stripped := f.getStripped(t, sh, "").Body.Bytes()
	require.NotEqual(t, packed, stripped)
	assert.Equal(t, stripped, decodeGzip(t, f.getStripped(t, sh, "gzip").Body.Bytes()))
	assert.Equal(t, packed, decodeGzip(t, f.get(t, sh, "gzip", "", "").Body.Bytes()))
}

// An upload that strip leaves alone is its own download. A zstd client gets
// the stored stream with no work.
func TestStrippedPassesAPlainUploadThrough(t *testing.T) {
	t.Serial()
	upload := bytes.Repeat([]byte("MZqFpD='an ape, which is not an ELF'\n"), 2048)
	f := newRawFixture(t, upload)
	sh := newTestShaper(t)

	assert.Equal(t, upload, f.getStripped(t, sh, "").Body.Bytes())

	rec := f.getStripped(t, sh, "zstd, gzip")
	assert.Equal(t, "zstd", rec.Header().Get("Content-Encoding"))
	assert.Equal(t, strconv.Itoa(rec.Body.Len()), rec.Header().Get("Content-Length"))
	assert.Equal(t, upload, decodeZstd(t, rec.Body.Bytes()))
	assert.Empty(t, cacheFiles(t, sh.Cache.Dir()), "a passthrough makes no cache entry")

	gz := f.getStripped(t, sh, "gzip")
	assert.Equal(t, "gzip", gz.Header().Get("Content-Encoding"))
	assert.Equal(t, upload, decodeGzip(t, gz.Body.Bytes()))
}

// A URL that names a coding answers with that coding even when the client
// accepts another, so the CDN's one object. This is for the URL is fixed.
func TestStrippedNamedCodingWins(t *testing.T) {
	t.Serial()
	f := newRawFixture(t, buildELFFixture(t))
	sh := newTestShaper(t)
	want := f.packageBytes(t)

	gz := f.getStrippedQuery(t, sh, "coding=gzip&fmt=stripped", "zstd, gzip")
	assert.Equal(t, "gzip", gz.Header().Get("Content-Encoding"))
	assert.Equal(t, want, decodeGzip(t, gz.Body.Bytes()))

	zs := f.getStrippedQuery(t, sh, "coding=zstd&fmt=stripped", "gzip, zstd")
	assert.Equal(t, "zstd", zs.Header().Get("Content-Encoding"))
	assert.Equal(t, want, decodeZstd(t, zs.Body.Bytes()))
}

// A client that cannot take the URL's named coding gets the uncoded bytes,
// and no shared cache may keep them for that URL.
func TestStrippedNamedCodingUncodedFallbackIsNotCached(t *testing.T) {
	t.Serial()
	f := newRawFixture(t, buildELFFixture(t))
	sh := newTestShaper(t)

	rec := f.getStrippedQuery(t, sh, "coding=gzip&fmt=stripped", "identity")
	assert.Empty(t, rec.Header().Get("Content-Encoding"))
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
}

// The entity tag names the coding, so a tag of one coding never answers
// another.
func TestServe_StrippedFormat_EntityTagFollowsTheCoding(t *testing.T) {
	t.Serial()
	h, d, store := setupIntegration(t)
	ctx := context.Background()

	proj := &db.Project{Name: "myapp", Versioning: db.VersioningSemver}
	require.NoError(t, d.CreateProject(ctx, proj))
	rel := &db.Release{ProjectID: proj.ID, Version: "1.0.0", VersionNum: 1000000}
	require.NoError(t, d.CreateRelease(ctx, rel))
	require.NoError(t, d.PublishRelease(ctx, rel.ID))
	upload := strings.Repeat("a binary that compresses well\n", 512)
	key, size, err := store.Put(ctx, strings.NewReader(upload))
	require.NoError(t, err)
	require.NoError(t, d.CreateArtifact(ctx, &db.Artifact{
		ReleaseID: rel.ID, OS: db.OSLinux, Arch: db.ArchAMD64,
		Kind: db.KindBinary, StorageKey: key, Size: size, SHA256: key,
	}))

	get := func(accept, match string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/file?arch=amd64&fmt=stripped&os=linux&project=myapp&v=1.0.0", nil)
		req = withProject(req, proj)
		if accept != "" {
			req.Header.Set("Accept-Encoding", accept)
		}
		if match != "" {
			req.Header.Set("If-None-Match", match)
		}
		rec := httptest.NewRecorder()
		h.Serve(rec, req)
		return rec
	}

	plain := get("", "")
	require.Equal(t, http.StatusOK, plain.Code)
	assert.Equal(t, upload, plain.Body.String())
	assert.Equal(t, "Accept-Encoding", plain.Header().Get("Vary"))

	gz := get("gzip", "")
	require.Equal(t, http.StatusOK, gz.Code)
	assert.Equal(t, "gzip", gz.Header().Get("Content-Encoding"))
	assert.Equal(t, upload, string(decodeGzip(t, gz.Body.Bytes())))

	plainTag, gzipTag := plain.Header().Get("ETag"), gz.Header().Get("ETag")
	require.NotEmpty(t, plainTag)
	assert.NotEqual(t, plainTag, gzipTag)

	assert.Equal(t, http.StatusNotModified, get("gzip", gzipTag).Code)
	assert.Equal(t, http.StatusNotModified, get("", plainTag).Code)
	assert.Equal(t, http.StatusOK, get("", gzipTag).Code, "a gzip tag does not name the identity body")
}
