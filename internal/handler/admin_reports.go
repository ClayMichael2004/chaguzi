package handler

import (
	"context"
	"encoding/csv"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/analytics"
	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/internal/pdf"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/web/templates"
	"github.com/google/uuid"
)

type ReportsTallyRepo interface {
	ListTallies(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.TallyRow, error)
	GetManifest(ctx context.Context, tenantID, electionID uuid.UUID) (domain.CertifiedManifest, error)
}

type BatchManifestRepo interface {
	ListManifestsByTenant(ctx context.Context, tenantID uuid.UUID) (map[uuid.UUID]domain.CertifiedManifest, error)
}

type TagTurnoutRepo interface {
	AggregateTagTurnoutByTenant(ctx context.Context, tenantID uuid.UUID) (map[uuid.UUID][]domain.TagTurnout, error)
}

type AdminReportsHandler struct {
	cfg       *config.Config
	elections ElectionManagerRepo
	ballot    BallotCounter
	tallies   ReportsTallyRepo
	voters    TurnoutListRepo
	cache     cache.Store
	analytics *analytics.Client
	storage   storage.ObjectStore
}

func NewAdminReportsHandler(
	cfg *config.Config,
	elections ElectionManagerRepo,
	ballot BallotCounter,
	tallies ReportsTallyRepo,
	voters TurnoutListRepo,
	c cache.Store,
	analyticsClient *analytics.Client,
	st storage.ObjectStore,
) *AdminReportsHandler {
	return &AdminReportsHandler{
		cfg:       cfg,
		elections: elections,
		ballot:    ballot,
		tallies:   tallies,
		voters:    voters,
		cache:     c,
		analytics: analyticsClient,
		storage:   st,
	}
}

var allowedChartKinds = map[string]bool{
	"participation_pie":     true,
	"position_distribution": true,
	"demographic_turnout":   true,
	"inter_election_trend":  true,
	"inter_election_cohort": true,
}

func isReportableStatus(st domain.ElectionStatus) bool {
	return st == domain.StatusClosed || st == domain.StatusCertified || st == domain.StatusArchived
}

