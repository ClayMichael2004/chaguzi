package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/store"
	"github.com/google/uuid"
)

type BlindTokenInput struct {
	PositionID    uuid.UUID
	BlindedMsgB64 string
}

type BlindTokenOutput struct {
	PositionID     uuid.UUID `json:"position_id"`
	BlindSigB64    string    `json:"blind_signature"`
}

type AnonymousCastItem struct {
	PositionID    uuid.UUID
	TokenB64      string
	SignatureB64  string
	SealedBallotB64 string
}

// IssueBlindTokens validates that the voter is eligible for every requested position,
// checks election OPEN status, and atomically/idempotently blind-signs each blinded token.
func (s *VotingService) IssueBlindTokens(
	ctx context.Context,
	tenantID, electionID, voterID uuid.UUID,
	items []BlindTokenInput,
) ([]BlindTokenOutput, error) {
	if len(items) == 0 {
		return nil, errors.New("no positions requested")
	}
	el, err := s.elections.GetElectionByID(ctx, tenantID, electionID)
	if err != nil {
		return nil, err
	}
	if el.Status != domain.StatusOpen {
		return nil, errors.New("election is not open")
	}
	voter, err := s.voters.FindByID(ctx, tenantID, electionID, voterID)
	if err != nil {
		return nil, err
	}

	positions, err := s.config.ListPositions(ctx, tenantID, electionID)
	if err != nil {
		return nil, err
	}
	posByID := make(map[uuid.UUID]domain.Position, len(positions))
	for _, p := range positions {
		posByID[p.ID] = p
	}

	posKeys, err := s.tokens.ListPositionKeys(ctx, tenantID, electionID)
	if err != nil {
		return nil, err
	}
	keyByPos := make(map[uuid.UUID]domain.PositionKey, len(posKeys))
	for _, pk := range posKeys {
		keyByPos[pk.PositionID] = pk
	}

	reqs := make([]store.BlindIssueRequest, 0, len(items))
	seenPos := make(map[uuid.UUID]bool, len(items))
	for _, it := range items {
		if seenPos[it.PositionID] {
			return nil, errors.New("duplicate position in token request")
		}
		seenPos[it.PositionID] = true

		pos, ok := posByID[it.PositionID]
		if !ok {
			return nil, errors.New("invalid position id")
		}
		if !domain.VoterEligibleForPosition(voter.Tags, pos.RequiredTags) {
			return nil, fmt.Errorf("not eligible for position %q", pos.Title)
		}

		blindedBytes, err := base64.RawURLEncoding.DecodeString(it.BlindedMsgB64)
		if err != nil || len(blindedBytes) != 256 {
			return nil, errors.New("invalid blinded message length")
		}
		sum := sha256.Sum256(blindedBytes)
		reqs = append(reqs, store.BlindIssueRequest{
			PositionID:     it.PositionID,
			BlindedMsg:     blindedBytes,
			BlindedMsgHash: hex.EncodeToString(sum[:]),
		})
	}

	issued, err := s.tokens.IssueTokensIdempotent(ctx, tenantID, electionID, voterID, reqs, func(posID uuid.UUID, blindedMsg []byte) ([]byte, error) {
		pk, ok := keyByPos[posID]
		if !ok || len(pk.RSAPrivateEnc) == 0 {
			return nil, errors.New("signing key unavailable for position")
		}
		posAAD := []byte(tenantID.String() + ":" + electionID.String() + ":" + posID.String())
		privDER, err := crypto.DecryptEnvelope(s.kek, pk.RSAPrivateEnc, posAAD)
		if err != nil {
			return nil, err
		}
		rsaPriv, err := crypto.ParseRSAPrivateKeyDER(privDER)
		if err != nil {
			return nil, err
		}
		return crypto.BlindSignToken(rsaPriv, blindedMsg)
	})
	if err != nil {
		return nil, err
	}

	out := make([]BlindTokenOutput, 0, len(issued))
	for _, res := range issued {
		out = append(out, BlindTokenOutput{
			PositionID:  res.PositionID,
			BlindSigB64: base64.RawURLEncoding.EncodeToString(res.BlindSignature),
		})
	}
	return out, nil
}

// CastAnonymousBallot verifies every unblinded RSA blind signature against the position public key,
// rejects duplicates via UNIQUE(tenant_id, position_id, token_hash), inserts sealed ballots with
// zero PII/timestamps, and returns a participation receipt hash.
func (s *VotingService) CastAnonymousBallot(
	ctx context.Context,
	tenantID, electionID uuid.UUID,
	items []AnonymousCastItem,
) (receiptHash string, err error) {
	if len(items) == 0 {
		return "", errors.New("no ballot items submitted")
	}
	el, err := s.elections.GetElectionByID(ctx, tenantID, electionID)
	if err != nil {
		return "", err
	}
	if el.Status != domain.StatusOpen {
		return "", errors.New("voting is closed for this election")
	}

	posKeys, err := s.tokens.ListPositionKeys(ctx, tenantID, electionID)
	if err != nil {
		return "", err
	}
	pubByPos := make(map[uuid.UUID][]byte, len(posKeys))
	for _, pk := range posKeys {
		pubByPos[pk.PositionID] = pk.RSAPublicDER
	}

	castRows := make([]store.BallotCastItem, 0, len(items))
	tokenHashes := make([]string, 0, len(items))
	seenPos := make(map[uuid.UUID]bool, len(items))

	for _, it := range items {
		if seenPos[it.PositionID] {
			return "", errors.New("duplicate position in ballot submission")
		}
		seenPos[it.PositionID] = true

		pubDER, ok := pubByPos[it.PositionID]
		if !ok {
			return "", errors.New("unknown position key")
		}
		rsaPub, err := crypto.ParseRSAPublicKeyDER(pubDER)
		if err != nil {
			return "", err
		}

		tokenBytes, err := base64.RawURLEncoding.DecodeString(it.TokenB64)
		if err != nil || len(tokenBytes) < 16 {
			return "", errors.New("invalid ballot token")
		}
		sigBytes, err := base64.RawURLEncoding.DecodeString(it.SignatureB64)
		if err != nil || len(sigBytes) != 256 {
			return "", errors.New("invalid blind signature")
		}
		sealedBytes, err := base64.RawURLEncoding.DecodeString(it.SealedBallotB64)
		if err != nil || len(sealedBytes) < 80 {
			return "", errors.New("invalid sealed ballot payload")
		}

		if err := crypto.VerifyBlindToken(rsaPub, tokenBytes, sigBytes); err != nil {
			return "", errors.New("ballot token signature verification failed")
		}

		sum := sha256.Sum256(tokenBytes)
		tokHash := hex.EncodeToString(sum[:])
		tokenHashes = append(tokenHashes, tokHash)

		castRows = append(castRows, store.BallotCastItem{
			PositionID:    it.PositionID,
			TokenHash:     tokHash,
			SealedPayload: sealedBytes,
		})
	}

	if err := s.ballots.InsertBallots(ctx, tenantID, electionID, castRows); err != nil {
		return "", err
	}

	sort.Strings(tokenHashes)
	receiptSum := sha256.Sum256([]byte(strings.Join(tokenHashes, ":")))
	return hex.EncodeToString(receiptSum[:]), nil
}
