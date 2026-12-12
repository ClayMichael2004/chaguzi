package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
)

type memTallyRepo struct {
	rows     []domain.TallyRow
	manifest domain.CertifiedManifest
}

func (m *memTallyRepo) SaveCertifiedTallies(_ context.Context, _, _ uuid.UUID, rows []domain.TallyRow, manifest domain.CertifiedManifest) error {
	m.rows = rows
	m.manifest = manifest
	return nil
}

func (m *memTallyRepo) ListTallies(_ context.Context, _, _ uuid.UUID) ([]domain.TallyRow, error) {
	return m.rows, nil
}

func (m *memTallyRepo) GetManifest(_ context.Context, _, _ uuid.UUID) (domain.CertifiedManifest, error) {
	return m.manifest, nil
}

type memSealedBallotReader struct {
	items []domain.SealedBallot
}

func (m memSealedBallotReader) ListSealedBallots(_ context.Context, _, _ uuid.UUID) ([]domain.SealedBallot, error) {
	return append([]domain.SealedBallot(nil), m.items...), nil
}

type stubTurnout struct {
	elig, issued int
}

func (s stubTurnout) CountTurnout(_ context.Context, _, _ uuid.UUID) (int, int, error) {
	return s.elig, s.issued, nil
}

type stubPurger struct {
	called bool
	purged int
}

func (s *stubPurger) PurgeDueElections(_ context.Context, _ time.Time) (int, error) {
	s.called = true
	return s.purged, nil
}

func TestCertifyElectionTalliesAndPurge(t *testing.T) {
	ctx := context.Background()
	tid := uuid.New()
	eid := uuid.New()
	pid := uuid.New()
	c1 := uuid.New()
	c2 := uuid.New()
	actor := uuid.New()

	kekSum := sha256.Sum256([]byte("test-kek-32-bytes"))
	elPub, elPrivRaw, _ := crypto.GenerateElectionKeypair()
	elPrivEnc, _ := crypto.EncryptEnvelope(kekSum[:], elPrivRaw, []byte(tid.String()+":"+eid.String()))

	elRepo := &memElectionLifecycleRepo{
		el: domain.Election{ID: eid, TenantID: tid, Title: "Guild 2026", Status: domain.StatusClosed, VoterRollHash: "rollhash123"},
	}
	cfg := memBallotConfig{
		positions: []domain.Position{{ID: pid, TenantID: tid, ElectionID: eid, Title: "President"}},
		candidates: []domain.Candidate{
			{ID: c1, TenantID: tid, ElectionID: eid, PositionID: pid, FullName: "Alice"},
			{ID: c2, TenantID: tid, ElectionID: eid, PositionID: pid, FullName: "Bob"},
		},
	}
	vault := &memTokenVaultTestRepo{elPub: elPub, elPrivEnc: elPrivEnc}
	tallyRepo := &memTallyRepo{}

	sealVote := func(candID string, abstain bool) domain.SealedBallot {
		raw, _ := json.Marshal(map[string]any{"position_id": pid.String(), "candidate_id": candID, "abstain": abstain})
		enc, _ := crypto.SealBallot(elPub, eid.String(), pid.String(), raw)
		return domain.SealedBallot{ID: uuid.New(), TenantID: tid, ElectionID: eid, PositionID: pid, SealedPayload: enc}
	}

	ballots := memSealedBallotReader{
		items: []domain.SealedBallot{
			sealVote(c1.String(), false),
			sealVote(c1.String(), false),
			sealVote(c2.String(), false),
			sealVote("", true),
		},
	}

	svc := NewTallyService(elRepo, cfg, stubTurnout{elig: 10, issued: 4}, vault, ballots, tallyRepo, nil, kekSum[:])
	manifest, err := svc.CertifyElection(ctx, tid, eid, actor, "returning_officer")
	if err != nil {
		t.Fatalf("CertifyElection failed: %v", err)
	}
	if elRepo.el.Status != domain.StatusCertified || manifest.BallotsCounted != 4 || manifest.ManifestHash == "" {
		t.Fatalf("unexpected certification state: status=%s manifest=%+v", elRepo.el.Status, manifest)
	}

	counts := map[string]int{}
	for _, r := range tallyRepo.rows {
		if r.CandidateID == nil {
			counts["abstain"] = r.VoteCount
		} else {
			counts[r.CandidateID.String()] = r.VoteCount
		}
	}
	if counts[c1.String()] != 2 || counts[c2.String()] != 1 || counts["abstain"] != 1 {
		t.Fatalf("unexpected tallies: %+v", counts)
	}

	purger := &stubPurger{purged: 1}
	ps := NewPurgeService(purger, time.Minute)
	n, err := ps.RunOnce(ctx)
	if err != nil || !purger.called || n != 1 {
		t.Fatalf("expected PurgeService RunOnce to succeed: n=%d err=%v", n, err)
	}
}
