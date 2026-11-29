package static

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/pack"
	"github.com/wow-look-at-my/buildhost/internal/recompress"
	"github.com/wow-look-at-my/buildhost/internal/storage"
)

type rawFixture struct {
	store    storage.Storage
	artifact db.Artifact
	tmp      string
	upload   []byte
}

func newRawFixture(t *testing.T, upload []byte) *rawFixture {
	t.Helper()
	return newRawFixtureIn(t, upload, true)
}

// newRawFixtureIn stores the upload with the store's zstd compression on or off.
func newRawFixtureIn(t *testing.T, upload []byte, compress bool) *rawFixture {
	t.Helper()
	store, err := storage.NewFilesystem(t.TempDir(), compress)
	require.NoError(t, err)
	key, size, err := store.Put(context.Background(), bytes.NewReader(upload))
	require.NoError(t, err)
	return &rawFixture{
		store:    store,
		tmp:      t.TempDir(),
		upload:   upload,
		artifact: db.Artifact{StorageKey: key, Size: size, SHA256: key, Kind: db.KindBinary},
	}
}

func (f *rawFixture) get(t *testing.T, shaper *Shaper, accept, query, ip string) *httptest.ResponseRecorder {
	t.Helper()
	ctx := ServeContext{
		Project:  db.Project{Name: "fixture"},
		Artifact: f.artifact,
		Store:    f.store,
		TmpDir:   f.tmp,
		Shaper:   shaper,
	}
	req := httptest.NewRequest("GET", "/file?fmt=raw"+query, nil)
	if accept != "" {
		req.Header.Set("Accept-Encoding", accept)
	}
	if ip != "" {
		req.Header.Set("X-Forwarded-For", ip)
	}
	rec := httptest.NewRecorder()
	format := &rawFmt{}
	require.NoError(t, format.Serve(rec, req, ctx), "serve")
	return rec
}

func decodeZstd(t *testing.T, data []byte) []byte {
	t.Helper()
	r, err := zstd.NewReader(bytes.NewReader(data))
	require.NoError(t, err, "zstd reader")
	defer r.Close()
	out, err := io.ReadAll(r)
	require.NoError(t, err, "zstd decode")
	return out
}

func decodeBrotli(t *testing.T, body []byte) []byte {
	t.Helper()
	out, err := io.ReadAll(brotli.NewReader(bytes.NewReader(body)))
	require.NoError(t, err, "brotli decode")
	return out
}

func decodeGzip(t *testing.T, body []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(body))
	require.NoError(t, err, "gzip decode")
	defer zr.Close()
	out, err := io.ReadAll(zr)
	require.NoError(t, err, "gzip read")
	return out
}

// buildELFFixture compiles a real Linux executable to strip and pack.
func buildELFFixture(t *testing.T) []byte {
	t.Helper()
	return buildELFFixtureSaying(t, "packed-fixture")
}

// buildELFFixtureSaying compiles an executable that prints line. A different
// line is a different artifact.
func buildELFFixtureSaying(t *testing.T, line string) []byte {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(src, []byte(
		"package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\""+line+"\") }\n"), 0o644))
	out := filepath.Join(dir, "fixture")
	cmd := exec.Command("go", "build", "-o", out, src)
	env := make([]string, 0, len(os.Environ())+3)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GOFLAGS=") {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot build an ELF fixture (no go toolchain?): %s: %s", err, b)
	}
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	return data
}

func testPacker(t *testing.T) *pack.Packer { return pack.New(t.TempDir()) }

// requireUPX skips a packing assertion when the host has no packer. Packing is
// optional: without upx the download is served stripped.
func requireUPX(t *testing.T) {
	t.Helper()
	if !pack.New(t.TempDir()).Available() {
		t.Skip("no upx executable: the download is served stripped")
	}
}

