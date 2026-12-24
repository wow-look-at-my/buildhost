package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/auth"
	"github.com/wow-look-at-my/buildhost/internal/cicache"
	"github.com/wow-look-at-my/buildhost/internal/diskusage"
)

// cacheRepo returns testRunRepo as a run of ref.
func cacheRepo(ref string) auth.OIDCRepoIdentity {
	repo := testRunRepo
	repo.Ref = ref
	return repo
}

func putCache(t *testing.T, h *Handler, repo auth.OIDCRepoIdentity, key string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	q := url.Values{"repository": {repo.RepoPath}}
	req := httptest.NewRequest("PUT", "/api/v1/cache/"+key+"?"+q.Encode(), bytes.NewReader(body))
	req.SetPathValue("key", key)
	req = req.WithContext(runLockCtx(req.Context(), repo))
	rec := httptest.NewRecorder()
	h.PutCache(rec, req)
	return rec
}

func findCache(t *testing.T, h *Handler, repo auth.OIDCRepoIdentity, key string, restoreKeys ...string) (*httptest.ResponseRecorder, cacheFindResponse) {
	t.Helper()
	q := url.Values{"repository": {repo.RepoPath}, "key": {key}, "restore_keys": restoreKeys}
	req := httptest.NewRequest("GET", "/api/v1/cache?"+q.Encode(), nil)
	req = req.WithContext(runLockCtx(req.Context(), repo))
	rec := httptest.NewRecorder()
	h.FindCache(rec, req)
	var resp cacheFindResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp), rec.Body.String())
	return rec, resp
}

func getCache(t *testing.T, h *Handler, repo auth.OIDCRepoIdentity, key, ref string) *httptest.ResponseRecorder {
	t.Helper()
	q := url.Values{"repository": {repo.RepoPath}, "ref": {ref}}
	req := httptest.NewRequest("GET", "/api/v1/cache/"+key+"?"+q.Encode(), nil)
	req.SetPathValue("key", key)
	req = req.WithContext(runLockCtx(req.Context(), repo))
	rec := httptest.NewRecorder()
	h.GetCache(rec, req)
	return rec
}

func TestCache_SaveThenRestoreExact(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	master := cacheRepo("refs/heads/master")
	payload := bytes.Repeat([]byte("go-build "), 4096)

	rec := putCache(t, h, master, "dist-bootstrap-Linux-abc", payload)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec, found := findCache(t, h, master, "dist-bootstrap-Linux-abc")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, found.Exact)
	assert.Equal(t, "refs/heads/master", found.Ref)
	assert.Equal(t, []string{master.RepoPath}, found.Scopes, "the cache is repository-wide")

	rec = getCache(t, h, master, "dist-bootstrap-Linux-abc", found.Ref)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, payload, rec.Body.Bytes())
	assert.Equal(t, found.SHA256, rec.Header().Get("X-Content-SHA256"))
}

func TestCache_RestoreKeysTakeTheNewestPrefixMatch(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	master := cacheRepo("refs/heads/master")
	require.Equal(t, http.StatusCreated, putCache(t, h, master, "wasm-old", []byte("old")).Code)
	_, err := h.DB.Exec(`UPDATE cache_entries SET created_at = datetime('now', '-1 hour') WHERE key = 'wasm-old'`)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, putCache(t, h, master, "wasm-new", []byte("new")).Code)

	rec, found := findCache(t, h, master, "wasm-missing", "nothing-", "wasm-")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "wasm-new", found.Key, "the newest entry the prefix matches wins")
	assert.False(t, found.Exact)
}

func TestCache_EntriesAreSharedAcrossBranchesAndPullRequests(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	master := cacheRepo("refs/heads/master")
	pr := cacheRepo("refs/pull/7/merge")
	other := cacheRepo("refs/pull/8/merge")
	branch := cacheRepo("refs/heads/feature")
	require.Equal(t, http.StatusCreated, putCache(t, h, master, "deps-1", []byte("master")).Code)
	require.Equal(t, http.StatusCreated, putCache(t, h, pr, "deps-2", []byte("pull request")).Code)

	rec, found := findCache(t, h, other, "deps-1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, found.Exact)
	assert.Equal(t, "refs/heads/master", found.Ref, "a pull request reads an entry master saved")

	rec, found = findCache(t, h, branch, "deps-2")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, found.Exact)
	assert.Equal(t, "refs/pull/7/merge", found.Ref, "a branch reads an entry another pull request saved")

	rec, found = findCache(t, h, master, "deps-3", "deps-")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "refs/pull/7/merge", found.Ref, "a prefix search spans every ref")
	assert.False(t, found.Exact)

	rec = getCache(t, h, master, "deps-2", "refs/pull/7/merge")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []byte("pull request"), rec.Body.Bytes())
	rec = getCache(t, h, branch, "deps-2", "refs/heads/feature")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String(), "the ref query does not restrict a lookup")

	dup := putCache(t, h, other, "deps-2", []byte("again"))
	assert.Equal(t, http.StatusConflict, dup.Code, "a key is written once per repository, whichever ref saved it")
}

