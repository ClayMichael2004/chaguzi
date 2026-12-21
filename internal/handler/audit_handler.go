package handler

import (
	"context"
	"fmt"
	"net/http"

	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/internal/service"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/web/templates"
	"github.com/google/uuid"
)

type AuditLogReader interface {
	List(ctx context.Context, tenantID uuid.UUID, electionID *uuid.UUID, limit int) ([]domain.AuditLog, error)
	VerifyTenantChain(ctx context.Context, tenantID uuid.UUID) (bool, int, error)
}

type Certifier interface {
	CertifyElection(ctx context.Context, tenantID, electionID, actorID uuid.UUID, actorRole string) (domain.CertifiedManifest, error)
}

type AuditHandler struct {
	cfg       *config.Config
	audit     AuditLogReader
	certifier Certifier
	purger    *service.PurgeService
	storage   storage.ObjectStore
}

func NewAuditHandler(
	cfg *config.Config,
	audit AuditLogReader,
	certifier Certifier,
	purger *service.PurgeService,
	st storage.ObjectStore,
) *AuditHandler {
	return &AuditHandler{
		cfg:       cfg,
		audit:     audit,
		certifier: certifier,
		purger:    purger,
		storage:   st,
	}
}

func (h *AuditHandler) ViewAuditLog(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	adminUser, ok := middleware.CurrentAdmin(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	valid, total, err := h.audit.VerifyTenantChain(r.Context(), tenant.ID)
	if err != nil {
		renderError(w, r, http.StatusInternalServerError, "Unable to Verify Audit Chain", "We could not verify the integrity of the audit log right now. Please try again.")
		return
	}
	logs, err := h.audit.List(r.Context(), tenant.ID, nil, 250)
	if err != nil {
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Audit Log", "We could not load recent audit entries right now. Please try again.")
		return
	}

	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Audit Log", adminNavLinks(tenant.Slug, "audit", adminUser.Role))
	meta.Sidebar = buildAdminSidebar(tenant, adminUser, h.storage, "audit", nil, nil, false)
	render(w, r, http.StatusOK, templates.AdminAuditPage(meta, tenant, adminUser, valid, total, logs))
}

func (h *AuditHandler) CertifyElection(w http.ResponseWriter, r *http.Request) {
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
	manifest, err := h.certifier.CertifyElection(r.Context(), tenant.ID, elID, adminUser.ID, string(adminUser.Role))
	if err != nil {
		setFlash(w, "danger", err.Error(), h.cfg.CookieSecure)
	} else {
		setFlash(w, "success", fmt.Sprintf("Election certified (%d ballots tallied).", manifest.BallotsCounted), h.cfg.CookieSecure)
	}
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin?election="+elID.String(), http.StatusSeeOther)
}

func (h *AuditHandler) TriggerPIIPurge(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	adminUser, ok := middleware.CurrentAdmin(r.Context())
	if !ok || !adminUser.Role.CanManageElections() {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	n, err := h.purger.RunOnce(r.Context())
	if err != nil {
		setFlash(w, "danger", "PII retention sweep failed: "+err.Error(), h.cfg.CookieSecure)
	} else {
		setFlash(w, "info", fmt.Sprintf("Retention sweep completed (%d election(s) purged).", n), h.cfg.CookieSecure)
	}
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/audit", http.StatusSeeOther)
}
