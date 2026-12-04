// githubapp.go holds the githubapp code.

package auth

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// GitHub App authentication for buildhost's own REST lookups (resolving a
// repo's default branch).

type githubApp struct {
	appID      string
	privateKey *rsa.PrivateKey

	mu        sync.Mutex
	jwtVal    string
	jwtExpiry time.Time
	instCache map[string]instEntry // owner/repo -> installation id
	tokCache  map[int64]appTok     // installation id -> access token
	lastErr   string               // why the last installation token request failed
}

func (a *githubApp) fail(format string, args ...any) {
	a.mu.Lock()
	a.lastErr = fmt.Sprintf(format, args...)
	a.mu.Unlock()
}

type instEntry struct {
	id     int64
	expiry time.Time
}

type appTok struct {
	token  string
	expiry time.Time
}

var (
	ghApp   *githubApp
	ghAppMu sync.RWMutex
)

// SetGitHubApp configures GitHub App auth for default-branch lookups. appID is
// the app's numeric ID (or client ID); privateKeyPEM is its PEM private key.
// Either being empty disables App auth (the lookup falls back to
// BUILDHOST_GITHUB_TOKEN, then anonymous). Returns an error only for a malformed
// key, so a bad config surfaces at startup rather than silently degrading.
func SetGitHubApp(appID, privateKeyPEM string) error {
	if appID == "" || privateKeyPEM == "" {
		ghAppMu.Lock()
		ghApp = nil
		ghAppMu.Unlock()
		return nil
	}
	key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(privateKeyPEM))
	if err != nil {
		return fmt.Errorf("parse GitHub App private key: %w", err)
	}
	ghAppMu.Lock()
	ghApp = &githubApp{
		appID:      appID,
		privateKey: key,
		instCache:  map[string]instEntry{},
		tokCache:   map[int64]appTok{},
	}
	ghAppMu.Unlock()
	return nil
}

func currentGitHubApp() *githubApp {
	ghAppMu.RLock()
	defer ghAppMu.RUnlock()
	return ghApp
}

// HasGitHubApp reports whether App auth is configured, so a caller can name
func HasGitHubApp() bool { return currentGitHubApp() != nil }

// GitHubCredentialSource names what authenticates buildhost's own GitHub REST
// calls: "app", "token" or "none".
func GitHubCredentialSource() string {
	if HasGitHubApp() {
		return "app"
	}
	if currentGitHubToken() != "" {
		return "token"
	}
	return "none"
}

