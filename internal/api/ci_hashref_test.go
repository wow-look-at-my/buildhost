package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/auth"
)

func sumOf(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// putRunFileByHash sends a hash reference: no body, and the sha256 of the bytes it names.
func putRunFileByHash(t *testing.T, h *Handler, repo auth.OIDCRepoIdentity, name, sum string) *httptest.ResponseRecorder {
	t.Helper()
	q := url.Values{"repository": {repo.RepoPath}, "run_id": {repo.RunID}, "upload_sha256": {sum}}
	req := httptest.NewRequest("PUT", "/api/v1/run-files/"+name+"?"+q.Encode(), nil)
	req.SetPathValue("name", name)
	req = req.WithContext(runLockCtx(req.Context(), repo))
	rec := httptest.NewRecorder()
	h.PutRunFile(rec, req)
	return rec
}

func putCacheByHash(t *testing.T, h *Handler, repo auth.OIDCRepoIdentity, key, sum string) *httptest.ResponseRecorder {
	t.Helper()
	q := url.Values{"repository": {repo.RepoPath}, "upload_sha256": {sum}}
	req := httptest.NewRequest("PUT", "/api/v1/cache/"+key+"?"+q.Encode(), nil)
	req.SetPathValue("key", key)
	req = req.WithContext(runLockCtx(req.Context(), repo))
	rec := httptest.NewRecorder()
	h.PutCache(rec, req)
	return rec
}

func TestRunFile_HashReferenceAnswersWithTheHeldFile(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	payload := []byte("the test archive")
	rec := putRunFile(t, h, testRunRepo, testRunRepo, "archive", payload)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var sent runFileResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &sent))
	require.Equal(t, sumOf(payload), sent.SHA256, "the answer names the sha256 of the bytes as sent")

	rec = putRunFileByHash(t, h, testRunRepo, "archive", sent.SHA256)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var again runFileResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &again))
	assert.Equal(t, sent, again, "a hash reference answers with the file the run holds")

	got := getRunFile(t, h, testRunRepo, "archive", nil)
	require.Equal(t, http.StatusOK, got.Code, got.Body.String())
	assert.Equal(t, payload, got.Body.Bytes(), "a hash reference must not replace the file with its empty body")
}

func TestRunFile_MissedHashReferenceStoresNothing(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	other := sumOf([]byte("bytes the run never got"))

	rec := putRunFileByHash(t, h, testRunRepo, "archive", other)
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	require.Equal(t, http.StatusNotFound, getRunFile(t, h, testRunRepo, "archive", nil).Code, "a missed hash reference must not create the file")

	payload := []byte("the test archive")
	require.Equal(t, http.StatusCreated, putRunFile(t, h, testRunRepo, testRunRepo, "archive", payload).Code)
	rec = putRunFileByHash(t, h, testRunRepo, "archive", other)
	require.Equal(t, http.StatusNotFound, rec.Code, "the run holds other bytes under this name: %s", rec.Body.String())
	assert.Equal(t, payload, getRunFile(t, h, testRunRepo, "archive", nil).Body.Bytes(), "a missed hash reference must leave the file as it is")
}

func TestCache_HashReferenceAnswersWithTheHeldEntry(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	master := cacheRepo("refs/heads/master")
	payload := []byte("the cached tree")
	rec := putCache(t, h, master, "k", payload)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var saved cacheEntryResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &saved))
	require.Equal(t, sumOf(payload), saved.SHA256, "the answer names the sha256 of the bytes as sent")

	rec = putCacheByHash(t, h, master, "k", saved.SHA256)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var again cacheEntryResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &again))
	assert.Equal(t, saved, again, "a hash reference answers with the entry the repository holds")
	assert.Equal(t, payload, getCache(t, h, master, "k", "refs/heads/master").Body.Bytes())
}

func TestCache_MissedHashReferenceStoresNothing(t *testing.T) {
	t.Serial()
	h := setupTestHandler(t)
	master := cacheRepo("refs/heads/master")
	other := sumOf([]byte("bytes the repository never got"))

	rec := putCacheByHash(t, h, master, "k", other)
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	found, _ := findCache(t, h, master, "k")
	require.Equal(t, http.StatusNotFound, found.Code, "a missed hash reference must not write the key")

	payload := []byte("the cached tree")
	require.Equal(t, http.StatusCreated, putCache(t, h, master, "k", payload).Code, "the key is still free for the real save")
	rec = putCacheByHash(t, h, master, "k", other)
	assert.Equal(t, http.StatusConflict, rec.Code, "the key holds another job's bytes: %s", rec.Body.String())
	assert.Equal(t, payload, getCache(t, h, master, "k", "refs/heads/master").Body.Bytes())
}
