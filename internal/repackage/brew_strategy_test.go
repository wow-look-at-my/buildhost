package repackage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const strategyTestURL = "https://dl.example.test/myrepo/myapp?arch=amd64&fmt=stripped&os=linux&v=1.0.0"

// runStrategy loads the private download strategy in Ruby with HOME set to a
// directory whose git config holds gitHeaders for the authenticated tap.
func runStrategy(t *testing.T, envToken string, gitHeaders ...string) string {
	t.Helper()
	return runStrategyMode(t, "private", envToken, gitHeaders...)
}

func runStrategyMode(t *testing.T, mode, envToken string, gitHeaders ...string) string {
	t.Helper()
	if _, err := exec.LookPath("ruby"); err != nil {
		t.Skip("ruby not available")
	}
	home := t.TempDir()
	for _, h := range gitHeaders {
		cmd := exec.Command("git", "config", "--file", filepath.Join(home, ".gitconfig"), "--add",
			"http.https://brew.example.test/private/.extraHeader", h)
		require.NoError(t, cmd.Run())
	}
	dir := t.TempDir()
	download := filepath.Join(dir, "download.rb")
	require.NoError(t, os.WriteFile(download, []byte(BrewDownloadStrategy), 0o644))
	private := filepath.Join(dir, "private.rb")
	require.NoError(t, os.WriteFile(private, []byte(BrewPrivateStrategy), 0o644))

	cmd := exec.Command("ruby", "testdata/brew-strategy-driver.rb", mode, download, private, strategyTestURL)
	// Homebrew passes HOME and the HOMEBREW_ variables to a formula, and nothing else that matters here.
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
	if envToken != "" {
		cmd.Env = append(cmd.Env, "HOMEBREW_BUILDHOST_TOKEN="+envToken)
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

// Every download asks curl for a compressed transfer, which is what makes curl
// send Accept-Encoding and decode the response. A download never resumes: a
// byte range of a compressed body cannot be decoded. The private strategy
// inherits both.
func TestBrewDownloadStrategy_AsksCurlForCompression(t *testing.T) {
	out := runStrategyMode(t, "curl", "bh_env")
	for _, class := range []string{"CompressedCurlDownloadStrategy", "BuildhostCurlDownloadStrategy"} {
		assert.Contains(t, out, class+"=--compressed --location --output out "+strategyTestURL+"\n")
		assert.Contains(t, out+"\n", class+" resumed=--compressed --dump-header - --output out "+strategyTestURL+"\n")
	}
}

// The credential the user gave git for the tap authenticates the download, with no second variable.
func TestBrewPrivateStrategy_UsesTheTapCredential(t *testing.T) {
	out := runStrategy(t, "", "Authorization: Basic eDpzZWNyZXQ=")
	assert.Equal(t, "header=Authorization: Basic eDpzZWNyZXQ=", out)
}

func TestBrewPrivateStrategy_EnvTokenTakesPrecedence(t *testing.T) {
	out := runStrategy(t, "bh_env", "Authorization: Basic eDpzZWNyZXQ=")
	assert.Equal(t, "header=Authorization: Bearer bh_env", out)
}

// A header git sends for another reason is not a credential.
func TestBrewPrivateStrategy_PicksTheAuthorizationHeader(t *testing.T) {
	out := runStrategy(t, "", "X-Other: 1", "Authorization: Basic eDpzZWNyZXQ=")
	assert.Equal(t, "header=Authorization: Basic eDpzZWNyZXQ=", out)
}

func TestBrewPrivateStrategy_NoCredentialNamesBothWays(t *testing.T) {
	out := runStrategy(t, "")
	assert.Contains(t, out, "error=No buildhost credential for https://brew.example.test/private/tap.git")
	assert.Contains(t, out, `"http.https://brew.example.test/private/.extraHeader"`)
	assert.Contains(t, out, "HOMEBREW_BUILDHOST_TOKEN")
}