// GitHubAppLastError says why the last installation token request of the App failed, or "".
func GitHubAppLastError() string {
	app := currentGitHubApp()
	if app == nil {
		return ""
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.lastErr
}

// missingCredentialReason says why bearerForRepo returned no token for owner/repo.
func missingCredentialReason(owner, repo string) string {
	if app := currentGitHubApp(); app != nil {
		app.mu.Lock()
		why := app.lastErr
		app.mu.Unlock()
		if why == "" {
			why = "no reason was recorded"
		}
		return "the GitHub App got no installation token for " + owner + "/" + repo + ": " + why
	}
	return "buildhost has no GitHub credential. Set BUILDHOST_SECRET_SERVER_TOKEN, BUILDHOST_GITHUB_TOKEN, or the GitHub App id and private key on the Settings page"
}

// bearerForRepo returns the bearer token to authenticate a github.com REST call
func BearerForRepo(ctx context.Context, owner, repo string) string {
	return bearerForRepo(ctx, owner, repo)
}

func bearerForRepo(ctx context.Context, owner, repo string) string {
	if app := currentGitHubApp(); app != nil {
		if tok := app.installationToken(ctx, owner, repo); tok != "" {
			return tok
		}
	}
	return currentGitHubToken()
}

const appInstallTokenTTLBuffer = time.Minute

// installationToken returns a cached or freshly-minted installation access token
// for the installation covering owner/repo, or "" on any failure.
func (a *githubApp) installationToken(ctx context.Context, owner, repo string) string {
	instID := a.installationID(ctx, owner, repo)
	if instID == 0 {
		return ""
	}

	a.mu.Lock()
	if e, ok := a.tokCache[instID]; ok && time.Now().Before(e.expiry.Add(-appInstallTokenTTLBuffer)) {
		tok := e.token
		a.mu.Unlock()
		return tok
	}
	a.mu.Unlock()

	jwtStr := a.signedJWT()
	if jwtStr == "" {
		return ""
	}
	token, exp := a.createInstallationToken(ctx, jwtStr, instID)
	if token == "" {
		return ""
	}
	a.mu.Lock()
	a.tokCache[instID] = appTok{token: token, expiry: exp}
	a.mu.Unlock()
	return token
}

const appInstallationIDTTL = 24 * time.Hour

// installationID resolves (and caches by repository) the installation id covering
func (a *githubApp) installationID(ctx context.Context, owner, repo string) int64 {
	// An installation can cover only some repositories of an owner, so the key names the repository.
	key := owner + "/" + repo
	now := time.Now()
	a.mu.Lock()
	if e, ok := a.instCache[key]; ok && now.Before(e.expiry) {
		id := e.id
		a.mu.Unlock()
		return id
	}
	a.mu.Unlock()

	jwtStr := a.signedJWT()
	if jwtStr == "" {
		return 0
	}

	var body struct {
		ID int64 `json:"id"`
	}
	if !a.appGet(ctx, jwtStr, "/repos/"+owner+"/"+repo+"/installation", &body) || body.ID == 0 {
		return 0
	}
	a.mu.Lock()
	a.instCache[key] = instEntry{id: body.ID, expiry: now.Add(appInstallationIDTTL)}
	a.mu.Unlock()
	return body.ID
}

func (a *githubApp) createInstallationToken(ctx context.Context, jwtStr string, instID int64) (string, time.Time) {
	ctx, cancel := context.WithTimeout(ctx, branchLookupBudget)
	defer cancel()

	url := gitHubAPIBase + "/app/installations/" + strconv.FormatInt(instID, 10) + "/access_tokens"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return "", time.Time{}
	}
	req.Header.Set("User-Agent", "buildhost")
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+jwtStr)

	resp, err := githubBranchHTTPClient.Do(req)
	if err != nil {
		slog.WarnContext(ctx, "github app: installation token request failed", "installation", instID, "err", err)
		a.fail("the installation token request failed: %v", err)
		return "", time.Time{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		slog.WarnContext(ctx, "github app: installation token refused", "installation", instID, "status", resp.StatusCode)
		a.fail("GitHub answered %d to the installation token request for installation %d", resp.StatusCode, instID)
		return "", time.Time{}
	}
	var body struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil || body.Token == "" {
		return "", time.Time{}
	}
	if body.ExpiresAt.IsZero() {
		body.ExpiresAt = time.Now().Add(time.Hour)
	}
	return body.Token, body.ExpiresAt
}

// appGet performs an app-JWT-authenticated GET and decodes JSON into out.
func (a *githubApp) appGet(ctx context.Context, jwtStr, path string, out any) bool {
	ctx, cancel := context.WithTimeout(ctx, branchLookupBudget)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, gitHubAPIBase+path, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "buildhost")
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+jwtStr)

	resp, err := githubBranchHTTPClient.Do(req)
	if err != nil {
		slog.WarnContext(ctx, "github app: request failed", "path", path, "err", err)
		a.fail("GET %s failed: %v", path, err)
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		slog.WarnContext(ctx, "github app: request refused", "path", path, "status", resp.StatusCode)
		if resp.StatusCode == http.StatusNotFound && strings.HasSuffix(path, "/installation") {
			a.fail("the App is not installed on that repository (GitHub answered 404 to GET %s)", path)
		} else {
			a.fail("GitHub answered %d to GET %s with the App JWT", resp.StatusCode, path)
		}
		return false
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out) == nil
}

// signedJWT returns a cached or freshly-signed app JWT (RS256). GitHub caps app
func (a *githubApp) signedJWT() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.jwtVal != "" && time.Now().Before(a.jwtExpiry.Add(-time.Minute)) {
		return a.jwtVal
	}
	now := time.Now()
	exp := now.Add(9 * time.Minute)
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer:    a.appID,
		IssuedAt:  jwt.NewNumericDate(now.Add(-30 * time.Second)),
		ExpiresAt: jwt.NewNumericDate(exp),
	})
	signed, err := tok.SignedString(a.privateKey)
	if err != nil {
		return ""
	}
	a.jwtVal = signed
	a.jwtExpiry = exp
	return signed
}
