package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/analytics"
	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/google/uuid"
)

type spyReportsElections struct {
	elections []domain.Election
}

func (s spyReportsElections) CreateElection(context.Context, uuid.UUID, string, string, string, domain.EligibilityMode, bool, int, *time.Time, *time.Time) (domain.Election, error) {
	return domain.Election{}, nil
}
func (s spyReportsElections) ListElections(context.Context, uuid.UUID) ([]domain.Election, error) {
	return s.elections, nil
}
func (s spyReportsElections) GetElectionByID(_ context.Context, _ uuid.UUID, id uuid.UUID) (domain.Election, error) {
	for _, el := range s.elections {
		if el.ID == id {
			return el, nil
		}
	}
	return domain.Election{}, http.ErrMissingFile
}
func (s spyReportsElections) UpdateDraftSettings(context.Context, uuid.UUID, uuid.UUID, string, string, domain.EligibilityMode, int, *time.Time, *time.Time) error {
	return nil
}

type spyReportsBallot struct {
	listCalls atomic.Int32
}

func (s *spyReportsBallot) ListCategories(context.Context, uuid.UUID, uuid.UUID) ([]domain.Category, error) {
	s.listCalls.Add(1)
	return nil, nil
}
func (s *spyReportsBallot) ListPositions(context.Context, uuid.UUID, uuid.UUID) ([]domain.Position, error) {
	s.listCalls.Add(1)
	return []domain.Position{{ID: uuid.New(), Title: "President"}}, nil
}
func (s *spyReportsBallot) ListCandidates(context.Context, uuid.UUID, uuid.UUID) ([]domain.Candidate, error) {
	s.listCalls.Add(1)
	return nil, nil
}

type spyReportsTallies struct {
	listCalls atomic.Int32
}

func (s *spyReportsTallies) ListTallies(context.Context, uuid.UUID, uuid.UUID) ([]domain.TallyRow, error) {
	s.listCalls.Add(1)
	return nil, nil
}
func (s *spyReportsTallies) GetManifest(context.Context, uuid.UUID, uuid.UUID) (domain.CertifiedManifest, error) {
	return domain.CertifiedManifest{}, nil
}

type spyReportsVoters struct {
	listCalls  atomic.Int32
	countCalls atomic.Int32
}

func (s *spyReportsVoters) ListAllVotersForHash(context.Context, uuid.UUID, uuid.UUID) ([]domain.Voter, error) {
	s.listCalls.Add(1)
	return nil, nil
}
func (s *spyReportsVoters) CountTurnout(context.Context, uuid.UUID, uuid.UUID) (int, int, error) {
	s.countCalls.Add(1)
	return 100, 75, nil
}

func TestServeChartUsesCacheWithoutRequeryingHeavyStores(t *testing.T) {
	tenant := domain.Tenant{ID: uuid.New(), Slug: "kabarak", Name: "Kabarak"}
	elID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)
	els := spyReportsElections{
		elections: []domain.Election{{
			ID: elID, TenantID: tenant.ID, Slug: "guild-2026", Title: "Guild 2026",
			Status: domain.StatusCertified, UpdatedAt: now, CertifiedAt: &now,
		}},
	}
	ballot := &spyReportsBallot{}
	tallies := &spyReportsTallies{}
	voters := &spyReportsVoters{}
	mem := cache.NewMemoryStore()
	defer mem.Close()

	h := NewAdminReportsHandler(&config.Config{}, els, ballot, tallies, voters, mem, analytics.NewClient("", ""), nil)

	serve := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/o/kabarak/admin/reports/chart/participation_pie?election="+elID.String(), nil)
		req.SetPathValue("kind", "participation_pie")
		req = req.WithContext(middleware.WithTenant(req.Context(), tenant))
		rec := httptest.NewRecorder()
		h.ServeChart(rec, req)
		return rec
	}

	// First request (cold) populates cache and uses CountTurnout instead of ListAllVotersForHash for unrestricted positions.
	rec1 := serve()
	if rec1.Code != http.StatusOK || rec1.Body.Len() == 0 {
		t.Fatalf("expected 200 chart on cold request, got %d (%d bytes)", rec1.Code, rec1.Body.Len())
	}
	if voters.listCalls.Load() != 0 || voters.countCalls.Load() != 1 {
		t.Fatalf("expected unrestricted position fast path (list=0, count=1), got list=%d count=%d", voters.listCalls.Load(), voters.countCalls.Load())
	}

	ballotBefore := ballot.listCalls.Load()
	tallyBefore := tallies.listCalls.Load()
	voterCountBefore := voters.countCalls.Load()

	// Second request (warm) MUST hit cache directly with ZERO heavy DB queries.
	rec2 := serve()
	if rec2.Code != http.StatusOK || rec2.Body.Len() == 0 {
		t.Fatalf("expected 200 chart on warm request, got %d", rec2.Code)
	}
	if ballot.listCalls.Load() != ballotBefore || tallies.listCalls.Load() != tallyBefore || voters.countCalls.Load() != voterCountBefore {
		t.Fatalf("warm ServeChart must NOT requery ballot/tally/voter stores")
	}
}

func TestAnalyticsCacheKeyChangesWhenOtherElectionCertified(t *testing.T) {
	tenantID := uuid.New()
	now := time.Unix(1700000000, 0).UTC()
	selected := domain.Election{ID: uuid.New(), Status: domain.StatusCertified, UpdatedAt: now}
	other := domain.Election{ID: uuid.New(), Status: domain.StatusClosed, UpdatedAt: now}

	h := &AdminReportsHandler{}
	key1 := h.analyticsCacheKey(tenantID, selected, []domain.Election{selected, other})

	other.Status = domain.StatusCertified
	key2 := h.analyticsCacheKey(tenantID, selected, []domain.Election{selected, other})

	if key1 == key2 {
		t.Fatalf("expected cache key to change when another reportable election is certified, got identical %q", key1)
	}
}
