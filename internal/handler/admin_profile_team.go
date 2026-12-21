package handler

import (
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/media"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/web/templates"
	"github.com/google/uuid"
)

func (h *AdminAuthHandler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	adminUser, ok := middleware.CurrentAdmin(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if err := r.ParseMultipartForm(media.MaxUploadBytes + (1 << 20)); err != nil {
		setFlash(w, "danger", "Unable to process profile form.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin", http.StatusSeeOther)
		return
	}

	fullName := strings.TrimSpace(r.FormValue("full_name"))
	email, err := mailer.ValidateEmail(r.FormValue("email"))
	if err != nil || len(fullName) < 2 {
		setFlash(w, "danger", "Valid name and email are required.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin", http.StatusSeeOther)
		return
	}

	pwHash := ""
	if newPw := r.FormValue("password"); newPw != "" {
		pwHash, err = crypto.HashPassword(newPw)
		if err != nil {
			setFlash(w, "danger", "New password must be at least 8 characters.", h.cfg.CookieSecure)
			http.Redirect(w, r, "/o/"+tenant.Slug+"/admin", http.StatusSeeOther)
			return
		}
	}

	avatarKey := ""
	file, _, fileErr := r.FormFile("avatar")
	if fileErr == nil {
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, media.MaxUploadBytes+1))
		if err == nil && len(raw) > 0 {
			sanitized, ct, err := media.SanitizeImage(raw)
			if err != nil {
				setFlash(w, "danger", "Avatar upload rejected: "+err.Error(), h.cfg.CookieSecure)
				http.Redirect(w, r, "/o/"+tenant.Slug+"/admin", http.StatusSeeOther)
				return
			}
			key := "tenants/" + tenant.ID.String() + "/avatars/" + uuid.NewString() + ".jpg"
			if err := h.storage.Put(r.Context(), key, sanitized, ct); err != nil {
				setFlash(w, "danger", "Failed to save avatar image.", h.cfg.CookieSecure)
				http.Redirect(w, r, "/o/"+tenant.Slug+"/admin", http.StatusSeeOther)
				return
			}
			avatarKey = key
		}
	}

	if err := h.users.UpdateUserProfile(r.Context(), tenant.ID, adminUser.ID, fullName, email, avatarKey, pwHash); err != nil {
		setFlash(w, "danger", "Failed to update profile.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin", http.StatusSeeOther)
		return
	}
	if pwHash != "" {
		// Revoke existing sessions when password changes, keeping the admin safe across devices.
		_ = h.users.DeleteUserSessions(r.Context(), tenant.ID, adminUser.ID)
	}
	setFlash(w, "success", "Profile updated.", h.cfg.CookieSecure)
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin", http.StatusSeeOther)
}

func (h *AdminAuthHandler) InviteMember(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	adminUser, ok := middleware.CurrentAdmin(r.Context())
	if !ok || !adminUser.Role.CanManageOrg() {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	email, err := mailer.ValidateEmail(r.FormValue("email"))
	if err != nil {
		setFlash(w, "danger", "Enter a valid email address.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/team", http.StatusSeeOther)
		return
	}
	role := domain.OrgRole(strings.TrimSpace(r.FormValue("role")))
	switch role {
	case domain.RoleOwner, domain.RoleReturningOfficer, domain.RoleObserver:
	default:
		setFlash(w, "danger", "Invalid role selected.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/team", http.StatusSeeOther)
		return
	}

	rawTok, err := crypto.RandomTokenHex(24)
	if err != nil {
		setFlash(w, "danger", "Unable to generate invitation.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/team", http.StatusSeeOther)
		return
	}
	tokHash := crypto.HashIdentifier(h.cfg.OTPPepper, rawTok)
	if _, err := h.users.CreateInvitation(r.Context(), tenant.ID, email, role, tokHash, time.Now().Add(48*time.Hour)); err != nil {
		setFlash(w, "danger", "Unable to create invitation.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/team", http.StatusSeeOther)
		return
	}
	if h.audit != nil {
		_ = h.audit.Append(r.Context(), tenant.ID, nil, &adminUser.ID, string(adminUser.Role), "TEAM_INVITE_CREATED", map[string]any{
			"role": string(role),
		})
	}
	invitePath := "/o/" + tenant.Slug + "/admin/accept-invite?token=" + rawTok
	setFlash(w, "success", "Invitation link created: "+invitePath, h.cfg.CookieSecure)
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/team", http.StatusSeeOther)
}

func (h *AdminAuthHandler) AcceptInviteForm(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		http.Error(w, "Missing invitation token", http.StatusBadRequest)
		return
	}
	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Accept Invitation", nil)
	render(w, r, http.StatusOK, templates.AcceptInvitePage(meta, tenant.Slug, token, "Invited Member", "Organization Team", ""))
}

