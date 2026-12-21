package handler

import (
	"context"
	"crypto/subtle"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/web/templates"
)

var slugRegex = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}[a-z0-9]$`)

type OrgCreator interface {
	CreateOrganizationWithOwner(ctx context.Context, slug, name, allowedDomain, ownerName, ownerEmail, passwordHash string) (domain.Tenant, domain.OrgUser, error)
}

type PublicHandler struct {
	orgs             OrgCreator
	audit            AuditAppender
	cookieSecure     bool
	limiter          *cache.RateLimiter
	trustProxy       bool
	setupAccessCode  string
	turnstile        *middleware.TurnstileVerifier
	turnstileSiteKey string
}

func NewPublicHandler(orgs OrgCreator, audit AuditAppender, cookieSecure bool) *PublicHandler {
	return &PublicHandler{
		orgs:         orgs,
		audit:        audit,
		cookieSecure: cookieSecure,
	}
}

// SetRateLimiter enables per-IP quota protection on public organization registration.
func (h *PublicHandler) SetRateLimiter(rl *cache.RateLimiter, trustProxy bool) {
	h.limiter = rl
	h.trustProxy = trustProxy
}

// SetSetupAccessCode gates POST /setup behind a constant-time-verified onboarding code when non-empty.
func (h *PublicHandler) SetSetupAccessCode(code string) {
	h.setupAccessCode = strings.TrimSpace(code)
}

// SetTurnstile enables Cloudflare Turnstile verification on public organization registration.
func (h *PublicHandler) SetTurnstile(v *middleware.TurnstileVerifier, siteKey string) {
	h.turnstile = v
	h.turnstileSiteKey = strings.TrimSpace(siteKey)
}

func (h *PublicHandler) landingOptions() templates.LandingOptions {
	return templates.LandingOptions{
		RequireSetupCode: h.setupAccessCode != "",
		TurnstileSiteKey: h.turnstileSiteKey,
	}
}

func (h *PublicHandler) Landing(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		renderError(w, r, http.StatusNotFound, "Page Not Found", "The page you requested does not exist. Check the address and try again.")
		return
	}
	fType, fMsg := consumeFlash(w, r, h.cookieSecure)
	meta := templates.PageMeta{
		Title:     "Chaguzi — Institutional E-Voting Platform",
		Subtitle:  "Institutional E-Voting",
		FlashType: fType,
		FlashMsg:  fMsg,
		RightNote: "Multi-Tenant Anonymous Voting",
	}
	render(w, r, http.StatusOK, templates.LandingPage(meta, "", h.landingOptions()))
}

func (h *PublicHandler) SetupOrg(w http.ResponseWriter, r *http.Request) {
	renderErr := func(status int, msg string) {
		meta := templates.PageMeta{
			Title:     "Chaguzi — Register Organization",
			Subtitle:  "Institutional E-Voting",
			RightNote: "Multi-Tenant Anonymous Voting",
		}
		render(w, r, status, templates.LandingPage(meta, msg, h.landingOptions()))
	}

	if h.limiter != nil {
		ip := middleware.ResolveClientIP(r, h.trustProxy)
		allowed, _, retryAfter, _ := h.limiter.AllowWithRetry(r.Context(), "org_setup_ip", ip, 5, time.Hour)
		if !allowed {
			middleware.SetRetryAfter(w, retryAfter)
			renderErr(http.StatusTooManyRequests, "Too many organization registrations from your network. Try again later.")
			return
		}
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	if h.turnstile != nil && h.turnstile.Enabled() {
		ip := middleware.ResolveClientIP(r, h.trustProxy)
		okTurnstile, err := h.turnstile.Verify(r.Context(), r.FormValue("cf-turnstile-response"), ip)
		if err != nil || !okTurnstile {
			renderErr(http.StatusForbidden, "Bot verification failed. Please complete the challenge and try again.")
			return
		}
	}

	if h.setupAccessCode != "" {
		provided := strings.TrimSpace(r.FormValue("setup_code"))
		if subtle.ConstantTimeCompare([]byte(provided), []byte(h.setupAccessCode)) != 1 {
			renderErr(http.StatusForbidden, "A valid onboarding access code is required to register a new organization.")
			return
		}
	}

	orgName := strings.TrimSpace(r.FormValue("org_name"))
	orgSlug := strings.ToLower(strings.TrimSpace(r.FormValue("org_slug")))
	allowedDomain := strings.ToLower(strings.TrimSpace(r.FormValue("allowed_domain")))
	ownerName := strings.TrimSpace(r.FormValue("owner_name"))
	ownerEmailRaw := strings.TrimSpace(r.FormValue("owner_email"))
	password := r.FormValue("password")

	if len(orgName) < 2 || len(orgName) > 140 {
		renderErr(http.StatusBadRequest, "Organization name must be between 2 and 140 characters.")
		return
	}
	if !slugRegex.MatchString(orgSlug) {
		renderErr(http.StatusBadRequest, "Portal slug must be 3-50 lowercase letters, numbers, or hyphens.")
		return
	}
	ownerEmail, err := mailer.ValidateEmail(ownerEmailRaw)
	if err != nil {
		renderErr(http.StatusBadRequest, "Enter a valid administrator email address.")
		return
	}
	if len(ownerName) < 2 || len(ownerName) > 120 {
		renderErr(http.StatusBadRequest, "Administrator full name must be between 2 and 120 characters.")
		return
	}
	pwHash, err := crypto.HashPassword(password)
	if err != nil {
		renderErr(http.StatusBadRequest, "Password must be at least 8 characters.")
		return
	}

	tenant, user, err := h.orgs.CreateOrganizationWithOwner(
		r.Context(),
		orgSlug, orgName, allowedDomain,
		ownerName, ownerEmail, pwHash,
	)
	if err != nil {
		renderErr(http.StatusBadRequest, "That organization slug is already taken or invalid.")
		return
	}

	if h.audit != nil {
		_ = h.audit.Append(r.Context(), tenant.ID, nil, &user.ID, string(user.Role), "ORG_CREATED", map[string]any{
			"slug": tenant.Slug,
			"name": tenant.Name,
		})
	}

	setFlash(w, "success", "Organization created. Sign in with your administrator email.", h.cookieSecure)
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/login", http.StatusSeeOther)
}
