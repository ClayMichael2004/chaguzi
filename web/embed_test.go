package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStaticHandlerServesAssetsWithNosniff(t *testing.T) {
	h := StaticHandler()
	assets := []string{
		"/css/style.css",
		"/js/app.js",
		"/js/ballot-crypto.js",
		"/js/ballot-booth.js",
	}
	for _, p := range assets {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for embedded asset %s, got %d", p, rec.Code)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("expected nosniff header for %s", p)
		}
		if rec.Body.Len() == 0 {
			t.Fatalf("embedded asset %s is empty", p)
		}
	}
}
