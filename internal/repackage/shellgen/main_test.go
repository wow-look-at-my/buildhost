package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func answers(t *testing.T, body string, statuses ...int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(n.Add(1)) - 1
		if i < len(statuses) {
			w.WriteHeader(statuses[i])
			return
		}
		io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return s, &n
}

// No test may ask the real mirror. A test that needs a mirror points mirrorURL at its own server.
func TestMain(m *testing.M) {
	mirrorURL = ""
	os.Exit(m.Run())
}

// The mirror answers when Docker Hub stays over its rate limit, and it never gets the Docker Hub token.
func TestGetAsksTheMirrorWhenDockerHubRefuses(t *testing.T) {
	t.Serial()
	fastRetries(t)
	var hubAsked, mirrorAsked atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hubAsked.Add(1)
		assert.Equal(t, "Bearer t", r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(hub.Close)
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirrorAsked.Add(1)
		assert.Empty(t, r.Header.Get("Authorization"), "the Docker Hub token stays with Docker Hub")
		assert.Equal(t, "/v2/x", r.URL.Path)
		assert.Equal(t, "a/b", r.Header.Get("Accept"))
		io.WriteString(w, "layer")
	}))
	t.Cleanup(mirror.Close)
	oldURL := registryURL
	registryURL, mirrorURL = hub.URL, mirror.URL
	t.Cleanup(func() { registryURL, mirrorURL = oldURL, "" })

	ctx, cancel := context.WithTimeout(context.Background(), fetchDeadline)
	defer cancel()
	body, err := get(ctx, "t", "/v2/x", "a/b")
	require.NoError(t, err)
	defer body.Close()
	got, _ := io.ReadAll(body)
	assert.Equal(t, "layer", string(got))
	assert.EqualValues(t, 1, hubAsked.Load(), "one refusal from Docker Hub")
	assert.EqualValues(t, 1, mirrorAsked.Load(), "the mirror answers in the same round, with no wait")
}

func fastRetries(t *testing.T) {
	t.Helper()
	oldEvery, oldDeadline := retryEvery, fetchDeadline
	retryEvery, fetchDeadline = 5*time.Millisecond, 2*time.Second
	t.Cleanup(func() { retryEvery, fetchDeadline = oldEvery, oldDeadline })
}

func TestGetAsksAgainAfterARateLimitOrServerError(t *testing.T) {
	t.Serial()
	fastRetries(t)
	s, asked := answers(t, "layer", http.StatusTooManyRequests, http.StatusBadGateway)
	oldURL := registryURL
	registryURL = s.URL
	t.Cleanup(func() { registryURL = oldURL })

	ctx, cancel := context.WithTimeout(context.Background(), fetchDeadline)
	defer cancel()
	body, err := get(ctx, "t", "/v2/x", "")
	require.NoError(t, err)
	defer body.Close()
	got, _ := io.ReadAll(body)
	assert.Equal(t, "layer", string(got))
	assert.EqualValues(t, 3, asked.Load(), "two refusals, then the answer")
}

func TestGetDoesNotRetryAnAnswerThatWillNotChange(t *testing.T) {
	t.Serial()
	fastRetries(t)
	s, asked := answers(t, "", http.StatusNotFound)
	oldURL := registryURL
	registryURL = s.URL
	t.Cleanup(func() { registryURL = oldURL })

	_, err := get(context.Background(), "t", "/v2/x", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 404")
	assert.EqualValues(t, 1, asked.Load())
}

func TestGetGivesUpAtTheDeadlineAndSaysSo(t *testing.T) {
	t.Serial()
	fastRetries(t)
	fetchDeadline = time.Second
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(s.Close)
	oldURL := registryURL
	registryURL = s.URL
	t.Cleanup(func() { registryURL = oldURL })

	ctx, cancel := context.WithTimeout(context.Background(), fetchDeadline)
	defer cancel()
	_, err := get(ctx, "t", "/v2/x", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 429")
	assert.Contains(t, err.Error(), "deadline")
}

// The deadline can end a request in flight instead of a pause. The error must still name the last status.
func TestGetNamesTheLastStatusWhenTheDeadlineEndsARequest(t *testing.T) {
	t.Serial("swaps the package-wide retry timing and registry URL")
	fastRetries(t)
	fetchDeadline = time.Second
	var n atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		<-r.Context().Done()
	}))
	t.Cleanup(s.Close)
	oldURL := registryURL
	registryURL = s.URL
	t.Cleanup(func() { registryURL = oldURL })

	ctx, cancel := context.WithTimeout(context.Background(), fetchDeadline)
	defer cancel()
	_, err := get(ctx, "t", "/v2/x", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 429")
	assert.Contains(t, err.Error(), "deadline")
}

func TestFetchTokenAsksAgainAfterARateLimit(t *testing.T) {
	t.Serial()
	fastRetries(t)
	s, asked := answers(t, `{"token":"abc"}`, http.StatusTooManyRequests)
	oldURL := tokenURL
	tokenURL = s.URL
	t.Cleanup(func() { tokenURL = oldURL })

	ctx, cancel := context.WithTimeout(context.Background(), fetchDeadline)
	defer cancel()
	token, err := fetchToken(ctx)
	require.NoError(t, err)
	assert.Equal(t, "abc", token)
	assert.EqualValues(t, 2, asked.Load())
}
