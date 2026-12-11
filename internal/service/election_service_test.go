package service

import (
	"context"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
)

type memElectionLifecycleRepo struct {
	el domain.Election
}

func (m *memElectionLifecycleRepo) CreateElection(_ context.Context, tenantID uuid.UUID, slug, title, description string, mode domain.EligibilityMode, isSandbox bool, retentionDays int, _, _ *time.Time) (domain.Election, error) {
	return m.el, nil
}

func (m *memElectionLifecycleRepo) GetElectionByID(_ context.Context, tenantID, electionID uuid.UUID) (domain.Election, error) {
	return m.el, nil
}

func (m *memElectionLifecycleRepo) TransitionLocked(_ context.Context, _, _ uuid.UUID, rollHash string) error {
	m.el.Status = domain.StatusLocked
	m.el.VoterRollHash = rollHash
	return nil
}

func (m *memElectionLifecycleRepo) TransitionOpen(_ context.Context, _, _ uuid.UUID) error {
	m.el.Status = domain.StatusOpen
	return nil
}

func (m *memElectionLifecycleRepo) TransitionClosed(_ context.Context, _, _ uuid.UUID) error {
	m.el.Status = domain.StatusClosed
	return nil
}

func (m *memElectionLifecycleRepo) TransitionCertified(_ context.Context, _, _ uuid.UUID) error {
	m.el.Status = domain.StatusCertified
	return nil
}

type memBallotConfig struct {
	positions  []domain.Position
	candidates []domain.Candidate
}

func (m memBallotConfig) ListCategories(_ context.Context, _, _ uuid.UUID) ([]domain.Category, error) {
	return nil, nil
}
func (m memBallotConfig) ListPositions(_ context.Context, _, _ uuid.UUID) ([]domain.Position, error) {
	return m.positions, nil
}
func (m memBallotConfig) ListCandidates(_ context.Context, _, _ uuid.UUID) ([]domain.Candidate, error) {
	return m.candidates, nil
}

type memVoterRoll struct {
	voters []domain.Voter
}

func (m memVoterRoll) ListAllVotersForHash(_ context.Context, _, _ uuid.UUID) ([]domain.Voter, error) {
	return m.voters, nil
}

type memKeyVault struct {
	elPub      string
	elPrivEnc  []byte
	posKeys    map[uuid.UUID]domain.PositionKey
	destroyed  bool
}

func (m *memKeyVault) SaveElectionKeys(_ context.Context, _, _ uuid.UUID, pubB64 string, privEnc []byte, _, _ int) error {
	m.elPub = pubB64
	m.elPrivEnc = privEnc
	return nil
}

func (m *memKeyVault) SavePositionKey(_ context.Context, k domain.PositionKey) error {
	if m.posKeys == nil {
		m.posKeys = make(map[uuid.UUID]domain.PositionKey)
	}
	m.posKeys[k.PositionID] = k
	return nil
}

func (m *memKeyVault) DestroyPositionSigningKeys(_ context.Context, _, _ uuid.UUID) error {
	m.destroyed = true
	for id, k := range m.posKeys {
		k.RSAPrivateEnc = nil
		now := time.Now()
		k.DestroyedAt = &now
		m.posKeys[id] = k
	}
	return nil
}

func TestElectionLifecycleLockOpenCloseAndKeyDestruction(t *testing.T) {
	ctx := context.Background()
	tid := uuid.New()
	eid := uuid.New()
	pid := uuid.New()
	actor := uuid.New()

	kekSum := sha256.Sum256([]byte("test-kek-32-bytes"))
	elRepo := &memElectionLifecycleRepo{
		el: domain.Election{ID: eid, TenantID: tid, Title: "Guild 2026", Status: domain.StatusDraft, EligibilityMode: domain.EligibilityRollOnly},
	}
	cfg := memBallotConfig{
		positions:  []domain.Position{{ID: pid, TenantID: tid, ElectionID: eid, Title: "President"}},
		candidates: []domain.Candidate{{ID: uuid.New(), TenantID: tid, ElectionID: eid, PositionID: pid, FullName: "Jane Doe"}},
	}
	voters := memVoterRoll{
		voters: []domain.Voter{{ID: uuid.New(), EmailHash: "abc", Tags: []string{"faculty:computing"}}},
	}
	vault := &memKeyVault{}
	svc := NewElectionService(elRepo, cfg, voters, vault, nil, kekSum[:])

	rollHash, err := svc.LockElection(ctx, tid, eid, actor, "returning_officer")
	if err != nil {
		t.Fatalf("LockElection failed: %v", err)
	}
	if len(rollHash) != 64 || elRepo.el.Status != domain.StatusLocked {
		t.Fatalf("expected LOCKED state and 64-char SHA-256 hash, got status=%s hash=%s", elRepo.el.Status, rollHash)
	}
	if vault.elPub == "" || len(vault.posKeys[pid].RSAPrivateEnc) == 0 {
		t.Fatal("expected election and position keys to be generated on Lock")
	}

	// Second lock fails
	if _, err := svc.LockElection(ctx, tid, eid, actor, "returning_officer"); err == nil {
		t.Fatal("expected locking non-DRAFT election to fail")
	}

	if err := svc.OpenElection(ctx, tid, eid, actor, "returning_officer"); err != nil {
		t.Fatalf("OpenElection failed: %v", err)
	}
	if err := svc.CloseElection(ctx, tid, eid, actor, "returning_officer"); err != nil {
		t.Fatalf("CloseElection failed: %v", err)
	}
	if !vault.destroyed || len(vault.posKeys[pid].RSAPrivateEnc) != 0 {
		t.Fatal("expected blind signing private keys to be permanently destroyed on Close")
	}
}
