package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/analytics"
	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/internal/service"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/google/uuid"
)

type stubVoterWorkflow struct {
	ballotCalled bool
	castReceipt  string
}

func (s *stubVoterWorkflow) RequestVoterOTP(_ context.Context, _ domain.Tenant, _ domain.Election, _, _, _, _ string) (string, error) {
	return "ch-1", nil
}
func (s *stubVoterWorkflow) VerifyVoterOTP(_ context.Context, _, _ uuid.UUID, _, _ string) (uuid.UUID, error) {
	return uuid.New(), nil
}
func (s *stubVoterWorkflow) BuildPersonalizedBallot(_ context.Context, _, _, _ uuid.UUID) (service.PersonalizedBallot, error) {
	s.ballotCalled = true
	return service.PersonalizedBallot{}, nil
}
func (s *stubVoterWorkflow) IssueBlindTokens(_ context.Context, _, _, _ uuid.UUID, _ []service.BlindTokenInput) ([]service.BlindTokenOutput, error) {
	return nil, nil
}
func (s *stubVoterWorkflow) CastAnonymousBallot(_ context.Context, _, _ uuid.UUID, _ []service.AnonymousCastItem) (string, error) {
	return s.castReceipt, nil
}
func (s *stubVoterWorkflow) SendParticipationConfirmation(_ context.Context, _ domain.Tenant, _ domain.Election, _ uuid.UUID, _ string) error {
	return nil
}

type fakeResultsTallyRepo struct {
	tallies  []domain.TallyRow
	manifest domain.CertifiedManifest
}

func (f fakeResultsTallyRepo) ListTallies(_ context.Context, _, _ uuid.UUID) ([]domain.TallyRow, error) {
	return f.tallies, nil
}
func (f fakeResultsTallyRepo) GetManifest(_ context.Context, _, _ uuid.UUID) (domain.CertifiedManifest, error) {
	return f.manifest, nil
}

type fakeTurnoutList struct {
	voters []domain.Voter
}

func (f fakeTurnoutList) ListAllVotersForHash(_ context.Context, _, _ uuid.UUID) ([]domain.Voter, error) {
	return f.voters, nil
}
func (f fakeTurnoutList) AggregateTagTurnoutByTenant(_ context.Context, _ uuid.UUID) (map[uuid.UUID][]domain.TagTurnout, error) {
	out := make(map[uuid.UUID][]domain.TagTurnout)
	byElTag := make(map[uuid.UUID]map[string]*domain.TagTurnout)
	for _, v := range f.voters {
		if byElTag[v.ElectionID] == nil {
			byElTag[v.ElectionID] = make(map[string]*domain.TagTurnout)
		}
		for _, tag := range v.Tags {
			tt := byElTag[v.ElectionID][tag]
			if tt == nil {
				tt = &domain.TagTurnout{Tag: tag}
				byElTag[v.ElectionID][tag] = tt
			}
			tt.Eligible++
			if v.TokenIssued {
				tt.Voted++
			}
		}
	}
	for elID, m := range byElTag {
		for _, tt := range m {
			out[elID] = append(out[elID], *tt)
		}
	}
	return out, nil
}

type fakeAuditReader struct {
	logs []domain.AuditLog
}

func (f fakeAuditReader) List(_ context.Context, _ uuid.UUID, _ *uuid.UUID, _ int) ([]domain.AuditLog, error) {
	return f.logs, nil
}
func (f fakeAuditReader) VerifyTenantChain(_ context.Context, _ uuid.UUID) (bool, int, error) {
	return true, len(f.logs), nil
}

type fakeCertifier struct {
	called bool
}

func (f *fakeCertifier) CertifyElection(_ context.Context, _, _, _ uuid.UUID, _ string) (domain.CertifiedManifest, error) {
	f.called = true
	return domain.CertifiedManifest{}, nil
}

