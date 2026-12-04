// webhooks.go holds the webhooks code.

package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/wow-look-at-my/buildhost/internal/auth"
	"github.com/wow-look-at-my/buildhost/internal/retention"
	"github.com/wow-look-at-my/go-containers/set"
)

const maxWebhookBody = 1 << 20

func init() {
	auth.HandleRawPrimary("POST /api/v1/webhooks/github", handler.GitHubWebhook)
}

type githubDeleteEvent struct {
	Ref        string `json:"ref"`
	RefType    string `json:"ref_type"`
	Repository struct {
		Name     string `json:"name"`
		FullName string `json:"full_name"`
	} `json:"repository"`
}

func (h *Handler) GitHubWebhook(w http.ResponseWriter, r *http.Request) {
	secret := h.GitHubWebhookSecret
	if secret == "" {
		secret = auth.GitHubWebhookSecret()
	}
	if secret == "" {
		jsonError(w, http.StatusNotFound, "webhook not configured")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		jsonError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !validGitHubSignature(r.Header.Get("X-Hub-Signature-256"), body, secret) {
		jsonError(w, http.StatusUnauthorized, "invalid webhook signature")
		return
	}

	event := r.Header.Get("X-GitHub-Event")
	switch event {
	case "ping":
		jsonResponse(w, http.StatusOK, map[string]any{"ok": true})
	case "delete":
		h.handleGitHubDelete(w, r, body)
	case "create":
		h.handleGitHubCreate(w, r, body)
	default:
		jsonResponse(w, http.StatusOK, map[string]any{"ok": true, "ignored": true})
	}
}

func (h *Handler) handleGitHubDelete(w http.ResponseWriter, r *http.Request, body []byte) {
	var event githubDeleteEvent
	if err := json.Unmarshal(body, &event); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid delete payload")
		return
	}

	if event.RefType != "branch" {
		jsonResponse(w, http.StatusOK, map[string]any{"ok": true, "ignored": true})
		return
	}

	repoName := auth.RepoProjectName(strings.TrimSpace(event.Repository.Name))
	branch := strings.TrimSpace(event.Ref)
	if repoName == "" || branch == "" {
		jsonError(w, http.StatusBadRequest, "repository.name and ref are required")
		return
	}
	if !validProjectName(repoName) || !validGitBranch(branch) {
		jsonError(w, http.StatusBadRequest, "invalid repository or branch name")
		return
	}

	// Starts the retention TTL on the branch's releases.
	if event.Repository.FullName != "" {
		if err := h.DB.RecordBranchDeletedForRepo(r.Context(), event.Repository.FullName, branch, time.Now()); err != nil {
			jsonError(w, http.StatusInternalServerError, "failed to record the deleted branch")
			return
		}
	}

	deleted, err := h.DB.DeleteSitesByRepositoryBranch(r.Context(), repoName, branch)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "failed to delete branch sites")
		return
	}

	blobsDeleted := 0
	seenKeys := set.New[string]()
	for _, site := range deleted {
		if site.StorageKey == "" {
			continue
		}
		if seenKeys.Contains(site.StorageKey) {
			continue
		}
		seenKeys.Add(site.StorageKey)
		ok, err := retention.DeleteBlobIfUnreferenced(r.Context(), h.DB, h.Store, site.StorageKey, true)
		if err != nil {
			slog.WarnContext(r.Context(), "github webhook: failed to delete unreferenced site blob",
				"repository", repoName, "branch", branch, "project", site.ProjectName, "key", site.StorageKey, "err", err)
			continue
		}
		if ok {
			blobsDeleted++
		}
	}

	jsonResponse(w, http.StatusOK, map[string]any{
		"ok":            true,
		"repository":    repoName,
		"branch":        branch,
		"sites_deleted": len(deleted),
		"blobs_deleted": blobsDeleted,
	})
}

// handleGitHubCreate forgets a recorded deletion when the branch comes back.
func (h *Handler) handleGitHubCreate(w http.ResponseWriter, r *http.Request, body []byte) {
	var event githubDeleteEvent
	if err := json.Unmarshal(body, &event); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid create payload")
		return
	}
	branch := strings.TrimSpace(event.Ref)
	if event.RefType != "branch" || event.Repository.FullName == "" || branch == "" {
		jsonResponse(w, http.StatusOK, map[string]any{"ok": true, "ignored": true})
		return
	}
	if err := h.DB.ClearBranchDeletedForRepo(r.Context(), event.Repository.FullName, branch); err != nil {
		jsonError(w, http.StatusInternalServerError, "failed to clear the deleted branch")
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"ok": true, "repository": event.Repository.FullName, "branch": branch})
}

func validGitHubSignature(header string, body []byte, secret string) bool {
	if !strings.HasPrefix(header, "sha256=") {
		return false
	}
	got, err := hex.DecodeString(strings.TrimPrefix(header, "sha256="))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	want := mac.Sum(nil)
	return hmac.Equal(got, want)
}
