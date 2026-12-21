package handler

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/web/templates"
	"github.com/google/uuid"
)

const (
	adminOTPTTL       = 10 * time.Minute
	maxOTPAttempts    = 5
	adminSessionHours = 8
)

type AdminUserRepo interface {
	GetUserByEmail(ctx context.Context, tenantID uuid.UUID, email string) (domain.OrgUser, error)
	GetUserByID(ctx context.Context, tenantID, userID uuid.UUID) (domain.OrgUser, error)
	ListUsers(ctx context.Context, tenantID uuid.UUID) ([]domain.OrgUser, error)
	UpdateUserProfile(ctx context.Context, tenantID, userID uuid.UUID, fullName, email, avatarKey, passwordHash string) error
	UpdateUserPassword(ctx context.Context, tenantID, userID uuid.UUID, passwordHash string) error
	CreateInvitation(ctx context.Context, tenantID uuid.UUID, email string, role domain.OrgRole, tokenHash string, expiresAt time.Time) (domain.OrgInvitation, error)
	AcceptInvitation(ctx context.Context, tenantID uuid.UUID, tokenHash, fullName, passwordHash string) (domain.OrgUser, error)
	UpdateUserRole(ctx context.Context, tenantID, userID uuid.UUID, role domain.OrgRole, active bool) error
	CreateAdminSession(ctx context.Context, tenantID, userID uuid.UUID, tokenHash string, expiresAt time.Time) error
	DeleteAdminSession(ctx context.Context, tenantID uuid.UUID, tokenHash string) error
	DeleteUserSessions(ctx context.Context, tenantID, userID uuid.UUID) error
}

// dummyPasswordHash prevents user-enumeration timing leaks on missing/inactive accounts.
var dummyPasswordHash = func() string {
	buf := make([]byte, 16)
	_, _ = crand.Read(buf)
	h, err := crypto.HashPassword(hex.EncodeToString(buf))
	if err != nil {
		return ""
	}
	return h
}()

func (h *AdminAuthHandler) otpTTL() time.Duration {
	if h.cfg != nil && h.cfg.OTPTTL > 0 {
		return h.cfg.OTPTTL
	}
	return adminOTPTTL
}

func (h *AdminAuthHandler) adminSessionTTL() time.Duration {
	if h.cfg != nil && h.cfg.AdminSessionTTL > 0 {
		return h.cfg.AdminSessionTTL
	}
	return adminSessionHours * time.Hour
}

type otpCacheEntry struct {
	TenantID uuid.UUID `json:"t"`
	UserID   uuid.UUID `json:"u"`
	Email    string    `json:"e"`
	CodeHash string    `json:"h"`
	Attempts int       `json:"a"`
	Purpose  string    `json:"p"`
}

type AdminAuthHandler struct {
	cfg     *config.Config
	users   AdminUserRepo
	audit   AuditAppender
	cache   cache.Store
	limiter *cache.RateLimiter
	mailer  mailer.Sender
	storage storage.ObjectStore
}

func NewAdminAuthHandler(
	cfg *config.Config,
	users AdminUserRepo,
	audit AuditAppender,
	c cache.Store,
	mail mailer.Sender,
	st storage.ObjectStore,
) *AdminAuthHandler {
	return &AdminAuthHandler{
		cfg:     cfg,
		users:   users,
		audit:   audit,
		cache:   c,
		limiter: cache.NewRateLimiter(c),
		mailer:  mail,
		storage: st,
	}
}

func (h *AdminAuthHandler) LoginForm(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Admin Sign In", nil)
	meta.RightNote = "Administrator Portal"
	render(w, r, http.StatusOK, templates.AdminLoginPage(meta, tenant.Slug, ""))
}