func TestVoterCrossElectionIsolationAndResultsStrictGating(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	pepper := []byte("test-pepper-0123456789")
	cfg := &config.Config{SessionSecret: secret, OTPPepper: pepper}

	tenant := domain.Tenant{ID: uuid.New(), Slug: "kabarak", Name: "Kabarak University"}
	elOpenID := uuid.New()
	elOtherID := uuid.New()
	elCertID := uuid.New()
	posID := uuid.New()
	candID := uuid.New()

	elRepo := &fakeAdminElectionRepo{
		elections: map[uuid.UUID]domain.Election{
			elOpenID:  {ID: elOpenID, TenantID: tenant.ID, Slug: "open-26", Title: "Open Election", Status: domain.StatusOpen},
			elOtherID: {ID: elOtherID, TenantID: tenant.ID, Slug: "other-26", Title: "Other Election", Status: domain.StatusOpen},
			elCertID:  {ID: elCertID, TenantID: tenant.ID, Slug: "cert-26", Title: "Certified Election", Status: domain.StatusCertified, VoterRollHash: "rollhash"},
		},
	}
	ballotRepo := &fakeBallotConfigRepo{
		positions:  []domain.Position{{ID: posID, TenantID: tenant.ID, ElectionID: elCertID, Title: "President", CategoryName: "Exec"}},
		candidates: []domain.Candidate{{ID: candID, TenantID: tenant.ID, ElectionID: elCertID, PositionID: posID, FullName: "Sarah Wanjiku", Department: "Computing"}},
	}

	wf := &stubVoterWorkflow{castReceipt: "receipt-abc"}
	st, _ := storage.NewLocalStore(t.TempDir(), "http://localhost/media")
	vh := NewVoterHandler(cfg, elRepo, ballotRepo, wf, nil, st)

	// Voter cookie minted ONLY for elOpenID
	voterCookieVal, _ := middleware.SignPayload(secret, middleware.VoterClaims{
		TenantID: tenant.ID, ElectionID: elOpenID, VoterID: uuid.New(), ExpiresAt: time.Now().Add(time.Minute).Unix(),
	})

	mux := http.NewServeMux()
	withTenant := middleware.RequireTenant(stubTenantDir{t: tenant}, "")
	mux.Handle("GET /o/{orgSlug}/e/{electionSlug}/ballot", withTenant(middleware.RequireVoter(secret)(http.HandlerFunc(vh.BallotBooth))))

	// Using elOpenID cookie on elOtherID MUST redirect back to elOtherID portal and NEVER call BuildPersonalizedBallot
	crossReq := httptest.NewRequest(http.MethodGet, "/o/kabarak/e/other-26/ballot", nil)
	crossReq.AddCookie(&http.Cookie{Name: middleware.VoterCookieName, Value: voterCookieVal})
	crossRec := httptest.NewRecorder()
	mux.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusSeeOther || wf.ballotCalled {
		t.Fatalf("expected cross-election voter session to be blocked, got %d (called=%v)", crossRec.Code, wf.ballotCalled)
	}

	// Results gating: OPEN election MUST block /results, /results.pdf, /turnout.csv
	tallyRepo := fakeResultsTallyRepo{
		tallies:  []domain.TallyRow{{PositionID: posID, CandidateID: &candID, VoteCount: 42}},
		manifest: domain.CertifiedManifest{EligibleCount: 100, TurnoutCount: 42, BallotsCounted: 42, ManifestHash: "mhash", CertifiedAt: time.Now()},
	}
	turnoutList := fakeTurnoutList{
		voters: []domain.Voter{
			{ElectionID: elCertID, EmailHash: "h1", FullName: "=CMD|calc", Tags: []string{"gender:female", "group:pwd", "+bad"}, TokenIssued: true},
			{ElectionID: elCertID, EmailHash: "h2", FullName: "Non Voter", Tags: []string{"gender:male"}, TokenIssued: false},
		},
	}
	rh := NewResultsHandler(cfg, elRepo, ballotRepo, tallyRepo, turnoutList, st)
	mux.Handle("GET /o/{orgSlug}/e/{electionSlug}/results", withTenant(http.HandlerFunc(rh.ViewResults)))
	mux.Handle("GET /o/{orgSlug}/e/{electionSlug}/results.pdf", withTenant(http.HandlerFunc(rh.ExportsRestrictedToAdmin)))
	mux.Handle("GET /o/{orgSlug}/e/{electionSlug}/turnout.csv", withTenant(http.HandlerFunc(rh.ExportsRestrictedToAdmin)))

	// OPEN election MUST redirect /results (no live leak)
	openReq := httptest.NewRequest(http.MethodGet, "/o/kabarak/e/open-26/results", nil)
	openRec := httptest.NewRecorder()
	mux.ServeHTTP(openRec, openReq)
	if openRec.Code != http.StatusSeeOther || strings.Contains(openRec.Body.String(), "Sarah Wanjiku") {
		t.Fatalf("expected OPEN election /results to redirect (303) with zero leak, got %d", openRec.Code)
	}

	// Public /results.pdf and /turnout.csv MUST be strictly blocked (403 Forbidden)
	for _, path := range []string{"/o/kabarak/e/cert-26/results.pdf", "/o/kabarak/e/cert-26/turnout.csv", "/o/kabarak/e/open-26/results.pdf", "/o/kabarak/e/open-26/turnout.csv"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("SECURITY FAILURE: expected public export %s to return 403 Forbidden, got %d", path, rec.Code)
		}
	}

	// Public CERTIFIED /results HTML shows results ONLY (zero PDF/CSV download links)
	pubResRec := httptest.NewRecorder()
	mux.ServeHTTP(pubResRec, httptest.NewRequest(http.MethodGet, "/o/kabarak/e/cert-26/results", nil))
	if pubResRec.Code != http.StatusOK || !strings.Contains(pubResRec.Body.String(), "Sarah Wanjiku") {
		t.Fatalf("expected public certified results 200 with candidate name, got %d", pubResRec.Code)
	}
	if strings.Contains(pubResRec.Body.String(), "results.pdf") || strings.Contains(pubResRec.Body.String(), "turnout.csv") {
		t.Fatal("expected public voter results page to contain NO PDF/CSV download links")
	}

	// Admin CAN access Reports & Records page, charts, certified PDF, turnout CSV, and demographics CSV
	obsID := uuid.New()
	obsTok := "obs-audit-tok"
	sessStore := stubAdminSessions{
		sessions: map[string]domain.AdminSession{
			crypto.HashIdentifier(pepper, obsTok): {TenantID: tenant.ID, UserID: obsID, TokenHash: crypto.HashIdentifier(pepper, obsTok), ExpiresAt: time.Now().Add(time.Hour)},
		},
		users: map[uuid.UUID]domain.OrgUser{
			obsID: {ID: obsID, TenantID: tenant.ID, Role: domain.RoleObserver, IsActive: true},
		},
	}
	certifier := &fakeCertifier{}
	ah := NewAuditHandler(cfg, fakeAuditReader{}, certifier, nil, st)
	withAdmin := func(hf http.HandlerFunc) http.Handler {
		return withTenant(middleware.RequireAdmin(sessStore, pepper, domain.RoleOwner, domain.RoleReturningOfficer, domain.RoleObserver)(hf))
	}
	memCache := cache.NewMemoryStore()
	defer memCache.Close()
	adminReports := NewAdminReportsHandler(cfg, elRepo, ballotRepo, tallyRepo, turnoutList, memCache, analytics.NewClient("", ""), st)
	mux.Handle("GET /o/{orgSlug}/admin/reports", withAdmin(adminReports.ReportsPage))
	mux.Handle("GET /o/{orgSlug}/admin/reports/chart/{kind}", withAdmin(adminReports.ServeChart))
	mux.Handle("GET /o/{orgSlug}/admin/elections/{electionID}/reports/results.pdf", withAdmin(adminReports.DownloadPDF))
	mux.Handle("GET /o/{orgSlug}/admin/elections/{electionID}/reports/turnout.csv", withAdmin(adminReports.DownloadTurnoutCSV))
	mux.Handle("GET /o/{orgSlug}/admin/elections/{electionID}/reports/demographics.csv", withAdmin(adminReports.DownloadDemographicsCSV))

	repReq := httptest.NewRequest(http.MethodGet, "/o/kabarak/admin/reports?election="+elCertID.String(), nil)
	repReq.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: obsTok})
	repRec := httptest.NewRecorder()
	mux.ServeHTTP(repRec, repReq)
	if repRec.Code != http.StatusOK || !strings.Contains(repRec.Body.String(), "Reports &amp; Election Analytics") && !strings.Contains(repRec.Body.String(), "Reports & Election Analytics") {
		t.Fatalf("expected admin reports page 200, got %d", repRec.Code)
	}

	chartReq := httptest.NewRequest(http.MethodGet, "/o/kabarak/admin/reports/chart/participation_pie?election="+elCertID.String(), nil)
	chartReq.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: obsTok})
	chartRec := httptest.NewRecorder()
	mux.ServeHTTP(chartRec, chartReq)
	if chartRec.Code != http.StatusOK || chartRec.Body.Len() == 0 {
		t.Fatalf("expected admin participation_pie chart 200, got %d", chartRec.Code)
	}

	pdfReq := httptest.NewRequest(http.MethodGet, "/o/kabarak/admin/elections/"+elCertID.String()+"/reports/results.pdf", nil)
	pdfReq.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: obsTok})
	pdfRec := httptest.NewRecorder()
	mux.ServeHTTP(pdfRec, pdfReq)
	if pdfRec.Code != http.StatusOK || !bytes.HasPrefix(pdfRec.Body.Bytes(), []byte("%PDF-")) {
		t.Fatalf("expected valid admin certified PDF, got code=%d len=%d", pdfRec.Code, pdfRec.Body.Len())
	}

	csvReq := httptest.NewRequest(http.MethodGet, "/o/kabarak/admin/elections/"+elCertID.String()+"/reports/turnout.csv", nil)
	csvReq.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: obsTok})
	csvRec := httptest.NewRecorder()
	mux.ServeHTTP(csvRec, csvReq)
	if csvRec.Code != http.StatusOK || !strings.Contains(csvRec.Body.String(), "'=CMD|calc") || !strings.Contains(csvRec.Body.String(), "'+bad") {
		t.Fatalf("expected formula-neutralized admin turnout CSV, got %q", csvRec.Body.String())
	}
	if !strings.Contains(csvRec.Body.String(), "Female") || !strings.Contains(csvRec.Body.String(), "Voted") || !strings.Contains(csvRec.Body.String(), "Absent (Did Not Vote)") {
		t.Fatalf("expected CSV gender & turnout statuses, got %q", csvRec.Body.String())
	}

	demoReq := httptest.NewRequest(http.MethodGet, "/o/kabarak/admin/elections/"+elCertID.String()+"/reports/demographics.csv", nil)
	demoReq.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: obsTok})
	demoRec := httptest.NewRecorder()
	mux.ServeHTTP(demoRec, demoReq)
	if demoRec.Code != http.StatusOK || !strings.Contains(demoRec.Body.String(), "gender:female") || !strings.Contains(demoRec.Body.String(), "group:pwd") {
		t.Fatalf("expected demographics CSV with gender/pwd cohorts, got code=%d body=%q", demoRec.Code, demoRec.Body.String())
	}

	// Observer CAN view /admin/audit, CANNOT POST /certify
	mux.Handle("GET /o/{orgSlug}/admin/audit", withAdmin(ah.ViewAuditLog))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/certify", withAdmin(ah.CertifyElection))

	auditReq := httptest.NewRequest(http.MethodGet, "/o/kabarak/admin/audit", nil)
	auditReq.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: obsTok})
	auditRec := httptest.NewRecorder()
	mux.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("expected observer to view audit log (200), got %d", auditRec.Code)
	}

	certReq := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/elections/"+elCertID.String()+"/certify", nil)
	certReq.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: obsTok})
	certRec := httptest.NewRecorder()
	mux.ServeHTTP(certRec, certReq)
	if certRec.Code != http.StatusForbidden || certifier.called {
		t.Fatalf("expected observer certify attempt to return 403, got %d", certRec.Code)
	}

	// Org Voter Hub strictly hides DRAFT elections, exposes OPEN/LOCKED/CERTIFIED, and includes zero admin links
	draftID := uuid.New()
	lockedID := uuid.New()
	elRepo.elections[draftID] = domain.Election{ID: draftID, TenantID: tenant.ID, Slug: "secret-draft", Title: "Secret Draft Election", Status: domain.StatusDraft}
	elRepo.elections[lockedID] = domain.Election{ID: lockedID, TenantID: tenant.ID, Slug: "upcoming-26", Title: "Upcoming Election", Status: domain.StatusLocked}
	otherTenantID := uuid.New()
	elRepo.elections[uuid.New()] = domain.Election{ID: uuid.New(), TenantID: otherTenantID, Slug: "other-org", Title: "Other Org Election", Status: domain.StatusOpen}

	mux.Handle("GET /o/{orgSlug}", withTenant(http.HandlerFunc(vh.OrgHub)))
	hubReq := httptest.NewRequest(http.MethodGet, "/o/kabarak", nil)
	hubRec := httptest.NewRecorder()
	mux.ServeHTTP(hubRec, hubReq)
	hubBody := hubRec.Body.String()
	if hubRec.Code != http.StatusOK {
		t.Fatalf("expected OrgHub 200, got %d", hubRec.Code)
	}
	for _, mustShow := range []string{"Open Election", "Upcoming Election", "Certified Election"} {
		if !strings.Contains(hubBody, mustShow) {
			t.Fatalf("expected OrgHub to display %q", mustShow)
		}
	}
	for _, mustHide := range []string{"Secret Draft Election", "Other Org Election", "/admin/"} {
		if strings.Contains(hubBody, mustHide) {
			t.Fatalf("SECURITY FAILURE: OrgHub leaked %q", mustHide)
		}
	}
}