func TestCache_AKeyIsWrittenOnce(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	master := cacheRepo("refs/heads/master")
	require.Equal(t, http.StatusCreated, putCache(t, h, master, "k", []byte("first")).Code)
	rec := putCache(t, h, master, "k", []byte("second"))
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	rec = getCache(t, h, master, "k", "refs/heads/master")
	assert.Equal(t, "first", rec.Body.String(), "the second save stores nothing")
}

func TestCache_RefusesAMismatchedOrIncompleteCaller(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	noRef := cacheRepo("")
	assert.Equal(t, http.StatusForbidden, putCache(t, h, noRef, "k", []byte("x")).Code, "a token with no ref is refused")

	master := cacheRepo("refs/heads/master")
	q := url.Values{"repository": {"someone/else"}, "key": {"k"}}
	req := httptest.NewRequest("GET", "/api/v1/cache?"+q.Encode(), nil)
	req = req.WithContext(runLockCtx(req.Context(), master))
	rec := httptest.NewRecorder()
	h.FindCache(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code, "the request names another repository than its token")

	assert.Equal(t, http.StatusBadRequest, putCache(t, h, master, "bad%20key", []byte("x")).Code)
}

// Restores of one key from many jobs at once. That key is with a janitor
// pass under disk pressure among them, must all hit the entry an earlier job
// saved.
func TestCache_ConcurrentRestoresOfOneKeyAllHitThroughAPressureSweep(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	branch := cacheRepo("refs/heads/claude/funny-pascal")
	payload := bytes.Repeat([]byte("stage1 "), 8192)
	key := "rust-stage1-x86_64-linux-6ed81d93"
	require.Equal(t, http.StatusCreated, putCache(t, h, branch, key, payload).Code)

	janitor := &cicache.Janitor{
		DB: h.DB, Store: h.Store, DataDir: t.TempDir(), Keep: 7 * 24 * time.Hour, MinFreePercent: 15,
		Disk: func(string) (diskusage.Usage, error) { return diskusage.Usage{Total: 100, Free: 5, Used: 95}, nil },
	}
	const legs = 10
	codes := make([]int, legs)
	bodies := make([][]byte, legs)
	var wg sync.WaitGroup
	for i := range legs {
		wg.Go(func() {
			if i == legs/2 {
				assert.NoError(t, janitor.Sweep(t.Context(), time.Now()))
			}
			q := url.Values{"repository": {branch.RepoPath}, "key": {key}}
			req := httptest.NewRequest("GET", "/api/v1/cache?"+q.Encode(), nil)
			req = req.WithContext(runLockCtx(req.Context(), branch))
			rec := httptest.NewRecorder()
			h.FindCache(rec, req)
			codes[i] = rec.Code
			if rec.Code != http.StatusOK {
				bodies[i] = rec.Body.Bytes()
				return
			}
			q = url.Values{"repository": {branch.RepoPath}, "ref": {branch.Ref}}
			req = httptest.NewRequest("GET", "/api/v1/cache/"+key+"?"+q.Encode(), nil)
			req.SetPathValue("key", key)
			req = req.WithContext(runLockCtx(req.Context(), branch))
			rec = httptest.NewRecorder()
			h.GetCache(rec, req)
			codes[i] = rec.Code
			bodies[i] = rec.Body.Bytes()
		})
	}
	wg.Wait()
	for i := range legs {
		require.Equal(t, http.StatusOK, codes[i], "leg %d: %s", i, bodies[i])
		assert.Equal(t, payload, bodies[i], "leg %d", i)
	}
	_, found, err := h.DB.GetCache(t.Context(), branch.RepoID, key)
	require.NoError(t, err)
	assert.True(t, found, "the pressure sweep keeps an entry saved and restored minutes ago")
}
