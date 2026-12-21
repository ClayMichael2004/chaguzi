package handler

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/service"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/internal/store"
	"github.com/cloudflare/circl/blindsign/blindrsa"
	"github.com/google/uuid"
)

type benchElectionRepo struct {
	service.ElectionRepo
	el domain.Election
}

func (b *benchElectionRepo) GetElectionByID(_ context.Context, _, _ uuid.UUID) (domain.Election, error) {
	return b.el, nil
}

type benchTokenVault struct {
	service.TokenVaultRepository
	keys []domain.PositionKey
}

func (b *benchTokenVault) ListPositionKeys(_ context.Context, _, _ uuid.UUID) ([]domain.PositionKey, error) {
	return b.keys, nil
}

type benchBallotBox struct{}

func (b *benchBallotBox) InsertBallots(_ context.Context, _, _ uuid.UUID, _ []store.BallotCastItem) error {
	return nil
}

func newBenchRouter(tb testing.TB) http.Handler {
	tb.Helper()
	cfg := &config.Config{
		Env:                 "development",
		BaseURL:             "http://localhost:8080",
		MediaBaseURL:        "http://localhost:8080/media",
		SessionSecret:       []byte("bench-session-secret-0123456789abcdef012345"),
		OTPPepper:           []byte("bench-otp-pepper-0123456789abcdef01234567"),
		StorageProvider:     "local",
		LocalStorageDir:     tb.TempDir(),
		MaxInFlightRequests: 1024,
		VoterIPRateLimit:    1500,
	}
	st, err := storage.NewLocalStore(cfg.LocalStorageDir, cfg.MediaBaseURL)
	if err != nil {
		tb.Fatalf("local store: %v", err)
	}
	return NewRouter(RouterDeps{
		Config:  cfg,
		Cache:   cache.NewMemoryStore(),
		Mailer:  mailer.NewConsoleSender(),
		Storage: st,
	})
}

func BenchmarkMiddlewareStackStatic(b *testing.B) {
	router := newBenchRouter(b)
	req := httptest.NewRequest(http.MethodGet, "/static/css/style.css", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("unexpected status %d", rec.Code)
		}
	}
}

func BenchmarkMiddlewareStackHTML(b *testing.B) {
	router := newBenchRouter(b)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("unexpected status %d", rec.Code)
		}
	}
}

func BenchmarkCastAnonymousBallotService(b *testing.B) {
	tenantID := uuid.New()
	electionID := uuid.New()
	posID := uuid.New()
	rsaPriv, err := crypto.GenerateBlindRSAKeypair()
	if err != nil {
		b.Fatal(err)
	}
	pubDER, err := crypto.MarshalRSAPublicKeyDER(&rsaPriv.PublicKey)
	if err != nil {
		b.Fatal(err)
	}
	pubB64, _, err := crypto.GenerateElectionKeypair()
	if err != nil {
		b.Fatal(err)
	}
	client, err := blindrsa.NewClient(crypto.BlindVariant, &rsaPriv.PublicKey)
	if err != nil {
		b.Fatal(err)
	}
	tok := make([]byte, 32)
	_, _ = rand.Read(tok)
	blinded, verifier, err := client.Blind(rand.Reader, tok)
	if err != nil {
		b.Fatal(err)
	}
	blindSig, err := crypto.BlindSignToken(rsaPriv, blinded)
	if err != nil {
		b.Fatal(err)
	}
	sig, err := client.Finalize(verifier, blindSig)
	if err != nil {
		b.Fatal(err)
	}
	voteJSON, _ := json.Marshal(map[string]any{"position_id": posID.String(), "abstain": true})
	sealed, err := crypto.SealBallot(pubB64, electionID.String(), posID.String(), voteJSON)
	if err != nil {
		b.Fatal(err)
	}

	items := []service.AnonymousCastItem{{
		PositionID:      posID,
		TokenB64:        base64.RawURLEncoding.EncodeToString(tok),
		SignatureB64:    base64.RawURLEncoding.EncodeToString(sig),
		SealedBallotB64: base64.RawURLEncoding.EncodeToString(sealed),
	}}

	c := cache.NewMemoryStore()
	defer c.Close()
	svc := service.NewVotingService(
		&benchElectionRepo{el: domain.Election{ID: electionID, TenantID: tenantID, Status: domain.StatusOpen}},
		nil, nil,
		&benchTokenVault{keys: []domain.PositionKey{{TenantID: tenantID, ElectionID: electionID, PositionID: posID, RSAPublicDER: pubDER}}},
		&benchBallotBox{},
		c,
		mailer.NewConsoleSender(),
		make([]byte, 32),
		[]byte("bench-pepper-0123456789abcdef01234567"),
	)

	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := svc.CastAnonymousBallot(ctx, tenantID, electionID, items); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkUnsealBallotBatch(b *testing.B) {
	electionID := uuid.New().String()
	posID := uuid.New().String()
	pubB64, privRaw, err := crypto.GenerateElectionKeypair()
	if err != nil {
		b.Fatal(err)
	}
	voteJSON, _ := json.Marshal(map[string]any{"position_id": posID, "abstain": true})
	const batchSize = 50
	ballots := make([][]byte, batchSize)
	for i := 0; i < batchSize; i++ {
		s, err := crypto.SealBallot(pubB64, electionID, posID, voteJSON)
		if err != nil {
			b.Fatal(err)
		}
		ballots[i] = s
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for j := 0; j < batchSize; j++ {
			if _, err := crypto.UnsealBallot(privRaw, electionID, posID, ballots[j]); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkUnsealBallotBatchWithKey(b *testing.B) {
	electionID := uuid.New().String()
	posID := uuid.New().String()
	pubB64, privRaw, err := crypto.GenerateElectionKeypair()
	if err != nil {
		b.Fatal(err)
	}
	privKey, err := crypto.ParseElectionPrivateKey(privRaw)
	if err != nil {
		b.Fatal(err)
	}
	voteJSON, _ := json.Marshal(map[string]any{"position_id": posID, "abstain": true})
	const batchSize = 50
	ballots := make([][]byte, batchSize)
	for i := 0; i < batchSize; i++ {
		s, err := crypto.SealBallot(pubB64, electionID, posID, voteJSON)
		if err != nil {
			b.Fatal(err)
		}
		ballots[i] = s
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for j := 0; j < batchSize; j++ {
			if _, err := crypto.UnsealBallotWithKey(privKey, electionID, posID, ballots[j]); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkRateLimiterMemoryStore(b *testing.B) {
	c := cache.NewMemoryStore()
	defer c.Close()
	rl := cache.NewRateLimiter(c)
	ctx := context.Background()
	_ = c.Set(ctx, "otp:bench", "payload-value", 5*time.Minute)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = c.Get(ctx, "otp:bench")
		_, _, _, _ = rl.AllowWithRetry(ctx, "ballot_cast_ip", "203.0.113.10", 1000000, 5*time.Minute)
	}
}
