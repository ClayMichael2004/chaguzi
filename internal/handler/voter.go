package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/internal/service"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/web/templates"
	"github.com/google/uuid"
)

const voterPendingCookieName = "chaguzi_voter_otp"

type PublicElectionLookup interface {
	GetElectionBySlug(ctx context.Context, tenantID uuid.UUID, slug string) (domain.Election, error)
	ListElections(ctx context.Context, tenantID uuid.UUID) ([]domain.Election, error)
}

type VoterWorkflow interface {
	RequestVoterOTP(ctx context.Context, tenant domain.Tenant, election domain.Election, rawFullName, rawEmail, rawPhone, clientIP string) (string, error)
	VerifyVoterOTP(ctx context.Context, tenantID, electionID uuid.UUID, challengeID, inputCode string) (uuid.UUID, error)
	BuildPersonalizedBallot(ctx context.Context, tenantID, electionID, voterID uuid.UUID) (service.PersonalizedBallot, error)
	IssueBlindTokens(ctx context.Context, tenantID, electionID, voterID uuid.UUID, items []service.BlindTokenInput) ([]service.BlindTokenOutput, error)
	CastAnonymousBallot(ctx context.Context, tenantID, electionID uuid.UUID, items []service.AnonymousCastItem) (string, error)
	SendParticipationConfirmation(ctx context.Context, tenant domain.Tenant, election domain.Election, voterID uuid.UUID, receiptHash string) error
}

type VoterHandler struct {
	cfg       *config.Config
	elections PublicElectionLookup
	ballot    BallotConfigRepo
	workflow  VoterWorkflow
	turnstile *middleware.TurnstileVerifier
	storage   storage.ObjectStore
	limiter   *cache.RateLimiter
}

// SetRateLimiter enables per-IP and per-voter rate limits on voter verification and token issuance.
func (h *VoterHandler) SetRateLimiter(rl *cache.RateLimiter) {
	h.limiter = rl
}

func (h *VoterHandler) voterIPLimit() int64 {
	if h.cfg != nil && h.cfg.VoterIPRateLimit > 0 {
		return h.cfg.VoterIPRateLimit
	}
	return 1500
}

func NewVoterHandler(
	cfg *config.Config,
	elections PublicElectionLookup,
	ballot BallotConfigRepo,
	workflow VoterWorkflow,
	turnstile *middleware.TurnstileVerifier,
	st storage.ObjectStore,
) *VoterHandler {
	return &VoterHandler{
		cfg:       cfg,
		elections: elections,
		ballot:    ballot,
		workflow:  workflow,
		turnstile: turnstile,
		storage:   st,
	}
}