// The identity download is the stripped, packed binary: smaller than the
// upload, still an ELF, and the packer's signature is on it.
func TestRawIdentityIsPacked(t *testing.T) {
	t.Serial()
	requireUPX(t)
	f := newRawFixture(t, buildELFFixture(t))
	sh := newTestShaper(t)

	rec := f.get(t, sh, "", "", "")
	assert.Empty(t, rec.Header().Get("Content-Encoding"))
	assert.Equal(t, "Accept-Encoding", rec.Header().Get("Vary"))
	assert.Equal(t, "available", rec.Header().Get("X-Debug-Symbols"))

	body := rec.Body.Bytes()
	assert.Less(t, len(body), len(f.upload), "the identity download must be smaller than the upload")
	assert.True(t, bytes.HasPrefix(body, []byte{0x7f, 'E', 'L', 'F'}), "the served file must remain an ELF")
	assert.True(t, bytes.Contains(body, []byte("UPX!")), "the served file must be UPX-packed")

	again := f.get(t, sh, "", "", "")
	assert.Equal(t, body, again.Body.Bytes(), "an immutable URL must serve identical bytes")
}

// A host without a packer serves the stripped binary: complete, smaller than
// the upload and identical on a repeat.
func TestRawWithoutAPackerIsStillComplete(t *testing.T) {
	t.Serial()
	t.Setenv("PATH", t.TempDir())
	t.Setenv(pack.EnvOverride, "")
	f := newRawFixture(t, buildELFFixture(t))
	sh := newTestShaper(t)

	rec := f.get(t, sh, "", "", "")
	requireStatus(t, rec)
	body := rec.Body.Bytes()
	assert.True(t, bytes.HasPrefix(body, []byte{0x7f, 'E', 'L', 'F'}))
	assert.Less(t, len(body), len(f.upload), "the stripped download must still be smaller")
	assert.NotContains(t, string(body), "UPX!", "packing must not have run")

	again := f.get(t, sh, "", "", "")
	assert.Equal(t, body, again.Body.Bytes())
}

// br and gzip decode to the same payload, and that payload is the packed
// binary rather than the raw upload.
func TestRawBrotliAndGzipDecodeIdentically(t *testing.T) {
	t.Serial()
	f := newRawFixture(t, buildELFFixture(t))
	sh := newTestShaper(t)

	identity := f.get(t, sh, "", "", "").Body.Bytes()

	br := f.get(t, sh, "br", "", "")
	assert.Equal(t, "br", br.Header().Get("Content-Encoding"))
	assert.Equal(t, "Accept-Encoding", br.Header().Get("Vary"))
	brotliBody := decodeBrotli(t, br.Body.Bytes())
	assert.Equal(t, identity, brotliBody, "brotli must decode to the served payload")

	gz := f.get(t, sh, "gzip", "", "")
	assert.Equal(t, "gzip", gz.Header().Get("Content-Encoding"))
	assert.Equal(t, brotliBody, decodeGzip(t, gz.Body.Bytes()), "gzip and brotli must decode identically")
}

// A cache in front of the server keeps one object for a URL and serves it to
// every client. So a zstd client of an ELF gets the same stripped, packed
// program as every other client, and never the stored upload.
func TestRawZstdOfAnExecutableDecodesToTheServedPayload(t *testing.T) {
	t.Serial()
	f := newRawFixture(t, buildELFFixture(t))
	sh := newTestShaper(t)

	identity := f.get(t, sh, "", "", "").Body.Bytes()
	require.NotEqual(t, f.upload, identity, "the fixture must be a transformed download")

	rec := f.get(t, sh, "zstd, br, gzip", "", "")
	assert.Equal(t, "zstd", rec.Header().Get("Content-Encoding"))
	assert.Equal(t, identity, decodeZstd(t, rec.Body.Bytes()), "zstd must decode to the bytes identity serves")
}

// An upload that is its own payload passes the stored zstd stream through:
// no work, and a known length.
func TestRawZstdPassesAPlainUploadThrough(t *testing.T) {
	t.Serial()
	upload := bytes.Repeat([]byte("a plain data file, not a program\n"), 2048)
	f := newRawFixture(t, upload)
	sh := newTestShaper(t)

	rec := f.get(t, sh, "zstd, br, gzip", "", "")
	assert.Equal(t, "zstd", rec.Header().Get("Content-Encoding"))
	assert.Equal(t, strconv.Itoa(rec.Body.Len()), rec.Header().Get("Content-Length"))
	assert.Equal(t, upload, decodeZstd(t, rec.Body.Bytes()))
	assert.Empty(t, cacheFiles(t, sh.Cache.Dir()), "a passthrough makes no cache entry")
}

