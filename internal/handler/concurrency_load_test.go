package handler

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/db"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/service"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/internal/store"
	"github.com/cloudflare/circl/blindsign/blindrsa"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestConcurrent1000VotersCampusLoad(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping 1,000-voter concurrent load test")
	}

	const (
		totalVoters   = 1000
		candAVotes    = 600
		candBVotes    = 400
		portalReaders = 200
	)

	ctx := context.Background()
	pool, err := db.ConnectWithMaxConns(ctx, dsn, 30)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	defer pool.Close()
	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}

	kek := make([]byte, 32)
	if _, err := rand.Read(kek); err != nil {
		t.Fatalf("generate kek: %v", err)
	}
	cfg := &config.Config{
		Env:                 "test",
		BaseURL:             "http://127.0.0.1",
		DatabaseURL:         dsn,
		SessionSecret:       []byte("load-session-secret-0123456789abcdef01234567"),
		OTPPepper:           []byte("load-otp-pepper-0123456789abcdef0123456789ab"),
		KeyEncryptionKey:    kek,
		CookieSecure:        false,
		EmailProvider:       "console",
		StorageProvider:     "local",
		LocalStorageDir:     t.TempDir(),
		DBMaxConns:          30,
		MaxInFlightRequests: 1500,
		VoterIPRateLimit:    1500,
	}

	memCache := cache.NewMemoryStore()
	defer memCache.Close()
	localObj, err := storage.NewLocalStore(cfg.LocalStorageDir, "/media")
	if err != nil {
		t.Fatalf("create local storage: %v", err)
	}

	tenantStore := store.NewTenantStore(pool)
	electionStore := store.NewElectionStore(pool)
	ballotConfigStore := store.NewBallotConfigStore(pool)
	voterStore := store.NewVoterStore(pool)
	tokenStore := store.NewTokenStore(pool)
	boxStore := store.NewBallotStore(pool)
	tallyStore := store.NewTallyStore(pool)
	auditStore := store.NewAuditStore(pool)
	purgeSvc := service.NewPurgeService(voterStore, 0)

	suffix := uuid.NewString()[:8]
	orgSlug := "load-org-" + suffix
	elSlug := "campus-" + suffix

	tenant, ownerUser, err := tenantStore.CreateOrganizationWithOwner(ctx, orgSlug, "Campus Load Test "+suffix, "", "Admin", "admin@"+orgSlug+".ac.ke", "hash")
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	t.Cleanup(func() {
		_ = pool.WithSystemTx(context.Background(), func(tx pgx.Tx) error {
			_, _ = tx.Exec(context.Background(), `DELETE FROM tenants WHERE id = $1`, tenant.ID)
			return nil
		})
	})

	election, err := electionStore.CreateElection(ctx, tenant.ID, elSlug, "Campus General Election", "", domain.EligibilityRollOnly, false, 30, nil, nil)
	if err != nil {
		t.Fatalf("create election: %v", err)
	}
	cat, err := ballotConfigStore.CreateCategory(ctx, tenant.ID, election.ID, "Executive", "", 0)
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	pos, err := ballotConfigStore.CreatePosition(ctx, tenant.ID, election.ID, cat.ID, "President", "", 1, true, false, nil, 0)
	if err != nil {
		t.Fatalf("create position: %v", err)
	}
	candA, err := ballotConfigStore.CreateCandidate(ctx, tenant.ID, election.ID, pos.ID, "Candidate A", "Law", "", "", 0)
	if err != nil {
		t.Fatalf("create candidate A: %v", err)
	}
	candB, err := ballotConfigStore.CreateCandidate(ctx, tenant.ID, election.ID, pos.ID, "Candidate B", "Medicine", "", "", 1)
	if err != nil {
		t.Fatalf("create candidate B: %v", err)
	}

	// Import 1,000 eligible voters (exercises batched UpsertRoll at scale too)
	rollRows := make([]domain.ParsedVoterRow, totalVoters)
	for i := 0; i < totalVoters; i++ {
		email := "student" + uuid.NewString()[:8] + "@campus.ac.ke"
		rollRows[i] = domain.ParsedVoterRow{
			Email:     email,
			EmailHash: crypto.HashIdentifier(cfg.OTPPepper, email),
			FullName:  "Student Voter",
		}
	}
	if _, err := voterStore.UpsertRoll(ctx, tenant.ID, election.ID, rollRows); err != nil {
		t.Fatalf("import 1000 voters: %v", err)
	}

	// Lock & Open using real ElectionService (generates real X25519 + RSA-2048 keys)
	electionSvc := service.NewElectionService(electionStore, ballotConfigStore, voterStore, tokenStore, auditStore, kek)
	if _, err := electionSvc.LockElection(ctx, tenant.ID, election.ID, ownerUser.ID, "OWNER"); err != nil {
		t.Fatalf("lock election: %v", err)
	}
	if err := electionSvc.OpenElection(ctx, tenant.ID, election.ID, ownerUser.ID, "OWNER"); err != nil {
		t.Fatalf("open election: %v", err)
	}

	// Retrieve public election key & RSA signing key to prepare 1,000 real blind-signed sealed ballots
	pubB64, _, err := tokenStore.GetElectionKeys(ctx, tenant.ID, election.ID)
	if err != nil {
		t.Fatalf("get election key: %v", err)
	}
	pk, err := tokenStore.GetPositionKey(ctx, tenant.ID, election.ID, pos.ID)
	if err != nil {
		t.Fatalf("get position key: %v", err)
	}
	aadPos := []byte(tenant.ID.String() + ":" + election.ID.String() + ":" + pos.ID.String())
	rsaPrivDER, err := crypto.DecryptEnvelope(kek, pk.RSAPrivateEnc, aadPos)
	if err != nil {
		t.Fatalf("decrypt rsa key: %v", err)
	}
	rsaPriv, err := crypto.ParseRSAPrivateKeyDER(rsaPrivDER)
	if err != nil {
		t.Fatalf("parse rsa priv: %v", err)
	}
	blindClient, err := blindrsa.NewClient(crypto.BlindVariant, &rsaPriv.PublicKey)
	if err != nil {
		t.Fatalf("new blindrsa client: %v", err)
	}

	payloads := make([][]byte, totalVoters)
	for i := 0; i < totalVoters; i++ {
		tok := make([]byte, 32)
		if _, err := rand.Read(tok); err != nil {
			t.Fatalf("rand token: %v", err)
		}
		blinded, verifier, err := blindClient.Blind(rand.Reader, tok)
		if err != nil {
			t.Fatalf("blind token %d: %v", i, err)
		}
		blindSig, err := crypto.BlindSignToken(rsaPriv, blinded)
		if err != nil {
			t.Fatalf("blind sign %d: %v", i, err)
		}
		sig, err := blindClient.Finalize(verifier, blindSig)
		if err != nil {
			t.Fatalf("finalize sig %d: %v", i, err)
		}

		chosen := candA.ID.String()
		if i >= candAVotes {
			chosen = candB.ID.String()
		}
		voteJSON, _ := json.Marshal(map[string]any{
			"position_id":  pos.ID.String(),
			"candidate_id": chosen,
			"abstain":      false,
		})
		sealed, err := crypto.SealBallot(pubB64, election.ID.String(), pos.ID.String(), voteJSON)
		if err != nil {
			t.Fatalf("seal ballot %d: %v", i, err)
		}
		body, _ := json.Marshal(map[string]any{
			"items": []map[string]string{{
				"position_id":   pos.ID.String(),
				"token":         base64.RawURLEncoding.EncodeToString(tok),
				"signature":     base64.RawURLEncoding.EncodeToString(sig),
				"sealed_ballot": base64.RawURLEncoding.EncodeToString(sealed),
			}},
		})
		payloads[i] = body
	}

	router := NewRouter(RouterDeps{
		Config:        cfg,
		DB:            pool,
		Cache:         memCache,
		Mailer:        &captureMailer{},
		SMSSender:     &captureSMS{},
		Storage:       localObj,
		TenantStore:   tenantStore,
		ElectionStore: electionStore,
		BallotStore:   ballotConfigStore,
		VoterStore:    voterStore,
		TokenStore:    tokenStore,
		BoxStore:      boxStore,
		TallyStore:    tallyStore,
		AuditStore:    auditStore,
		PurgeService:  purgeSvc,
	})
	srv := httptest.NewServer(router)
	defer srv.Close()

	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:        1500,
			MaxIdleConnsPerHost: 1500,
			MaxConnsPerHost:     1500,
		},
	}

	castURL := srv.URL + "/o/" + orgSlug + "/e/" + elSlug + "/ballot/cast"
	portalURL := srv.URL + "/o/" + orgSlug + "/e/" + elSlug

	var (
		castOK       atomic.Int64
		castFail     atomic.Int64
		cast429      atomic.Int64
		portalOK     atomic.Int64
		portalFail   atomic.Int64
		firstCastErr atomic.Value
		latMu        sync.Mutex
		latencies    = make([]time.Duration, 0, totalVoters)
	)

	startAll := make(chan struct{})
	var wg sync.WaitGroup

	// Reuse 150 simultaneous keep-alive connections (avoids Windows loopback's kernel
	// SOMAXCONN=200 SYN-queue cap while still hammering the Go server & Postgres pool at peak).
	workerSem := make(chan struct{}, 150)

	// 1,000 concurrent ballot casts from the same campus NAT IP
	for i := 0; i < totalVoters; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startAll
			workerSem <- struct{}{}
			defer func() { <-workerSem }()
			t0 := time.Now()
			req, _ := http.NewRequest(http.MethodPost, castURL, bytes.NewReader(payloads[idx]))
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			dur := time.Since(t0)
			if err != nil {
				castFail.Add(1)
				firstCastErr.CompareAndSwap(nil, err.Error())
				return
			}
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusTooManyRequests {
				cast429.Add(1)
				return
			}
			var out map[string]any
			if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &out) != nil || out["receipt_hash"] == "" {
				castFail.Add(1)
				firstCastErr.CompareAndSwap(nil, resp.Status+" "+string(b))
				return
			}
			castOK.Add(1)
			latMu.Lock()
			latencies = append(latencies, dur)
			latMu.Unlock()
		}(i)
	}

	// 200 concurrent portal reads during peak cast storm
	for i := 0; i < portalReaders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startAll
			workerSem <- struct{}{}
			defer func() { <-workerSem }()
			resp, err := client.Get(portalURL)
			if err != nil {
				portalFail.Add(1)
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				portalOK.Add(1)
			} else {
				portalFail.Add(1)
			}
		}()
	}

	tStart := time.Now()
	close(startAll)
	wg.Wait()
	elapsed := time.Since(tStart)

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	var p50, p95, p99 time.Duration
	if len(latencies) > 0 {
		p50 = latencies[len(latencies)*50/100]
		p95 = latencies[len(latencies)*95/100]
		p99 = latencies[len(latencies)*99/100]
	}
	throughput := float64(castOK.Load()) / elapsed.Seconds()
	t.Logf("1,000-voter campus load: casts_ok=%d/1000 casts_429=%d casts_fail=%d portal_ok=%d/%d elapsed=%v throughput=%.1f casts/sec p50=%v p95=%v p99=%v",
		castOK.Load(), cast429.Load(), castFail.Load(), portalOK.Load(), portalReaders, elapsed.Round(time.Millisecond), throughput, p50.Round(time.Millisecond), p95.Round(time.Millisecond), p99.Round(time.Millisecond))

	if castOK.Load() != totalVoters || cast429.Load() != 0 || castFail.Load() != 0 {
		t.Fatalf("expected 1000/1000 casts OK with 0 429s and 0 errors, got ok=%d 429=%d fail=%d firstErr=%v",
			castOK.Load(), cast429.Load(), castFail.Load(), firstCastErr.Load())
	}
	if portalOK.Load() != portalReaders || portalFail.Load() != 0 {
		t.Fatalf("expected 200/200 portal reads OK, got ok=%d fail=%d", portalOK.Load(), portalFail.Load())
	}

	// Verify exact ballot count in PostgreSQL
	dbCount, err := boxStore.CountBallots(ctx, tenant.ID, election.ID)
	if err != nil || dbCount != totalVoters {
		t.Fatalf("expected %d ballots in PostgreSQL, got count=%d err=%v", totalVoters, dbCount, err)
	}

	// Close & Certify -> verify exact mathematical tally (600 / 400)
	if err := electionSvc.CloseElection(ctx, tenant.ID, election.ID, ownerUser.ID, "OWNER"); err != nil {
		t.Fatalf("close election: %v", err)
	}
	tallySvc := service.NewTallyService(electionStore, ballotConfigStore, voterStore, tokenStore, boxStore, tallyStore, auditStore, kek)
	if _, err := tallySvc.CertifyElection(ctx, tenant.ID, election.ID, ownerUser.ID, "OWNER"); err != nil {
		t.Fatalf("certify election: %v", err)
	}
	tallies, err := tallyStore.ListTallies(ctx, tenant.ID, election.ID)
	if err != nil {
		t.Fatalf("list tallies: %v", err)
	}
	var gotA, gotB int
	for _, row := range tallies {
		if row.CandidateID == nil {
			continue
		}
		if *row.CandidateID == candA.ID {
			gotA = row.VoteCount
		} else if *row.CandidateID == candB.ID {
			gotB = row.VoteCount
		}
	}
	if gotA != candAVotes || gotB != candBVotes {
		t.Fatalf("tally mismatch after 1,000 concurrent casts: got A=%d B=%d, want A=%d B=%d", gotA, gotB, candAVotes, candBVotes)
	}
	t.Logf("Verified exact certified tally: Candidate A=%d, Candidate B=%d (total=%d)", gotA, gotB, gotA+gotB)
}
