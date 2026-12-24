// cache.go holds init.

package api

import (
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/buildhost/internal/auth"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/buildhost/internal/retention"
)

// A cache entry is a directory a CI job saves under a key, for jobs of later
// runs to restore. Entries belong to the repository, so any branch or pull
// request reads and writes them. It is not a release.
func init() {
	auth.HandleRawPrimary("GET /api/v1/cache", handler.FindCache)
	auth.HandleRawPrimary("PUT /api/v1/cache/{key}", handler.PutCache)
	auth.HandleRawPrimary("GET /api/v1/cache/{key}", handler.GetCache)
}

var validCacheKey = regexp.MustCompile(`^[A-Za-z0-9._-]{1,512}$`)

const cacheKeyRule = "1-512 of [A-Za-z0-9._-]"

type cacheEntryResponse struct {
	Key    string `json:"key"`
	Ref    string `json:"ref"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Exact  bool   `json:"exact"`
}

// cacheFindResponse is a restore's answer. Scopes names the repository-wide
// scope that was searched; ref is the ref that first saved the matched entry.
type cacheFindResponse struct {
	Key    string   `json:"key,omitempty"`
	Ref    string   `json:"ref,omitempty"`
	Size   int64    `json:"size,omitempty"`
	SHA256 string   `json:"sha256,omitempty"`
	Exact  bool     `json:"exact,omitempty"`
	Scopes []string `json:"scopes"`
}

// cacheCaller returns the repository and ref the request's OIDC token names.
// The request also names its repository, and a request that names another is
// refused. It writes the error and returns false.
func cacheCaller(w http.ResponseWriter, r *http.Request) (auth.OIDCRepoIdentity, bool) {
	repo, ok := auth.RunRepoFrom(r.Context())
	if !ok && auth.TokenFrom(r.Context()) == nil {
		jsonError(w, http.StatusUnauthorized, "authentication required: present the job's GitHub Actions OIDC token")
		return repo, false
	}
	if !ok || repo.Ref == "" {
		jsonError(w, http.StatusForbidden, "the cache needs a GitHub Actions OIDC token that names its repository id and ref")
		return repo, false
	}
	if got := r.URL.Query().Get("repository"); !strings.EqualFold(got, repo.RepoPath) {
		jsonError(w, http.StatusForbidden, "the request names repository "+got+", but the token was minted by "+repo.RepoPath)
		return repo, false
	}
	return repo, true
}

// FindCache answers the entry a restore reads for key and restore_keys. It
// covers the exact key, then each restore key as a prefix, over every entry of
// the repository.
func (h *Handler) FindCache(w http.ResponseWriter, r *http.Request) {
	repo, ok := cacheCaller(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	key := q.Get("key")
	if !validCacheKey.MatchString(key) {
		jsonError(w, http.StatusBadRequest, "invalid cache key: want "+cacheKeyRule)
		return
	}
	restoreKeys := q["restore_keys"]
	for _, prefix := range restoreKeys {
		if !validCacheKey.MatchString(prefix) {
			jsonError(w, http.StatusBadRequest, "invalid restore key "+strconv.Quote(prefix)+": want "+cacheKeyRule)
			return
		}
	}
	match, found, err := h.DB.FindCache(r.Context(), repo.RepoID, key, restoreKeys)
	if err != nil {
		slog.ErrorContext(r.Context(), "cache: find", "err", err)
		jsonError(w, http.StatusInternalServerError, "failed to read the cache")
		return
	}
	resp := cacheFindResponse{Scopes: []string{repo.RepoPath}}
	if !found {
		jsonResponse(w, http.StatusNotFound, resp)
		return
	}
	resp.Key, resp.Ref, resp.Size, resp.SHA256, resp.Exact = match.Key, match.Ref, match.Size, match.StorageKey, match.Key == key
	jsonResponse(w, http.StatusOK, resp)
}

// PutCache stores the body under key for the caller's repository.
func (h *Handler) PutCache(w http.ResponseWriter, r *http.Request) {
	repo, ok := cacheCaller(w, r)
	if !ok {
		return
	}
	key := r.PathValue("key")
	if !validCacheKey.MatchString(key) {
		jsonError(w, http.StatusBadRequest, "invalid cache key: want "+cacheKeyRule)
		return
	}
	ctx := r.Context()
	entry, held, err := h.DB.GetCache(ctx, repo.RepoID, key)
	if err != nil {
		slog.ErrorContext(ctx, "cache: read", "err", err)
		jsonError(w, http.StatusInternalServerError, "failed to read the cache")
		return
	}
	// A hash reference has no body. A client sends it when the answer to its session finalize did not arrive.
	ref, byHash := hashRefRequest(r)
	switch {
	case byHash && held && entry.StorageKey == ref:
		jsonResponse(w, http.StatusCreated, cacheEntryResponse{Key: key, Ref: entry.Ref, Size: entry.Size, SHA256: entry.StorageKey, Exact: true})
		return
	case held:
		jsonError(w, http.StatusConflict, repo.RepoPath+" already holds cache key "+key)
		return
	case byHash:
		jsonError(w, http.StatusNotFound, repo.RepoPath+" holds no cache entry "+key+" with this upload_sha256")
		return
	}

	storageKey, size, ok := h.storeCIBody(w, r, "cache entry")
	if !ok {
		return
	}

	inserted, err := h.DB.PutCache(ctx, repo.RepoID, repo.Ref, key, repo.RepoPath, db.RunBlob{StorageKey: storageKey, Size: size})
	if err != nil {
		slog.ErrorContext(ctx, "cache: record", "err", err)
		jsonError(w, http.StatusInternalServerError, "failed to record cache entry")
		return
	}
	if !inserted {
		// A concurrent save of the same key won. This body is not kept.
		if _, err := retention.DeleteBlobIfUnreferenced(ctx, h.DB, h.Store, storageKey, true); err != nil {
			slog.ErrorContext(ctx, "cache: delete the losing blob", "key", storageKey, "err", err)
		}
		jsonError(w, http.StatusConflict, repo.RepoPath+" already holds cache key "+key)
		return
	}
	slog.InfoContext(ctx, "cache entry stored", "repo", repo.RepoPath, "ref", repo.Ref, "key", key, "size", size)
	jsonResponse(w, http.StatusCreated, cacheEntryResponse{Key: key, Ref: repo.Ref, Size: size, SHA256: storageKey, Exact: true})
}

// GetCache serves the entry the repository holds under key. It honors Range,
// so a download that breaks can resume. The ref query is accepted for older
// clients and does not restrict the lookup.
func (h *Handler) GetCache(w http.ResponseWriter, r *http.Request) {
	repo, ok := cacheCaller(w, r)
	if !ok {
		return
	}
	key := r.PathValue("key")
	if !validCacheKey.MatchString(key) {
		jsonError(w, http.StatusBadRequest, "invalid cache key: want "+cacheKeyRule)
		return
	}
	ctx := r.Context()
	entry, found, err := h.DB.GetCache(ctx, repo.RepoID, key)
	if err != nil {
		slog.ErrorContext(ctx, "cache: read", "err", err)
		jsonError(w, http.StatusInternalServerError, "failed to read the cache")
		return
	}
	if !found {
		jsonError(w, http.StatusNotFound, repo.RepoPath+" holds no cache key "+key)
		return
	}
	// A resumed download asks again with Range. Only the first request of a
	// download counts as a use.
	if r.Header.Get("Range") == "" {
		if err := h.DB.MarkCacheRead(ctx, repo.RepoID, key); err != nil {
			slog.ErrorContext(ctx, "cache: count read", "err", err)
		}
	}

	h.serveCIBlob(w, r, key, entry.StorageKey, "cache entry")
}