// A blob the store keeps uncompressed has no zstd stream to pass through. A
// zstd client must then get a real zstd body, and never the plain bytes under
// a zstd header.
func TestRawZstdOfAnUncompressedBlobIsRealZstd(t *testing.T) {
	t.Serial()
	upload := bytes.Repeat([]byte("stored with compression off\n"), 2048)
	f := newRawFixtureIn(t, upload, false)
	sh := newTestShaper(t)

	for range 2 {
		rec := f.get(t, sh, "zstd", "", "")
		require.Equal(t, "zstd", rec.Header().Get("Content-Encoding"))
		assert.NotEqual(t, upload, rec.Body.Bytes(), "the body must not be the plain upload")
		assert.Equal(t, upload, decodeZstd(t, rec.Body.Bytes()))
	}
	assert.Len(t, cacheFiles(t, sh.Cache.Dir()), 1, "the generated variant is cached once")

	plain := f.get(t, sh, "", "", "")
	assert.Empty(t, plain.Header().Get("Content-Encoding"))
	assert.Equal(t, upload, plain.Body.Bytes())
}

// A cached variant answers every client, and the second request rewrites
// nothing.
func TestRawCacheServesRepeatsWithoutRewriting(t *testing.T) {
	t.Serial()
	f := newRawFixture(t, buildELFFixture(t))
	sh := newTestShaper(t)
	cache := sh.Cache

	first := f.get(t, sh, "br", "", "")
	requireStatus(t, first)
	assert.Equal(t, "br", first.Header().Get("Content-Encoding"))

	entries := cacheFiles(t, sh.Cache.Dir())
	require.Len(t, entries, 2, "want the payload and its brotli variant")
	stamps := map[string]time.Time{}
	for _, name := range entries {
		info, err := os.Stat(filepath.Join(cache.Dir(), name))
		require.NoError(t, err)
		stamps[name] = info.ModTime()
	}

	time.Sleep(10 * time.Millisecond)
	second := f.get(t, sh, "br", "", "")
	assert.Equal(t, first.Body.String(), second.Body.String())
	assert.Equal(t, strconv.Itoa(second.Body.Len()), second.Header().Get("Content-Length"), "a hit has a known length")
	assert.ElementsMatch(t, entries, cacheFiles(t, sh.Cache.Dir()), "a hit must not add an entry")
	for _, name := range entries {
		info, err := os.Stat(filepath.Join(cache.Dir(), name))
		require.NoError(t, err)
		assert.Equal(t, stamps[name], info.ModTime(), "a hit must not rewrite the entry")
	}
}

// The allowance is per IP and covers a pack and a compression alike. A denied
// compression is still a complete download, uncoded, with a known length.
func TestRawThrottleFallsBackToIdentity(t *testing.T) {
	t.Serial()
	f := newRawFixture(t, buildELFFixture(t))
	sh := newTestShaper(t)
	sh.Throttle = recompress.NewLimiter(recompress.LimiterConfig{
		PerIP: 2, Window: time.Minute, LoadCeiling: 1,
	}, func() float64 { return 0 })

	first := f.get(t, sh, "br", "", "203.0.113.9")
	requireStatus(t, first)
	assert.Equal(t, "br", first.Header().Get("Content-Encoding"), "one pack and one compression fit the allowance")
	payload := decodeBrotli(t, first.Body.Bytes())

	second := f.get(t, sh, "gzip", "", "203.0.113.9")
	requireStatus(t, second)
	assert.Empty(t, second.Header().Get("Content-Encoding"), "the allowance is spent")
	assert.Equal(t, payload, second.Body.Bytes(), "the fallback is the same payload, uncoded")
	assert.Equal(t, strconv.Itoa(second.Body.Len()), second.Header().Get("Content-Length"))
	assert.NotContains(t, second.Header().Get("Cache-Control"), "no-store", "the payload itself is the same bytes")

	again := f.get(t, sh, "br", "", "203.0.113.9")
	assert.Equal(t, "br", again.Header().Get("Content-Encoding"), "a cached variant costs no allowance")

	other := f.get(t, sh, "gzip", "", "203.0.113.10")
	requireStatus(t, other)
	assert.Equal(t, "gzip", other.Header().Get("Content-Encoding"), "another client still compresses")
}

