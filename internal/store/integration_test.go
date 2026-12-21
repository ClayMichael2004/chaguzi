package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/db"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestPostgresRLSAndTriggers(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping live PostgreSQL RLS integration test")
	}

	ctx := context.Background()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	defer pool.Close()

	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}

	ts := NewTenantStore(pool)
	es := NewElectionStore(pool)
	bcs := NewBallotConfigStore(pool)
	bs := NewBallotStore(pool)
	as := NewAuditStore(pool)

	suffix := uuid.NewString()[:8]
	t1, u1, err := ts.CreateOrganizationWithOwner(ctx, "school-a-"+suffix, "School A", "a.edu", "Owner A", "owner@a.edu", "hash")
	if err != nil {
		t.Fatalf("create tenant A: %v", err)
	}
	t2, _, err := ts.CreateOrganizationWithOwner(ctx, "school-b-"+suffix, "School B", "b.edu", "Owner B", "owner@b.edu", "hash")
	if err != nil {
		t.Fatalf("create tenant B: %v", err)
	}

	e1, err := es.CreateElection(ctx, t1.ID, "guild-"+suffix, "Guild 2026", "", domain.EligibilityRollOnly, false, 30, nil, nil)
	if err != nil {
		t.Fatalf("create election: %v", err)
	}

	// Cross-tenant RLS read check
	listB, err := es.ListElections(ctx, t2.ID)
	if err != nil {
		t.Fatalf("list elections for tenant B: %v", err)
	}
	if len(listB) != 0 {
		t.Fatalf("RLS breach: tenant B saw %d elections from tenant A", len(listB))
	}

	cat, err := bcs.CreateCategory(ctx, t1.ID, e1.ID, "Executive", "", 0)
	if err != nil {
		t.Fatalf("create category in DRAFT: %v", err)
	}
	pos, err := bcs.CreatePosition(ctx, t1.ID, e1.ID, cat.ID, "President", "", 1, true, true, nil, 0)
	if err != nil {
		t.Fatalf("create position in DRAFT: %v", err)
	}

	// Lock election -> backward transition LOCKED -> DRAFT MUST fail, late category MUST fail
	if err := es.TransitionLocked(ctx, t1.ID, e1.ID, "rollhash"); err != nil {
		t.Fatalf("lock election: %v", err)
	}
	if err := pool.WithTenantTx(ctx, t1.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE elections SET status = 'DRAFT' WHERE id = $1`, e1.ID)
		return err
	}); err == nil {
		t.Fatal("expected DB trigger to block backward transition LOCKED -> DRAFT")
	}
	if _, err := bcs.CreateCategory(ctx, t1.ID, e1.ID, "Late Category", "", 1); err == nil {
		t.Fatal("expected DB trigger to block category creation after DRAFT")
	}

	// Ballot insert MUST fail while LOCKED (trg_ballots_open_only)
	if err := bs.InsertBallots(ctx, t1.ID, e1.ID, []BallotCastItem{{PositionID: pos.ID, TokenHash: "early-" + suffix, SealedPayload: []byte("cipher")}}); err == nil {
		t.Fatal("expected DB trigger to block ballot INSERT while LOCKED")
	}

	// Open election -> insert valid ballot -> verify append-only DELETE block
	if err := es.TransitionOpen(ctx, t1.ID, e1.ID); err != nil {
		t.Fatalf("open election: %v", err)
	}
	if err := bs.InsertBallots(ctx, t1.ID, e1.ID, []BallotCastItem{{PositionID: pos.ID, TokenHash: "tok-" + suffix, SealedPayload: []byte("cipher")}}); err != nil {
		t.Fatalf("insert ballot: %v", err)
	}
	if err := pool.WithTenantTx(ctx, t1.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM ballots WHERE election_id = $1`, e1.ID)
		return err
	}); err == nil {
		t.Fatal("expected DB trigger to block DELETE FROM ballots")
	}

	// Identical byte-for-byte ballot retry MUST succeed idempotently (slow-network safety)
	if err := bs.InsertBallots(ctx, t1.ID, e1.ID, []BallotCastItem{{PositionID: pos.ID, TokenHash: "tok-" + suffix, SealedPayload: []byte("cipher")}}); err != nil {
		t.Fatalf("expected identical byte-for-byte ballot retry to succeed idempotently, got: %v", err)
	}
	if gotCount, err := bs.CountBallots(ctx, t1.ID, e1.ID); err != nil || gotCount != 1 {
		t.Fatalf("expected idempotent retry to leave ballot count at 1, got count=%d err=%v", gotCount, err)
	}

	// Duplicate ballot token with different payload MUST be rejected by batched InsertBallots while OPEN
	if err := bs.InsertBallots(ctx, t1.ID, e1.ID, []BallotCastItem{{PositionID: pos.ID, TokenHash: "tok-" + suffix, SealedPayload: []byte("cipher2")}}); err == nil {
		t.Fatal("expected duplicate ballot token error from batched InsertBallots")
	}

	// Save position key, wipe it on close, and verify DB blocks restoring destroyed private key
	tkStore := NewTokenStore(pool)
	if err := tkStore.SavePositionKey(ctx, domain.PositionKey{
		TenantID: t1.ID, ElectionID: e1.ID, PositionID: pos.ID,
		RSAPublicDER: []byte("pub"), RSAPrivateEnc: []byte("priv"),
	}); err != nil {
		t.Fatalf("save position key: %v", err)
	}
	if err := tkStore.DestroyPositionSigningKeys(ctx, t1.ID, e1.ID); err != nil {
		t.Fatalf("destroy position keys: %v", err)
	}
	if err := pool.WithTenantTx(ctx, t1.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE position_keys SET rsa_private_enc = $1, destroyed_at = NULL WHERE position_id = $2`, []byte("restored"), pos.ID)
		return err
	}); err == nil {
		t.Fatal("expected DB trigger to block restoring destroyed blind-signing private key")
	}

	// Close election -> late ballot INSERT MUST fail
	if err := es.TransitionClosed(ctx, t1.ID, e1.ID); err != nil {
		t.Fatalf("close election: %v", err)
	}
	if err := bs.InsertBallots(ctx, t1.ID, e1.ID, []BallotCastItem{{PositionID: pos.ID, TokenHash: "late-" + suffix, SealedPayload: []byte("cipher")}}); err == nil {
		t.Fatal("expected DB trigger to block ballot INSERT while CLOSED")
	}

	// Audit log append-only check
	_ = as.Append(ctx, t1.ID, &e1.ID, nil, "system", "TEST_EVENT", map[string]any{"k": "v"})
	if err := pool.WithTenantTx(ctx, t1.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE audit_logs SET action = 'FORGED' WHERE tenant_id = $1`, t1.ID)
		return err
	}); err == nil {
		t.Fatal("expected DB trigger to block UPDATE on audit_logs")
	}

	// Abstain tally (candidate_id IS NULL) upsert deduplication check while CLOSED
	if err := pool.WithTenantTx(ctx, t1.ID, func(tx pgx.Tx) error {
		upsertSQL := `
			INSERT INTO tallies (tenant_id, election_id, position_id, candidate_id, vote_count)
			VALUES ($1, $2, $3, NULL, $4)
			ON CONFLICT (tenant_id, election_id, position_id, candidate_id)
			DO UPDATE SET vote_count = EXCLUDED.vote_count
		`
		if _, err := tx.Exec(ctx, upsertSQL, t1.ID, e1.ID, pos.ID, 1); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, upsertSQL, t1.ID, e1.ID, pos.ID, 2); err != nil {
			return err
		}
		var count, votes int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*), COALESCE(MAX(vote_count), 0)
			FROM tallies
			WHERE tenant_id = $1 AND election_id = $2 AND position_id = $3 AND candidate_id IS NULL
		`, t1.ID, e1.ID, pos.ID).Scan(&count, &votes); err != nil {
			return err
		}
		if count != 1 || votes != 2 {
			t.Fatalf("expected 1 abstain tally row with vote_count=2, got count=%d vote_count=%d", count, votes)
		}
		return nil
	}); err != nil {
		t.Fatalf("abstain tally upsert verification failed: %v", err)
	}

	// Certify election -> mutating tallies after CERTIFIED MUST be blocked by DB trigger
	if err := es.TransitionCertified(ctx, t1.ID, e1.ID); err != nil {
		t.Fatalf("certify election: %v", err)
	}
	if err := pool.WithTenantTx(ctx, t1.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tallies SET vote_count = 999 WHERE election_id = $1`, e1.ID)
		return err
	}); err == nil {
		t.Fatal("expected DB trigger to block tally mutation after CERTIFIED")
	}

	// Batched UpsertRoll + single-query CountTurnoutByTenant
	vs := NewVoterStore(pool)
	eDraft, err := es.CreateElection(ctx, t1.ID, "batch-"+suffix, "Batch Test", "", domain.EligibilityRollOnly, false, 30, nil, nil)
	if err != nil {
		t.Fatalf("create draft election for batch test: %v", err)
	}
	if n, err := vs.UpsertRoll(ctx, t1.ID, eDraft.ID, []domain.ParsedVoterRow{
		{Email: "v1@a.edu", EmailHash: "h1-" + suffix, FullName: "Voter One", Tags: []string{"cs"}},
		{Email: "v2@a.edu", EmailHash: "h2-" + suffix, FullName: "Voter Two", Tags: []string{}},
	}); err != nil || n != 2 {
		t.Fatalf("expected batched UpsertRoll=2, got n=%d err=%v", n, err)
	}
	turnoutMap, err := vs.CountTurnoutByTenant(ctx, t1.ID)
	if err != nil {
		t.Fatalf("CountTurnoutByTenant failed: %v", err)
	}
	if got := turnoutMap[eDraft.ID]; got[0] != 2 || got[1] != 0 {
		t.Fatalf("expected turnout [2,0] for eDraft, got %v", got)
	}

	// AuditStore.List returns newest first & streaming VerifyTenantChain passes
	_ = as.Append(ctx, t1.ID, &eDraft.ID, nil, "system", "SECOND_EVENT", map[string]any{"n": 2})
	logs, err := as.List(ctx, t1.ID, nil, 10)
	if err != nil || len(logs) < 2 || logs[0].Action != "SECOND_EVENT" {
		t.Fatalf("expected AuditStore.List newest-first with SECOND_EVENT first, got err=%v logs=%+v", err, logs)
	}
	valid, total, err := as.VerifyTenantChain(ctx, t1.ID)
	if err != nil || !valid || total < 2 {
		t.Fatalf("expected streaming VerifyTenantChain valid=true total>=2, got valid=%v total=%d err=%v", valid, total, err)
	}

	// Cross-tenant AcceptInvitation MUST be rejected
	if _, err := ts.CreateInvitation(ctx, t1.ID, "invitee@a.edu", domain.RoleObserver, "inv-tok-"+suffix, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("CreateInvitation failed: %v", err)
	}
	if _, err := ts.AcceptInvitation(ctx, t2.ID, "inv-tok-"+suffix, "Attacker", "pw"); err == nil {
		t.Fatal("SECURITY FAILURE: cross-tenant AcceptInvitation succeeded")
	}

	// DeleteUserSessions revokes all active sessions for that user
	sessTok := "sess-revoke-" + suffix
	if err := ts.CreateAdminSession(ctx, t1.ID, u1.ID, sessTok, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("CreateAdminSession failed: %v", err)
	}
	if err := ts.DeleteUserSessions(ctx, t1.ID, u1.ID); err != nil {
		t.Fatalf("DeleteUserSessions failed: %v", err)
	}
	if _, err := ts.GetAdminSession(ctx, t1.ID, sessTok); err != ErrNotFound {
		t.Fatalf("expected revoked session to return ErrNotFound, got %v", err)
	}
}
