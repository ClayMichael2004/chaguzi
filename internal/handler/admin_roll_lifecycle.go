package handler

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/google/uuid"
)

func (h *AdminBallotHandler) ImportVotersCSV(w http.ResponseWriter, r *http.Request) {
	tenant, elID, adminUser, ok := h.requireDraftAction(w, r)
	if !ok {
		return
	}
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		setFlash(w, "danger", "Unable to parse CSV upload.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/voters", http.StatusSeeOther)
		return
	}
	file, _, err := r.FormFile("csv_file")
	if err != nil {
		setFlash(w, "danger", "Choose a CSV file to upload.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/voters", http.StatusSeeOther)
		return
	}
	defer file.Close()

	rows, err := domain.ParseVoterRollCSV(io.LimitReader(file, 8<<20), h.cfg.OTPPepper)
	if err != nil {
		setFlash(w, "danger", "CSV error: "+err.Error(), h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/voters", http.StatusSeeOther)
		return
	}
	count, err := h.voters.UpsertRoll(r.Context(), tenant.ID, elID, rows)
	if err != nil {
		setFlash(w, "danger", "Failed to save voter roll: "+err.Error(), h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/voters", http.StatusSeeOther)
		return
	}
	h.logAudit(r.Context(), tenant.ID, elID, adminUser, "VOTER_ROLL_IMPORTED", map[string]any{"rows": count})
	setFlash(w, "success", fmt.Sprintf("Imported %d voter(s).", count), h.cfg.CookieSecure)
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/voters", http.StatusSeeOther)
}

func (h *AdminBallotHandler) AddSingleVoter(w http.ResponseWriter, r *http.Request) {
	tenant, elID, adminUser, ok := h.requireDraftAction(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	email, err := mailer.ValidateEmail(r.FormValue("email"))
	if err != nil {
		setFlash(w, "danger", "Enter a valid email address.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/voters", http.StatusSeeOther)
		return
	}
	name := strings.TrimSpace(r.FormValue("full_name"))
	tags := domain.MergeDemographicTags(
		r.FormValue("gender"),
		r.FormValue("is_pwd") == "1",
		r.FormValue("tags"),
	)
	row := domain.ParsedVoterRow{
		Email:     email,
		EmailHash: crypto.HashIdentifier(h.cfg.OTPPepper, email),
		FullName:  name,
		Tags:      tags,
	}
	if _, err := h.voters.UpsertRoll(r.Context(), tenant.ID, elID, []domain.ParsedVoterRow{row}); err != nil {
		setFlash(w, "danger", "Failed to add voter.", h.cfg.CookieSecure)
	} else {
		h.logAudit(r.Context(), tenant.ID, elID, adminUser, "VOTER_ADDED", map[string]any{"tags": tags})
		setFlash(w, "success", "Voter added to draft roll.", h.cfg.CookieSecure)
	}
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/voters", http.StatusSeeOther)
}

func (h *AdminBallotHandler) DeleteVoter(w http.ResponseWriter, r *http.Request) {
	tenant, elID, adminUser, ok := h.requireDraftAction(w, r)
	if !ok {
		return
	}
	voterID, err := uuid.Parse(r.PathValue("voterID"))
	if err != nil {
		http.Error(w, "Invalid voter id", http.StatusBadRequest)
		return
	}
	if err := h.voters.DeleteVoter(r.Context(), tenant.ID, elID, voterID); err != nil {
		setFlash(w, "danger", "Failed to remove voter.", h.cfg.CookieSecure)
	} else {
		h.logAudit(r.Context(), tenant.ID, elID, adminUser, "VOTER_REMOVED", map[string]any{"voter_id": voterID.String()})
		setFlash(w, "info", "Voter removed.", h.cfg.CookieSecure)
	}
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin/elections/"+elID.String()+"/voters", http.StatusSeeOther)
}

func (h *AdminBallotHandler) LockElection(w http.ResponseWriter, r *http.Request) {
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
	_, err = h.lifecycle.LockElection(r.Context(), tenant.ID, elID, adminUser.ID, string(adminUser.Role))
	if err != nil {
		setFlash(w, "danger", err.Error(), h.cfg.CookieSecure)
	} else {
		setFlash(w, "success", "Election locked and voter list frozen. You can now open voting when ready.", h.cfg.CookieSecure)
	}
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin?election="+elID.String(), http.StatusSeeOther)
}

func (h *AdminBallotHandler) OpenElection(w http.ResponseWriter, r *http.Request) {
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
	if err := h.lifecycle.OpenElection(r.Context(), tenant.ID, elID, adminUser.ID, string(adminUser.Role)); err != nil {
		setFlash(w, "danger", err.Error(), h.cfg.CookieSecure)
	} else {
		setFlash(w, "success", "Polls are now OPEN for eligible voters.", h.cfg.CookieSecure)
	}
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin?election="+elID.String(), http.StatusSeeOther)
}

func (h *AdminBallotHandler) CloseElection(w http.ResponseWriter, r *http.Request) {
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
	if err := h.lifecycle.CloseElection(r.Context(), tenant.ID, elID, adminUser.ID, string(adminUser.Role)); err != nil {
		setFlash(w, "danger", err.Error(), h.cfg.CookieSecure)
	} else {
		setFlash(w, "info", "Polls closed and blind-signing private keys permanently destroyed.", h.cfg.CookieSecure)
	}
	http.Redirect(w, r, "/o/"+tenant.Slug+"/admin?election="+elID.String(), http.StatusSeeOther)
}
