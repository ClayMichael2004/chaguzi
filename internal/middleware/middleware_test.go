package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/store"
	"github.com/google/uuid"
)

type stubTenantLookup struct {
	tenants map[string]domain.Tenant
}

func (s stubTenantLookup) GetTenantBySlug(_ context.Context, slug string) (domain.Tenant, error) {
	t, ok := s.tenants[slug]
	if !ok {
		return domain.Tenant{}, store.ErrNotFound
	}
	return t, nil
}

type stubSessionStore struct {
	session domain.AdminSession
	user    domain.OrgUser
}

func (s stubSessionStore) GetAdminSession(_ context.Context, tenantID uuid.UUID, tokenHash string) (domain.AdminSession, error) {
	if s.session.TenantID != tenantID || s.session.TokenHash != tokenHash {
		return domain.AdminSession{}, store.ErrNotFound
	}
	return s.session, nil
}

func (s stubSessionStore) GetUserByID(_ context.Context, tenantID, userID uuid.UUID) (domain.OrgUser, error) {
	if s.user.TenantID != tenantID || s.user.ID != userID {
		return domain.OrgUser{}, store.ErrNotFound
	}
	return s.user, nil
}

func TestSecurityHeadersAndCSP(t *testing.T) {
	h := SecurityHeaders("https://media.chaguzi.app", true)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if CSPNonce(r.Context()) == "" {
			t.Fatal("expected CSP nonce in context")
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "https://media.chaguzi.app") {
		t.Fatalf("unexpected CSP header: %s", csp)
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("expected no-referrer policy")
	}
}

func TestCSRFProtectionAndExemptCast(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	mw := CSRF(secret, false, "/ballot/cast")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(CSRFToken(r.Context())))
	}))

	// 1. GET issues CSRF cookie + token
	getReq := httptest.NewRequest(http.MethodGet, "/o/demo/admin", nil)
	getRec := httptest.NewRecorder()
	mw.ServeHTTP(getRec, getReq)
	token := getRec.Body.String()
	cookies := getRec.Result().Cookies()
	if len(cookies) == 0 || token == "" {
		t.Fatal("expected CSRF cookie and token")
	}

	// 2. POST without token is rejected
	badPost := httptest.NewRequest(http.MethodPost, "/o/demo/admin", nil)
	badPost.AddCookie(cookies[0])
	badRec := httptest.NewRecorder()
	mw.ServeHTTP(badRec, badPost)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for missing CSRF token, got %d", badRec.Code)
	}

	// 3. POST with valid cookie + header succeeds
	goodPost := httptest.NewRequest(http.MethodPost, "/o/demo/admin", nil)
	goodPost.AddCookie(cookies[0])
	goodPost.Header.Set("X-CSRF-Token", token)
	goodRec := httptest.NewRecorder()
	mw.ServeHTTP(goodRec, goodPost)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid CSRF token, got %d", goodRec.Code)
	}

	// 4. Anonymous /ballot/cast bypasses cookie CSRF
	castReq := httptest.NewRequest(http.MethodPost, "/o/demo/e/guild/ballot/cast", nil)
	castRec := httptest.NewRecorder()
	mw.ServeHTTP(castRec, castReq)
	if castRec.Code != http.StatusOK {
		t.Fatalf("expected /ballot/cast exemption to allow POST, got %d", castRec.Code)
	}
}

func TestTenantIsolationAndRBAC(t *testing.T) {
	t1 := domain.Tenant{ID: uuid.New(), Slug: "kabarak", Name: "Kabarak"}
	t2 := domain.Tenant{ID: uuid.New(), Slug: "egerton", Name: "Egerton"}
	lookup := stubTenantLookup{tenants: map[string]domain.Tenant{"kabarak": t1, "egerton": t2}}

	pepper := []byte("pepper")
	rawTok := "admin-session-token"
	uid := uuid.New()
	sessions := stubSessionStore{
		session: domain.AdminSession{TenantID: t1.ID, UserID: uid, TokenHash: crypto.HashIdentifier(pepper, rawTok), ExpiresAt: time.Now().Add(time.Hour)},
		user:    domain.OrgUser{ID: uid, TenantID: t1.ID, Role: domain.RoleObserver, IsActive: true},
	}

	mux := http.NewServeMux()
	mux.Handle("/o/{orgSlug}/admin", RequireTenant(lookup, "")(
		RequireAdmin(sessions, pepper, domain.RoleOwner)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})),
	))

	// Observer trying owner-only endpoint gets 403
	req1 := httptest.NewRequest(http.MethodGet, "/o/kabarak/admin", nil)
	req1.AddCookie(&http.Cookie{Name: AdminCookieName, Value: rawTok})
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for observer on owner route, got %d", rec1.Code)
	}

	// Session from tenant 1 used on tenant 2 redirects to tenant 2 login
	req2 := httptest.NewRequest(http.MethodGet, "/o/egerton/admin", nil)
	req2.AddCookie(&http.Cookie{Name: AdminCookieName, Value: rawTok})
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusSeeOther {
		t.Fatalf("expected cross-tenant session to redirect (303), got %d", rec2.Code)
	}
}

func TestAnonymousCastGuardStripsPII(t *testing.T) {
	h := AnonymousCastGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RemoteAddr != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("User-Agent") != "" {
			t.Fatal("expected identifying headers and IP to be stripped")
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/cast", nil)
	req.RemoteAddr = "197.232.1.1:443"
	req.Header.Set("Cookie", "chaguzi_voter=secret")
	req.Header.Set("X-Forwarded-For", "197.232.1.1")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d", rec.Code)
	}
}
