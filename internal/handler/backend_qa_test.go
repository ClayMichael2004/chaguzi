package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/google/uuid"
)

type stubDBPinger struct{ err error }

func (s stubDBPinger) Ping(_ context.Context) error { return s.err }

func TestReadinessEndpointHealthyAndDegraded(t *testing.T) {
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

	healthyRouter := NewRouter(RouterDeps{
		Config:  cfg,
		DB:      stubDBPinger{err: nil},
		Cache:   c,
		Mailer:  mailer.NewConsoleSender(),
		Storage: st,
	})
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rec := httptest.NewRecorder()
	healthyRouter.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected /readyz 200 when healthy, got %d body=%s", rec.Code, rec.Body.String())
	}

	degradedRouter := NewRouter(RouterDeps{
		Config:  cfg,
		DB:      stubDBPinger{err: errors.New("db down")},
		Cache:   c,
		Mailer:  mailer.NewConsoleSender(),
		Storage: st,
	})
	dRec := httptest.NewRecorder()
	degradedRouter.ServeHTTP(dRec, req)
	if dRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected /readyz 503 when db down, got %d", dRec.Code)
	}
	if strings.Contains(dRec.Body.String(), "db down") {
		t.Fatal("expected /readyz not to leak internal error details")
	}
}

func TestRecovererAndMaxBodyBytes(t *testing.T) {
	panicH := middleware.Recoverer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	pRec := httptest.NewRecorder()
	panicH.ServeHTTP(pRec, httptest.NewRequest(http.MethodGet, "/boom", nil))
	if pRec.Code != http.StatusInternalServerError {
		t.Fatalf("expected Recoverer to return 500, got %d", pRec.Code)
	}

	limited := middleware.MaxBodyBytes(64, 128)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := new(bytes.Buffer)
		if _, err := buf.ReadFrom(r.Body); err != nil {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	bigReq := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader(strings.Repeat("x", 256)))
	bigRec := httptest.NewRecorder()
	limited.ServeHTTP(bigRec, bigReq)
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected MaxBodyBytes to reject oversized body (413), got %d", bigRec.Code)
	}
}

