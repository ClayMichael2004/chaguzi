package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
)

func TestFullRouterWiringSecurityAndCSRF(t *testing.T) {
	cfg := &config.Config{
		Env:             "development",
		BaseURL:         "http://localhost:8080",
		MediaBaseURL:    "http://localhost:8080/media",
		SessionSecret:   []byte("0123456789abcdef0123456789abcdef"),
		OTPPepper:       []byte("test-pepper-0123456789"),
		StorageProvider: "local",
		LocalStorageDir: t.TempDir(),
	}
	st, err := storage.NewLocalStore(cfg.LocalStorageDir, cfg.MediaBaseURL)
	if err != nil {
		t.Fatalf("NewLocalStore failed: %v", err)
	}

	router := NewRouter(RouterDeps{
		Config:  cfg,
		Cache:   cache.NewMemoryStore(),
		Mailer:  mailer.NewConsoleSender(),
		Storage: st,
	})

	// 1. Health check
	hReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	hRec := httptest.NewRecorder()
	router.ServeHTTP(hRec, hReq)
	if hRec.Code != http.StatusOK || hRec.Body.String() != "ok" {
		t.Fatalf("expected /healthz 200 ok, got %d %q", hRec.Code, hRec.Body.String())
	}

	// 2. Landing page carries strict security headers + CSRF cookie
	lReq := httptest.NewRequest(http.MethodGet, "/", nil)
	lRec := httptest.NewRecorder()
	router.ServeHTTP(lRec, lReq)
	if lRec.Code != http.StatusOK {
		t.Fatalf("expected GET / 200, got %d", lRec.Code)
	}
	if lRec.Header().Get("X-Frame-Options") != "DENY" || lRec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("missing security headers on /")
	}
	if !strings.Contains(lRec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("unexpected CSP on /: %s", lRec.Header().Get("Content-Security-Policy"))
	}

	// 3. Static asset route
	sReq := httptest.NewRequest(http.MethodGet, "/static/css/style.css", nil)
	sRec := httptest.NewRecorder()
	router.ServeHTTP(sRec, sReq)
	if sRec.Code != http.StatusOK || !strings.Contains(sRec.Body.String(), "--accent: #059669") {
		t.Fatalf("expected /static/css/style.css 200 with theme tokens, got %d", sRec.Code)
	}

	// 4. POST /setup without CSRF MUST fail 403
	pReq := httptest.NewRequest(http.MethodPost, "/setup", strings.NewReader("org_name=Test"))
	pReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pRec := httptest.NewRecorder()
	router.ServeHTTP(pRec, pReq)
	if pRec.Code != http.StatusForbidden {
		t.Fatalf("expected POST /setup without CSRF to return 403, got %d", pRec.Code)
	}
}
