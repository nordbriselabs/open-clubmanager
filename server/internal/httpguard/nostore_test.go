package httpguard

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5/middleware"
)

// The other answers are covered by TestNoAnswerMayBeCached in cmd/server; no
// route there panics.
func TestNoStoreAfterPanic(t *testing.T) {
	handler := NoStore(middleware.Recoverer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("test")
	})))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if got := rec.Header().Get("Cache-Control"); rec.Code != http.StatusInternalServerError || got != "no-store" {
		t.Errorf("status = %d, Cache-Control = %q; want 500 and no-store", rec.Code, got)
	}
}