func TestRateLimitingPerIPAndPerAccountAndSessionRevocation(t *testing.T) {
	c := cache.NewMemoryStore()
	defer c.Close()
	rl := cache.NewRateLimiter(c)
	pepper := []byte("0123456789abcdef0123456789abcdef")

	// 1. Public /setup per-IP limit (5 / hr -> 6th returns 429 + Retry-After)
	pub := NewPublicHandler(stubOrgCreator{}, nil, false)
	pub.SetRateLimiter(rl, false)
	for i := 0; i < 6; i++ {
		req := httptest.NewRequest(http.MethodPost, "/setup", strings.NewReader("org_name=X"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "203.0.113.10:12345"
		rec := httptest.NewRecorder()
		pub.SetupOrg(rec, req)
		if i < 5 && rec.Code == http.StatusTooManyRequests {
			t.Fatalf("setup request %d unexpectedly rate-limited", i+1)
		}
		if i == 5 {
			if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
				t.Fatalf("expected 6th /setup to return 429 + Retry-After, got %d retry=%q", rec.Code, rec.Header().Get("Retry-After"))
			}
		}
	}

	// 2. Admin Login per-account limit across rotating IPs (8 / 15m -> 9th returns 429)
	tenant := domain.Tenant{ID: uuid.New(), Slug: "kabarak", Name: "Kabarak"}
	cfg := &config.Config{
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		OTPPepper:     pepper,
	}
	repo := newMemAdminUserRepo()
	uid := uuid.New()
	pwHash, _ := crypto.HashPassword("StrongPass2026!")
	repo.users[tenant.ID.String()+":admin@kabarak.ac.ke"] = domain.OrgUser{
		ID: uid, TenantID: tenant.ID, FullName: "Admin", Email: "admin@kabarak.ac.ke",
		PasswordHash: pwHash, Role: domain.RoleOwner, IsActive: true,
	}
	cs := mailer.NewConsoleSender()
	st, _ := storage.NewLocalStore(t.TempDir(), "http://localhost/media")
	ah := NewAdminAuthHandler(cfg, repo, nil, c, cs, st)

	for i := 0; i < 9; i++ {
		form := url.Values{"email": {"admin@kabarak.ac.ke"}, "password": {"wrongpass"}}
		req := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "198.51.100." + string(rune('1'+i)) + ":4000"
		req = req.WithContext(middleware.WithTenant(req.Context(), tenant))
		rec := httptest.NewRecorder()
		ah.LoginSubmit(rec, req)
		if i == 8 && (rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "") {
			t.Fatalf("expected 9th login attempt across rotating IPs to hit per-account 429, got %d", rec.Code)
		}
	}

	// 3. Forgot password per-email limit across rotating IPs (4 / 15m -> 5th returns 429)
	for i := 0; i < 5; i++ {
		form := url.Values{"email": {"admin@kabarak.ac.ke"}}
		req := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/forgot-password", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "192.0.2." + string(rune('1'+i)) + ":5000"
		req = req.WithContext(middleware.WithTenant(req.Context(), tenant))
		rec := httptest.NewRecorder()
		ah.ForgotPasswordSubmit(rec, req)
		if i == 4 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 5th forgot-password across rotating IPs to return 429, got %d", rec.Code)
		}
	}

	// 4. Password reset revokes existing sessions
	_ = repo.CreateAdminSession(context.Background(), tenant.ID, uid, "old-sess-hash", time.Now().Add(time.Hour))
	chID := "reset-ch-1"
	scope := "adminreset:" + tenant.ID.String() + ":" + uid.String()
	entryRaw, _ := json.Marshal(otpCacheEntry{
		TenantID: tenant.ID, UserID: uid, Email: "admin@kabarak.ac.ke",
		CodeHash: crypto.HashOTP(pepper, scope, "654321"), Purpose: "admin_reset",
	})
	_ = c.Set(context.Background(), "otp:adminreset:"+chID, string(entryRaw), 10*time.Minute)
	pendingTok, _ := middleware.SignPayload(cfg.SessionSecret, middleware.PendingChallenge{
		TenantID: tenant.ID, Purpose: "admin_reset", Subject: chID, ExpiresAt: time.Now().Add(time.Minute).Unix(),
	})
	rForm := url.Values{"reset_code": {"654321"}, "password": {"NewStrongPass2026!"}}
	rReq := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/reset-password", strings.NewReader(rForm.Encode()))
	rReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rReq.AddCookie(&http.Cookie{Name: middleware.PendingCookieName, Value: pendingTok})
	rReq = rReq.WithContext(middleware.WithTenant(rReq.Context(), tenant))
	rRec := httptest.NewRecorder()
	ah.ResetPasswordSubmit(rRec, rReq)
	if rRec.Code != http.StatusSeeOther || len(repo.sessions) != 0 {
		t.Fatalf("expected password reset to revoke all sessions, code=%d remaining=%d", rRec.Code, len(repo.sessions))
	}

	// 5. IPRateLimit before AnonymousCastGuard enforces 429 while still stripping cookies & IP
	var sawCookie, sawRemote string
	guarded := middleware.IPRateLimit(rl, "cast_test", 1, time.Minute, false, pepper, true)(
		middleware.AnonymousCastGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sawCookie = r.Header.Get("Cookie")
			sawRemote = r.RemoteAddr
			w.WriteHeader(http.StatusOK)
		})),
	)
	g1 := httptest.NewRequest(http.MethodPost, "/cast", nil)
	g1.RemoteAddr = "203.0.113.77:9999"
	g1.Header.Set("Cookie", "chaguzi_admin=secret")
	rec1 := httptest.NewRecorder()
	guarded.ServeHTTP(rec1, g1)
	if rec1.Code != http.StatusOK || sawCookie != "" || sawRemote != "" {
		t.Fatalf("expected AnonymousCastGuard to strip Cookie & RemoteAddr, code=%d cookie=%q remote=%q", rec1.Code, sawCookie, sawRemote)
	}
	g2 := httptest.NewRequest(http.MethodPost, "/cast", nil)
	g2.RemoteAddr = "203.0.113.77:9999"
	rec2 := httptest.NewRecorder()
	guarded.ServeHTTP(rec2, g2)
	if rec2.Code != http.StatusTooManyRequests || rec2.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 2nd cast request to return 429 + Retry-After, got %d", rec2.Code)
	}
}