func (h *VoterHandler) OrgHub(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	all, err := h.elections.ListElections(r.Context(), tenant.ID)
	if err != nil {
		slog.Error("org_hub_list_elections_failed", "request_id", middleware.GetRequestID(r.Context()), "tenant_id", tenant.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Elections", "We could not load elections right now. Please refresh or try again shortly.")
		return
	}
	var openEls, upcomingEls, certifiedEls []domain.Election
	for _, el := range all {
		switch el.Status {
		case domain.StatusOpen:
			openEls = append(openEls, el)
		case domain.StatusLocked:
			upcomingEls = append(upcomingEls, el)
		case domain.StatusCertified, domain.StatusArchived:
			certifiedEls = append(certifiedEls, el)
		// DRAFT and CLOSED are intentionally excluded from public voter hub
		}
	}
	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Official Voting Portal", nil)
	meta.RightNote = "Secure Email / SMS OTP Voting"
	render(w, r, http.StatusOK, templates.OrgVoterHubPage(meta, tenant, openEls, upcomingEls, certifiedEls))
}

func (h *VoterHandler) Portal(w http.ResponseWriter, r *http.Request) {
	tenant, el, ok := h.resolveTenantAndElection(w, r)
	if !ok {
		return
	}
	positions, err := h.ballot.ListPositions(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("portal_list_positions_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Ballot Details", "We could not load election positions right now. Please refresh in a moment.")
		return
	}
	candidates, err := h.ballot.ListCandidates(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("portal_list_candidates_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Candidates", "We could not load candidate profiles right now. Please refresh in a moment.")
		return
	}
	byPos := make(map[uuid.UUID][]domain.Candidate)
	for _, c := range candidates {
		byPos[c.PositionID] = append(byPos[c.PositionID], c)
	}
	portalPos := make([]templates.VoterPortalPosition, 0, len(positions))
	for _, p := range positions {
		portalPos = append(portalPos, templates.VoterPortalPosition{Position: p, Candidates: byPos[p.ID]})
	}

	pendingOTP := r.URL.Query().Get("step") == "otp"
	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — "+el.Title, voterNavLinks(tenant.Slug, el))
	meta.RightNote = "Secure Email OTP Voting"
	render(w, r, http.StatusOK, templates.VoterPortalPage(meta, tenant, el, portalPos, h.cfg.TurnstileSiteKey, pendingOTP, "", h.storage))
}

func (h *VoterHandler) RequestOTP(w http.ResponseWriter, r *http.Request) {
	tenant, el, ok := h.resolveTenantAndElection(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}

	ip := clientIP(r, h.cfg.TrustProxyHeaders)
	if h.turnstile != nil && h.turnstile.Enabled() {
		okTurnstile, err := h.turnstile.Verify(r.Context(), r.FormValue("cf-turnstile-response"), ip)
		if err != nil || !okTurnstile {
			setFlash(w, "danger", "Bot verification failed. Try again.", h.cfg.CookieSecure)
			http.Redirect(w, r, "/o/"+tenant.Slug+"/e/"+el.Slug, http.StatusSeeOther)
			return
		}
	}

	challengeID, err := h.workflow.RequestVoterOTP(
		r.Context(),
		tenant,
		el,
		r.FormValue("full_name"),
		r.FormValue("email"),
		r.FormValue("phone"),
		ip,
	)
	if err != nil {
		setFlash(w, "danger", err.Error(), h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/e/"+el.Slug, http.StatusSeeOther)
		return
	}

	otpTTL := 10 * time.Minute
	if h.cfg != nil && h.cfg.OTPTTL > 0 {
		otpTTL = h.cfg.OTPTTL
	}
	tok, _ := middleware.SignPayload(h.cfg.SessionSecret, middleware.PendingChallenge{
		TenantID:   tenant.ID,
		ElectionID: el.ID,
		Purpose:    "voter_otp",
		Subject:    challengeID,
		ExpiresAt:  time.Now().Add(otpTTL).Unix(),
	})
	http.SetCookie(w, &http.Cookie{
		Name:     voterPendingCookieName,
		Value:    tok,
		Path:     "/o/" + tenant.Slug + "/e/" + el.Slug,
		HttpOnly: true,
		Secure:   h.cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(otpTTL.Seconds()),
	})
	http.Redirect(w, r, "/o/"+tenant.Slug+"/e/"+el.Slug+"?step=otp", http.StatusSeeOther)
}

func (h *VoterHandler) VerifyOTP(w http.ResponseWriter, r *http.Request) {
	tenant, el, ok := h.resolveTenantAndElection(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}

	if h.limiter != nil {
		ip := clientIP(r, h.cfg.TrustProxyHeaders)
		if allowed, _, retryAfter, _ := h.limiter.AllowWithRetry(r.Context(), "voter_verify_ip", ip, h.voterIPLimit(), 5*time.Minute); !allowed {
			middleware.SetRetryAfter(w, retryAfter)
			setFlash(w, "danger", "Too many verification attempts. Wait a few minutes and try again.", h.cfg.CookieSecure)
			http.Redirect(w, r, "/o/"+tenant.Slug+"/e/"+el.Slug+"?step=otp", http.StatusSeeOther)
			return
		}
	}

	c, err := r.Cookie(voterPendingCookieName)
	if err != nil || c.Value == "" {
		setFlash(w, "danger", "Verification session expired. Enter your email again.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/e/"+el.Slug, http.StatusSeeOther)
		return
	}
	var ch middleware.PendingChallenge
	if err := middleware.VerifyPayload(h.cfg.SessionSecret, c.Value, &ch); err != nil ||
		ch.TenantID != tenant.ID || ch.ElectionID != el.ID || ch.Purpose != "voter_otp" || time.Now().Unix() > ch.ExpiresAt {
		setFlash(w, "danger", "Verification session expired.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/e/"+el.Slug, http.StatusSeeOther)
		return
	}

	voterID, err := h.workflow.VerifyVoterOTP(r.Context(), tenant.ID, el.ID, ch.Subject, r.FormValue("otp_code"))
	if err != nil {
		setFlash(w, "danger", err.Error(), h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/e/"+el.Slug+"?step=otp", http.StatusSeeOther)
		return
	}

	// Clear pending OTP cookie and issue scoped 30-min voter session cookie
	http.SetCookie(w, &http.Cookie{
		Name:     voterPendingCookieName,
		Value:    "",
		Path:     "/o/" + tenant.Slug + "/e/" + el.Slug,
		HttpOnly: true,
		Secure:   h.cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	sessionTTL := 30 * time.Minute
	if h.cfg != nil && h.cfg.VoterSessionTTL > 0 {
		sessionTTL = h.cfg.VoterSessionTTL
	}
	_ = middleware.SetVoterCookieWithTTL(w, h.cfg.SessionSecret, tenant.Slug, el.Slug, middleware.VoterClaims{
		TenantID:   tenant.ID,
		ElectionID: el.ID,
		VoterID:    voterID,
		ExpiresAt:  time.Now().Add(sessionTTL).Unix(),
	}, sessionTTL, h.cfg.CookieSecure)

	http.Redirect(w, r, "/o/"+tenant.Slug+"/e/"+el.Slug+"/ballot", http.StatusSeeOther)
}

func (h *VoterHandler) BallotBooth(w http.ResponseWriter, r *http.Request) {
	tenant, el, ok := h.resolveTenantAndElection(w, r)
	if !ok {
		return
	}
	claims, ok := middleware.CurrentVoter(r.Context())
	if !ok || claims.ElectionID != el.ID {
		http.Redirect(w, r, "/o/"+tenant.Slug+"/e/"+el.Slug, http.StatusSeeOther)
		return
	}

	ballot, err := h.workflow.BuildPersonalizedBallot(r.Context(), tenant.ID, el.ID, claims.VoterID)
	if err != nil {
		setFlash(w, "danger", err.Error(), h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/e/"+el.Slug, http.StatusSeeOther)
		return
	}

	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, el.Title+" — Ballot", nil)
	meta.RightNote = "Anonymous Ballot Booth"
	render(w, r, http.StatusOK, templates.VoterBallotPage(meta, tenant, ballot, h.storage))
}

func (h *VoterHandler) IssueTokens(w http.ResponseWriter, r *http.Request) {
	tenant, el, ok := h.resolveTenantAndElection(w, r)
	if !ok {
		return
	}
	claims, ok := middleware.CurrentVoter(r.Context())
	if !ok || claims.ElectionID != el.ID {
		writeJSONError(w, http.StatusUnauthorized, "voter verification required")
		return
	}

	if h.limiter != nil {
		ip := clientIP(r, h.cfg.TrustProxyHeaders)
		if allowed, _, retryAfter, _ := h.limiter.AllowWithRetry(r.Context(), "issue_tok_ip", ip, h.voterIPLimit(), 5*time.Minute); !allowed {
			middleware.SetRetryAfter(w, retryAfter)
			writeJSONError(w, http.StatusTooManyRequests, "too many token requests from your network")
			return
		}
		voterKey := tenant.ID.String() + ":" + el.ID.String() + ":" + claims.VoterID.String()
		if allowed, _, retryAfter, _ := h.limiter.AllowWithRetry(r.Context(), "issue_tok_voter", voterKey, 10, 5*time.Minute); !allowed {
			middleware.SetRetryAfter(w, retryAfter)
			writeJSONError(w, http.StatusTooManyRequests, "too many token requests for this voter session")
			return
		}
	}

	var body struct {
		Items []struct {
			PositionID string `json:"position_id"`
			BlindedMsg string `json:"blinded_msg"`
		} `json:"items"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	reqs := make([]service.BlindTokenInput, 0, len(body.Items))
	for _, it := range body.Items {
		pid, err := uuid.Parse(it.PositionID)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid position id")
			return
		}
		reqs = append(reqs, service.BlindTokenInput{PositionID: pid, BlindedMsgB64: it.BlindedMsg})
	}

	sigs, err := h.workflow.IssueBlindTokens(r.Context(), tenant.ID, el.ID, claims.VoterID, reqs)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"signatures": sigs})
}

// CastBallot runs behind AnonymousCastGuard (zero cookies, zero IP/UA logging).
func (h *VoterHandler) CastBallot(w http.ResponseWriter, r *http.Request) {
	tenant, el, ok := h.resolveTenantAndElection(w, r)
	if !ok {
		return
	}

	var body struct {
		Items []struct {
			PositionID   string `json:"position_id"`
			Token        string `json:"token"`
			Signature    string `json:"signature"`
			SealedBallot string `json:"sealed_ballot"`
		} `json:"items"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid ballot submission")
		return
	}

	items := make([]service.AnonymousCastItem, 0, len(body.Items))
	for _, it := range body.Items {
		pid, err := uuid.Parse(it.PositionID)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid position id")
			return
		}
		items = append(items, service.AnonymousCastItem{
			PositionID:      pid,
			TokenB64:        it.Token,
			SignatureB64:    it.Signature,
			SealedBallotB64: it.SealedBallot,
		})
	}

	receiptHash, err := h.workflow.CastAnonymousBallot(r.Context(), tenant.ID, el.ID, items)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"receipt_hash": receiptHash})
}

// ConfirmParticipation sends a zero-choice confirmation email/SMS after voting.
// Deliberately separate from /ballot/cast so the ballot box endpoint stays strictly zero-PII.
func (h *VoterHandler) ConfirmParticipation(w http.ResponseWriter, r *http.Request) {
	tenant, el, ok := h.resolveTenantAndElection(w, r)
	if !ok {
		return
	}
	claims, ok := middleware.CurrentVoter(r.Context())
	if !ok || claims.ElectionID != el.ID {
		writeJSONError(w, http.StatusUnauthorized, "voter verification required")
		return
	}
	var body struct {
		ReceiptHash string `json:"receipt_hash"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid confirmation payload")
		return
	}
	ref := strings.TrimSpace(body.ReceiptHash)
	if ref == "" {
		writeJSONError(w, http.StatusBadRequest, "missing receipt reference")
		return
	}
	if err := h.workflow.SendParticipationConfirmation(r.Context(), tenant, el, claims.VoterID, ref); err != nil {
		slog.Warn("participation_confirmation_delivery_issue", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		writeJSON(w, http.StatusOK, map[string]any{"sent": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sent": true})
}

func (h *VoterHandler) Receipt(w http.ResponseWriter, r *http.Request) {
	tenant, el, ok := h.resolveTenantAndElection(w, r)
	if !ok {
		return
	}
	middleware.ClearVoterCookie(w, tenant.Slug, el.Slug, h.cfg.CookieSecure)
	receiptHash := strings.TrimSpace(r.URL.Query().Get("hash"))
	if receiptHash == "" {
		http.Redirect(w, r, "/o/"+tenant.Slug+"/e/"+el.Slug, http.StatusSeeOther)
		return
	}
	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, el.Title+" — Ballot Receipt", voterNavLinks(tenant.Slug, el))
	render(w, r, http.StatusOK, templates.VoterReceiptPage(meta, tenant, el, receiptHash))
}

func (h *VoterHandler) resolveTenantAndElection(w http.ResponseWriter, r *http.Request) (domain.Tenant, domain.Election, bool) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return domain.Tenant{}, domain.Election{}, false
	}
	slug := strings.ToLower(strings.TrimSpace(r.PathValue("electionSlug")))
	el, err := h.elections.GetElectionBySlug(r.Context(), tenant.ID, slug)
	if err != nil {
		renderError(w, r, http.StatusNotFound, "Election Not Found", "This election link could not be found. Check with your organization administrator for the correct voting link.")
		return domain.Tenant{}, domain.Election{}, false
	}
	return tenant, el, true
}

func voterNavLinks(orgSlug string, el domain.Election) []templates.NavLink {
	if el.Status == domain.StatusCertified {
		return []templates.NavLink{
			{Label: "Official Results", Href: "/o/" + orgSlug + "/e/" + el.Slug + "/results", Active: true},
		}
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
