package handler

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/middleware"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/internal/store"
	"github.com/google/uuid"
)

type fakeAdminElectionRepo struct {
	elections map[uuid.UUID]domain.Election
}

func (f *fakeAdminElectionRepo) CreateElection(_ context.Context, tenantID uuid.UUID, slug, title, description string, mode domain.EligibilityMode, isSandbox bool, retentionDays int, _, _ *time.Time) (domain.Election, error) {
	el := domain.Election{ID: uuid.New(), TenantID: tenantID, Slug: slug, Title: title, Description: description, Status: domain.StatusDraft, EligibilityMode: mode, IsSandbox: isSandbox, PIIRetentionDays: retentionDays}
	f.elections[el.ID] = el
	return el, nil
}
func (f *fakeAdminElectionRepo) ListElections(_ context.Context, tenantID uuid.UUID) ([]domain.Election, error) {
	var out []domain.Election
	for _, e := range f.elections {
		if e.TenantID == tenantID {
			out = append(out, e)
		}
	}
	return out, nil
}
func (f *fakeAdminElectionRepo) GetElectionByID(_ context.Context, tenantID, elID uuid.UUID) (domain.Election, error) {
	e, ok := f.elections[elID]
	if !ok || e.TenantID != tenantID {
		return e, store.ErrNotFound
	}
	return e, nil
}
func (f *fakeAdminElectionRepo) GetElectionBySlug(_ context.Context, tenantID uuid.UUID, slug string) (domain.Election, error) {
	for _, e := range f.elections {
		if e.TenantID == tenantID && e.Slug == slug {
			return e, nil
		}
	}
	return domain.Election{}, store.ErrNotFound
}
func (f *fakeAdminElectionRepo) UpdateDraftSettings(_ context.Context, tenantID, elID uuid.UUID, title, desc string, mode domain.EligibilityMode, retDays int, _, _ *time.Time) error {
	e, ok := f.elections[elID]
	if !ok || e.TenantID != tenantID || e.Status != domain.StatusDraft {
		return context.Canceled
	}
	e.Title = title
	f.elections[elID] = e
	return nil
}

type fakeBallotConfigRepo struct {
	categories []domain.Category
	positions  []domain.Position
	candidates []domain.Candidate
}

func (f *fakeBallotConfigRepo) CreateCategory(_ context.Context, tenantID, elID uuid.UUID, name, desc string, order int) (domain.Category, error) {
	c := domain.Category{ID: uuid.New(), TenantID: tenantID, ElectionID: elID, Name: name, Description: desc, DisplayOrder: order}
	f.categories = append(f.categories, c)
	return c, nil
}
func (f *fakeBallotConfigRepo) UpdateCategory(_ context.Context, _, _ uuid.UUID, _, _ string) error { return nil }
func (f *fakeBallotConfigRepo) DeleteCategory(_ context.Context, _, _ uuid.UUID) error             { return nil }
func (f *fakeBallotConfigRepo) ListCategories(_ context.Context, _, _ uuid.UUID) ([]domain.Category, error) {
	return f.categories, nil
}
func (f *fakeBallotConfigRepo) CreatePosition(_ context.Context, tenantID, elID, catID uuid.UUID, title, desc string, maxSel int, abstain, randOrd bool, tags []string, order int) (domain.Position, error) {
	p := domain.Position{ID: uuid.New(), TenantID: tenantID, ElectionID: elID, CategoryID: catID, Title: title, MaxSelections: maxSel, AllowAbstain: abstain, RandomizeOrder: randOrd, RequiredTags: tags}
	f.positions = append(f.positions, p)
	return p, nil
}
func (f *fakeBallotConfigRepo) DeletePosition(_ context.Context, _, _ uuid.UUID) error { return nil }
func (f *fakeBallotConfigRepo) ListPositions(_ context.Context, _, _ uuid.UUID) ([]domain.Position, error) {
	return f.positions, nil
}
func (f *fakeBallotConfigRepo) CreateCandidate(_ context.Context, tenantID, elID, posID uuid.UUID, fullName, dept, motto, photoKey string, order int) (domain.Candidate, error) {
	c := domain.Candidate{ID: uuid.New(), TenantID: tenantID, ElectionID: elID, PositionID: posID, FullName: fullName, Department: dept, Motto: motto, PhotoKey: photoKey}
	f.candidates = append(f.candidates, c)
	return c, nil
}
func (f *fakeBallotConfigRepo) DeleteCandidate(_ context.Context, _, _ uuid.UUID) error { return nil }
func (f *fakeBallotConfigRepo) ListCandidates(_ context.Context, _, _ uuid.UUID) ([]domain.Candidate, error) {
	return f.candidates, nil
}

