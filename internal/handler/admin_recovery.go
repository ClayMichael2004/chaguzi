package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/web/templates"
)

func (h *AdminAuthHandler) ForgotPasswordForm(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Reset Password", nil)
	render(w, r, http.StatusOK, templates.AdminForgotPasswordPage(meta, tenant.Slug, ""))
}

func (h *AdminAuthHandler) ForgotPasswordSubmit(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}

	ip := clientIP(r, h.cfg.TrustProxyHeaders)
	if allowed, _, retryAfter, _ := h.limiter.AllowWithRetry(r.Context(), "admin_reset_ip", ip, 8, 10*time.Minute); !allowed {
		middleware.SetRetryAfter(w, retryAfter)
		meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Reset Password", nil)
		render(w, r, http.StatusTooManyRequests, templates.AdminForgotPasswordPage(meta, tenant.Slug, "Too many reset requests. Please wait."))
		return
	}

	email, err := mailer.ValidateEmail(r.FormValue("email"))
	if err != nil {
		meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Reset Password", nil)
		render(w, r, http.StatusBadRequest, templates.AdminForgotPasswordPage(meta, tenant.Slug, "Enter a valid email address."))
		return
	}

	emailHash := crypto.HashIdentifier(h.cfg.OTPPepper, email)
	if allowed, _, retryAfter, _ := h.limiter.AllowWithRetry(r.Context(), "admin_reset_acct", tenant.ID.String()+":"+emailHash, 4, 15*time.Minute); !allowed {
		middleware.SetRetryAfter(w, retryAfter)
		meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Reset Password", nil)
		render(w, r, http.StatusTooManyRequests, templates.AdminForgotPasswordPage(meta, tenant.Slug, "Too many reset requests for this account. Please wait."))
		return
	}

	challengeID, _ := crypto.RandomTokenHex(24)
	user, err := h.users.GetUserByEmail(r.Context(), tenant.ID, email)
	if err == nil && user.IsActive {
		code, genErr := crypto.GenerateOTP()
		if genErr == nil {
			scope := "adminreset:" + tenant.ID.String() + ":" + user.ID.String()
			entry := otpCacheEntry{
				TenantID: tenant.ID,
				UserID:   user.ID,
				Email:    user.Email,
				CodeHash: crypto.HashOTP(h.cfg.OTPPepper, scope, code),
				Purpose:  "admin_reset",
			}
			rawEntry, _ := json.Marshal(entry)
			_ = h.cache.Set(r.Context(), "otp:adminreset:"+challengeID, string(rawEntry), adminOTPTTL)
			_ = h.mailer.SendOTP(r.Context(), mailer.OTPMessage{
				To:        user.Email,
				OrgName:   tenant.Name,
				Purpose:   "Password Reset Code",
				Code:      code,
				ExpiresIn: "10 minutes",
			})
		}
	}

	// Anti-enumeration: always issue pending challenge and show generic guidance
	pendingTok, _ := middleware.SignPayload(h.cfg.SessionSecret, middleware.PendingChallenge{
		TenantID:  tenant.ID,
		Purpose:   "admin_reset",
		Subject:   challengeID,
		ExpiresAt: time.Now().Add(adminOTPTTL).Unix(),
	})
	http.SetCookie(w, &http.Cookie{
		Name:     middleware.PendingCookieName,
		Value:    pendingTok,
		Path:     "/o/" + tenant.Slug + "/admin",
		HttpOnly: true,
		Secure:   h.cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(adminOTPTTL.Seconds()),
	})
	setFlash(w, "info", "If that account exists, a 6-digit reset code has been sent.", h.cfg.CookieSecure)
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/reset-password", http.StatusSeeOther)
}

func (h *AdminAuthHandler) ResetPasswordForm(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	entry, _, valid := h.loadPendingOTP(r, tenant, "admin_reset")
	masked := "your email"
	if valid && entry.Email != "" {
		masked = mailer.MaskEmail(entry.Email)
	}
	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Set New Password", nil)
	render(w, r, http.StatusOK, templates.AdminResetPasswordPage(meta, tenant.Slug, masked, ""))
}

func (h *AdminAuthHandler) ResetPasswordSubmit(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	entry, cacheKey, valid := h.loadPendingOTP(r, tenant, "admin_reset")
	if !valid {
		setFlash(w, "danger", "Reset session expired or invalid.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/forgot-password", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}

	renderErr := func(status int, msg string) {
		meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Set New Password", nil)
		render(w, r, status, templates.AdminResetPasswordPage(meta, tenant.Slug, mailer.MaskEmail(entry.Email), msg))
	}

	ip := clientIP(r, h.cfg.TrustProxyHeaders)
	if allowed, _, retryAfter, _ := h.limiter.AllowWithRetry(r.Context(), "admin_reset_submit_ip", ip, 15, 10*time.Minute); !allowed {
		middleware.SetRetryAfter(w, retryAfter)
		renderErr(http.StatusTooManyRequests, "Too many attempts. Please wait before trying again.")
		return
	}

	code := strings.TrimSpace(r.FormValue("reset_code"))
	newPassword := r.FormValue("password")
	scope := "adminreset:" + tenant.ID.String() + ":" + entry.UserID.String()

	if !crypto.VerifyOTP(h.cfg.OTPPepper, scope, code, entry.CodeHash) {
		entry.Attempts++
		if entry.Attempts >= maxOTPAttempts {
			_ = h.cache.Del(r.Context(), cacheKey)
			h.clearPendingCookie(w, tenant.Slug)
			setFlash(w, "danger", "Too many failed attempts. Request a new reset code.", h.cfg.CookieSecure)
			http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/forgot-password", http.StatusSeeOther)
			return
		}
		updated, _ := json.Marshal(entry)
		_ = h.cache.Set(r.Context(), cacheKey, string(updated), adminOTPTTL)
		renderErr(http.StatusBadRequest, "Invalid reset code.")
		return
	}

	pwHash, err := crypto.HashPassword(newPassword)
	if err != nil {
		renderErr(http.StatusBadRequest, "New password must be at least 8 characters.")
		return
	}
	if err := h.users.UpdateUserPassword(r.Context(), tenant.ID, entry.UserID, pwHash); err != nil {
		renderErr(http.StatusInternalServerError, "Unable to update password.")
		return
	}

	// Revoke all existing sessions after password reset.
	_ = h.users.DeleteUserSessions(r.Context(), tenant.ID, entry.UserID)
	_ = h.cache.Del(r.Context(), cacheKey)
	h.clearPendingCookie(w, tenant.Slug)
	if h.audit != nil {
		_ = h.audit.Append(r.Context(), tenant.ID, nil, &entry.UserID, "admin", "ADMIN_PASSWORD_RESET", map[string]any{})
	}
	setFlash(w, "success", "Password updated. Sign in with your new password.", h.cfg.CookieSecure)
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/login", http.StatusSeeOther)
}
