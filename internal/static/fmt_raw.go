// fmt_raw.go holds the fmt raw code.

package static

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/buildhost/internal/pack"
	"github.com/wow-look-at-my/buildhost/internal/recompress"
	"github.com/wow-look-at-my/buildhost/internal/storage"
	"github.com/wow-look-at-my/buildhost/internal/strip"
)

type rawFmt struct{}

func (f *rawFmt) Name() string { return "raw" }

// negotiatedFmt is a format whose response coding follows Accept-Encoding.
// variant is the part of its entity tag that is not the coding.
type negotiatedFmt interface {
	variant(r *http.Request) string
}

func (f *rawFmt) variant(r *http.Request) string {
	if r.URL.Query().Get("debug") == "1" {
		return variantDebug
	}
	return ""
}

// The ETag variants of a raw download that is not the URL's own payload.
const (
	variantDebug    = "-debug"
	variantStripped = "-stripped"
)

// errBodyStarted reports a failure after body bytes went out.
var errBodyStarted = errors.New("static: the response failed after the body started")

// Serve answers a raw download. Every coding of one URL decodes to the same
// bytes. A cache in front of the server keeps one object for the URL and
// serves it to every client. An ELF is stripped and packed. Any other upload
// is the payload itself, which is why only that one passes the stored zstd
// stream through.
func (f *rawFmt) Serve(w http.ResponseWriter, r *http.Request, ctx ServeContext) error {
	if ctx.Artifact.StorageKey == "" {
		return fmt.Errorf("raw format requires an artifact: %w", errNotThere)
	}
	debug := r.URL.Query().Get("debug") == "1"

	head, err := peekHead(r.Context(), ctx.Store, ctx.Artifact.StorageKey)
	if err != nil {
		return errArtifactNotFound
	}
	isELF := strip.LooksELF(bytes.NewReader(head))
	w.Header().Set("Vary", "Accept-Encoding")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", ctx.Project.Name))
	if isELF {
		w.Header().Set("X-Debug-Symbols", "available")
	} else {
		w.Header().Set("X-Debug-Symbols", "unavailable")
	}

	enc := responseCoding(r)
	noStoreUncodedFallback(w, r, enc)

	// debug=1 is the upload, byte for byte. It is never recompressed.
	if debug {
		if enc == codingZstd && serveStoredZstd(w, r, ctx, variantDebug) {
			return nil
		}
		return sendStored(w, r, ctx, variantDebug)
	}
	if !isELF {
		return serveUpload(w, r, ctx, enc)
	}

	p, err := ctx.Shaper.executablePayload(r.Context(), ctx.Store, ctx.Artifact, ctx.TmpDir, clientIP(r))
	if err != nil {
		return err
	}
	defer p.Close()
	switch p.state {
	case payloadVerbatim:
		return serveUpload(w, r, ctx, enc)
	case payloadDegraded:
		// The packed binary is the payload of this URL. This stand-in must not take its place in a cache.
		if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			w.Header().Set("Cache-Control", "no-store")
		}
		return sendIdentity(w, ctx, variantStripped, p.f, p.size)
	}
	if enc == codingIdentity {
		return sendIdentity(w, ctx, "", p.f, p.size)
	}
	return serveCoded(w, r, ctx, enc, func() (io.ReadCloser, int64, error) {
		return io.NopCloser(p.f), p.size, nil
	})
}

// serveUpload serves an upload that is its own payload. A zstd client gets
// the stored stream unchanged.
func serveUpload(w http.ResponseWriter, r *http.Request, ctx ServeContext, enc coding) error {
	if enc == codingZstd && serveStoredZstd(w, r, ctx, "") {
		return nil
	}
	if enc == codingIdentity {
		return sendStored(w, r, ctx, "")
	}
	return serveCoded(w, r, ctx, enc, func() (io.ReadCloser, int64, error) {
		return ctx.Store.Get(r.Context(), ctx.Artifact.StorageKey)
	})
}

// serveCoded serves the payload under a transfer coding. A cached variant
// costs no work. A client over its allowance gets the payload uncoded.
func serveCoded(w http.ResponseWriter, r *http.Request, ctx ServeContext, enc coding, open func() (io.ReadCloser, int64, error)) error {
	sh := ctx.Shaper
	key := recompress.Key(ctx.Artifact.StorageKey, pack.TransformVersion, string(enc), false)
	if serveCached(w, ctx, sh, key, enc, "") {
		return nil
	}
	src, size, err := open()
	if err != nil {
		return errArtifactNotFound
	}
	defer src.Close()
	if !sh.recompressionAllowed(clientIP(r)) {
		return sendIdentity(w, ctx, "", src, size)
	}
	return streamCoded(w, r, ctx, enc, key, src, "")
}

// streamCoded compresses src to the client and to a cache entry at the same
// time. The first byte does not wait for the whole artifact.
func streamCoded(w http.ResponseWriter, r *http.Request, ctx ServeContext, enc coding, key string, src io.Reader, variant string) error {
	h := w.Header()
	h.Set("ETag", rawETag(ctx, enc, variant))
	h.Set("Content-Encoding", string(enc))
	h.Del("Content-Length")

	tee := newCacheTee(ctx.Shaper)
	client := &clientWriter{w: w}
	err := compress(enc, io.MultiWriter(client, tee), src)
	if err == nil {
		tee.commit(key)
		return nil
	}
	tee.discard()
	if client.err == nil {
		slog.ErrorContext(r.Context(), "compressing a download failed",
			"error", err, "encoding", string(enc), "storage_key", ctx.Artifact.StorageKey)
	}
	if client.n == 0 {
		h.Del("Content-Encoding")
		return err
	}
	return fmt.Errorf("%w: %v", errBodyStarted, err)
}

