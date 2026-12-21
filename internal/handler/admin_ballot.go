package handler

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/media"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/web/templates"
	"github.com/google/uuid"
)

type BallotConfigRepo interface {
	CreateCategory(ctx context.Context, tenantID, electionID uuid.UUID, name, description string, displayOrder int) (domain.Category, error)
	UpdateCategory(ctx context.Context, tenantID, categoryID uuid.UUID, name, description string) error
	DeleteCategory(ctx context.Context, tenantID, categoryID uuid.UUID) error
	ListCategories(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Category, error)

	CreatePosition(ctx context.Context, tenantID, electionID, categoryID uuid.UUID, title, description string, maxSelections int, allowAbstain, randomizeOrder bool, requiredTags []string, displayOrder int) (domain.Position, error)
	DeletePosition(ctx context.Context, tenantID, positionID uuid.UUID) error
	ListPositions(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Position, error)

	CreateCandidate(ctx context.Context, tenantID, electionID, positionID uuid.UUID, fullName, department, motto, photoKey string, displayOrder int) (domain.Candidate, error)
	DeleteCandidate(ctx context.Context, tenantID, candidateID uuid.UUID) error
	ListCandidates(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Candidate, error)
}

type VoterRollRepo interface {
	UpsertRoll(ctx context.Context, tenantID, electionID uuid.UUID, rows []domain.ParsedVoterRow) (int, error)
	DeleteVoter(ctx context.Context, tenantID, electionID, voterID uuid.UUID) error
	ListVoters(ctx context.Context, tenantID, electionID uuid.UUID, limit int) ([]domain.Voter, error)
	CountTurnout(ctx context.Context, tenantID, electionID uuid.UUID) (int, int, error)
}

type LifecycleController interface {
	LockElection(ctx context.Context, tenantID, electionID, actorID uuid.UUID, actorRole string) (string, error)
	OpenElection(ctx context.Context, tenantID, electionID, actorID uuid.UUID, actorRole string) error
	CloseElection(ctx context.Context, tenantID, electionID, actorID uuid.UUID, actorRole string) error
}

type AdminBallotHandler struct {
	cfg       *config.Config
	elections ElectionManagerRepo
	ballot    BallotConfigRepo
	voters    VoterRollRepo
	lifecycle LifecycleController
	audit     AuditAppender
	storage   storage.ObjectStore
}

func NewAdminBallotHandler(
	cfg *config.Config,
	elections ElectionManagerRepo,
	ballot BallotConfigRepo,
	voters VoterRollRepo,
	lifecycle LifecycleController,
	audit AuditAppender,
	st storage.ObjectStore,
) *AdminBallotHandler {
	return &AdminBallotHandler{
		cfg:       cfg,
		elections: elections,
		ballot:    ballot,
		voters:    voters,
		lifecycle: lifecycle,
		audit:     audit,
		storage:   st,
	}
}

func (h *AdminBallotHandler) loadElectionContext(w http.ResponseWriter, r *http.Request) (domain.Tenant, domain.OrgUser, domain.Election, []domain.Election, bool) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return domain.Tenant{}, domain.OrgUser{}, domain.Election{}, nil, false
	}
	adminUser, ok := middleware.CurrentAdmin(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return domain.Tenant{}, domain.OrgUser{}, domain.Election{}, nil, false
	}
	elID, err := uuid.Parse(r.PathValue("electionID"))
	if err != nil {
		http.NotFound(w, r)
		return domain.Tenant{}, domain.OrgUser{}, domain.Election{}, nil, false
	}
	el, err := h.elections.GetElectionByID(r.Context(), tenant.ID, elID)
	if err != nil {
		http.NotFound(w, r)
		return domain.Tenant{}, domain.OrgUser{}, domain.Election{}, nil, false
	}
	allEls, _ := h.elections.ListElections(r.Context(), tenant.ID)
	return tenant, adminUser, el, allEls, true
}

