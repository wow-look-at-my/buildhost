// fmt_stripped.go serves the binary that every package format carries, with no archive around it.

package static

import (
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/wow-look-at-my/buildhost/internal/recompress"
	"github.com/wow-look-at-my/buildhost/internal/repackage"
)

type strippedFmt struct{}

func (f *strippedFmt) Name() string { return repackage.PayloadFormat }

func (f *strippedFmt) variant(*http.Request) string { return variantStripped }

// strippedTransform tags the cache entries of this format.
const strippedTransform = "stripped-" + repackage.TransformVersion

// Serve answers with the upload after the strip. An ELF is never packed here,
// so the bytes are fixed for the artifact and a checksum can name them. The
// coding follows Accept-Encoding, and every coding decodes to those bytes.
func (f *strippedFmt) Serve(w http.ResponseWriter, r *http.Request, ctx ServeContext) error {
	if ctx.Artifact.StorageKey == "" {
		return fmt.Errorf("%s format requires an artifact: %w", f.Name(), errNotThere)
	}
	w.Header().Set("Vary", "Accept-Encoding")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", ctx.Project.Name))

	enc := responseCoding(r)
	noStoreUncodedFallback(w, r, enc)
	key := recompress.Key(ctx.Artifact.StorageKey, strippedTransform, string(enc), false)
	if enc != codingIdentity && serveCached(w, ctx, ctx.Shaper, key, enc, variantStripped) {
		return nil
	}

	src, size, stripped, err := repackage.OpenArtifactPayload(r.Context(), ctx.Store, ctx.Artifact, ctx.TmpDir)
	if errors.Is(err, os.ErrNotExist) {
		return errArtifactNotFound
	}
	if err != nil {
		return fmt.Errorf("open artifact: %w", err)
	}
	defer src.Close()

	// The stored zstd stream is the upload, so it is the payload only when strip changed nothing.
	if !stripped && enc == codingZstd && serveStoredZstd(w, r, ctx, variantStripped) {
		return nil
	}
	if enc == codingIdentity || !ctx.Shaper.recompressionAllowed(clientIP(r)) {
		return sendIdentity(w, ctx, variantStripped, src, size)
	}
	return streamCoded(w, r, ctx, enc, key, src, variantStripped)
}
