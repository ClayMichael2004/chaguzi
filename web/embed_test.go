package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
)

func TestAssetVersionIsDeterministicAndNonEmpty(t *testing.T) {
	v := AssetVersion()
	if !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(v) {
		t.Fatalf("expected 12-char hex asset version, got %q", v)
	}
	if v2 := computeAssetVersion(); v2 != v {
		t.Fatalf("expected deterministic asset version, got %q vs %q", v, v2)
	}
}

func TestStaticHandlerServesAssetsWithNosniff(t *testing.T) {
	h := StaticHandler()
	assets := []string{
		"/css/style.css?v=" + AssetVersion(),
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
