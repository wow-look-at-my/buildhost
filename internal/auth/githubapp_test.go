package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/router"
)

func testAppKeyPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	}))
}

// withStubGitHubApp points the resolver at a stub and configures a GitHub App,
// restoring all globals afterward.
func withStubGitHubApp(t *testing.T, h http.Handler) {
	t.Helper()
	srv := httptest.NewServer(h)
	prevBase := gitHubAPIBase
	gitHubAPIBase = srv.URL
	require.NoError(t, SetGitHubApp("12345", testAppKeyPEM(t)))
	t.Cleanup(func() {
		gitHubAPIBase = prevBase
		_ = SetGitHubApp("", "")
		SetGitHubToken("")
		branchCacheMu.Lock()
		branchCache = map[string]branchCacheEntry{}
		branchCacheMu.Unlock()
		srv.Close()
	})
}

// goToolchainAppRoutes serves the App auth chain for wow-look-at-my/go-toolchain and
// records how many times each endpoint is hit.
func goToolchainAppRoutes(reposAuth *string, tokenMints, repoCalls *atomic.Int32) *router.Router {
	rt := router.New()
	rt.HandleFunc("GET /repos/wow-look-at-my/go-toolchain/installation", router.Allow, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":42}`)
	})
	rt.HandleFunc("POST /app/installations/42/access_tokens", router.Allow, func(w http.ResponseWriter, r *http.Request) {
		tokenMints.Add(1)
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"token":"ghs_install","expires_at":"2999-01-01T00:00:00Z"}`)
	})
	rt.HandleFunc("GET /repos/wow-look-at-my/go-toolchain", router.Allow, func(w http.ResponseWriter, r *http.Request) {
		repoCalls.Add(1)
		if reposAuth != nil {
			*reposAuth = r.Header.Get("Authorization")
		}
		fmt.Fprint(w, `{"default_branch":"v1"}`)
	})
	return rt
}

func TestGitHubApp_UsesInstallationToken(t *testing.T) {
	t.Serial()
	var reposAuth string
	var mints, calls atomic.Int32
	withStubGitHubApp(t, goToolchainAppRoutes(&reposAuth, &mints, &calls))

	got := GitHubDefaultBranch(context.Background(), "wow-look-at-my/go-toolchain")
	assert.Equal(t, "v1", got)
	assert.Equal(t, "Bearer ghs_install", reposAuth, "repos call must use the installation token, not the app JWT")
	assert.Equal(t, int32(1), mints.Load())
}

func TestGitHubApp_CachesInstallationToken(t *testing.T) {
	t.Serial()
	var mints, calls atomic.Int32
	withStubGitHubApp(t, goToolchainAppRoutes(nil, &mints, &calls))

	ctx := context.Background()
	assert.Equal(t, "v1", GitHubDefaultBranch(ctx, "wow-look-at-my/go-toolchain"))
	// Force a fresh branch lookup (clear only the branch cache), so the repos call
	branchCacheMu.Lock()
	branchCache = map[string]branchCacheEntry{}
	branchCacheMu.Unlock()
	assert.Equal(t, "v1", GitHubDefaultBranch(ctx, "wow-look-at-my/go-toolchain"))

	assert.Equal(t, int32(2), calls.Load(), "both branch lookups should reach the repos endpoint")
	assert.Equal(t, int32(1), mints.Load(), "installation token must be minted once and cached")
}

// When the app is not installed on the repo (installation discovery 404s), the
// lookup falls back to the static PAT.
// An installation can cover one repository of an owner and not another. The
// uncovered one must keep the fallback token after the covered one is read.
func TestGitHubApp_InstallationIsPerRepository(t *testing.T) {
	t.Serial()
	rt := router.New()
	rt.HandleFunc("GET /repos/acme/covered/installation", router.Allow, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":42}`)
	})
	rt.HandleFunc("GET /repos/acme/uncovered/installation", router.Allow, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	rt.HandleFunc("POST /app/installations/42/access_tokens", router.Allow, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"token":"ghs_install","expires_at":"2999-01-01T00:00:00Z"}`)
	})
	withStubGitHubApp(t, rt)
	SetGitHubToken("ghp_fallback")

	ctx := context.Background()
	assert.Equal(t, "ghp_fallback", bearerForRepo(ctx, "acme", "uncovered"))
	assert.Equal(t, "ghs_install", bearerForRepo(ctx, "acme", "covered"))
	assert.Equal(t, "ghp_fallback", bearerForRepo(ctx, "acme", "uncovered"),
		"the covered repository's installation must not answer for the uncovered one")
}

func TestGitHubApp_FallsBackToPATWhenNotInstalled(t *testing.T) {
	t.Serial()
	var reposAuth string
	rt := router.New()
	rt.HandleFunc("GET /repos/acme/widget/installation", router.Allow, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	rt.HandleFunc("GET /repos/acme/widget", router.Allow, func(w http.ResponseWriter, r *http.Request) {
		reposAuth = r.Header.Get("Authorization")
		fmt.Fprint(w, `{"default_branch":"main"}`)
	})
	withStubGitHubApp(t, rt)
	SetGitHubToken("ghp_fallback")

	got := GitHubDefaultBranch(context.Background(), "acme/widget")
	assert.Equal(t, "main", got)
	assert.Equal(t, "Bearer ghp_fallback", reposAuth, "uninstalled repo must fall back to the static PAT")
}