func (h *AdminAuthHandler) LoginSubmit(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}

	renderErr := func(status int, msg string) {
		meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Admin Sign In", nil)
		meta.RightNote = "Administrator Portal"
		render(w, r, status, templates.AdminLoginPage(meta, tenant.Slug, msg))
	}

	ip := clientIP(r, h.cfg.TrustProxyHeaders)
	if allowed, _, retryAfter, _ := h.limiter.AllowWithRetry(r.Context(), "admin_login_ip", ip, 15, 5*time.Minute); !allowed {
		middleware.SetRetryAfter(w, retryAfter)
		renderErr(http.StatusTooManyRequests, "Too many sign-in attempts. Wait a few minutes and try again.")
		return
	}

	email, err := mailer.ValidateEmail(r.FormValue("email"))
	password := r.FormValue("password")
	if err != nil || password == "" {
		renderErr(http.StatusUnauthorized, "Invalid email or password.")
		return
	}

	emailHash := crypto.HashIdentifier(h.cfg.OTPPepper, email)
	if allowed, _, retryAfter, _ := h.limiter.AllowWithRetry(r.Context(), "admin_login_acct", tenant.ID.String()+":"+emailHash, 8, 15*time.Minute); !allowed {
		middleware.SetRetryAfter(w, retryAfter)
		renderErr(http.StatusTooManyRequests, "Too many sign-in attempts for this account. Wait a few minutes and try again.")
		return
	}

	user, err := h.users.GetUserByEmail(r.Context(), tenant.ID, email)
	if err != nil || !user.IsActive {
		if dummyPasswordHash != "" {
			_, _ = crypto.VerifyPassword(password, dummyPasswordHash)
		}
		renderErr(http.StatusUnauthorized, "Invalid email or password.")
		return
	}
	match, err := crypto.VerifyPassword(password, user.PasswordHash)
	if err != nil || !match {
		if h.audit != nil {
			_ = h.audit.Append(r.Context(), tenant.ID, nil, &user.ID, string(user.Role), "ADMIN_LOGIN_FAILED", map[string]any{})
		}
		renderErr(http.StatusUnauthorized, "Invalid email or password.")
		return
	}

	code, err := crypto.GenerateOTP()
	if err != nil {
		renderErr(http.StatusInternalServerError, "Unable to generate security code.")
		return
	}
	challengeID, err := crypto.RandomTokenHex(24)
	if err != nil {
		renderErr(http.StatusInternalServerError, "Unable to create verification challenge.")
		return
	}

	scope := "admin2fa:" + tenant.ID.String() + ":" + user.ID.String()
	entry := otpCacheEntry{
		TenantID: tenant.ID,
		UserID:   user.ID,
		Email:    user.Email,
		CodeHash: crypto.HashOTP(h.cfg.OTPPepper, scope, code),
		Purpose:  "admin_2fa",
	}
	ttl := h.otpTTL()
	rawEntry, _ := json.Marshal(entry)
	if err := h.cache.Set(r.Context(), "otp:admin2fa:"+challengeID, string(rawEntry), ttl); err != nil {
		renderErr(http.StatusInternalServerError, "Unable to store verification challenge.")
		return
	}

	if err := h.mailer.SendOTP(r.Context(), mailer.OTPMessage{
		To:        user.Email,
		OrgName:   tenant.Name,
		Purpose:   "Administrator Sign-In Code",
		Code:      code,
		ExpiresIn: fmt.Sprintf("%d minutes", int(ttl.Minutes())),
	}); err != nil {
		renderErr(http.StatusBadGateway, "Unable to deliver verification email.")
		return
	}

	pendingTok, _ := middleware.SignPayload(h.cfg.SessionSecret, middleware.PendingChallenge{
		TenantID:  tenant.ID,
		UserID:    user.ID,
		Purpose:   "admin_2fa",
		Subject:   challengeID,
		ExpiresAt: time.Now().Add(ttl).Unix(),
	})
	http.SetCookie(w, &http.Cookie{
		Name:     middleware.PendingCookieName,
		Value:    pendingTok,
		Path:     "/o/" + tenant.Slug + "/admin",
		HttpOnly: true,
		Secure:   h.cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(ttl.Seconds()),
	})

	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/verify-otp", http.StatusSeeOther)
}

func (h *AdminAuthHandler) VerifyOTPForm(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	entry, _, valid := h.loadPendingOTP(r, tenant, "admin_2fa")
	if !valid {
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/login", http.StatusSeeOther)
		return
	}
	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Verify Code", nil)
	render(w, r, http.StatusOK, templates.AdminVerifyOTPPage(meta, tenant.Slug, mailer.MaskEmail(entry.Email), ""))
}

