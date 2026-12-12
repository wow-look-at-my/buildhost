package static

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/pack"
	"github.com/wow-look-at-my/buildhost/internal/recompress"
)

// newTestShaper is a shaper with a cache and the host's packer.
func newTestShaper(t *testing.T) *Shaper {
	t.Helper()
	cache, err := recompress.NewCache(t.TempDir(), 64<<20, 64, time.Hour)
	require.NoError(t, err)
	return &Shaper{Cache: cache, Pack: testPacker(t)}
}

// scriptedPacker is a packer a test controls. It writes a fixed body, waits
// for release when one is set, and answers with err.
type scriptedPacker struct {
	mu      sync.Mutex
	calls   int
	err     error
	release chan struct{}
	started chan struct{}
}

var scriptedBody = []byte("\x7fELF scripted packed body")

func (p *scriptedPacker) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *scriptedPacker) Pack(ctx context.Context, _, dst string) (bool, error) {
	p.mu.Lock()
	p.calls++
	err, release, started := p.err, p.release, p.started
	p.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	if err != nil {
		return false, err
	}
	return true, os.WriteFile(dst, scriptedBody, 0o600)
}

func (p *scriptedPacker) setErr(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.err = err
}

// waitForIdle waits until no pack is in flight.
func waitForIdle(t *testing.T, sh *Shaper) {
	t.Helper()
	require.Eventually(t, func() bool {
		sh.mu.Lock()
		defer sh.mu.Unlock()
		return len(sh.jobs) == 0
	}, 10*time.Second, 5*time.Millisecond)
}

// Every download that arrives while an artifact is packed shares one pack.
func TestRawConcurrentDownloadsShareOnePack(t *testing.T) {
	f := newRawFixture(t, buildELFFixture(t))
	packer := &scriptedPacker{release: make(chan struct{}), started: make(chan struct{}, 1)}
	sh := newTestShaper(t)
	sh.Pack = packer

	const clients = 8
	bodies := make([][]byte, clients)
	var wg sync.WaitGroup
	for i := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			bodies[i] = f.get(t, sh, "", "", "").Body.Bytes()
		}()
	}
	<-packer.started
	time.Sleep(50 * time.Millisecond)
	close(packer.release)
	wg.Wait()

	assert.Equal(t, 1, packer.count(), "one pack serves every client")
	for i, body := range bodies {
		assert.Equal(t, scriptedBody, body, "client %d", i)
	}
	again := f.get(t, sh, "", "", "")
	assert.Equal(t, scriptedBody, again.Body.Bytes())
	assert.Equal(t, 1, packer.count(), "a later download reads the cache")
}

// A pack that takes longer than the wait does not hold the download. The
// client gets the stripped binary, which no cache may keep, and the pack goes
// on for the next client.
func TestRawSlowPackServesTheStrippedBinaryUncached(t *testing.T) {
	f := newRawFixture(t, buildELFFixture(t))
	packer := &scriptedPacker{release: make(chan struct{})}
	sh := newTestShaper(t)
	sh.Pack = packer
	sh.Limits = func() PackLimits { return PackLimits{Wait: 20 * time.Millisecond, Timeout: time.Minute, Slots: 1} }

	start := time.Now()
	early := f.get(t, sh, "br", "", "")
	requireStatus(t, early)
	assert.Less(t, time.Since(start), 5*time.Second, "the download does not wait for the pack")
	assert.Equal(t, "no-store", early.Header().Get("Cache-Control"))
	assert.Empty(t, early.Header().Get("Content-Encoding"))
	body := early.Body.Bytes()
	assert.True(t, bytes.HasPrefix(body, []byte{0x7f, 'E', 'L', 'F'}))
	assert.NotEqual(t, scriptedBody, body)
	assert.Less(t, len(body), len(f.upload), "the stand-in is the stripped binary")
	assert.Equal(t, strconv.Itoa(len(body)), early.Header().Get("Content-Length"))

	close(packer.release)
	waitForIdle(t, sh)
	late := f.get(t, sh, "", "", "")
	assert.Equal(t, scriptedBody, late.Body.Bytes(), "the pack finished for the next client")
	assert.NotContains(t, late.Header().Get("Cache-Control"), "no-store")
	assert.NotEqual(t, early.Header().Get("ETag"), late.Header().Get("ETag"), "the stand-in has its own entity tag")
	assert.Equal(t, 1, packer.count())
}

// A pack that the timeout stops gave no answer. Nothing is cached, and the
// next download starts a new pack.
func TestRawPackTimeoutIsRetried(t *testing.T) {
	f := newRawFixture(t, buildELFFixture(t))
	packer := &scriptedPacker{release: make(chan struct{})}
	sh := newTestShaper(t)
	sh.Pack = packer
	// The timeout bounds a whole pack, and every pack strips the upload before the packer runs.
	sh.Limits = func() PackLimits { return PackLimits{Wait: 10 * time.Second, Timeout: 5 * time.Second, Slots: 1} }

	first := f.get(t, sh, "", "", "")
	requireStatus(t, first)
	assert.Equal(t, "no-store", first.Header().Get("Cache-Control"))
	assert.Empty(t, cacheFiles(t, sh.Cache.Dir()))
	waitForIdle(t, sh)

	close(packer.release)
	second := f.get(t, sh, "", "", "")
	assert.Equal(t, scriptedBody, second.Body.Bytes())
	assert.Equal(t, 2, packer.count(), "a stopped pack is tried again")
}