type fakeVoterRollRepo struct {
	rows []domain.ParsedVoterRow
}

func (f *fakeVoterRollRepo) UpsertRoll(_ context.Context, _, _ uuid.UUID, rows []domain.ParsedVoterRow) (int, error) {
	f.rows = append(f.rows, rows...)
	return len(rows), nil
}
func (f *fakeVoterRollRepo) DeleteVoter(_ context.Context, _, _, _ uuid.UUID) error { return nil }
func (f *fakeVoterRollRepo) ListVoters(_ context.Context, _, _ uuid.UUID, _ int) ([]domain.Voter, error) {
	return nil, nil
}
func (f *fakeVoterRollRepo) CountTurnout(_ context.Context, _, _ uuid.UUID) (int, int, error) {
	return len(f.rows), 0, nil
}

type stubLifecycle struct{ lockCalled bool }

func (s *stubLifecycle) LockElection(_ context.Context, _, _, _ uuid.UUID, _ string) (string, error) {
	s.lockCalled = true
	return "abcdef0123456789abcdef0123456789", nil
}
func (s *stubLifecycle) OpenElection(_ context.Context, _, _, _ uuid.UUID, _ string) error  { return nil }
func (s *stubLifecycle) CloseElection(_ context.Context, _, _, _ uuid.UUID, _ string) error { return nil }

type stubAdminSessions struct {
	sessions map[string]domain.AdminSession
	users    map[uuid.UUID]domain.OrgUser
}

func (s stubAdminSessions) GetAdminSession(_ context.Context, tenantID uuid.UUID, tokenHash string) (domain.AdminSession, error) {
	sess, ok := s.sessions[tokenHash]
	if !ok || sess.TenantID != tenantID {
		return sess, store.ErrNotFound
	}
	return sess, nil
}

func (s stubAdminSessions) GetUserByID(_ context.Context, tenantID, userID uuid.UUID) (domain.OrgUser, error) {
	u, ok := s.users[userID]
	if !ok || u.TenantID != tenantID {
		return u, store.ErrNotFound
	}
	return u, nil
}

