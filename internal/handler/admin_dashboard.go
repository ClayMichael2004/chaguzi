package handler

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/web/templates"
	"github.com/google/uuid"
)

type ElectionManagerRepo interface {
	CreateElection(ctx context.Context, tenantID uuid.UUID, slug, title, description string, mode domain.EligibilityMode, isSandbox bool, retentionDays int, startsAt, endsAt *time.Time) (domain.Election, error)
	ListElections(ctx context.Context, tenantID uuid.UUID) ([]domain.Election, error)
	GetElectionByID(ctx context.Context, tenantID, electionID uuid.UUID) (domain.Election, error)
	UpdateDraftSettings(ctx context.Context, tenantID, electionID uuid.UUID, title, description string, mode domain.EligibilityMode, retentionDays int, startsAt, endsAt *time.Time) error
}

type VoterCounter interface {
	CountTurnout(ctx context.Context, tenantID, electionID uuid.UUID) (int, int, error)
}

type BatchTurnoutCounter interface {
	CountTurnoutByTenant(ctx context.Context, tenantID uuid.UUID) (map[uuid.UUID][2]int, error)
}

type BallotCounter interface {
	ListCategories(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Category, error)
	ListPositions(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Position, error)
	ListCandidates(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Candidate, error)
}

type AdminDashboardHandler struct {
	cfg       *config.Config
	elections ElectionManagerRepo
	ballot    BallotCounter
	voters    VoterCounter
	users     AdminUserRepo
	audit     AuditAppender
	storage   storage.ObjectStore
}

func NewAdminDashboardHandler(
	cfg *config.Config,
	elections ElectionManagerRepo,
	ballot BallotCounter,
	voters VoterCounter,
	users AdminUserRepo,
	audit AuditAppender,
	st storage.ObjectStore,
) *AdminDashboardHandler {
	return &AdminDashboardHandler{
		cfg:       cfg,
		elections: elections,
		ballot:    ballot,
		voters:    voters,
		users:     users,
		audit:     audit,
		storage:   st,
	}
}

func (h *AdminDashboardHandler) Dashboard(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	adminUser, ok := middleware.CurrentAdmin(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	rawElections, err := h.elections.ListElections(r.Context(), tenant.ID)
	if err != nil {
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Elections", "We could not load organization elections right now. Please try again.")
		return
	}

	summaries := make([]templates.ElectionSummary, 0, len(rawElections))
	selectedID := strings.TrimSpace(r.URL.Query().Get("election"))
	var active *templates.ElectionSummary

	var turnoutByEl map[uuid.UUID][2]int
	if batch, ok := h.voters.(BatchTurnoutCounter); ok {
		var tErr error
		turnoutByEl, tErr = batch.CountTurnoutByTenant(r.Context(), tenant.ID)
		if tErr != nil {
			slog.Error("dashboard_batch_turnout_failed", "request_id", middleware.GetRequestID(r.Context()), "tenant_id", tenant.ID, "err", tErr)
		}
	}

	for _, el := range rawElections {
		var elig, issued int
		if turnoutByEl != nil {
			counts := turnoutByEl[el.ID]
			elig, issued = counts[0], counts[1]
		} else {
			var cErr error
			elig, issued, cErr = h.voters.CountTurnout(r.Context(), tenant.ID, el.ID)
			if cErr != nil {
				slog.Error("dashboard_count_turnout_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", el.ID, "err", cErr)
			}
		}
		sum := templates.ElectionSummary{
			Election:      el,
			EligibleCount: elig,
			TurnoutCount:  issued,
		}
		summaries = append(summaries, sum)
		if selectedID != "" && el.ID.String() == selectedID {
			copySum := sum
			active = &copySum
		}
	}
	var activeEl *domain.Election
	if active == nil && len(summaries) > 0 {
		copySum := summaries[0]
		active = &copySum
	}
	if active != nil {
		elCopy := active.Election
		activeEl = &elCopy
		if h.ballot != nil {
			if cats, err := h.ballot.ListCategories(r.Context(), tenant.ID, active.Election.ID); err == nil {
				active.CategoriesCount = len(cats)
			}
			if pos, err := h.ballot.ListPositions(r.Context(), tenant.ID, active.Election.ID); err == nil {
				active.PositionsCount = len(pos)
			}
			if cands, err := h.ballot.ListCandidates(r.Context(), tenant.ID, active.Election.ID); err == nil {
				active.CandidatesCount = len(cands)
			}
		}
	}

	avatarURL := ""
	if h.storage != nil && adminUser.AvatarKey != "" {
		avatarURL = h.storage.PublicURL(adminUser.AvatarKey)
	}
	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Admin Dashboard", adminNavLinks(tenant.Slug, "dashboard", adminUser.Role))
	meta.Sidebar = buildAdminSidebar(tenant, adminUser, h.storage, "dashboard", rawElections, activeEl, true)
	render(w, r, http.StatusOK, templates.AdminDashboardPage(meta, tenant, adminUser, avatarURL, summaries, active))
}

func (h *AdminDashboardHandler) CreateElection(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	adminUser, ok := middleware.CurrentAdmin(r.Context())
	if !ok || !adminUser.Role.CanManageElections() {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}

	title := strings.TrimSpace(r.FormValue("title"))
	slug := strings.ToLower(strings.TrimSpace(r.FormValue("slug")))
	desc := strings.TrimSpace(r.FormValue("description"))
	mode := domain.EligibilityMode(strings.TrimSpace(r.FormValue("eligibility_mode")))
	isSandbox := r.FormValue("is_sandbox") == "1" || r.FormValue("is_sandbox") == "true"

	switch mode {
	case domain.EligibilityRollOnly, domain.EligibilityDomainOnly, domain.EligibilityHybrid:
	default:
		mode = domain.EligibilityRollOnly
	}

	if len(title) < 3 || !slugRegex.MatchString(slug) {
		setFlash(w, "danger", "Valid title and lowercase slug (3-50 chars) are required.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin", http.StatusSeeOther)
		return
	}

	el, err := h.elections.CreateElection(r.Context(), tenant.ID, slug, title, desc, mode, isSandbox, 30, nil, nil)
	if err != nil {
		setFlash(w, "danger", "Unable to create election. Slug may already exist.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin", http.StatusSeeOther)
		return
	}

	if h.audit != nil {
		_ = h.audit.Append(r.Context(), tenant.ID, &el.ID, &adminUser.ID, string(adminUser.Role), "ELECTION_CREATED", map[string]any{
			"slug":       el.Slug,
			"is_sandbox": isSandbox,
		})
	}
	setFlash(w, "success", "Election created in DRAFT.", h.cfg.CookieSecure)
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+el.ID.String()+"/builder", http.StatusSeeOther)
}

