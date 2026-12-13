package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
)

type ElectionRepo interface {
	CreateElection(ctx context.Context, tenantID uuid.UUID, slug, title, description string, mode domain.EligibilityMode, isSandbox bool, retentionDays int, startsAt, endsAt *time.Time) (domain.Election, error)
	GetElectionByID(ctx context.Context, tenantID, electionID uuid.UUID) (domain.Election, error)
	TransitionLocked(ctx context.Context, tenantID, electionID uuid.UUID, rollHash string) error
	TransitionOpen(ctx context.Context, tenantID, electionID uuid.UUID) error
	TransitionClosed(ctx context.Context, tenantID, electionID uuid.UUID) error
	TransitionCertified(ctx context.Context, tenantID, electionID uuid.UUID) error
}

type BallotConfigReader interface {
	ListCategories(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Category, error)
	ListPositions(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Position, error)
	ListCandidates(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Candidate, error)
}

type VoterRollReader interface {
	ListAllVotersForHash(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Voter, error)
}

type KeyVaultRepo interface {
	SaveElectionKeys(ctx context.Context, tenantID, electionID uuid.UUID, pubB64 string, privEnc []byte, k, n int) error
	SavePositionKey(ctx context.Context, key domain.PositionKey) error
	DestroyPositionSigningKeys(ctx context.Context, tenantID, electionID uuid.UUID) error
}

type AuditWriter interface {
	Append(ctx context.Context, tenantID uuid.UUID, electionID *uuid.UUID, actorID *uuid.UUID, actorRole, action string, details map[string]any) error
}

type ElectionService struct {
	elections ElectionRepo
	config    BallotConfigReader
	voters    VoterRollReader
	keys      KeyVaultRepo
	audit     AuditWriter
	kek       []byte
}

func NewElectionService(
	elections ElectionRepo,
	cfg BallotConfigReader,
	voters VoterRollReader,
	keys KeyVaultRepo,
	audit AuditWriter,
	kek []byte,
) *ElectionService {
	return &ElectionService{
		elections: elections,
		config:    cfg,
		voters:    voters,
		keys:      keys,
		audit:     audit,
		kek:       kek,
	}
}

// LockElection freezes ballot config and voter roll, generates P-256 sealing keys and
// per-position RSA-2048 blind-signing keys, and transitions DRAFT -> LOCKED.
func (s *ElectionService) LockElection(ctx context.Context, tenantID, electionID, actorID uuid.UUID, actorRole string) (string, error) {
	el, err := s.elections.GetElectionByID(ctx, tenantID, electionID)
	if err != nil {
		return "", err
	}
	if el.Status != domain.StatusDraft {
		return "", fmt.Errorf("election is %s; only DRAFT elections can be locked", el.Status)
	}

	positions, err := s.config.ListPositions(ctx, tenantID, electionID)
	if err != nil {
		return "", err
	}
	if len(positions) == 0 {
		return "", errors.New("add at least one position before locking")
	}

	candidates, err := s.config.ListCandidates(ctx, tenantID, electionID)
	if err != nil {
		return "", err
	}
	candsByPos := make(map[uuid.UUID]int)
	for _, c := range candidates {
		candsByPos[c.PositionID]++
	}
	for _, p := range positions {
		if candsByPos[p.ID] == 0 {
			return "", fmt.Errorf("position %q has no candidates", p.Title)
		}
	}

	voters, err := s.voters.ListAllVotersForHash(ctx, tenantID, electionID)
	if err != nil {
		return "", err
	}
	if (el.EligibilityMode == domain.EligibilityRollOnly || el.EligibilityMode == domain.EligibilityHybrid) && len(voters) == 0 {
		return "", errors.New("import at least one eligible voter before locking")
	}
	rollHash := domain.ComputeVoterRollHash(voters)

	// 1. Election P-256 sealing keypair
	pubB64, privRaw, err := crypto.GenerateElectionKeypair()
	if err != nil {
		return "", err
	}
	aad := []byte(tenantID.String() + ":" + electionID.String())
	privEnc, err := crypto.EncryptEnvelope(s.kek, privRaw, aad)
	if err != nil {
		return "", err
	}
	if err := s.keys.SaveElectionKeys(ctx, tenantID, electionID, pubB64, privEnc, 1, 1); err != nil {
		return "", err
	}

	// 2. Per-position RSA-2048 blind-signing keypairs
	for _, p := range positions {
		rsaPriv, err := crypto.GenerateBlindRSAKeypair()
		if err != nil {
			return "", err
		}
		pubDER, err := crypto.MarshalRSAPublicKeyDER(&rsaPriv.PublicKey)
		if err != nil {
			return "", err
		}
		privDER, err := crypto.MarshalRSAPrivateKeyDER(rsaPriv)
		if err != nil {
			return "", err
		}
		posAAD := []byte(tenantID.String() + ":" + electionID.String() + ":" + p.ID.String())
		rsaPrivEnc, err := crypto.EncryptEnvelope(s.kek, privDER, posAAD)
		if err != nil {
			return "", err
		}
		if err := s.keys.SavePositionKey(ctx, domain.PositionKey{
			TenantID:      tenantID,
			ElectionID:    electionID,
			PositionID:    p.ID,
			RSAPublicDER:  pubDER,
			RSAPrivateEnc: rsaPrivEnc,
		}); err != nil {
			return "", err
		}
	}

	if err := s.elections.TransitionLocked(ctx, tenantID, electionID, rollHash); err != nil {
		return "", err
	}

	if s.audit != nil {
		_ = s.audit.Append(ctx, tenantID, &electionID, &actorID, actorRole, "ELECTION_LOCKED", map[string]any{
			"voter_roll_hash": rollHash,
			"eligible_count":  len(voters),
			"positions_count": len(positions),
		})
	}
	return rollHash, nil
}

// OpenElection transitions LOCKED -> OPEN so verified voters can request OTPs and cast ballots.
func (s *ElectionService) OpenElection(ctx context.Context, tenantID, electionID, actorID uuid.UUID, actorRole string) error {
	el, err := s.elections.GetElectionByID(ctx, tenantID, electionID)
	if err != nil {
		return err
	}
	if el.Status != domain.StatusLocked {
		return fmt.Errorf("election must be LOCKED to open (currently %s)", el.Status)
	}
	if err := s.elections.TransitionOpen(ctx, tenantID, electionID); err != nil {
		return err
	}
	if s.audit != nil {
		_ = s.audit.Append(ctx, tenantID, &electionID, &actorID, actorRole, "ELECTION_OPENED", map[string]any{})
	}
	return nil
}

// CloseElection transitions OPEN -> CLOSED and permanently wipes all position blind-signing private keys.
func (s *ElectionService) CloseElection(ctx context.Context, tenantID, electionID, actorID uuid.UUID, actorRole string) error {
	el, err := s.elections.GetElectionByID(ctx, tenantID, electionID)
	if err != nil {
		return err
	}
	if el.Status != domain.StatusOpen {
		return fmt.Errorf("election must be OPEN to close (currently %s)", el.Status)
	}
	if err := s.keys.DestroyPositionSigningKeys(ctx, tenantID, electionID); err != nil {
		return fmt.Errorf("destroy blind signing keys: %w", err)
	}
	if err := s.elections.TransitionClosed(ctx, tenantID, electionID); err != nil {
		return err
	}
	if s.audit != nil {
		_ = s.audit.Append(ctx, tenantID, &electionID, &actorID, actorRole, "ELECTION_CLOSED_KEYS_WIPED", map[string]any{})
	}
	return nil
}
