package handler

import (
	"context"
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
	"github.com/ClayMichael2004/chaguzi/internal/store"
	"github.com/google/uuid"
)

type memAdminUserRepo struct {
	users    map[string]domain.OrgUser
	sessions map[string]domain.AdminSession
}

func newMemAdminUserRepo() *memAdminUserRepo {
	return &memAdminUserRepo{
		users:    make(map[string]domain.OrgUser),
		sessions: make(map[string]domain.AdminSession),
	}
}

func (m *memAdminUserRepo) GetUserByEmail(_ context.Context, tenantID uuid.UUID, email string) (domain.OrgUser, error) {
	u, ok := m.users[tenantID.String()+":"+strings.ToLower(email)]
	if !ok {
		return u, store.ErrNotFound
	}
	return u, nil
}

func (m *memAdminUserRepo) GetUserByID(_ context.Context, tenantID, userID uuid.UUID) (domain.OrgUser, error) {
	for _, u := range m.users {
		if u.TenantID == tenantID && u.ID == userID {
			return u, nil
		}
	}
	return domain.OrgUser{}, store.ErrNotFound
}

func (m *memAdminUserRepo) ListUsers(_ context.Context, tenantID uuid.UUID) ([]domain.OrgUser, error) {
	var out []domain.OrgUser
	for _, u := range m.users {
		if u.TenantID == tenantID {
			out = append(out, u)
		}
	}
	return out, nil
}

func (m *memAdminUserRepo) UpdateUserProfile(_ context.Context, tenantID, userID uuid.UUID, fullName, email, avatarKey, passwordHash string) error {
	return nil
}

func (m *memAdminUserRepo) UpdateUserPassword(_ context.Context, tenantID, userID uuid.UUID, passwordHash string) error {
	for k, u := range m.users {
		if u.TenantID == tenantID && u.ID == userID {
			u.PasswordHash = passwordHash
			m.users[k] = u
			return nil
		}
	}
	return store.ErrNotFound
}

func (m *memAdminUserRepo) CreateInvitation(_ context.Context, tenantID uuid.UUID, email string, role domain.OrgRole, tokenHash string, expiresAt time.Time) (domain.OrgInvitation, error) {
	return domain.OrgInvitation{ID: uuid.New(), TenantID: tenantID, Email: email, Role: role, TokenHash: tokenHash, ExpiresAt: expiresAt}, nil
}

func (m *memAdminUserRepo) AcceptInvitation(_ context.Context, _ uuid.UUID, tokenHash, fullName, passwordHash string) (domain.OrgUser, error) {
	return domain.OrgUser{}, store.ErrNotFound
}

func (m *memAdminUserRepo) UpdateUserRole(_ context.Context, tenantID, userID uuid.UUID, role domain.OrgRole, active bool) error {
	return nil
}

func (m *memAdminUserRepo) CreateAdminSession(_ context.Context, tenantID, userID uuid.UUID, tokenHash string, expiresAt time.Time) error {
	m.sessions[tokenHash] = domain.AdminSession{ID: uuid.New(), TenantID: tenantID, UserID: userID, TokenHash: tokenHash, ExpiresAt: expiresAt}
	return nil
}

func (m *memAdminUserRepo) DeleteAdminSession(_ context.Context, _ uuid.UUID, tokenHash string) error {
	delete(m.sessions, tokenHash)
	return nil
}

func (m *memAdminUserRepo) DeleteUserSessions(_ context.Context, tenantID, userID uuid.UUID) error {
	for k, s := range m.sessions {
		if s.TenantID == tenantID && s.UserID == userID {
			delete(m.sessions, k)
		}
	}
	return nil
}

type stubOrgCreator struct{}

func (stubOrgCreator) CreateOrganizationWithOwner(_ context.Context, slug, name, allowedDomain, ownerName, ownerEmail, passwordHash string) (domain.Tenant, domain.OrgUser, error) {
	t := domain.Tenant{ID: uuid.New(), Slug: slug, Name: name, AllowedEmailDomain: allowedDomain}
	u := domain.OrgUser{ID: uuid.New(), TenantID: t.ID, FullName: ownerName, Email: ownerEmail, PasswordHash: passwordHash, Role: domain.RoleOwner, IsActive: true}
	return t, u, nil
}