func (h *AdminAuthHandler) VerifyOTPSubmit(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	entry, cacheKey, valid := h.loadPendingOTP(r, tenant, "admin_2fa")
	if !valid {
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/login", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}

	renderErr := func(status int, msg string) {
		meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Verify Code", nil)
		render(w, r, status, templates.AdminVerifyOTPPage(meta, tenant.Slug, mailer.MaskEmail(entry.Email), msg))
	}

	ip := clientIP(r, h.cfg.TrustProxyHeaders)
	if allowed, _, retryAfter, _ := h.limiter.AllowWithRetry(r.Context(), "admin_otp_ip", ip, 20, 5*time.Minute); !allowed {
		middleware.SetRetryAfter(w, retryAfter)
		renderErr(http.StatusTooManyRequests, "Too many verification attempts. Wait a few minutes.")
		return
	}

	code := strings.TrimSpace(r.FormValue("otp_code"))
	scope := "admin2fa:" + tenant.ID.String() + ":" + entry.UserID.String()
	if !crypto.VerifyOTP(h.cfg.OTPPepper, scope, code, entry.CodeHash) {
		entry.Attempts++
		if entry.Attempts >= maxOTPAttempts {
			_ = h.cache.Del(r.Context(), cacheKey)
			h.clearPendingCookie(w, tenant.Slug)
			setFlash(w, "danger", "Too many invalid security codes. Please sign in again.", h.cfg.CookieSecure)
			http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/login", http.StatusSeeOther)
			return
		}
		updated, _ := json.Marshal(entry)
		_ = h.cache.Set(r.Context(), cacheKey, string(updated), h.otpTTL())
		renderErr(http.StatusUnauthorized, "Invalid verification code.")
		return
	}

	_ = h.cache.Del(r.Context(), cacheKey)
	h.clearPendingCookie(w, tenant.Slug)

	rawSession, err := crypto.RandomTokenHex(32)
	if err != nil {
		renderErr(http.StatusInternalServerError, "Unable to establish session.")
		return
	}
	sessionTTL := h.adminSessionTTL()
	sessionHash := crypto.HashIdentifier(h.cfg.OTPPepper, rawSession)
	if err := h.users.CreateAdminSession(r.Context(), tenant.ID, entry.UserID, sessionHash, time.Now().Add(sessionTTL)); err != nil {
		renderErr(http.StatusInternalServerError, "Unable to save session.")
		return
	}

	middleware.SetAdminCookieWithTTL(w, tenant.Slug, rawSession, sessionTTL, h.cfg.CookieSecure)
	if h.audit != nil {
		_ = h.audit.Append(r.Context(), tenant.ID, nil, &entry.UserID, "admin", "ADMIN_LOGIN_SUCCESS", map[string]any{})
	}
	setFlash(w, "success", "Signed in successfully.", h.cfg.CookieSecure)
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin", http.StatusSeeOther)
}

func (h *AdminAuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	if c, err := r.Cookie(middleware.AdminCookieName); err == nil && c.Value != "" {
		_ = h.users.DeleteAdminSession(r.Context(), tenant.ID, crypto.HashIdentifier(h.cfg.OTPPepper, c.Value))
	}
	middleware.ClearAdminCookie(w, tenant.Slug, h.cfg.CookieSecure)
	setFlash(w, "info", "You have been signed out.", h.cfg.CookieSecure)
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/login", http.StatusSeeOther)
}

func (h *AdminAuthHandler) loadPendingOTP(r *http.Request, tenant domain.Tenant, purpose string) (otpCacheEntry, string, bool) {
	c, err := r.Cookie(middleware.PendingCookieName)
	if err != nil || c.Value == "" {
		return otpCacheEntry{}, "", false
	}
	var ch middleware.PendingChallenge
	if err := middleware.VerifyPayload(h.cfg.SessionSecret, c.Value, &ch); err != nil {
		return otpCacheEntry{}, "", false
	}
	if ch.TenantID != tenant.ID || ch.Purpose != purpose || time.Now().Unix() > ch.ExpiresAt {
		return otpCacheEntry{}, "", false
	}
	prefix := "otp:admin2fa:"
	if purpose == "admin_reset" {
		prefix = "otp:adminreset:"
	}
	cacheKey := prefix + ch.Subject
	raw, err := h.cache.Get(r.Context(), cacheKey)
	if err != nil {
		if errors.Is(err, cache.ErrNotFound) && purpose == "admin_reset" {
			return otpCacheEntry{TenantID: tenant.ID, Purpose: purpose}, cacheKey, true
		}
		return otpCacheEntry{}, "", false
	}
	var entry otpCacheEntry
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		return otpCacheEntry{}, "", false
	}
	return entry, cacheKey, true
}

func (h *AdminAuthHandler) clearPendingCookie(w http.ResponseWriter, orgSlug string) {
	http.SetCookie(w, &http.Cookie{
		Name:     middleware.PendingCookieName,
		Value:    "",
		Path:     "/o/" + orgSlug + "/admin",
		HttpOnly: true,
		Secure:   h.cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}
