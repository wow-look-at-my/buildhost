// fmt_repackage.go holds the fmt repackage code.

package static

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/repackage"
)

type repackageFmt struct {
	format repackage.Format
}

func RegisterRepackageFmt(format repackage.Format) {
	RegisterFmt(&repackageFmt{format: format})
}

func (f *repackageFmt) Name() string { return string(f.format) }

func (f *repackageFmt) Serve(w http.ResponseWriter, r *http.Request, ctx ServeContext) error {
	if ctx.Artifact.StorageKey == "" {
		return fmt.Errorf("format %s requires an artifact: %w", f.format, errNotThere)
	}

	rp, ok := repackage.LookupRepackager(f.format)
	if !ok {
		return fmt.Errorf("unsupported format: %s", f.format)
	}

	reader, size, err := repackage.OpenArtifactStream(r.Context(), ctx.Store, ctx.Artifact, ctx.TmpDir)
	if errors.Is(err, os.ErrNotExist) {
		return errArtifactNotFound
	}
	if err != nil {
		return fmt.Errorf("open artifact: %w", err)
	}

	out, err := rp.Repackage(r.Context(), repackage.Input{
		Project:  ctx.Project,
		Release:  ctx.Release,
		Artifact: ctx.Artifact,
		Reader:   reader,
		Size:     size,
		Reopen: func() (io.ReadCloser, int64, error) {
			return repackage.OpenArtifactStream(r.Context(), ctx.Store, ctx.Artifact, ctx.TmpDir)
		},
		TmpDir:  ctx.TmpDir,
		BaseURL: ctx.BaseURL,
		DownloadURL: func(name, version string, os db.OS, arch db.Arch, format string) string {
			p := For(name).WithVersion(version).WithOS(os).WithArch(arch).WithFmt(format)
			if format == repackage.PayloadFormat {
				p = p.WithCoding(repackage.BrewDownloadCoding)
			}
			return URL(ctx.StaticURL, p)
		},
	})
	if err != nil {
		reader.Close()
		return err
	}
	// The repackager reads the input lazily.
	out.Reader = repackage.ChainClose(out.Reader, reader)
	defer out.Reader.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", out.Filename))
	// A streamed (size-unknown) body is sent with chunked Transfer-Encoding; a known-size
	// output keeps Content-Length.
	if out.Size >= 0 {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", out.Size))
	}
	client := &clientWriter{w: w}
	if _, err := io.Copy(client, out.Reader); err != nil {
		if client.n == 0 && client.err == nil {
			w.Header().Del("Content-Length")
			return err
		}
		return fmt.Errorf("%w: %v", errBodyStarted, err)
	}
	return nil
}