// A refusal is the packer's answer for the input. The stripped binary is then
// the payload of the URL: cached, the same on every download, and the packer
// is not asked again.
func TestRawPackRefusalMakesTheStrippedBinaryThePayload(t *testing.T) {
	f := newRawFixture(t, buildELFFixture(t))
	packer := &scriptedPacker{err: pack.ErrRefused}
	sh := newTestShaper(t)
	sh.Pack = packer

	first := f.get(t, sh, "", "", "")
	second := f.get(t, sh, "", "", "")
	requireStatus(t, first)
	assert.NotContains(t, first.Header().Get("Cache-Control"), "no-store")
	assert.True(t, bytes.HasPrefix(first.Body.Bytes(), []byte{0x7f, 'E', 'L', 'F'}))
	assert.Less(t, first.Body.Len(), len(f.upload))
	assert.Equal(t, first.Body.Bytes(), second.Body.Bytes())
	assert.Equal(t, first.Header().Get("ETag"), second.Header().Get("ETag"))
	assert.Equal(t, 1, packer.count(), "a refusal is not asked again")
}

// A packer failure that is no answer caches nothing. Each download is still a
// complete program, and a later pack can succeed.
func TestRawPackFailureIsNotCached(t *testing.T) {
	f := newRawFixture(t, buildELFFixture(t))
	packer := &scriptedPacker{err: errors.New("the scratch disk is full")}
	sh := newTestShaper(t)
	sh.Pack = packer

	failed := f.get(t, sh, "", "", "")
	requireStatus(t, failed)
	assert.Equal(t, "no-store", failed.Header().Get("Cache-Control"))
	assert.True(t, bytes.HasPrefix(failed.Body.Bytes(), []byte{0x7f, 'E', 'L', 'F'}))
	assert.Empty(t, cacheFiles(t, sh.Cache.Dir()))

	packer.setErr(nil)
	ok := f.get(t, sh, "", "", "")
	assert.Equal(t, scriptedBody, ok.Body.Bytes())
	assert.Equal(t, 2, packer.count())
}

// Zero slots turn packing off. The stripped binary is then the payload.
func TestRawPackingCanBeTurnedOff(t *testing.T) {
	f := newRawFixture(t, buildELFFixture(t))
	packer := &scriptedPacker{}
	sh := newTestShaper(t)
	sh.Pack = packer
	sh.Limits = func() PackLimits { return PackLimits{Wait: time.Second, Timeout: time.Minute, Slots: 0} }

	rec := f.get(t, sh, "", "", "")
	requireStatus(t, rec)
	assert.NotContains(t, rec.Header().Get("Cache-Control"), "no-store")
	assert.Less(t, rec.Body.Len(), len(f.upload))
	assert.Zero(t, packer.count())
}

// No more packs run at once than there are slots.
func TestRawPacksAreBoundedBySlots(t *testing.T) {
	packer := &scriptedPacker{release: make(chan struct{})}
	sh := newTestShaper(t)
	sh.Pack = packer
	sh.Limits = func() PackLimits { return PackLimits{Wait: 10 * time.Millisecond, Timeout: time.Minute, Slots: 1} }

	// Each artifact has its own bytes, so each is its own pack.
	for i := range 3 {
		f := newRawFixture(t, buildELFFixtureSaying(t, "slot-fixture-"+strconv.Itoa(i)))
		requireStatus(t, f.get(t, sh, "", "", ""))
	}
	require.Eventually(t, func() bool { return packer.count() == 1 }, 10*time.Second, 5*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, 1, packer.count(), "one slot runs one pack at a time")
	close(packer.release)
	waitForIdle(t, sh)
	assert.Equal(t, 3, packer.count(), "the packs that waited ran after it")
}

// failAfter yields its bytes and then fails.
type failAfter struct {
	data []byte
	err  error
}