func (h *AdminDashboardHandler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	adminUser, ok := middleware.CurrentAdmin(r.Context())
	if !ok || !adminUser.Role.CanManageElections() {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	elID, err := uuid.Parse(r.PathValue("electionID"))
	if err != nil {
		http.Error(w, "Invalid election id", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}

	title := strings.TrimSpace(r.FormValue("title"))
	desc := strings.TrimSpace(r.FormValue("description"))
	mode := domain.EligibilityMode(strings.TrimSpace(r.FormValue("eligibility_mode")))
	retDays, _ := strconv.Atoi(r.FormValue("pii_retention_days"))
	if retDays < 1 || retDays > 3650 {
		retDays = 30
	}

	if err := h.elections.UpdateDraftSettings(r.Context(), tenant.ID, elID, title, desc, mode, retDays, nil, nil); err != nil {
		setFlash(w, "danger", err.Error(), h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin?election="+elID.String(), http.StatusSeeOther)
		return
	}
	if h.audit != nil {
		_ = h.audit.Append(r.Context(), tenant.ID, &elID, &adminUser.ID, string(adminUser.Role), "ELECTION_SETTINGS_UPDATED", map[string]any{
			"mode":               string(mode),
			"pii_retention_days": retDays,
		})
	}
	setFlash(w, "success", "Election settings updated.", h.cfg.CookieSecure)
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin?election="+elID.String(), http.StatusSeeOther)
}

func (h *AdminDashboardHandler) TeamPage(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	adminUser, ok := middleware.CurrentAdmin(r.Context())
	if !ok || !adminUser.Role.CanManageOrg() {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	members, err := h.users.ListUsers(r.Context(), tenant.ID)
	if err != nil {
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Team", "We could not load organization members right now. Please try again.")
		return
	}
	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Team & Roles", adminNavLinks(tenant.Slug, "team", adminUser.Role))
	meta.Sidebar = buildAdminSidebar(tenant, adminUser, h.storage, "team", nil, nil, false)
	render(w, r, http.StatusOK, templates.AdminTeamPage(meta, tenant, adminUser, members))
}