func (h *AdminBallotHandler) BuilderPage(w http.ResponseWriter, r *http.Request) {
	tenant, adminUser, el, allEls, ok := h.loadElectionContext(w, r)
	if !ok {
		return
	}
	cats, err := h.ballot.ListCategories(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("builder_list_categories_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Categories", "Please refresh and try again.")
		return
	}
	pos, err := h.ballot.ListPositions(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("builder_list_positions_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Positions", "Please refresh and try again.")
		return
	}
	cands, err := h.ballot.ListCandidates(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("builder_list_candidates_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Ballot Summary", "Please refresh and try again.")
		return
	}
	eligCount, _, err := h.voters.CountTurnout(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("builder_count_turnout_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Voter Count", "Please refresh and try again.")
		return
	}

	counts := templates.SetupCounts{
		Categories: len(cats),
		Positions:  len(pos),
		Candidates: len(cands),
		Voters:     eligCount,
	}
	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, el.Title+" — Categories & Posts", adminNavLinks(tenant.Slug, "dashboard", adminUser.Role))
	meta.Sidebar = buildAdminSidebar(tenant, adminUser, h.storage, "builder", allEls, &el, false)
	render(w, r, http.StatusOK, templates.AdminBuilderPage(meta, tenant, adminUser, el, cats, pos, counts))
}

func (h *AdminBallotHandler) CandidatesPage(w http.ResponseWriter, r *http.Request) {
	tenant, adminUser, el, allEls, ok := h.loadElectionContext(w, r)
	if !ok {
		return
	}
	cats, err := h.ballot.ListCategories(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("candidates_list_categories_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Categories", "Please refresh and try again.")
		return
	}
	pos, err := h.ballot.ListPositions(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("candidates_list_positions_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Positions", "Please refresh and try again.")
		return
	}
	cands, err := h.ballot.ListCandidates(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("candidates_list_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Candidates", "Please refresh and try again.")
		return
	}
	eligCount, _, err := h.voters.CountTurnout(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("candidates_count_turnout_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Voter Count", "Please refresh and try again.")
		return
	}

	counts := templates.SetupCounts{
		Categories: len(cats),
		Positions:  len(pos),
		Candidates: len(cands),
		Voters:     eligCount,
	}
	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, el.Title+" — Candidates", adminNavLinks(tenant.Slug, "dashboard", adminUser.Role))
	meta.Sidebar = buildAdminSidebar(tenant, adminUser, h.storage, "candidates", allEls, &el, false)
	render(w, r, http.StatusOK, templates.AdminCandidatesPage(meta, tenant, adminUser, el, pos, cands, counts, h.storage))
}

func (h *AdminBallotHandler) VotersPage(w http.ResponseWriter, r *http.Request) {
	tenant, adminUser, el, allEls, ok := h.loadElectionContext(w, r)
	if !ok {
		return
	}
	cats, err := h.ballot.ListCategories(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("voters_list_categories_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Categories", "Please refresh and try again.")
		return
	}
	pos, err := h.ballot.ListPositions(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("voters_list_positions_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Positions", "Please refresh and try again.")
		return
	}
	cands, err := h.ballot.ListCandidates(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("voters_list_candidates_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Ballot Summary", "Please refresh and try again.")
		return
	}
	voters, err := h.voters.ListVoters(r.Context(), tenant.ID, el.ID, 500)
	if err != nil {
		slog.Error("voters_list_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Voter List", "Please refresh and try again.")
		return
	}
	eligCount, _, err := h.voters.CountTurnout(r.Context(), tenant.ID, el.ID)
	if err != nil {
		slog.Error("voters_count_turnout_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Voter Count", "Please refresh and try again.")
		return
	}

	counts := templates.SetupCounts{
		Categories: len(cats),
		Positions:  len(pos),
		Candidates: len(cands),
		Voters:     eligCount,
	}
	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, el.Title+" — Voter Roll", adminNavLinks(tenant.Slug, "dashboard", adminUser.Role))
	meta.Sidebar = buildAdminSidebar(tenant, adminUser, h.storage, "voters", allEls, &el, false)
	render(w, r, http.StatusOK, templates.AdminVotersPage(meta, tenant, adminUser, el, voters, counts))
}