func (r *failAfter) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func codedContext(t *testing.T, sh *Shaper) ServeContext {
	t.Helper()
	return ServeContext{
		Project:  db.Project{Name: "fixture"},
		Artifact: db.Artifact{StorageKey: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
		Shaper:   sh,
	}
}

// A source that fails after body bytes went out must not look like a complete
// download. The error tells the handler to abort the connection, the stream
// has no end marker, and nothing is cached.
func TestStreamCodedReportsAFailureAfterTheBodyStarted(t *testing.T) {
	sh := newTestShaper(t)
	ctx := codedContext(t, sh)
	boom := errors.New("the blob store failed")
	// Bytes that do not compress make each encoder write before the failure.
	data := make([]byte, 4<<20)
	_, _ = rand.NewChaCha8([32]byte{1}).Read(data)

	for _, enc := range []coding{codingGzip, codingBr, codingZstd} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/file", nil)
		key := recompress.Key(ctx.Artifact.StorageKey, pack.TransformVersion, string(enc), false)
		err := streamCoded(rec, req, ctx, enc, key, &failAfter{data: bytes.Clone(data), err: boom}, "")
		require.ErrorIs(t, err, errBodyStarted, "%s", enc)
		require.NotZero(t, rec.Body.Len(), "%s: the body started", enc)

		_, decodeErr := decodeAll(enc, rec.Body.Bytes())
		assert.Error(t, decodeErr, "%s: a short stream must not decode as complete", enc)
		_, _, hit := sh.Cache.Open(key)
		assert.False(t, hit, "%s: a failed variant is not cached", enc)
	}
	assert.Empty(t, cacheFiles(t, sh.Cache.Dir()))
}

// A failure before any byte leaves no coding header on the error response.
func TestStreamCodedBeforeTheBodyLeavesNoCodingHeader(t *testing.T) {
	sh := newTestShaper(t)
	ctx := codedContext(t, sh)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/file", nil)
	boom := errors.New("the blob store failed")

	err := streamCoded(rec, req, ctx, codingGzip, "k", &failAfter{err: boom}, "")
	require.ErrorIs(t, err, boom)
	assert.NotErrorIs(t, err, errBodyStarted)
	assert.Empty(t, rec.Header().Get("Content-Encoding"))
	assert.Zero(t, rec.Body.Len())
}

// A variant that does not fit in the cache still reaches the client whole.
func TestStreamCodedSurvivesACacheThatCannotHoldTheVariant(t *testing.T) {
	cache, err := recompress.NewCache(t.TempDir(), 64, 4, time.Hour)
	require.NoError(t, err)
	sh := &Shaper{Cache: cache}
	ctx := codedContext(t, sh)
	data := make([]byte, 1<<16)
	_, _ = rand.NewChaCha8([32]byte{2}).Read(data)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/file", nil)

	require.NoError(t, streamCoded(rec, req, ctx, codingGzip, "k", bytes.NewReader(data), ""))
	assert.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
	assert.Equal(t, data, decodeGzip(t, rec.Body.Bytes()))
	assert.Empty(t, cacheFiles(t, cache.Dir()), "the cache keeps no part of it")
}

// decodeAll decodes a body under a coding and returns the decoder's error.
func decodeAll(enc coding, body []byte) ([]byte, error) {
	switch enc {
	case codingGzip:
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		return io.ReadAll(zr)
	case codingBr:
		return io.ReadAll(brotli.NewReader(bytes.NewReader(body)))
	case codingZstd:
		zr, err := zstd.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		return io.ReadAll(zr)
	}
	return body, nil
}

// Each representation of a raw download has its own entity tag.
func TestRawEntityTagsNameTheRepresentation(t *testing.T) {
	ctx := codedContext(t, nil)
	tags := map[string]string{}
	for name, tag := range map[string]string{
		"identity": rawETag(ctx, codingIdentity, ""),
		"gzip":     rawETag(ctx, codingGzip, ""),
		"br":       rawETag(ctx, codingBr, ""),
		"zstd":     rawETag(ctx, codingZstd, ""),
		"debug":    rawETag(ctx, codingIdentity, variantDebug),
		"stripped": rawETag(ctx, codingIdentity, variantStripped),
	} {
		for other, seen := range tags {
			assert.NotEqual(t, seen, tag, "%s and %s share a tag", name, other)
		}
		tags[name] = tag
	}
}

// The client address is the entry that the outermost trusted proxy appended.
// Anything to its left is text the client sent.
func TestClientIPCountsTrustedProxiesFromTheRight(t *testing.T) {
	request := func(xff ...string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/file", nil)
		r.RemoteAddr = "10.0.0.7:4711"
		for _, v := range xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		return r
	}
	for _, tt := range []struct {
		name string
		r    *http.Request
		hops int
		want string
	}{
		{"cloudflare then nginx", request("203.0.113.9, 172.18.0.3"), 2, "203.0.113.9"},
		{"a forged entry is ignored", request("6.6.6.6, 203.0.113.9, 172.18.0.3"), 2, "203.0.113.9"},
		{"a forged header line is ignored", request("6.6.6.6", "203.0.113.9, 172.18.0.3"), 2, "203.0.113.9"},
		{"fewer entries than proxies", request("203.0.113.9"), 2, "203.0.113.9"},
		{"one proxy", request("6.6.6.6, 203.0.113.9"), 1, "203.0.113.9"},
		{"no proxy trusts no header", request("6.6.6.6"), 0, "10.0.0.7"},
		{"no header", request(), 2, "10.0.0.7"},
	} {
		assert.Equal(t, tt.want, clientIPBehind(tt.r, tt.hops), tt.name)
	}
}