func TestExactTieNeverDeclaresWinnerAndDemographicCompleteness(t *testing.T) {
	tenant := domain.Tenant{ID: uuid.New(), Slug: "kabarak", Name: "Kabarak University"}
	elID := uuid.New()
	posID := uuid.New()
	c1, c2, c3 := uuid.New(), uuid.New(), uuid.New()

	ballotRepo := &fakeBallotConfigRepo{
		positions: []domain.Position{{ID: posID, TenantID: tenant.ID, ElectionID: elID, Title: "President", CategoryName: "Exec"}},
		candidates: []domain.Candidate{
			{ID: c1, TenantID: tenant.ID, ElectionID: elID, PositionID: posID, FullName: "Alpha Candidate"},
			{ID: c2, TenantID: tenant.ID, ElectionID: elID, PositionID: posID, FullName: "Beta Candidate"},
			{ID: c3, TenantID: tenant.ID, ElectionID: elID, PositionID: posID, FullName: "Gamma Candidate"},
		},
	}
	tallyRepo := fakeResultsTallyRepo{
		tallies: []domain.TallyRow{
			{PositionID: posID, CandidateID: &c1, VoteCount: 10},
			{PositionID: posID, CandidateID: &c2, VoteCount: 10},
			{PositionID: posID, CandidateID: &c3, VoteCount: 5},
		},
		manifest: domain.CertifiedManifest{EligibleCount: 30, TurnoutCount: 25, BallotsCounted: 25, CertifiedAt: time.Now()},
	}
	voters := fakeTurnoutList{
		voters: make([]domain.Voter, 30),
	}
	for i := 0; i < 30; i++ {
		tags := []string(nil)
		if i < 10 {
			tags = []string{"gender:female", "group:pwd"}
		}
		voters.voters[i] = domain.Voter{ElectionID: elID, EmailHash: string(rune('a' + i)), Tags: tags, TokenIssued: i < 25}
	}

	st, _ := storage.NewLocalStore(t.TempDir(), "http://localhost/media")
	lb, pdfRes, err := buildElectionResultsPositions(context.Background(), tenant.ID, elID, ballotRepo, tallyRepo, voters, st)
	if err != nil {
		t.Fatalf("buildElectionResultsPositions failed: %v", err)
	}
	cands := lb[0].Candidates
	if cands[0].Elected || cands[1].Elected || !cands[0].Tied || !cands[1].Tied {
		t.Fatalf("SECURITY/MATH FAILURE: exact tie must mark neither Elected and both Tied, got %+v", cands)
	}
	if cands[0].Rank != 1 || cands[1].Rank != 1 || cands[2].Rank != 3 {
		t.Fatalf("expected standard competition ranking (1, 1, 3), got (%d, %d, %d)", cands[0].Rank, cands[1].Rank, cands[2].Rank)
	}
	if !lb[0].Reconciled || !pdfRes[0].Reconciled || lb[0].AbsentCount != 5 {
		t.Fatalf("expected reconciled position with 5 absent voters, got lb=%+v pdf=%+v", lb[0], pdfRes[0])
	}

	// Partial demographic tagging must reconcile Gender & PWD to 100% of eligible voters
	tagCounts, _ := voters.AggregateTagTurnoutByTenant(context.Background(), tenant.ID)
	demos := buildCompleteDemographics(tagCounts[elID], 30, 25)
	gElig, pElig := 0, 0
	hasUnspec, hasNonPWD := false, false
	for _, d := range demos {
		if d.Dimension == "Gender" {
			gElig += d.Eligible
			if d.Tag == "gender:unspecified" {
				hasUnspec = true
			}
		}
		if d.Dimension == "Inclusion & Accessibility" {
			pElig += d.Eligible
			if d.Tag == "group:non-pwd" {
				hasNonPWD = true
			}
		}
	}
	if !hasUnspec || gElig != 30 || !hasNonPWD || pElig != 30 {
		t.Fatalf("expected complete demographic reconciliation to 30 eligible each, got gElig=%d (unspec=%v) pElig=%d (nonPWD=%v)", gElig, hasUnspec, pElig, hasNonPWD)
	}
}