func (h *AdminReportsHandler) ReportsPage(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	adminUser, ok := middleware.CurrentAdmin(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	allEls, err := h.elections.ListElections(r.Context(), tenant.ID)
	if err != nil {
		slog.Error("reports_list_elections_failed", "request_id", middleware.GetRequestID(r.Context()), "tenant_id", tenant.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Reports", "We could not load organization elections right now. Please refresh.")
		return
	}

	reportable := make([]domain.Election, 0, len(allEls))
	for _, el := range allEls {
		if isReportableStatus(el.Status) {
			reportable = append(reportable, el)
		}
	}
	// Chronological order by effective completion time for accurate inter-election trends
	sort.Slice(reportable, func(i, j int) bool {
		return effectiveElectionTime(reportable[i]).Before(effectiveElectionTime(reportable[j]))
	})

	selectedParam := strings.TrimSpace(r.URL.Query().Get("election"))
	var selected *domain.Election
	for i := range reportable {
		if selectedParam != "" && reportable[i].ID.String() == selectedParam {
			selected = &reportable[i]
			break
		}
	}
	if selected == nil && len(reportable) > 0 {
		selected = &reportable[len(reportable)-1]
	}

	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, tenant.Name+" — Reports & Records", adminNavLinks(tenant.Slug, "reports", adminUser.Role))
	meta.Sidebar = buildAdminSidebar(tenant, adminUser, h.storage, "reports", allEls, selected, false)

	if selected == nil {
		render(w, r, http.StatusOK, templates.AdminReportsPage(meta, tenant, nil, nil, nil, analytics.AnalyzeResponse{}))
		return
	}

	req, comparisons, err := h.buildAnalyticsRequest(r.Context(), tenant, reportable, *selected)
	if err != nil {
		slog.Error("reports_build_request_failed", "request_id", middleware.GetRequestID(r.Context()), "election_id", selected.ID, "err", err)
		renderError(w, r, http.StatusInternalServerError, "Unable to Build Report", "We could not compute analytics for this election. Please try again.")
		return
	}

	cacheKey := h.analyticsCacheKey(tenant.ID, *selected, reportable)
	res, ok := h.analytics.GetCached(r.Context(), h.cache, cacheKey)
	if !ok {
		res, _ = h.analytics.AnalyzeCached(r.Context(), h.cache, cacheKey, req)
	}

	// Reorder comparisons newest-first for table display
	tableRows := append([]templates.ReportElectionRow(nil), comparisons...)
	sort.Slice(tableRows, func(i, j int) bool {
		return effectiveElectionTime(tableRows[i].Election).After(effectiveElectionTime(tableRows[j].Election))
	})

	render(w, r, http.StatusOK, templates.AdminReportsPage(meta, tenant, selected, reportable, tableRows, res))
}

func (h *AdminReportsHandler) ServeChart(w http.ResponseWriter, r *http.Request) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return
	}
	kind := strings.TrimSpace(r.PathValue("kind"))
	if !allowedChartKinds[kind] {
		http.NotFound(w, r)
		return
	}

	allEls, err := h.elections.ListElections(r.Context(), tenant.ID)
	if err != nil {
		http.Error(w, "Unable to load elections", http.StatusInternalServerError)
		return
	}
	var reportable []domain.Election
	for _, el := range allEls {
		if isReportableStatus(el.Status) {
			reportable = append(reportable, el)
		}
	}
	sort.Slice(reportable, func(i, j int) bool {
		return effectiveElectionTime(reportable[i]).Before(effectiveElectionTime(reportable[j]))
	})
	if len(reportable) == 0 {
		http.NotFound(w, r)
		return
	}

	selectedParam := strings.TrimSpace(r.URL.Query().Get("election"))
	selected := reportable[len(reportable)-1]
	for _, el := range reportable {
		if selectedParam != "" && el.ID.String() == selectedParam {
			selected = el
			break
		}
	}

	cacheKey := h.analyticsCacheKey(tenant.ID, selected, reportable)
	res, hit := h.analytics.GetCached(r.Context(), h.cache, cacheKey)
	if !hit {
		req, _, err := h.buildAnalyticsRequest(r.Context(), tenant, reportable, selected)
		if err != nil {
			http.Error(w, "Unable to generate chart", http.StatusInternalServerError)
			return
		}
		res, _ = h.analytics.AnalyzeCached(r.Context(), h.cache, cacheKey, req)
	}

	asset, ok := res.Charts[kind]
	if !ok || len(asset.Data) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(asset.Data)
}

func (h *AdminReportsHandler) DownloadPDF(w http.ResponseWriter, r *http.Request) {
	tenant, el, ok := h.resolveAdminElection(w, r, true)
	if !ok {
		return
	}
	manifest, err := h.tallies.GetManifest(r.Context(), tenant.ID, el.ID)
	if err != nil {
		renderError(w, r, http.StatusNotFound, "Certified Record Missing", "This election has not yet been certified.")
		return
	}
	_, pdfPositions, err := buildElectionResultsPositions(r.Context(), tenant.ID, el.ID, h.ballot, h.tallies, h.voters, h.storage)
	if err != nil {
		renderError(w, r, http.StatusInternalServerError, "Unable to Build Report", "Could not generate the certified PDF right now.")
		return
	}
	pdfBytes, err := pdf.RenderCertifiedReport(tenant, el, manifest, pdfPositions)
	if err != nil {
		renderError(w, r, http.StatusInternalServerError, "PDF Generation Failed", "Could not render the PDF document.")
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s-results.pdf"`, tenant.Slug, el.Slug))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pdfBytes)
}

func (h *AdminReportsHandler) DownloadTurnoutCSV(w http.ResponseWriter, r *http.Request) {
	tenant, el, ok := h.resolveAdminElection(w, r, false)
	if !ok {
		return
	}
	voters, err := h.voters.ListAllVotersForHash(r.Context(), tenant.ID, el.ID)
	if err != nil {
		renderError(w, r, http.StatusInternalServerError, "Unable to Export Turnout", "Could not load voter turnout records.")
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s-turnout.csv"`, tenant.Slug, el.Slug))
	w.Header().Set("Cache-Control", "no-store")

	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"voter_hash", "full_name", "gender", "pwd", "tags", "participated", "status"})
	for _, v := range voters {
		participated := "no"
		status := "Absent (Did Not Vote)"
		if v.TokenIssued {
			participated = "yes"
			status = "Voted"
		}
		pwdVal := "no"
		if domain.HasPWDTag(v.Tags) {
			pwdVal = "yes"
		}
		safeTags := make([]string, len(v.Tags))
		for i, tg := range v.Tags {
			safeTags[i] = domain.NeutralizeCSVCell(tg)
		}
		_ = cw.Write([]string{
			domain.NeutralizeCSVCell(v.EmailHash),
			domain.NeutralizeCSVCell(v.FullName),
			domain.NeutralizeCSVCell(domain.ExtractGenderLabel(v.Tags)),
			pwdVal,
			domain.NeutralizeCSVCell(strings.Join(safeTags, ";")),
			participated,
			status,
		})
	}
	cw.Flush()
}

