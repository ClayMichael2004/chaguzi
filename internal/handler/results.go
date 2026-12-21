package handler

import (
	"context"
	"math"
	"net/http"
	"sort"
	"strings"

	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/pdf"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/web/templates"
	"github.com/google/uuid"
)

type ResultsTallyRepo interface {
	ListTallies(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.TallyRow, error)
	GetManifest(ctx context.Context, tenantID, electionID uuid.UUID) (domain.CertifiedManifest, error)
}

type TurnoutListRepo interface {
	ListAllVotersForHash(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Voter, error)
}

type SingleTurnoutCounter interface {
	CountTurnout(ctx context.Context, tenantID, electionID uuid.UUID) (eligible int, issued int, err error)
}

type ResultsHandler struct {
	cfg       *config.Config
	elections PublicElectionLookup
	ballot    BallotConfigRepo
	tallies   ResultsTallyRepo
	voters    TurnoutListRepo
	storage   storage.ObjectStore
}

func NewResultsHandler(
	cfg *config.Config,
	elections PublicElectionLookup,
	ballot BallotConfigRepo,
	tallies ResultsTallyRepo,
	voters TurnoutListRepo,
	st storage.ObjectStore,
) *ResultsHandler {
	return &ResultsHandler{
		cfg:       cfg,
		elections: elections,
		ballot:    ballot,
		tallies:   tallies,
		voters:    voters,
		storage:   st,
	}
}

func (h *ResultsHandler) ViewResults(w http.ResponseWriter, r *http.Request) {
	tenant, el, ok := h.resolveCertifiedElection(w, r)
	if !ok {
		return
	}
	manifest, err := h.tallies.GetManifest(r.Context(), tenant.ID, el.ID)
	if err != nil {
		renderError(w, r, http.StatusNotFound, "Certified Record Not Found", "Certified results for this election are not available yet.")
		return
	}
	lbPositions, _, err := h.buildResultsData(r.Context(), tenant.ID, el.ID)
	if err != nil {
		renderError(w, r, http.StatusInternalServerError, "Unable to Load Results", "We could not load certified results right now. Please try again.")
		return
	}

	meta := buildOrgPageMeta(w, r, tenant, h.storage, h.cfg.CookieSecure, el.Title+" — Official Results", voterNavLinks(tenant.Slug, el))
	render(w, r, http.StatusOK, templates.CertifiedResultsPage(meta, tenant, el, manifest, lbPositions))
}

// ExportsRestrictedToAdmin blocks public/voter downloads of PDF reports and voter turnout CSVs.
func (h *ResultsHandler) ExportsRestrictedToAdmin(w http.ResponseWriter, r *http.Request) {
	renderError(w, r, http.StatusForbidden, "Administrator Access Required", "Official PDF reports and voter turnout records are restricted to organization administrators.")
}

func (h *ResultsHandler) resolveCertifiedElection(w http.ResponseWriter, r *http.Request) (domain.Tenant, domain.Election, bool) {
	tenant, ok := mustTenant(w, r)
	if !ok {
		return domain.Tenant{}, domain.Election{}, false
	}
	slug := strings.ToLower(strings.TrimSpace(r.PathValue("electionSlug")))
	el, err := h.elections.GetElectionBySlug(r.Context(), tenant.ID, slug)
	if err != nil {
		http.NotFound(w, r)
		return domain.Tenant{}, domain.Election{}, false
	}
	if el.Status != domain.StatusCertified && el.Status != domain.StatusArchived {
		setFlash(w, "info", "Official results are sealed until polls close and are certified.", h.cfg.CookieSecure)
		http.Redirect(w, r, "/o/"+tenant.Slug+"/e/"+el.Slug, http.StatusSeeOther)
		return domain.Tenant{}, domain.Election{}, false
	}
	return tenant, el, true
}

func (h *ResultsHandler) buildResultsData(ctx context.Context, tenantID, electionID uuid.UUID) ([]templates.LeaderboardPosition, []pdf.PositionResult, error) {
	return buildElectionResultsPositions(ctx, tenantID, electionID, h.ballot, h.tallies, h.voters, h.storage)
}