// A machine over its load ceiling starts no pack and no compression. Every
// download is still a complete program: the stripped binary, which no cache
// may keep in place of the packed one.
func TestRawLoadCeilingStopsPackingAndRecompression(t *testing.T) {
	t.Serial()
	f := newRawFixture(t, buildELFFixture(t))
	counting := &scriptedPacker{}
	sh := newTestShaper(t)
	sh.Pack = counting
	sh.Throttle = recompress.NewLimiter(recompress.LimiterConfig{
		PerIP: 100, Window: time.Minute, LoadCeiling: 1,
	}, func() float64 { return 4 })

	for _, accept := range []string{"", "br", "gzip", "zstd"} {
		rec := f.get(t, sh, accept, "", "203.0.113.9")
		requireStatus(t, rec)
		assert.Empty(t, rec.Header().Get("Content-Encoding"))
		assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		body := rec.Body.Bytes()
		assert.True(t, bytes.HasPrefix(body, []byte{0x7f, 'E', 'L', 'F'}))
		assert.Less(t, len(body), len(f.upload), "the stand-in is the stripped binary")
		assert.Equal(t, strconv.Itoa(len(body)), rec.Header().Get("Content-Length"))
	}
	assert.Zero(t, counting.count(), "no pack starts over the ceiling")
	assert.Empty(t, cacheFiles(t, sh.Cache.Dir()), "a stand-in is never cached")
}

// An APE is its own payload. The packer never sees it, so no request copies
// the whole file to scratch, and a zstd client gets the stored stream.
func TestRawAPEIsServedAsUploaded(t *testing.T) {
	t.Serial()
	ape := append([]byte("MZqFpD"), bytes.Repeat([]byte{0x90}, 8192)...)
	f := newRawFixture(t, ape)
	counting := &scriptedPacker{}
	sh := newTestShaper(t)
	sh.Pack = counting

	first := f.get(t, sh, "", "", "")
	second := f.get(t, sh, "", "", "")
	assert.Equal(t, ape, first.Body.Bytes(), "an APE is served byte for byte")
	assert.Equal(t, first.Body.Bytes(), second.Body.Bytes())
	assert.Equal(t, "unavailable", first.Header().Get("X-Debug-Symbols"))

	z := f.get(t, sh, "zstd", "", "")
	assert.Equal(t, "zstd", z.Header().Get("Content-Encoding"))
	assert.Equal(t, ape, decodeZstd(t, z.Body.Bytes()))

	assert.Zero(t, counting.count(), "the packer is never asked")
	scratch, err := os.ReadDir(f.tmp)
	require.NoError(t, err)
	assert.Empty(t, scratch, "no request writes the APE to scratch")
}

func TestRawDebugReturnsTheUpload(t *testing.T) {
	t.Serial()
	f := newRawFixture(t, buildELFFixture(t))
	sh := newTestShaper(t)

	rec := f.get(t, sh, "", "&debug=1", "")
	requireStatus(t, rec)
	assert.Equal(t, f.upload, rec.Body.Bytes())
}

func TestNegotiate(t *testing.T) {
	t.Serial()
	assert.Equal(t, codingZstd, Negotiate("zstd, br, gzip"))
	assert.Equal(t, codingBr, Negotiate("gzip, deflate, br"))
	assert.Equal(t, codingGzip, Negotiate("gzip, deflate"))
	assert.Equal(t, codingIdentity, Negotiate(""))
	assert.Equal(t, codingIdentity, Negotiate("identity"))
	assert.Equal(t, codingIdentity, Negotiate("*"), "a wildcard does not name an encoding")
	assert.Equal(t, codingGzip, Negotiate("br;q=0, gzip"))
	assert.Equal(t, codingIdentity, Negotiate("br;q=0"))
}


func requireStatus(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
}

func cacheFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Type().IsRegular() {
			names = append(names, e.Name())
		}
	}
	return names
}