// clientWriter counts the bytes that went to the client and keeps its error.
type clientWriter struct {
	w   io.Writer
	n   int64
	err error
}

func (c *clientWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	if err != nil {
		c.err = err
	}
	return n, err
}

// cacheTee writes a variant into the cache while the client receives it.
type cacheTee struct {
	cache *recompress.Cache
	f     *os.File
	n     int64
	limit int64
}

func newCacheTee(sh *Shaper) *cacheTee {
	if sh == nil || sh.Cache == nil {
		return &cacheTee{}
	}
	f, err := sh.Cache.Create()
	if err != nil {
		slog.Error("a compressed download is not cached: no cache file", "error", err)
		return &cacheTee{}
	}
	return &cacheTee{cache: sh.Cache, f: f, limit: sh.Cache.Limit()}
}

func (t *cacheTee) Write(p []byte) (int, error) {
	if t.f == nil {
		return len(p), nil
	}
	if t.limit > 0 && t.n+int64(len(p)) > t.limit {
		t.discard()
		return len(p), nil
	}
	if _, err := t.f.Write(p); err != nil {
		slog.Error("a compressed download is not cached: the cache write failed", "error", err)
		t.discard()
		return len(p), nil
	}
	t.n += int64(len(p))
	return len(p), nil
}

func (t *cacheTee) discard() {
	if t.f == nil {
		return
	}
	t.f.Close()
	os.Remove(t.f.Name())
	t.f = nil
}

func (t *cacheTee) commit(key string) {
	if t.f == nil {
		return
	}
	name := t.f.Name()
	err := t.f.Close()
	t.f = nil
	if err == nil {
		_, err = t.cache.Insert(key, name)
	}
	if err != nil {
		os.Remove(name)
		slog.Error("a compressed download is not cached", "error", err)
	}
}

// rawETag is the entity tag of one representation of a raw download.
func rawETag(ctx ServeContext, enc coding, variant string) string {
	return computeETag(ctx, "raw-"+string(enc)+variant)
}

// sendStored streams the upload uncoded.
func sendStored(w http.ResponseWriter, r *http.Request, ctx ServeContext, variant string) error {
	rc, size, err := ctx.Store.Get(r.Context(), ctx.Artifact.StorageKey)
	if err != nil {
		return errArtifactNotFound
	}
	defer rc.Close()
	return sendIdentity(w, ctx, variant, rc, size)
}

// sendIdentity sends a body of a known size with no transfer coding.
func sendIdentity(w http.ResponseWriter, ctx ServeContext, variant string, src io.Reader, size int64) error {
	w.Header().Set("ETag", rawETag(ctx, codingIdentity, variant))
	w.Header().Del("Content-Encoding")
	return copyBody(w, src, size)
}

// serveStoredZstd streams the stored zstd blob unchanged. It reports false
// when the blob is stored uncompressed. The caller then compresses the
// upload, or sends it uncoded.
func serveStoredZstd(w http.ResponseWriter, r *http.Request, ctx ServeContext, variant string) bool {
	cg, ok := ctx.Store.(storage.CompressedGetter)
	if !ok {
		return false
	}
	blob, err := cg.GetCompressed(r.Context(), ctx.Artifact.StorageKey)
	if err != nil {
		return false
	}
	if blob.Encoding != "zstd" {
		blob.Close()
		return false
	}
	defer blob.Close()
	w.Header().Set("ETag", rawETag(ctx, codingZstd, variant))
	w.Header().Set("Content-Encoding", "zstd")
	// A copy error here is the client's. The headers are out, so the response is over.
	copyBody(w, blob, blob.Size)
	return true
}

// serveCached serves a variant from the cache. A cache hit performs no work
// and is therefore never throttled.
func serveCached(w http.ResponseWriter, ctx ServeContext, sh *Shaper, key string, enc coding, variant string) bool {
	if sh == nil || sh.Cache == nil {
		return false
	}
	f, size, ok := sh.Cache.Open(key)
	if !ok {
		return false
	}
	defer f.Close()
	w.Header().Set("ETag", rawETag(ctx, enc, variant))
	w.Header().Set("Content-Encoding", string(enc))
	// A copy error here is the client's. The headers are out, so the response is over.
	copyBody(w, f, size)
	return true
}

func copyBody(w http.ResponseWriter, rc io.Reader, size int64) error {
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	_, err := io.Copy(w, rc)
	return err
}

type symbolsFmt struct{}

func (f *symbolsFmt) Name() string { return "symbols" }

func (f *symbolsFmt) Serve(w http.ResponseWriter, r *http.Request, ctx ServeContext) error {
	if ctx.Artifact.StorageKey == "" {
		return fmt.Errorf("symbols format requires an artifact: %w", errNotThere)
	}

	if !strip.Available() {
		return fmt.Errorf("debug symbols not available: %w", errNotThere)
	}

	rc, _, err := ctx.Store.Get(r.Context(), ctx.Artifact.StorageKey)
	if err != nil {
		return errArtifactNotFound
	}

	dr, dsize, err := strip.StripReaderDebug(rc, ctx.TmpDir)
	rc.Close()
	if err != nil {
		return fmt.Errorf("no debug symbols: %v: %w", err, errNotThere)
	}
	defer dr.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", ctx.Project.Name+".debug"))
	return copyBody(w, dr, dsize)
}