func (h *AdminBallotHandler) CreateCategory(w http.ResponseWriter, r *http.Request) {
	tenant, elID, adminUser, ok := h.requireDraftAction(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	desc := strings.TrimSpace(r.FormValue("description"))
	if len(name) < 2 {
		setFlash(w, "danger", "Category name is required.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/builder", http.StatusSeeOther)
		return
	}
	if _, err := h.ballot.CreateCategory(r.Context(), tenant.ID, elID, name, desc, 0); err != nil {
		setFlash(w, "danger", "Failed to add category: "+err.Error(), h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/builder", http.StatusSeeOther)
		return
	}
	h.logAudit(r.Context(), tenant.ID, elID, adminUser, "CATEGORY_CREATED", map[string]any{"name": name})
	setFlash(w, "success", "Category added.", h.cfg.CookieSecure)
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/builder", http.StatusSeeOther)
}

func (h *AdminBallotHandler) EditCategory(w http.ResponseWriter, r *http.Request) {
	tenant, elID, adminUser, ok := h.requireDraftAction(w, r)
	if !ok {
		return
	}
	catID, err := uuid.Parse(r.PathValue("categoryID"))
	if err != nil {
		http.Error(w, "Invalid category", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	desc := strings.TrimSpace(r.FormValue("description"))
	if err := h.ballot.UpdateCategory(r.Context(), tenant.ID, catID, name, desc); err != nil {
		setFlash(w, "danger", "Failed to update category.", h.cfg.CookieSecure)
	} else {
		h.logAudit(r.Context(), tenant.ID, elID, adminUser, "CATEGORY_UPDATED", map[string]any{"name": name})
		setFlash(w, "success", "Category updated.", h.cfg.CookieSecure)
	}
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/builder", http.StatusSeeOther)
}

func (h *AdminBallotHandler) DeleteCategory(w http.ResponseWriter, r *http.Request) {
	tenant, elID, adminUser, ok := h.requireDraftAction(w, r)
	if !ok {
		return
	}
	catID, err := uuid.Parse(r.PathValue("categoryID"))
	if err != nil {
		http.Error(w, "Invalid category", http.StatusBadRequest)
		return
	}
	if err := h.ballot.DeleteCategory(r.Context(), tenant.ID, catID); err != nil {
		setFlash(w, "danger", "Failed to delete category.", h.cfg.CookieSecure)
	} else {
		h.logAudit(r.Context(), tenant.ID, elID, adminUser, "CATEGORY_DELETED", map[string]any{"category_id": catID.String()})
		setFlash(w, "info", "Category removed.", h.cfg.CookieSecure)
	}
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/builder", http.StatusSeeOther)
}

func (h *AdminBallotHandler) CreatePosition(w http.ResponseWriter, r *http.Request) {
	tenant, elID, adminUser, ok := h.requireDraftAction(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	catID, err := uuid.Parse(r.FormValue("category_id"))
	if err != nil {
		setFlash(w, "danger", "Select a category first.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/builder", http.StatusSeeOther)
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	reqTags := domain.MergeDemographicTags(
		r.FormValue("gender_restriction"),
		r.FormValue("require_pwd") == "1",
		r.FormValue("required_tags"),
	)
	allowAbstain := r.FormValue("allow_abstain") == "1"
	randomize := r.FormValue("randomize_order") == "1"

	if _, err := h.ballot.CreatePosition(r.Context(), tenant.ID, elID, catID, title, "", 1, allowAbstain, randomize, reqTags, 0); err != nil {
		setFlash(w, "danger", "Failed to create position: "+err.Error(), h.cfg.CookieSecure)
	} else {
		h.logAudit(r.Context(), tenant.ID, elID, adminUser, "POSITION_CREATED", map[string]any{"title": title, "required_tags": reqTags})
		setFlash(w, "success", "Position created.", h.cfg.CookieSecure)
	}
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/builder", http.StatusSeeOther)
}

func (h *AdminBallotHandler) DeletePosition(w http.ResponseWriter, r *http.Request) {
	tenant, elID, adminUser, ok := h.requireDraftAction(w, r)
	if !ok {
		return
	}
	posID, err := uuid.Parse(r.PathValue("positionID"))
	if err != nil {
		http.Error(w, "Invalid position", http.StatusBadRequest)
		return
	}
	if err := h.ballot.DeletePosition(r.Context(), tenant.ID, posID); err != nil {
		setFlash(w, "danger", "Failed to remove position.", h.cfg.CookieSecure)
	} else {
		h.logAudit(r.Context(), tenant.ID, elID, adminUser, "POSITION_DELETED", map[string]any{"position_id": posID.String()})
		setFlash(w, "info", "Position removed.", h.cfg.CookieSecure)
	}
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/builder", http.StatusSeeOther)
}

func (h *AdminBallotHandler) CreateCandidate(w http.ResponseWriter, r *http.Request) {
	tenant, elID, adminUser, ok := h.requireDraftAction(w, r)
	if !ok {
		return
	}
	candURL := "/o/" + tenant.Slug + "/admin/elections/" + elID.String() + "/candidates"
	if err := r.ParseMultipartForm(media.MaxUploadBytes + (1 << 20)); err != nil {
		setFlash(w, "danger", "Failed to parse candidate upload.", h.cfg.CookieSecure)
		http.Redirect(w, r, candURL, http.StatusSeeOther)
		return
	}
	posID, err := uuid.Parse(r.FormValue("position_id"))
	if err != nil {
		setFlash(w, "danger", "Select a position.", h.cfg.CookieSecure)
		http.Redirect(w, r, candURL, http.StatusSeeOther)
		return
	}
	fullName := strings.TrimSpace(r.FormValue("full_name"))
	dept := strings.TrimSpace(r.FormValue("department"))
	motto := strings.TrimSpace(r.FormValue("motto"))

	photoKey := ""
	file, _, fileErr := r.FormFile("photo")
	if fileErr == nil {
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, media.MaxUploadBytes+1))
		if err == nil && len(raw) > 0 {
			sanitized, ct, err := media.SanitizeImage(raw)
			if err != nil {
				setFlash(w, "danger", "Photo rejected: "+err.Error(), h.cfg.CookieSecure)
				http.Redirect(w, r, candURL, http.StatusSeeOther)
				return
			}
			key := "tenants/" + tenant.ID.String() + "/elections/" + elID.String() + "/candidates/" + uuid.NewString() + ".jpg"
			if err := h.storage.Put(r.Context(), key, sanitized, ct); err != nil {
				setFlash(w, "danger", "Unable to store candidate photo.", h.cfg.CookieSecure)
				http.Redirect(w, r, candURL, http.StatusSeeOther)
				return
			}
			photoKey = key
		}
	}

	if _, err := h.ballot.CreateCandidate(r.Context(), tenant.ID, elID, posID, fullName, dept, motto, photoKey, 0); err != nil {
		setFlash(w, "danger", "Failed to add candidate: "+err.Error(), h.cfg.CookieSecure)
	} else {
		h.logAudit(r.Context(), tenant.ID, elID, adminUser, "CANDIDATE_ADDED", map[string]any{"name": fullName})
		setFlash(w, "success", "Candidate added.", h.cfg.CookieSecure)
	}
	http.Redirect(w, r, candURL, http.StatusSeeOther)
}

func (h *AdminBallotHandler) DeleteCandidate(w http.ResponseWriter, r *http.Request) {
	tenant, elID, adminUser, ok := h.requireDraftAction(w, r)
	if !ok {
		return
	}
	candID, err := uuid.Parse(r.PathValue("candidateID"))
	if err != nil {
		http.Error(w, "Invalid candidate", http.StatusBadRequest)
		return
	}
	if err := h.ballot.DeleteCandidate(r.Context(), tenant.ID, candID); err != nil {
		setFlash(w, "danger", "Failed to remove candidate.", h.cfg.CookieSecure)
	} else {
		h.logAudit(r.Context(), tenant.ID, elID, adminUser, "CANDIDATE_REMOVED", map[string]any{"candidate_id": candID.String()})
		setFlash(w, "info", "Candidate removed.", h.cfg.CookieSecure)
	}
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/candidates", http.StatusSeeOther)
}

func (h *AdminBallotHandler) requireDraftAction(w http.ResponseWriter, r *http.Request) (domain.Tenant, uuid.UUID, domain.OrgUser, bool) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return domain.Tenant{}, uuid.Nil, domain.OrgUser{}, false
	}
	adminUser, ok := middleware.CurrentAdmin(r.Context())
	if !ok || !adminUser.Role.CanManageElections() {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return domain.Tenant{}, uuid.Nil, domain.OrgUser{}, false
	}
	elID, err := uuid.Parse(r.PathValue("electionID"))
	if err != nil {
		http.Error(w, "Invalid election id", http.StatusBadRequest)
		return domain.Tenant{}, uuid.Nil, domain.OrgUser{}, false
	}
	el, err := h.elections.GetElectionByID(r.Context(), tenant.ID, elID)
	if err != nil {
		http.NotFound(w, r)
		return domain.Tenant{}, uuid.Nil, domain.OrgUser{}, false
	}
	if el.Status != domain.StatusDraft {
		setFlash(w, "danger", "Election is locked; edits are only permitted in DRAFT.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/builder", http.StatusSeeOther)
		return domain.Tenant{}, uuid.Nil, domain.OrgUser{}, false
	}
	return tenant, elID, adminUser, true
}

func (h *AdminBallotHandler) logAudit(ctx context.Context, tenantID, elID uuid.UUID, user domain.OrgUser, action string, details map[string]any) {
	if h.audit != nil {
		_ = h.audit.Append(ctx, tenantID, &elID, &user.ID, string(user.Role), action, details)
	}
}
