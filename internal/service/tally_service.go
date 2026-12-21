package service

import (
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"

	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
)

type SealedBallotReader interface {
	ListSealedBallots(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.SealedBallot, error)
}

type TurnoutCounter interface {
	CountTurnout(ctx context.Context, tenantID, electionID uuid.UUID) (eligible int, issued int, err error)
}

type TallyRepository interface {
	SaveCertifiedTallies(ctx context.Context, tenantID, electionID uuid.UUID, rows []domain.TallyRow, manifest domain.CertifiedManifest) error
	ListTallies(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.TallyRow, error)
	GetManifest(ctx context.Context, tenantID, electionID uuid.UUID) (domain.CertifiedManifest, error)
}

type TallyService struct {
	elections ElectionRepo
	config    BallotConfigReader
	voters    TurnoutCounter
	keys      TokenVaultRepository
	ballots   SealedBallotReader
	tallies   TallyRepository
	audit     AuditWriter
	kek       []byte
}

func NewTallyService(
	elections ElectionRepo,
	cfg BallotConfigReader,
	voters TurnoutCounter,
	keys TokenVaultRepository,
	ballots SealedBallotReader,
	tallies TallyRepository,
	audit AuditWriter,
	kek []byte,
) *TallyService {
	return &TallyService{
		elections: elections,
		config:    cfg,
		voters:    voters,
		keys:      keys,
		ballots:   ballots,
		tallies:   tallies,
		audit:     audit,
		kek:       kek,
	}
}

