package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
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
	for _, must := range []string{"frame-ancestors 'none'", "object-src 'none'", "base-uri 'none'", "https://media.chaguzi.app"} {
		if !strings.Contains(csp, must) {
			t.Fatalf("CSP missing %q: %s", must, csp)
		}
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("expected no-referrer policy")
	}
	if rec.Header().Get("Strict-Transport-Security") == "" {
		t.Fatal("expected HSTS header when enableHSTS=true")
	}
}

func TestCSRFProtectionSecFetchSiteAndExemptCast(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	mw := CSRF(secret, false, "/ballot/cast")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(CSRFToken(r.Context())))
	}))

	getReq := httptest.NewRequest(http.MethodGet, "/o/demo/admin", nil)
	getRec := httptest.NewRecorder()
	mw.ServeHTTP(getRec, getReq)
	token := getRec.Body.String()
	cookies := getRec.Result().Cookies()
	if len(cookies) == 0 || token == "" {
		t.Fatal("expected CSRF cookie and token")
	}

	// Missing token -> 403
	badPost := httptest.NewRequest(http.MethodPost, "/o/demo/admin", nil)
	badPost.AddCookie(cookies[0])
	badRec := httptest.NewRecorder()
	mw.ServeHTTP(badRec, badPost)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for missing CSRF token, got %d", badRec.Code)
	}

	// Cross-site Sec-Fetch-Site MUST be blocked even with valid CSRF token
	crossSite := httptest.NewRequest(http.MethodPost, "/o/demo/admin", nil)
	crossSite.AddCookie(cookies[0])
	crossSite.Header.Set("X-CSRF-Token", token)
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	crossRec := httptest.NewRecorder()
	mw.ServeHTTP(crossRec, crossSite)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for Sec-Fetch-Site: cross-site, got %d", crossRec.Code)
	}

	// Valid same-origin POST -> 200
	goodPost := httptest.NewRequest(http.MethodPost, "/o/demo/admin", nil)
	goodPost.AddCookie(cookies[0])
	goodPost.Header.Set("X-CSRF-Token", token)
	goodPost.Header.Set("Sec-Fetch-Site", "same-origin")
	goodRec := httptest.NewRecorder()
	mw.ServeHTTP(goodRec, goodPost)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid CSRF token, got %d", goodRec.Code)
	}

	// Form-submitted CSRF token -> 200
	form := url.Values{"csrf_token": {token}}
	formPost := httptest.NewRequest(http.MethodPost, "/o/demo/admin", strings.NewReader(form.Encode()))
	formPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formPost.AddCookie(cookies[0])
	formRec := httptest.NewRecorder()
	mw.ServeHTTP(formRec, formPost)
	if formRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for form CSRF token, got %d", formRec.Code)
	}

	// Anonymous /ballot/cast bypasses cookie CSRF
	castReq := httptest.NewRequest(http.MethodPost, "/o/demo/e/guild/ballot/cast", nil)
	castRec := httptest.NewRecorder()
	mw.ServeHTTP(castRec, castReq)
	if castRec.Code != http.StatusOK {
		t.Fatalf("expected /ballot/cast exemption to allow POST, got %d", castRec.Code)
	}
}

