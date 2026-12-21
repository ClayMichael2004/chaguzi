package handler

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
)

func TestFullstackRequestIDErrorPagesAndMaintenanceMode(t *testing.T) {
	cfg := &config.Config{
		Env:             "development",
		BaseURL:         "http://localhost:8080",
		MediaBaseURL:    "http://localhost:8080/media",
		SessionSecret:   []byte("0123456789abcdef0123456789abcdef"),
		OTPPepper:       []byte("0123456789abcdef0123456789abcdef"),
		EmailProvider:   "console",
		StorageProvider: "local",
		LocalStorageDir: t.TempDir(),
	}
	st, _ := storage.NewLocalStore(cfg.LocalStorageDir, cfg.MediaBaseURL)
	c := cache.NewMemoryStore()
	defer c.Close()

	router := NewRouter(RouterDeps{
		Config:  cfg,
		DB:      stubDBPinger{err: nil},
		Cache:   c,
		Mailer:  mailer.NewConsoleSender(),
		Storage: st,
	})

	// 1. Unknown route returns branded 404 HTML carrying X-Request-ID
	req404 := httptest.NewRequest(http.MethodGet, "/definitely-missing-page", nil)
	rec404 := httptest.NewRecorder()
	router.ServeHTTP(rec404, req404)
	rid := rec404.Header().Get("X-Request-ID")
	if rec404.Code != http.StatusNotFound || rid == "" {
		t.Fatalf("expected 404 with X-Request-ID, got code=%d rid=%q", rec404.Code, rid)
	}
	if !strings.Contains(rec404.Body.String(), "Page Not Found") || !strings.Contains(rec404.Body.String(), rid) {
		t.Fatalf("expected branded 404 page with reference code %q", rid)
	}

	// 2. Maintenance mode returns 503 + Retry-After on app routes, while /healthz and /readyz stay 200
	maintCfg := *cfg
	maintCfg.MaintenanceMode = true
	maintRouter := NewRouter(RouterDeps{
		Config:  &maintCfg,
		DB:      stubDBPinger{err: nil},
		Cache:   c,
		Mailer:  mailer.NewConsoleSender(),
		Storage: st,
	})
	mRec := httptest.NewRecorder()
	maintRouter.ServeHTTP(mRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if mRec.Code != http.StatusServiceUnavailable || mRec.Header().Get("Retry-After") != "300" {
		t.Fatalf("expected 503 + Retry-After=300 in maintenance mode, got %d retry=%q", mRec.Code, mRec.Header().Get("Retry-After"))
	}
	if !strings.Contains(mRec.Body.String(), "Scheduled Maintenance") {
		t.Fatal("expected branded maintenance page HTML")
	}
	hRec := httptest.NewRecorder()
	maintRouter.ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hRec.Code != http.StatusOK {
		t.Fatalf("expected /healthz 200 during maintenance, got %d", hRec.Code)
	}
	rRec := httptest.NewRecorder()
	maintRouter.ServeHTTP(rRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rRec.Code != http.StatusOK {
		t.Fatalf("expected /readyz 200 during maintenance, got %d", rRec.Code)
	}

	// 3. POST /o/{orgSlug}/admin/logout without CSRF MUST fail 403
	lReq := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/logout", nil)
	lRec := httptest.NewRecorder()
	router.ServeHTTP(lRec, lReq)
	if lRec.Code != http.StatusForbidden {
		t.Fatalf("expected POST logout without CSRF to return 403, got %d", lRec.Code)
	}
}

func TestRecovererAndStructuredLoggerZeroPII(t *testing.T) {
	var logBuf bytes.Buffer
	origLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(origLogger)

	// Panic recovery returns branded 500 with reference code and NO stack trace leakage
	panicChain := middleware.RequestID(
		middleware.RecovererWithRenderer(renderError)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic("sensitive-internal-secret-boom")
		})),
	)
	pRec := httptest.NewRecorder()
	panicChain.ServeHTTP(pRec, httptest.NewRequest(http.MethodGet, "/explode", nil))
	rid := pRec.Header().Get("X-Request-ID")
	if pRec.Code != http.StatusInternalServerError || rid == "" {
		t.Fatalf("expected 500 with X-Request-ID, got code=%d rid=%q", pRec.Code, rid)
	}
	if strings.Contains(pRec.Body.String(), "sensitive-internal-secret-boom") || strings.Contains(pRec.Body.String(), "goroutine") {
		t.Fatal("SECURITY FAILURE: panic response leaked internal error or stack trace")
	}
	if !strings.Contains(pRec.Body.String(), rid) {
		t.Fatal("expected error page to embed support reference code")
	}

	// StructuredLogger MUST exclude IP, Cookie, User-Agent, query strings, and receipt hash on /ballot/cast and /receipt
	logBuf.Reset()
	anonChain := middleware.RequestID(
		middleware.StructuredLogger(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})),
	)
	castReq := httptest.NewRequest(http.MethodPost, "/o/kabarak/e/guild/ballot/cast?secret=leak", nil)
	castReq.RemoteAddr = "203.0.113.88:5555"
	castReq.Header.Set("Cookie", "chaguzi_admin=supersecret")
	castReq.Header.Set("User-Agent", "UniqueVoterBrowser/99.1")
	anonChain.ServeHTTP(httptest.NewRecorder(), castReq)

	receiptReq := httptest.NewRequest(http.MethodGet, "/o/kabarak/e/guild/receipt?hash=deadbeefreceipt", nil)
	receiptReq.RemoteAddr = "198.51.100.42:4444"
	receiptReq.Header.Set("Cookie", "chaguzi_voter=secretvoter")
	anonChain.ServeHTTP(httptest.NewRecorder(), receiptReq)

	logged := logBuf.String()
	for _, forbidden := range []string{"203.0.113.88", "198.51.100.42", "supersecret", "secretvoter", "UniqueVoterBrowser", "deadbeefreceipt", "secret=leak"} {
		if strings.Contains(logged, forbidden) {
			t.Fatalf("PRIVACY FAILURE: anonymous route log leaked %q in %s", forbidden, logged)
		}
	}
}
