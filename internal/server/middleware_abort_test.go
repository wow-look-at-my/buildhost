package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A handler aborts a response that failed after its first byte. The recovery
// middleware must let that abort reach net/http, which then closes the
// connection.
func TestRecoveryLetsAnAbortThrough(t *testing.T) {
	aborting := recoveryMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("half of a body"))
		panic(http.ErrAbortHandler)
	}))
	rec := httptest.NewRecorder()
	assert.PanicsWithValue(t, http.ErrAbortHandler, func() {
		aborting.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/file", nil))
	})
	assert.Equal(t, "half of a body", rec.Body.String())
}

// Any other panic is still answered, so one broken request does not end the server.
func TestRecoveryAnswersAnOrdinaryPanic(t *testing.T) {
	broken := recoveryMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("a bug")
	}))
	rec := httptest.NewRecorder()
	assert.NotPanics(t, func() {
		broken.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/file", nil))
	})
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}
