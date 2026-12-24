package server_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/elffixture"
)

var formulaDownload = regexp.MustCompile(`(?m)^  url "([^"]+)", using: CompressedCurlDownloadStrategy\n  sha256 "([0-9a-f]{64})"$`)

// fetchCoded follows the redirects of a download as curl does, and returns
// the response of the last hop. accept is the Accept-Encoding it sends.
func (e *testEnv) fetchCoded(t *testing.T, download *url.URL, accept string) *http.Response {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	next := download
	for range 4 {
		req, err := http.NewRequest("GET", e.ts.URL+next.RequestURI(), nil)
		require.NoError(t, err)
		req.Host = next.Host
		// An explicit header stops the Go client from asking for gzip by itself.
		req.Header.Set("Accept-Encoding", accept)
		resp, err := client.Do(req)
		require.NoError(t, err)
		if resp.StatusCode != http.StatusMovedPermanently && resp.StatusCode != http.StatusFound {
			return resp
		}
		resp.Body.Close()
		next, err = next.Parse(resp.Header.Get("Location"))
		require.NoError(t, err)
	}
	t.Fatal("the download did not stop redirecting")
	return nil
}

func decodeBody(t *testing.T, encoding string, body []byte) []byte {
	t.Helper()
	var r io.Reader
	switch encoding {
	case "":
		return body
	case "gzip":
		zr, err := gzip.NewReader(bytes.NewReader(body))
		require.NoError(t, err)
		r = zr
	case "zstd":
		zr, err := zstd.NewReader(bytes.NewReader(body))
		require.NoError(t, err)
		defer zr.Close()
		r = zr
	case "br":
		r = brotli.NewReader(bytes.NewReader(body))
	default:
		t.Fatalf("unknown Content-Encoding %q", encoding)
	}
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	return out
}

// Homebrew checks the sha256 of the file curl wrote. So the formula's digest
// must be the digest of what its url serves, under every coding a client can
// ask for. The file is the binary: no archive wraps it.
func TestBrewFormulaNamesTheBytesItsURLServes(t *testing.T) {
	t.Serial("it boots the server, whose routes and download shaper are process-wide")
	env := setup(t)
	upload := elffixture.Bytes(t, "brew-download-fixture")

	resp := env.postJSON(t, "/api/v1/projects", `{"name":"brewapp","versioning":"auto"}`)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	resp.Body.Close()
	// The fixture is a plain Go ELF, which only an approved project may publish.
	proj, err := env.database.GetProject(context.Background(), "brewapp")
	require.NoError(t, err)
	require.NoError(t, env.database.SetPlatformLockIn(context.Background(), proj.ID, true))
	resp = env.postJSON(t, "/api/v1/projects/brewapp/releases", `{"git_branch":"master","git_commit":"abc123"}`)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	resp.Body.Close()
	resp = env.putBody(t, "/api/v1/projects/brewapp/releases/1/artifacts/linux/amd64", upload)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	resp.Body.Close()
	resp = env.postJSON(t, "/api/v1/projects/brewapp/releases/1/publish", `{}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp.Body.Close()

	resp = env.getSubdomain(t, "brew", "/Formula/brewapp.rb")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	formula := string(readBody(t, resp))
	m := formulaDownload.FindStringSubmatch(formula)
	require.NotNil(t, m, "no url and sha256 in the formula:\n%s", formula)
	download, err := url.Parse(m[1])
	require.NoError(t, err)
	wantSHA := m[2]
	assert.Equal(t, "dl.test.local", download.Host)

	for _, accept := range []string{"identity", "gzip", "zstd", "br", "deflate, gzip, br, zstd"} {
		resp := env.fetchCoded(t, download, accept)
		require.Equal(t, http.StatusOK, resp.StatusCode, accept)
		encoding := resp.Header.Get("Content-Encoding")
		wire := readBody(t, resp)
		if accept == "identity" {
			require.Empty(t, encoding)
			assert.True(t, bytes.HasPrefix(wire, []byte("\x7fELF")), "the download is the binary, not an archive")
			assert.Less(t, len(wire), len(upload), "the ELF is stripped")
		}
		// A busy host answers uncoded, so the coding is not asserted here. A coding the client did not name is an error.
		if encoding != "" {
			require.Contains(t, accept, encoding)
		}
		got := decodeBody(t, encoding, wire)
		assert.Equal(t, wantSHA, fmt.Sprintf("%x", sha256.Sum256(got)), "Accept-Encoding: %s", accept)
	}
}

// The formula URL names zstd, and an upload that is its own payload passes the
// stored zstd stream through. A zstd client gets it without recompression.
func TestBrewFormulaZstdDownload(t *testing.T) {
	t.Serial("it boots the server, whose routes and download shaper are process-wide")
	env := setup(t)
	payload, _ := seedAPERelease(t, env, "brewape")
	wantSHA := fmt.Sprintf("%x", sha256.Sum256(payload))

	resp := env.postJSON(t, "/api/v1/projects/brewape/releases/1/publish", `{}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp.Body.Close()

	resp = env.getSubdomain(t, "brew", "/Formula/brewape.rb")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	formula := string(readBody(t, resp))
	m := formulaDownload.FindStringSubmatch(formula)
	require.NotNil(t, m, "no url and sha256 in the formula:\n%s", formula)
	download, err := url.Parse(m[1])
	require.NoError(t, err)
	assert.Contains(t, m[1], "coding=zstd")
	assert.Equal(t, wantSHA, m[2])

	resp = env.fetchCoded(t, download, "zstd")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "zstd", resp.Header.Get("Content-Encoding"))
	wire := readBody(t, resp)
	got := decodeBody(t, "zstd", wire)
	assert.Equal(t, wantSHA, fmt.Sprintf("%x", sha256.Sum256(got)))
}