func TestAdminBallotRBACDraftLockAndMediaSanitization(t *testing.T) {
	pepper := []byte("test-pepper-0123456789")
	cfg := &config.Config{OTPPepper: pepper}
	tenant := domain.Tenant{ID: uuid.New(), Slug: "kabarak", Name: "Kabarak"}
	draftID := uuid.New()
	lockedID := uuid.New()
	posID := uuid.New()

	ownerID := uuid.New()
	obsID := uuid.New()
	ownerTok := "owner-tok"
	obsTok := "observer-tok"

	sessStore := stubAdminSessions{
		sessions: map[string]domain.AdminSession{
			crypto.HashIdentifier(pepper, ownerTok): {TenantID: tenant.ID, UserID: ownerID, TokenHash: crypto.HashIdentifier(pepper, ownerTok), ExpiresAt: time.Now().Add(time.Hour)},
			crypto.HashIdentifier(pepper, obsTok):   {TenantID: tenant.ID, UserID: obsID, TokenHash: crypto.HashIdentifier(pepper, obsTok), ExpiresAt: time.Now().Add(time.Hour)},
		},
		users: map[uuid.UUID]domain.OrgUser{
			ownerID: {ID: ownerID, TenantID: tenant.ID, Role: domain.RoleOwner, IsActive: true},
			obsID:   {ID: obsID, TenantID: tenant.ID, Role: domain.RoleObserver, IsActive: true},
		},
	}

	elRepo := &fakeAdminElectionRepo{
		elections: map[uuid.UUID]domain.Election{
			draftID:  {ID: draftID, TenantID: tenant.ID, Slug: "draft-26", Title: "Draft", Status: domain.StatusDraft},
			lockedID: {ID: lockedID, TenantID: tenant.ID, Slug: "locked-26", Title: "Locked", Status: domain.StatusLocked},
		},
	}
	ballotRepo := &fakeBallotConfigRepo{
		positions: []domain.Position{{ID: posID, TenantID: tenant.ID, ElectionID: draftID, Title: "President"}},
	}
	voterRepo := &fakeVoterRollRepo{}
	lifecycle := &stubLifecycle{}
	st, _ := storage.NewLocalStore(t.TempDir(), "http://localhost/media")

	h := NewAdminBallotHandler(cfg, elRepo, ballotRepo, voterRepo, lifecycle, nil, st)
	wrap := func(hf http.HandlerFunc) http.Handler {
		return middleware.RequireTenant(stubTenantDir{t: tenant}, "")(
			middleware.RequireAdmin(sessStore, pepper, domain.RoleOwner, domain.RoleReturningOfficer, domain.RoleObserver)(hf),
		)
	}

	mux := http.NewServeMux()
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/categories", wrap(h.CreateCategory))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/candidates", wrap(h.CreateCandidate))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/voters/csv", wrap(h.ImportVotersCSV))
	mux.Handle("POST /o/{orgSlug}/admin/elections/{electionID}/lock", wrap(h.LockElection))

	// 1. Observer MUST be forbidden (403) from creating category or locking
	obsReq := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/elections/"+draftID.String()+"/categories", strings.NewReader("name=Executive"))
	obsReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	obsReq.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: obsTok})
	obsRec := httptest.NewRecorder()
	mux.ServeHTTP(obsRec, obsReq)
	if obsRec.Code != http.StatusForbidden || len(ballotRepo.categories) != 0 {
		t.Fatalf("expected 403 for observer, got %d (cats=%d)", obsRec.Code, len(ballotRepo.categories))
	}

	obsLock := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/elections/"+draftID.String()+"/lock", nil)
	obsLock.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: obsTok})
	obsLockRec := httptest.NewRecorder()
	mux.ServeHTTP(obsLockRec, obsLock)
	if obsLockRec.Code != http.StatusForbidden || lifecycle.lockCalled {
		t.Fatalf("expected 403 for observer lock attempt, got %d", obsLockRec.Code)
	}

	// 2. Owner CANNOT add category to LOCKED election
	lockedReq := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/elections/"+lockedID.String()+"/categories", strings.NewReader("name=Sneaky"))
	lockedReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	lockedReq.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: ownerTok})
	lockedRec := httptest.NewRecorder()
	mux.ServeHTTP(lockedRec, lockedReq)
	if len(ballotRepo.categories) != 0 {
		t.Fatal("expected locked election to reject category creation")
	}

	// 3. Owner CAN add category to DRAFT election
	draftForm := url.Values{"name": {"Executive"}, "description": {"Main council"}}
	draftReq := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/elections/"+draftID.String()+"/categories", strings.NewReader(draftForm.Encode()))
	draftReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	draftReq.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: ownerTok})
	draftRec := httptest.NewRecorder()
	mux.ServeHTTP(draftRec, draftReq)
	if draftRec.Code != http.StatusSeeOther || len(ballotRepo.categories) != 1 {
		t.Fatalf("expected DRAFT category creation to succeed, code=%d cats=%d", draftRec.Code, len(ballotRepo.categories))
	}

	// 4. SVG candidate photo MUST be rejected and candidate NOT created
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("position_id", posID.String())
	_ = mw.WriteField("full_name", "Malicious Candidate")
	fw, _ := mw.CreateFormFile("photo", "xss.svg")
	_, _ = fw.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	_ = mw.Close()

	svgReq := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/elections/"+draftID.String()+"/candidates", &body)
	svgReq.Header.Set("Content-Type", mw.FormDataContentType())
	svgReq.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: ownerTok})
	svgRec := httptest.NewRecorder()
	mux.ServeHTTP(svgRec, svgReq)
	if len(ballotRepo.candidates) != 0 {
		t.Fatal("expected SVG candidate upload to be blocked before creating candidate")
	}

	// 5. Valid CSV import succeeds
	var csvBody bytes.Buffer
	cmw := multipart.NewWriter(&csvBody)
	cfw, _ := cmw.CreateFormFile("csv_file", "roll.csv")
	_, _ = cfw.Write([]byte("email,full_name,tags\nalice@kabarak.ac.ke,Alice,group:pwd\n"))
	_ = cmw.Close()

	csvReq := httptest.NewRequest(http.MethodPost, "/o/kabarak/admin/elections/"+draftID.String()+"/voters/csv", &csvBody)
	csvReq.Header.Set("Content-Type", cmw.FormDataContentType())
	csvReq.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: ownerTok})
	csvRec := httptest.NewRecorder()
	mux.ServeHTTP(csvRec, csvReq)
	if len(voterRepo.rows) != 1 || voterRepo.rows[0].Email != "alice@kabarak.ac.ke" {
		t.Fatalf("expected CSV voter import to record alice, got %+v", voterRepo.rows)
	}
	if loc := csvRec.Header().Get("Location"); !strings.HasSuffix(loc, "/voters") {
		t.Fatalf("expected CSV voter import redirect to /voters, got %q", loc)
	}

	// 6. Split GET setup pages (/builder, /candidates, /voters) render 200 OK for Owner & Observer (read-only)
	mux.Handle("GET /o/{orgSlug}/admin/elections/{electionID}/builder", wrap(h.BuilderPage))
	mux.Handle("GET /o/{orgSlug}/admin/elections/{electionID}/candidates", wrap(h.CandidatesPage))
	mux.Handle("GET /o/{orgSlug}/admin/elections/{electionID}/voters", wrap(h.VotersPage))

	for _, sub := range []struct {
		path   string
		marker string
	}{
		{"/builder", "Categories & Posts"},
		{"/candidates", "Registered Candidates"},
		{"/voters", "Eligible Voter Roll"},
	} {
		// Owner on DRAFT election
		req := httptest.NewRequest(http.MethodGet, "/o/kabarak/admin/elections/"+draftID.String()+sub.path, nil)
		req.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: ownerTok})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), sub.marker) {
			t.Fatalf("expected owner GET %s 200 containing %q, got %d", sub.path, sub.marker, rec.Code)
		}

		// Observer on LOCKED election sees read-only view with no Add/Upload form actions
		obsGet := httptest.NewRequest(http.MethodGet, "/o/kabarak/admin/elections/"+lockedID.String()+sub.path, nil)
		obsGet.AddCookie(&http.Cookie{Name: middleware.AdminCookieName, Value: obsTok})
		obsGetRec := httptest.NewRecorder()
		mux.ServeHTTP(obsGetRec, obsGet)
		if obsGetRec.Code != http.StatusOK || !strings.Contains(obsGetRec.Body.String(), "read-only") {
			t.Fatalf("expected observer GET locked %s 200 read-only view, got %d", sub.path, obsGetRec.Code)
		}
		for _, forbidden := range []string{"/categories\"", "/candidates\"", "/voters/csv\""} {
			if strings.Contains(obsGetRec.Body.String(), "action=\"/o/kabarak/admin/elections/"+lockedID.String()+forbidden) {
				t.Fatalf("RBAC/LOCK FAILURE: locked observer %s leaked mutating form %s", sub.path, forbidden)
			}
		}
	}
}

type stubTenantDir struct {
	t domain.Tenant
}

func (s stubTenantDir) GetTenantBySlug(_ context.Context, slug string) (domain.Tenant, error) {
	if slug == s.t.Slug {
		return s.t, nil
	}
	return domain.Tenant{}, store.ErrNotFound
}