// CertifyElection decrypts sealed ballots using the election private key, shuffles them
// before counting, tallies votes and explicit abstentions, computes a manifest hash,
// saves certified tallies, and transitions CLOSED -> CERTIFIED.
func (s *TallyService) CertifyElection(
	ctx context.Context,
	tenantID, electionID, actorID uuid.UUID,
	actorRole string,
) (domain.CertifiedManifest, error) {
	el, err := s.elections.GetElectionByID(ctx, tenantID, electionID)
	if err != nil {
		return domain.CertifiedManifest{}, err
	}
	if el.Status != domain.StatusClosed {
		return domain.CertifiedManifest{}, fmt.Errorf("election must be CLOSED to certify (currently %s)", el.Status)
	}

	_, privEnc, err := s.keys.GetElectionKeys(ctx, tenantID, electionID)
	if err != nil {
		return domain.CertifiedManifest{}, err
	}
	aad := []byte(tenantID.String() + ":" + electionID.String())
	privRaw, err := crypto.DecryptEnvelope(s.kek, privEnc, aad)
	if err != nil {
		return domain.CertifiedManifest{}, fmt.Errorf("decrypt election key: %w", err)
	}

	privKey, err := crypto.ParseElectionPrivateKey(privRaw)
	if err != nil {
		return domain.CertifiedManifest{}, err
	}
	electionIDStr := electionID.String()

	positions, err := s.config.ListPositions(ctx, tenantID, electionID)
	if err != nil {
		return domain.CertifiedManifest{}, err
	}
	posIDStr := make(map[uuid.UUID]string, len(positions))
	for _, p := range positions {
		posIDStr[p.ID] = p.ID.String()
	}
	candidates, err := s.config.ListCandidates(ctx, tenantID, electionID)
	if err != nil {
		return domain.CertifiedManifest{}, err
	}
	candValid := make(map[uuid.UUID]uuid.UUID, len(candidates))
	for _, c := range candidates {
		candValid[c.ID] = c.PositionID
	}

	sealedBallots, err := s.ballots.ListSealedBallots(ctx, tenantID, electionID)
	if err != nil {
		return domain.CertifiedManifest{}, err
	}
	shuffleBallots(sealedBallots)

	type tallyKey struct {
		posID  uuid.UUID
		candID uuid.UUID // uuid.Nil for abstain
	}
	counts := make(map[tallyKey]int, len(positions)+len(candidates))
	for _, p := range positions {
		counts[tallyKey{posID: p.ID}] = 0
	}
	for _, c := range candidates {
		counts[tallyKey{posID: c.PositionID, candID: c.ID}] = 0
	}

	ballotsCounted := 0
	var payload struct {
		PositionID  string `json:"position_id"`
		CandidateID string `json:"candidate_id"`
		Abstain     bool   `json:"abstain"`
	}
	for _, b := range sealedBallots {
		pStr := posIDStr[b.PositionID]
		if pStr == "" {
			pStr = b.PositionID.String()
			posIDStr[b.PositionID] = pStr
		}
		plain, err := crypto.UnsealBallotWithKey(privKey, electionIDStr, pStr, b.SealedPayload)
		if err != nil {
			return domain.CertifiedManifest{}, fmt.Errorf("unseal ballot %s: %w", b.ID, err)
		}
		payload.PositionID = ""
		payload.CandidateID = ""
		payload.Abstain = false
		if err := json.Unmarshal(plain, &payload); err != nil {
			return domain.CertifiedManifest{}, fmt.Errorf("decode ballot %s: %w", b.ID, err)
		}
		if payload.PositionID != pStr {
			return domain.CertifiedManifest{}, errors.New("ballot position mismatch")
		}
		if payload.Abstain || payload.CandidateID == "" {
			counts[tallyKey{posID: b.PositionID}]++
			ballotsCounted++
			continue
		}
		cid, err := uuid.Parse(payload.CandidateID)
		if err != nil || candValid[cid] != b.PositionID {
			return domain.CertifiedManifest{}, errors.New("ballot references invalid candidate for position")
		}
		counts[tallyKey{posID: b.PositionID, candID: cid}]++
		ballotsCounted++
	}

	rows := make([]domain.TallyRow, 0, len(counts))
	manifestLines := make([]string, 0, len(counts)+2)
	manifestLines = append(manifestLines, "roll:"+el.VoterRollHash)
	for k, cnt := range counts {
		var candPtr *uuid.UUID
		candLabel := "abstain"
		if k.candID != uuid.Nil {
			cid := k.candID
			candPtr = &cid
			candLabel = cid.String()
		}
		rows = append(rows, domain.TallyRow{
			TenantID:    tenantID,
			ElectionID:  electionID,
			PositionID:  k.posID,
			CandidateID: candPtr,
			VoteCount:   cnt,
		})
		manifestLines = append(manifestLines, posIDStr[k.posID]+":"+candLabel+"="+strconv.Itoa(cnt))
	}
	sort.Strings(manifestLines)
	mSum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%v", tenantID.String(), electionIDStr, ballotsCounted, manifestLines)))
	manifestHash := hex.EncodeToString(mSum[:])

	eligible, turnout, err := s.voters.CountTurnout(ctx, tenantID, electionID)
	if err != nil {
		return domain.CertifiedManifest{}, err
	}

	manifest := domain.CertifiedManifest{
		TenantID:       tenantID,
		ElectionID:     electionID,
		EligibleCount:  eligible,
		TurnoutCount:   turnout,
		BallotsCounted: ballotsCounted,
		ManifestHash:   manifestHash,
		CertifiedBy:    actorID,
	}

	if err := s.tallies.SaveCertifiedTallies(ctx, tenantID, electionID, rows, manifest); err != nil {
		return domain.CertifiedManifest{}, err
	}
	if err := s.elections.TransitionCertified(ctx, tenantID, electionID); err != nil {
		return domain.CertifiedManifest{}, err
	}

	if s.audit != nil {
		_ = s.audit.Append(ctx, tenantID, &electionID, &actorID, actorRole, "ELECTION_CERTIFIED", map[string]any{
			"eligible_count":  eligible,
			"turnout_count":   turnout,
			"ballots_counted": ballotsCounted,
			"manifest_hash":   manifestHash,
		})
	}
	return manifest, nil
}

func shuffleBallots(items []domain.SealedBallot) {
	for i := len(items) - 1; i > 0; i-- {
		jBig, err := crand.Int(crand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			continue
		}
		j := int(jBig.Int64())
		items[i], items[j] = items[j], items[i]
	}
}