func effectiveElectionTime(el domain.Election) time.Time {
	if el.CertifiedAt != nil {
		return *el.CertifiedAt
	}
	if el.ClosedAt != nil {
		return *el.ClosedAt
	}
	return el.CreatedAt
}

func halfUpPct2(part, total int) float64 {
	if total <= 0 {
		return 0
	}
	return math.Floor(float64(part)*10000.0/float64(total)+0.5) / 100.0
}

// buildCompleteDemographics appends "Not Specified" (for Gender) and "General / Non-PWD" (for PWD)
// whenever those dimensions are partially tagged so every cohort table reconciles to 100% of eligible voters.
func buildCompleteDemographics(tagCounts []domain.TagTurnout, eligible, voted int) []analytics.DemographicInput {
	demos := make([]analytics.DemographicInput, 0, len(tagCounts)+2)
	genderElig, genderVoted := 0, 0
	hasGender := false
	pwdElig, pwdVoted := 0, 0
	hasPWD := false

	for _, tt := range tagCounts {
		dim, lbl := domain.ClassifyTag(tt.Tag)
		if dim == "Gender" {
			hasGender = true
			genderElig += tt.Eligible
			genderVoted += tt.Voted
		} else if tt.Tag == "group:pwd" {
			hasPWD = true
			pwdElig += tt.Eligible
			pwdVoted += tt.Voted
		}
		demos = append(demos, analytics.DemographicInput{
			Dimension: dim,
			Label:     lbl,
			Tag:       tt.Tag,
			Eligible:  tt.Eligible,
			Voted:     tt.Voted,
			Absent:    max(0, tt.Eligible-tt.Voted),
		})
	}
	if hasGender && genderElig < eligible {
		remElig := eligible - genderElig
		remVoted := max(0, voted-genderVoted)
		demos = append(demos, analytics.DemographicInput{
			Dimension: "Gender",
			Label:     "Not Specified",
			Tag:       "gender:unspecified",
			Eligible:  remElig,
			Voted:     remVoted,
			Absent:    max(0, remElig-remVoted),
		})
	}
	if hasPWD && pwdElig < eligible {
		remElig := eligible - pwdElig
		remVoted := max(0, voted-pwdVoted)
		demos = append(demos, analytics.DemographicInput{
			Dimension: "Inclusion & Accessibility",
			Label:     "General / Non-PWD",
			Tag:       "group:non-pwd",
			Eligible:  remElig,
			Voted:     remVoted,
			Absent:    max(0, remElig-remVoted),
		})
	}
	return demos
}

func (h *AdminReportsHandler) DownloadDemographicsCSV(w http.ResponseWriter, r *http.Request) {
	tenant, el, ok := h.resolveAdminElection(w, r, false)
	if !ok {
		return
	}
	eligible, voted := 0, 0
	if batch, ok := h.voters.(BatchTurnoutCounter); ok {
		if m, err := batch.CountTurnoutByTenant(r.Context(), tenant.ID); err == nil {
			eligible, voted = m[el.ID][0], m[el.ID][1]
		}
	}
	if eligible == 0 {
		if voters, err := h.voters.ListAllVotersForHash(r.Context(), tenant.ID, el.ID); err == nil {
			eligible = len(voters)
			for _, v := range voters {
				if v.TokenIssued {
					voted++
				}
			}
		}
	}
	tagTurnout := h.loadTagTurnoutForTenant(r.Context(), tenant.ID)[el.ID]
	demos := buildCompleteDemographics(tagTurnout, eligible, voted)

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s-demographics.csv"`, tenant.Slug, el.Slug))
	w.Header().Set("Cache-Control", "no-store")

	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"dimension", "cohort", "tag", "eligible", "voted", "absent", "turnout_pct"})
	for _, d := range demos {
		pct := halfUpPct2(d.Voted, d.Eligible)
		_ = cw.Write([]string{
			domain.NeutralizeCSVCell(d.Dimension),
			domain.NeutralizeCSVCell(d.Label),
			domain.NeutralizeCSVCell(d.Tag),
			fmt.Sprintf("%d", d.Eligible),
			fmt.Sprintf("%d", d.Voted),
			fmt.Sprintf("%d", d.Absent),
			fmt.Sprintf("%.2f", pct),
		})
	}
	cw.Flush()
}