func TestTenantSubdomainIsolationRBACAndVoterSession(t *testing.T) {
	t1 := domain.Tenant{ID: uuid.New(), Slug: "kabarak", Name: "Kabarak"}
	t2 := domain.Tenant{ID: uuid.New(), Slug: "egerton", Name: "Egerton"}
	lookup := stubTenantLookup{tenants: map[string]domain.Tenant{"kabarak": t1, "egerton": t2}}

	// Subdomain resolution + unknown slug 404
	subHandler := RequireTenant(lookup, "chaguzi.app")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ := CurrentTenant(r.Context())
		_, _ = w.Write([]byte(got.Slug))
	}))
	subReq := httptest.NewRequest(http.MethodGet, "/admin", nil)
	subReq.Host = "kabarak.chaguzi.app"
	subRec := httptest.NewRecorder()
	subHandler.ServeHTTP(subRec, subReq)
	if subRec.Code != http.StatusOK || subRec.Body.String() != "kabarak" {
		t.Fatalf("expected subdomain tenant kabarak, got %d %q", subRec.Code, subRec.Body.String())
	}

	unknownReq := httptest.NewRequest(http.MethodGet, "/admin", nil)
	unknownReq.Host = "unknown.chaguzi.app"
	unknownRec := httptest.NewRecorder()
	subHandler.ServeHTTP(unknownRec, unknownReq)
	if unknownRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown tenant, got %d", unknownRec.Code)
	}

	// RBAC & cross-tenant admin session isolation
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

	req1 := httptest.NewRequest(http.MethodGet, "/o/kabarak/admin", nil)
	req1.AddCookie(&http.Cookie{Name: AdminCookieName, Value: rawTok})
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for observer on owner route, got %d", rec1.Code)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/o/egerton/admin", nil)
	req2.AddCookie(&http.Cookie{Name: AdminCookieName, Value: rawTok})
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusSeeOther {
		t.Fatalf("expected cross-tenant session to redirect (303), got %d", rec2.Code)
	}

	// Voter session cookie tampering, expiry, and cross-tenant rejection
	secret := []byte("0123456789abcdef0123456789abcdef")
	voterMux := http.NewServeMux()
	voterMux.Handle("/o/{orgSlug}/ballot", RequireTenant(lookup, "")(
		RequireVoter(secret)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})),
	))

	validCookie, _ := SignPayload(secret, VoterClaims{
		TenantID: t1.ID, ElectionID: uuid.New(), VoterID: uuid.New(), ExpiresAt: time.Now().Add(time.Minute).Unix(),
	})
	expiredCookie, _ := SignPayload(secret, VoterClaims{
		TenantID: t1.ID, ElectionID: uuid.New(), VoterID: uuid.New(), ExpiresAt: time.Now().Add(-time.Minute).Unix(),
	})

	// Cross-tenant voter cookie MUST fail with 401
	vCross := httptest.NewRequest(http.MethodGet, "/o/egerton/ballot", nil)
	vCross.AddCookie(&http.Cookie{Name: VoterCookieName, Value: validCookie})
	vCrossRec := httptest.NewRecorder()
	voterMux.ServeHTTP(vCrossRec, vCross)
	if vCrossRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for cross-tenant voter cookie, got %d", vCrossRec.Code)
	}

	// Expired voter cookie MUST fail with 401
	vExp := httptest.NewRequest(http.MethodGet, "/o/kabarak/ballot", nil)
	vExp.AddCookie(&http.Cookie{Name: VoterCookieName, Value: expiredCookie})
	vExpRec := httptest.NewRecorder()
	voterMux.ServeHTTP(vExpRec, vExp)
	if vExpRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired voter cookie, got %d", vExpRec.Code)
	}

	// Tampered voter cookie MUST fail with 401
	vTamper := httptest.NewRequest(http.MethodGet, "/o/kabarak/ballot", nil)
	vTamper.AddCookie(&http.Cookie{Name: VoterCookieName, Value: validCookie + "tamper"})
	vTamperRec := httptest.NewRecorder()
	voterMux.ServeHTTP(vTamperRec, vTamper)
	if vTamperRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for tampered voter cookie, got %d", vTamperRec.Code)
	}
}

func TestAnonymousCastGuardStripsPIIAndTurnstileVerifier(t *testing.T) {
	h := AnonymousCastGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, hdr := range []string{"Cookie", "Authorization", "X-Forwarded-For", "X-Real-Ip", "Cf-Connecting-Ip", "User-Agent", "Referer"} {
			if r.Header.Get(hdr) != "" {
				t.Fatalf("header %s was not stripped", hdr)
			}
		}
		if r.RemoteAddr != "" {
			t.Fatal("RemoteAddr was not stripped")
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/cast", nil)
	req.RemoteAddr = "197.232.1.1:443"
	req.Header.Set("Cookie", "chaguzi_voter=secret")
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("X-Forwarded-For", "197.232.1.1")
	req.Header.Set("CF-Connecting-IP", "197.232.1.1")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Referer", "https://kabarak.chaguzi.app/ballot")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d", rec.Code)
	}

	// Turnstile HTTP test
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.FormValue("response") == "good-token" {
			_, _ = w.Write([]byte(`{"success":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":false}`))
	}))
	defer srv.Close()

	tv := NewTurnstileVerifier("secret-key")
	tv.endpoint = srv.URL

	if ok, err := tv.Verify(context.Background(), "", "1.2.3.4"); err != nil || ok {
		t.Fatal("expected empty Turnstile token to fail")
	}
	if ok, err := tv.Verify(context.Background(), "bad-token", "1.2.3.4"); err != nil || ok {
		t.Fatal("expected invalid Turnstile token to fail")
	}
	if ok, err := tv.Verify(context.Background(), "good-token", "1.2.3.4"); err != nil || !ok {
		t.Fatal("expected valid Turnstile token to pass")
	}
}

type countingTenantLookup struct {
	calls atomic.Int32
	data  map[string]domain.Tenant
}

func (c *countingTenantLookup) GetTenantBySlug(_ context.Context, slug string) (domain.Tenant, error) {
	c.calls.Add(1)
	t, ok := c.data[slug]
	if !ok {
		return domain.Tenant{}, store.ErrNotFound
	}
	return t, nil
}