func TestOrgOnboardingAndAdmin2FAFlow(t *testing.T) {
	cfg := &config.Config{
		SessionSecret: []byte("0123456789abcdef0123456789abcdef"),
		OTPPepper:     []byte("test-otp-pepper-0123456789"),
		CookieSecure:  false,
	}

	pub := NewPublicHandler(stubOrgCreator{}, nil, false)
	form := url.Values{
		"org_name":       {"Kabarak University"},
		"org_slug":       {"kabarak"},
		"allowed_domain": {"kabarak.ac.ke"},
		"owner_name":     {"Grace Wanjiku"},
		"owner_email":    {"grace@kabarak.ac.ke"},
		"password":       {"StrongPass2026!"},
	}
	req := httptest.NewRequest(http.MethodPost, "/setup", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	pub.SetupOrg(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/o/kabarak/admin/login" {
		t.Fatalf("expected redirect to admin login, got %d %s", rec.Code, rec.Header().Get("Location"))
	}

	// Admin 2FA flow
	tenant := domain.Tenant{ID: uuid.New(), Slug: "kabarak", Name: "Kabarak University"}
	pwHash, _ := crypto.HashPassword("StrongPass2026!")
	repo := newMemAdminUserRepo()
	uid := uuid.New()
	repo.users[tenant.ID.String()+":grace@kabarak.ac.ke"] = domain.OrgUser{
		ID: uid, TenantID: tenant.ID, FullName: "Grace Wanjiku", Email: "grace@kabarak.ac.ke",
		PasswordHash: pwHash, Role: domain.RoleOwner, IsActive: true,
	}

	cs := mailer.NewConsoleSender()
	c := cache.NewMemoryStore()
	st, _ := storage.NewLocalStore(t.TempDir(), "http://localhost/media")
	ah := NewAdminAuthHandler(cfg, repo, nil, c, cs, st)

	loginForm := url.Values{"email": {"grace@kabarak.ac.ke"}, "password": {"StrongPass2026!"}}
	lReq := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/login", strings.NewReader(loginForm.Encode()))
	lReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	lReq = lReq.WithContext(middleware.WithTenant(lReq.Context(), tenant))
	lRec := httptest.NewRecorder()
	ah.LoginSubmit(lRec, lReq)
	if lRec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 after password verify, got %d", lRec.Code)
	}

	lastMsg, ok := cs.Last()
	if !ok || len(lastMsg.Code) != 6 {
		t.Fatal("expected 6-digit 2FA OTP email to be dispatched")
	}

	var pendingCookie *http.Cookie
	for _, ck := range lRec.Result().Cookies() {
		if ck.Name == middleware.PendingCookieName {
			pendingCookie = ck
		}
	}
	if pendingCookie == nil {
		t.Fatal("expected pending 2FA cookie")
	}

	// Wrong OTP fails
	badOTP := url.Values{"otp_code": {"000000"}}
	if lastMsg.Code == "000000" {
		badOTP.Set("otp_code", "111111")
	}
	bReq := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/verify-otp", strings.NewReader(badOTP.Encode()))
	bReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	bReq.AddCookie(pendingCookie)
	bReq = bReq.WithContext(middleware.WithTenant(bReq.Context(), tenant))
	bRec := httptest.NewRecorder()
	ah.VerifyOTPSubmit(bRec, bReq)
	if bRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong OTP, got %d", bRec.Code)
	}

	// Correct OTP issues session cookie
	goodOTP := url.Values{"otp_code": {lastMsg.Code}}
	gReq := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/verify-otp", strings.NewReader(goodOTP.Encode()))
	gReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	gReq.AddCookie(pendingCookie)
	gReq = gReq.WithContext(middleware.WithTenant(gReq.Context(), tenant))
	gRec := httptest.NewRecorder()
	ah.VerifyOTPSubmit(gRec, gReq)
	if gRec.Code != http.StatusSeeOther || gRec.Header().Get("Location") != "/o/kabarak/admin" {
		t.Fatalf("expected redirect to dashboard, got %d", gRec.Code)
	}
	if len(repo.sessions) != 1 {
		t.Fatalf("expected 1 DB session created, got %d", len(repo.sessions))
	}
}