func (h *AdminReportsHandler) resolveAdminElection(w http.ResponseWriter, r *http.Request, requireCertified bool) (domain.Tenant, domain.Election, bool) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return domain.Tenant{}, domain.Election{}, false
	}
	elID, err := uuid.Parse(r.PathValue("electionID"))
	if err != nil {
		http.NotFound(w, r)
		return domain.Tenant{}, domain.Election{}, false
	}
	el, err := h.elections.GetElectionByID(r.Context(), tenant.ID, elID)
	if err != nil {
		http.NotFound(w, r)
		return domain.Tenant{}, domain.Election{}, false
	}
	if requireCertified {
		if el.Status != domain.StatusCertified && el.Status != domain.StatusArchived {
			renderError(w, r, http.StatusConflict, "Election Not Yet Certified", "Certified PDF reports are available once voting closes and results are published.")
			return domain.Tenant{}, domain.Election{}, false
		}
	} else if !isReportableStatus(el.Status) {
		renderError(w, r, http.StatusConflict, "Election Still Active", "Turnout and demographic records are available once polls close.")
		return domain.Tenant{}, domain.Election{}, false
	}
	return tenant, el, true
}

func (h *AdminReportsHandler) loadTagTurnoutForTenant(ctx context.Context, tenantID uuid.UUID) map[uuid.UUID][]domain.TagTurnout {
	if repo, ok := h.voters.(TagTurnoutRepo); ok {
		if m, err := repo.AggregateTagTurnoutByTenant(ctx, tenantID); err == nil {
			return m
		}
	}
	return map[uuid.UUID][]domain.TagTurnout{}
}

func (h *AdminReportsHandler) analyticsCacheKey(tenantID uuid.UUID, selected domain.Election, reportable []domain.Election) string {
	certCount := 0
	var maxUpdated int64
	for _, el := range reportable {
		if el.Status == domain.StatusCertified || el.Status == domain.StatusArchived {
			certCount++
		}
		if ts := el.UpdatedAt.Unix(); ts > maxUpdated {
			maxUpdated = ts
		}
	}
	return fmt.Sprintf("analytics:v4:%s:%s:%s:%d:%d:%d:%d", tenantID, selected.ID, selected.Status, selected.UpdatedAt.Unix(), len(reportable), certCount, maxUpdated)
}