func TestCachedTenantLookupHitExpiryInvalidateAndConcurrency(t *testing.T) {
	t1 := domain.Tenant{ID: uuid.New(), Slug: "kabarak", Name: "Kabarak"}
	inner := &countingTenantLookup{data: map[string]domain.Tenant{"kabarak": t1}}
	now := time.Unix(1700000000, 0)
	cached := NewCachedTenantLookup(inner, 30*time.Second)
	cached.now = func() time.Time { return now }

	// First lookup hits inner, second hits cache
	if _, err := cached.GetTenantBySlug(context.Background(), "kabarak"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := cached.GetTenantBySlug(context.Background(), "KABARAK"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if inner.calls.Load() != 1 {
		t.Fatalf("expected 1 inner lookup on cache hit, got %d", inner.calls.Load())
	}

	// NotFound must NOT be cached
	if _, err := cached.GetTenantBySlug(context.Background(), "missing"); err != store.ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if _, err := cached.GetTenantBySlug(context.Background(), "missing"); err != store.ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if inner.calls.Load() != 3 {
		t.Fatalf("expected ErrNotFound not to be cached (calls=3), got %d", inner.calls.Load())
	}

	// Invalidate forces refresh
	cached.Invalidate("kabarak")
	if _, err := cached.GetTenantBySlug(context.Background(), "kabarak"); err != nil {
		t.Fatalf("unexpected error after invalidate: %v", err)
	}
	if inner.calls.Load() != 4 {
		t.Fatalf("expected 4 calls after invalidate, got %d", inner.calls.Load())
	}

	// TTL expiry forces refresh
	now = now.Add(31 * time.Second)
	if _, err := cached.GetTenantBySlug(context.Background(), "kabarak"); err != nil {
		t.Fatalf("unexpected error after expiry: %v", err)
	}
	if inner.calls.Load() != 5 {
		t.Fatalf("expected 5 calls after TTL expiry, got %d", inner.calls.Load())
	}

	// Concurrent safety
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = cached.GetTenantBySlug(context.Background(), "kabarak")
			}
		}()
	}
	wg.Wait()
}

type fastPathSessionStore struct {
	session   domain.AdminSession
	user      domain.OrgUser
	joinCalls atomic.Int32
	oldCalls  atomic.Int32
}

func (f *fastPathSessionStore) GetAdminSession(_ context.Context, _ uuid.UUID, _ string) (domain.AdminSession, error) {
	f.oldCalls.Add(1)
	return domain.AdminSession{}, store.ErrNotFound
}

func (f *fastPathSessionStore) GetUserByID(_ context.Context, _, _ uuid.UUID) (domain.OrgUser, error) {
	f.oldCalls.Add(1)
	return domain.OrgUser{}, store.ErrNotFound
}

func (f *fastPathSessionStore) GetAdminSessionWithUser(_ context.Context, tenantID uuid.UUID, tokenHash string) (domain.AdminSession, domain.OrgUser, error) {
	f.joinCalls.Add(1)
	if f.session.TenantID != tenantID || f.session.TokenHash != tokenHash {
		return domain.AdminSession{}, domain.OrgUser{}, store.ErrNotFound
	}
	return f.session, f.user, nil
}

func TestRequireAdminUsesSingleQueryFastPath(t *testing.T) {
	t1 := domain.Tenant{ID: uuid.New(), Slug: "kabarak", Name: "Kabarak"}
	pepper := []byte("pepper")
	rawTok := "fast-tok"
	uid := uuid.New()
	fs := &fastPathSessionStore{
		session: domain.AdminSession{TenantID: t1.ID, UserID: uid, TokenHash: crypto.HashIdentifier(pepper, rawTok)},
		user:    domain.OrgUser{ID: uid, TenantID: t1.ID, Role: domain.RoleOwner, IsActive: true},
	}

	mw := RequireAdmin(fs, pepper, domain.RoleOwner)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := CurrentAdmin(r.Context())
		if !ok || u.ID != uid {
			t.Fatal("expected authenticated admin in context")
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/o/kabarak/admin", nil)
	req = req.WithContext(WithTenant(req.Context(), t1))
	req.AddCookie(&http.Cookie{Name: AdminCookieName, Value: rawTok})
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || fs.joinCalls.Load() != 1 || fs.oldCalls.Load() != 0 {
		t.Fatalf("expected 200 via single JOIN query, got code=%d join=%d old=%d", rec.Code, fs.joinCalls.Load(), fs.oldCalls.Load())
	}

	// Inactive user MUST redirect even via fast path
	fs.user.IsActive = false
	recInactive := httptest.NewRecorder()
	mw.ServeHTTP(recInactive, req)
	if recInactive.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect for inactive admin, got %d", recInactive.Code)
	}

	// Active user with insufficient role MUST return 403
	fs.user.IsActive = true
	fs.user.Role = domain.RoleObserver
	recRole := httptest.NewRecorder()
	mw.ServeHTTP(recRole, req)
	if recRole.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for observer on owner route, got %d", recRole.Code)
	}
}

func BenchmarkCachedTenantLookup(b *testing.B) {
	t1 := domain.Tenant{ID: uuid.New(), Slug: "kabarak", Name: "Kabarak"}
	cached := NewCachedTenantLookup(stubTenantLookup{tenants: map[string]domain.Tenant{"kabarak": t1}}, 30*time.Second)
	_, _ = cached.GetTenantBySlug(context.Background(), "kabarak")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = cached.GetTenantBySlug(context.Background(), "kabarak")
	}
}
