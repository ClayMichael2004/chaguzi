package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
			{EmailHash: "h1", FullName: "=CMD|calc", Tags: []string{"+bad"}, TokenIssued: true},
			{EmailHash: "h2", FullName: "Non Voter", Tags: nil, TokenIssued: false},
		},
	}
	rh := NewResultsHandler(cfg, elRepo, ballotRepo, tallyRepo, turnoutList, st)
	mux.Handle("GET /o/{orgSlug}/e/{electionSlug}/results", withTenant(http.HandlerFunc(rh.ViewResults)))
	mux.Handle("GET /o/{orgSlug}/e/{electionSlug}/results.pdf", withTenant(http.HandlerFunc(rh.DownloadPDF)))
	mux.Handle("GET /o/{orgSlug}/e/{electionSlug}/turnout.csv", withTenant(http.HandlerFunc(rh.DownloadTurnoutCSV)))

	for _, path := range []string{"/o/kabarak/e/open-26/results", "/o/kabarak/e/open-26/results.pdf", "/o/kabarak/e/open-26/turnout.csv"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("expected OPEN election %s to redirect (303), got %d", path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "Sarah Wanjiku") {
			t.Fatalf("LIVE RESULT LEAK on %s", path)
		}
	}

	// CERTIFIED election serves HTML results, %PDF- report, and formula-neutralized CSV
	pdfReq := httptest.NewRequest(http.MethodGet, "/o/kabarak/e/cert-26/results.pdf", nil)
	pdfRec := httptest.NewRecorder()
	mux.ServeHTTP(pdfRec, pdfReq)
	if pdfRec.Code != http.StatusOK || !bytes.HasPrefix(pdfRec.Body.Bytes(), []byte("%PDF-")) {
		t.Fatalf("expected valid certified PDF, got code=%d len=%d", pdfRec.Code, pdfRec.Body.Len())
	}

	csvReq := httptest.NewRequest(http.MethodGet, "/o/kabarak/e/cert-26/turnout.csv", nil)
	csvRec := httptest.NewRecorder()
	mux.ServeHTTP(csvRec, csvReq)
	if csvRec.Code != http.StatusOK || !strings.Contains(csvRec.Body.String(), "'=CMD|calc") || !strings.Contains(csvRec.Body.String(), "'+bad") {
		t.Fatalf("expected formula-neutralized CSV export, got %q", csvRec.Body.String())
	}
	if !strings.Contains(csvRec.Body.String(), "Voted") || !strings.Contains(csvRec.Body.String(), "Absent (Did Not Vote)") {
		t.Fatalf("expected CSV turnout statuses Voted and Absent (Did Not Vote), got %q", csvRec.Body.String())
	}

	// Observer CAN view /admin/audit, CANNOT POST /certify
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
