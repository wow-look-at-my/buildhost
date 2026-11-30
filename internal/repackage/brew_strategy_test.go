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

// runStrategy loads the private download strategy in Ruby with HOME set to a
// directory whose git config holds gitHeaders for the authenticated tap.
func runStrategy(t *testing.T, envToken string, gitHeaders ...string) string {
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
	strategy := filepath.Join(t.TempDir(), "strategy.rb")
	require.NoError(t, os.WriteFile(strategy, []byte(BrewPrivateStrategy), 0o644))

	cmd := exec.Command("ruby", "testdata/brew-strategy-driver.rb", strategy,
		"https://dl.example.test/myrepo/myapp?arch=amd64&fmt=tar.gz&os=linux&v=1.0.0")
	// Homebrew passes HOME and the HOMEBREW_ variables to a formula, and nothing else that matters here.
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
	if envToken != "" {
		cmd.Env = append(cmd.Env, "HOMEBREW_BUILDHOST_TOKEN="+envToken)
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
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