func (h *AdminReportsHandler) buildAnalyticsRequest(
	ctx context.Context,
	tenant domain.Tenant,
	reportable []domain.Election,
	selected domain.Election,
) (analytics.AnalyzeRequest, []templates.ReportElectionRow, error) {
	turnoutByEl := map[uuid.UUID][2]int{}
	if batch, ok := h.voters.(BatchTurnoutCounter); ok {
		if m, err := batch.CountTurnoutByTenant(ctx, tenant.ID); err == nil {
			turnoutByEl = m
		}
	}
	manifestsByEl := map[uuid.UUID]domain.CertifiedManifest{}
	if batchM, ok := h.tallies.(BatchManifestRepo); ok {
		if m, err := batchM.ListManifestsByTenant(ctx, tenant.ID); err == nil {
			manifestsByEl = m
		}
	}
	tagsByEl := h.loadTagTurnoutForTenant(ctx, tenant.ID)

	elInputs := make([]analytics.ElectionAnalyticsInput, 0, len(reportable))
	comparisons := make([]templates.ReportElectionRow, 0, len(reportable))
	var selectedInput *analytics.ElectionAnalyticsInput

	for _, el := range reportable {
		tc := turnoutByEl[el.ID]
		eligible, voted := tc[0], tc[1]
		ballotsCounted := 0
		isCertified := el.Status == domain.StatusCertified || el.Status == domain.StatusArchived
		if m, ok := manifestsByEl[el.ID]; ok {
			eligible = m.EligibleCount
			voted = m.TurnoutCount
			ballotsCounted = m.BallotsCounted
			isCertified = true
		}
		absent := max(0, eligible-voted)

		demos := buildCompleteDemographics(tagsByEl[el.ID], eligible, voted)

		in := analytics.ElectionAnalyticsInput{
			ID:             el.ID.String(),
			Title:          el.Title,
			Status:         string(el.Status),
			IsSandbox:      el.IsSandbox,
			CreatedAt:      effectiveElectionTime(el).UTC().Format("2006-01-02"),
			Eligible:       eligible,
			Voted:          voted,
			Absent:         absent,
			BallotsCounted: ballotsCounted,
			Demographics:   demos,
		}
		elInputs = append(elInputs, in)

		turnoutPct := halfUpPct2(voted, eligible)
		comparisons = append(comparisons, templates.ReportElectionRow{
			Election:       el,
			Eligible:       eligible,
			Voted:          voted,
			Absent:         absent,
			BallotsCounted: ballotsCounted,
			TurnoutPct:     turnoutPct,
			IsCertified:    isCertified,
		})

		if el.ID == selected.ID {
			copyIn := in
			if selected.Status == domain.StatusCertified || selected.Status == domain.StatusArchived {
				copyIn.Positions = h.buildPositionInputs(ctx, tenant.ID, selected.ID)
			}
			selectedInput = &copyIn
		}
	}

	return analytics.AnalyzeRequest{
		OrgName:          tenant.Name,
		SelectedElection: selectedInput,
		Elections:        elInputs,
	}, comparisons, nil
}

func (h *AdminReportsHandler) buildPositionInputs(ctx context.Context, tenantID, electionID uuid.UUID) []analytics.PositionInput {
	positions, err := h.ballot.ListPositions(ctx, tenantID, electionID)
	if err != nil {
		return nil
	}
	candidates, err := h.ballot.ListCandidates(ctx, tenantID, electionID)
	if err != nil {
		return nil
	}
	tallies, err := h.tallies.ListTallies(ctx, tenantID, electionID)
	if err != nil {
		return nil
	}
	totalEligible, voters := loadEligibleCountOrVoters(ctx, tenantID, electionID, positions, h.voters)

	votesByCand := make(map[uuid.UUID]int)
	abstByPos := make(map[uuid.UUID]int)
	for _, t := range tallies {
		if t.CandidateID == nil {
			abstByPos[t.PositionID] = t.VoteCount
		} else {
			votesByCand[*t.CandidateID] = t.VoteCount
		}
	}
	candsByPos := make(map[uuid.UUID][]domain.Candidate)
	for _, c := range candidates {
		candsByPos[c.PositionID] = append(candsByPos[c.PositionID], c)
	}

	out := make([]analytics.PositionInput, 0, len(positions))
	for _, p := range positions {
		cList := candsByPos[p.ID]
		candInputs := make([]analytics.CandidateInput, 0, len(cList))
		totalVotes := 0
		for _, c := range cList {
			v := votesByCand[c.ID]
			totalVotes += v
			candInputs = append(candInputs, analytics.CandidateInput{
				Name:  c.FullName,
				Votes: v,
			})
		}
		elig := countPositionEligible(p.RequiredTags, totalEligible, voters)
		reqLabels := make([]string, 0, len(p.RequiredTags))
		for _, tag := range p.RequiredTags {
			reqLabels = append(reqLabels, domain.HumanRestrictionLabel(tag))
		}
		ab := abstByPos[p.ID]
		absent := max(0, elig-totalVotes-ab)
		out = append(out, analytics.PositionInput{
			Title:          p.Title,
			Category:       p.CategoryName,
			RequiredLabels: reqLabels,
			Eligible:       elig,
			VotesCast:      totalVotes,
			Abstentions:    ab,
			Absent:         absent,
			Candidates:     candInputs,
		})
	}
	return out
}