func buildElectionResultsPositions(
	ctx context.Context,
	tenantID, electionID uuid.UUID,
	ballot BallotCounter,
	talliesRepo ReportsTallyRepo,
	votersRepo TurnoutListRepo,
	st storage.ObjectStore,
) ([]templates.LeaderboardPosition, []pdf.PositionResult, error) {
	positions, err := ballot.ListPositions(ctx, tenantID, electionID)
	if err != nil {
		return nil, nil, err
	}
	candidates, err := ballot.ListCandidates(ctx, tenantID, electionID)
	if err != nil {
		return nil, nil, err
	}
	tallies, err := talliesRepo.ListTallies(ctx, tenantID, electionID)
	if err != nil {
		return nil, nil, err
	}
	totalEligible, voters := loadEligibleCountOrVoters(ctx, tenantID, electionID, positions, votersRepo)

	votesByCand := make(map[uuid.UUID]int)
	abstainsByPos := make(map[uuid.UUID]int)
	for _, t := range tallies {
		if t.CandidateID == nil {
			abstainsByPos[t.PositionID] = t.VoteCount
		} else {
			votesByCand[*t.CandidateID] = t.VoteCount
		}
	}

	candsByPos := make(map[uuid.UUID][]domain.Candidate)
	for _, c := range candidates {
		candsByPos[c.PositionID] = append(candsByPos[c.PositionID], c)
	}

	lbOut := make([]templates.LeaderboardPosition, 0, len(positions))
	pdfOut := make([]pdf.PositionResult, 0, len(positions))

	for _, p := range positions {
		cList := candsByPos[p.ID]
		totalPosVotes := 0
		for _, c := range cList {
			totalPosVotes += votesByCand[c.ID]
		}
		sort.Slice(cList, func(i, j int) bool {
			vi, vj := votesByCand[cList[i].ID], votesByCand[cList[j].ID]
			if vi != vj {
				return vi > vj
			}
			return cList[i].FullName < cList[j].FullName
		})

		lbCands := make([]templates.LeaderboardCandidate, 0, len(cList))
		pdfCands := make([]pdf.CandidateResult, 0, len(cList))
		topVotes := 0
		if len(cList) > 0 {
			topVotes = votesByCand[cList[0].ID]
		}
		isTopTie := len(cList) > 1 && topVotes > 0 && votesByCand[cList[1].ID] == topVotes

		// Standard competition ranking (1, 1, 3 on a two-way tie for first)
		currentRank := 1
		for idx, c := range cList {
			v := votesByCand[c.ID]
			if idx > 0 && v < votesByCand[cList[idx-1].ID] {
				currentRank = idx + 1
			}
			pct := 0.0
			if totalPosVotes > 0 {
				pct = math.Floor(float64(v)*10000.0/float64(totalPosVotes)+0.5) / 100.0
			}
			photoURL := ""
			if st != nil && c.PhotoKey != "" {
				photoURL = st.PublicURL(c.PhotoKey)
			}
			lbCands = append(lbCands, templates.LeaderboardCandidate{
				Name:       c.FullName,
				Department: c.Department,
				PhotoURL:   photoURL,
				Votes:      v,
				Percentage: pct,
				Rank:       currentRank,
				Elected:    idx == 0 && v > 0 && !isTopTie,
				Tied:       isTopTie && v == topVotes,
			})
			pdfCands = append(pdfCands, pdf.CandidateResult{
				Name:       c.FullName,
				Department: c.Department,
				Votes:      v,
				Percentage: pct,
				Rank:       currentRank,
				Tied:       isTopTie && v == topVotes,
			})
		}

		ab := abstainsByPos[p.ID]
		posEligible := countPositionEligible(p.RequiredTags, totalEligible, voters)
		participated := totalPosVotes + ab
		discrepancy := 0
		if participated > posEligible {
			discrepancy = participated - posEligible
		}
		absentCount := posEligible - participated
		if absentCount < 0 {
			absentCount = 0
		}
		reconciled := discrepancy == 0 && (totalPosVotes+ab+absentCount == posEligible)

		lbOut = append(lbOut, templates.LeaderboardPosition{
			Title:         p.Title,
			CategoryName:  p.CategoryName,
			EligibleCount: posEligible,
			VotesCast:     totalPosVotes,
			Abstentions:   ab,
			AbsentCount:   absentCount,
			Discrepancy:   discrepancy,
			Reconciled:    reconciled,
			Candidates:    lbCands,
		})
		pdfOut = append(pdfOut, pdf.PositionResult{
			Title:         p.Title,
			CategoryName:  p.CategoryName,
			EligibleCount: posEligible,
			Abstentions:   ab,
			AbsentCount:   absentCount,
			Discrepancy:   discrepancy,
			Reconciled:    reconciled,
			TotalVotes:    totalPosVotes,
			Candidates:    pdfCands,
		})
	}
	return lbOut, pdfOut, nil
}

// loadEligibleCountOrVoters avoids loading every voter row when all positions are unrestricted
// and the repository implements SingleTurnoutCounter.
func loadEligibleCountOrVoters(
	ctx context.Context,
	tenantID, electionID uuid.UUID,
	positions []domain.Position,
	votersRepo TurnoutListRepo,
) (int, []domain.Voter) {
	hasRestricted := false
	for _, p := range positions {
		if len(p.RequiredTags) > 0 {
			hasRestricted = true
			break
		}
	}
	if !hasRestricted {
		if counter, ok := votersRepo.(SingleTurnoutCounter); ok {
			if eligible, _, err := counter.CountTurnout(ctx, tenantID, electionID); err == nil {
				return eligible, nil
			}
		}
	}
	voters, _ := votersRepo.ListAllVotersForHash(ctx, tenantID, electionID)
	return len(voters), voters
}

// countPositionEligible returns the eligible voter count for a position in O(1) for unrestricted races.
func countPositionEligible(requiredTags []string, totalEligible int, voters []domain.Voter) int {
	if len(requiredTags) == 0 {
		return totalEligible
	}
	elig := 0
	for _, v := range voters {
		if domain.VoterEligibleForPosition(v.Tags, requiredTags) {
			elig++
		}
	}
	return elig
}