func (h *AdminAuthHandler) AcceptInviteSubmit(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	token := strings.TrimSpace(r.FormValue("token"))
	fullName := strings.TrimSpace(r.FormValue("full_name"))
	password := r.FormValue("password")

	renderErr := func(msg string) {
		meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Accept Invitation", nil)
		render(w, r, http.StatusBadRequest, templates.AcceptInvitePage(meta, tenant.Slug, token, "Invited Member", "Organization Team", msg))
	}

	if len(fullName) < 2 {
		renderErr("Full name is required.")
		return
	}
	pwHash, err := crypto.HashPassword(password)
	if err != nil {
		renderErr("Password must be at least 8 characters.")
		return
	}
	tokHash := crypto.HashIdentifier(h.cfg.OTPPepper, token)
	user, err := h.users.AcceptInvitation(r.Context(), tenant.ID, tokHash, fullName, pwHash)
	if err != nil {
		renderErr("Invitation is invalid or expired.")
		return
	}
	if h.audit != nil {
		_ = h.audit.Append(r.Context(), tenant.ID, nil, &user.ID, string(user.Role), "TEAM_INVITE_ACCEPTED", map[string]any{
			"role": string(user.Role),
		})
	}
	setFlash(w, "success", "Account activated. You may now sign in.", h.cfg.CookieSecure)
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/login", http.StatusSeeOther)
}

func (h *AdminAuthHandler) UpdateMemberRole(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	adminUser, ok := middleware.CurrentAdmin(r.Context())
	if !ok || !adminUser.Role.CanManageOrg() {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	targetID, err := uuid.Parse(r.PathValue("userID"))
	if err != nil {
		http.Error(w, "Invalid user id", http.StatusBadRequest)
		return
	}
	if targetID == adminUser.ID {
		setFlash(w, "danger", "You cannot modify your own role.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/team", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	role := domain.OrgRole(strings.TrimSpace(r.FormValue("role")))
	active := r.FormValue("is_active") == "1" || r.FormValue("is_active") == "true"
	switch role {
	case domain.RoleOwner, domain.RoleReturningOfficer, domain.RoleObserver:
	default:
		setFlash(w, "danger", "Invalid role.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/team", http.StatusSeeOther)
		return
	}

	if err := h.users.UpdateUserRole(r.Context(), tenant.ID, targetID, role, active); err != nil {
		setFlash(w, "danger", "Failed to update team member.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/team", http.StatusSeeOther)
		return
	}
	if !active {
		_ = h.users.DeleteUserSessions(r.Context(), tenant.ID, targetID)
	}
	if h.audit != nil {
		_ = h.audit.Append(r.Context(), tenant.ID, nil, &adminUser.ID, string(adminUser.Role), "TEAM_ROLE_UPDATED", map[string]any{
			"target_user_id": targetID.String(),
			"role":           string(role),
			"active":         active,
		})
	}
	setFlash(w, "success", "Team member updated.", h.cfg.CookieSecure)
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/team", http.StatusSeeOther)
}
