package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/store"
	"github.com/cloudflare/circl/blindsign/blindrsa"
	"github.com/google/uuid"
)

type countingElectionRepo struct {
	ElectionRepo
	status atomic.Value
	el     domain.Election
}

func (r *countingElectionRepo) GetElectionByID(_ context.Context, _, _ uuid.UUID) (domain.Election, error) {
	el := r.el
	el.Status = r.status.Load().(domain.ElectionStatus)
	return el, nil
}

type countingTokenVault struct {
	TokenVaultRepository
	keys      []domain.PositionKey
	listCalls atomic.Int64
}

func (v *countingTokenVault) ListPositionKeys(_ context.Context, _, _ uuid.UUID) ([]domain.PositionKey, error) {
	v.listCalls.Add(1)
	return v.keys, nil
}

type noopBallotBox struct{}

func (noopBallotBox) InsertBallots(_ context.Context, _, _ uuid.UUID, _ []store.BallotCastItem) error {
	return nil
}

func TestPublicKeyCacheHitsAndLiveStatusGuard(t *testing.T) {
	tenantID := uuid.New()
	electionID := uuid.New()
	posID := uuid.New()
	rsaPriv, err := crypto.GenerateBlindRSAKeypair()
	if err != nil {
		t.Fatal(err)
	}
	pubDER, _ := crypto.MarshalRSAPublicKeyDER(&rsaPriv.PublicKey)
	pubB64, _, _ := crypto.GenerateElectionKeypair()
	client, _ := blindrsa.NewClient(crypto.BlindVariant, &rsaPriv.PublicKey)

	makeCast := func() []AnonymousCastItem {
		tok := make([]byte, 32)
		_, _ = rand.Read(tok)
		blinded, verifier, _ := client.Blind(rand.Reader, tok)
		bsig, _ := crypto.BlindSignToken(rsaPriv, blinded)
		sig, _ := client.Finalize(verifier, bsig)
		plain, _ := json.Marshal(map[string]any{"position_id": posID.String(), "abstain": true})
		sealed, _ := crypto.SealBallot(pubB64, electionID.String(), posID.String(), plain)
		return []AnonymousCastItem{{
			PositionID:      posID,
			TokenB64:        base64.RawURLEncoding.EncodeToString(tok),
			SignatureB64:    base64.RawURLEncoding.EncodeToString(sig),
			SealedBallotB64: base64.RawURLEncoding.EncodeToString(sealed),
		}}
	}

	elRepo := &countingElectionRepo{el: domain.Election{ID: electionID, TenantID: tenantID}}
	elRepo.status.Store(domain.StatusOpen)
	tkRepo := &countingTokenVault{keys: []domain.PositionKey{{TenantID: tenantID, ElectionID: electionID, PositionID: posID, RSAPublicDER: pubDER}}}
	c := cache.NewMemoryStore()
	defer c.Close()

	svc := NewVotingService(elRepo, nil, nil, tkRepo, noopBallotBox{}, c, mailer.NewConsoleSender(), make([]byte, 32), []byte("test-pepper-0123456789abcdef"))

	for i := 0; i < 5; i++ {
		if _, err := svc.CastAnonymousBallot(context.Background(), tenantID, electionID, makeCast()); err != nil {
			t.Fatalf("cast %d failed: %v", i, err)
		}
	}
	if calls := tkRepo.listCalls.Load(); calls != 1 {
		t.Fatalf("expected O(1) public key cache to fetch position keys exactly once across 5 casts, got %d", calls)
	}

	// Security invariant: closing the election MUST immediately block casts even with warm public-key cache
	elRepo.status.Store(domain.StatusClosed)
	if _, err := svc.CastAnonymousBallot(context.Background(), tenantID, electionID, makeCast()); err == nil {
		t.Fatal("expected cast after election CLOSED to fail even with warm public-key cache")
	}
}
