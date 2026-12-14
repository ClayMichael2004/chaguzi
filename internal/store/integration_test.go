package store

import (
	"context"
	"os"
	"testing"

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
	t1, _, err := ts.CreateOrganizationWithOwner(ctx, "school-a-"+suffix, "School A", "a.edu", "Owner A", "owner@a.edu", "hash")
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

	// Ballot append-only check
	if err := bs.InsertBallots(ctx, t1.ID, e1.ID, []BallotCastItem{{PositionID: pos.ID, TokenHash: "tok-" + suffix, SealedPayload: []byte("cipher")}}); err != nil {
		t.Fatalf("insert ballot: %v", err)
	}
	if err := pool.WithTenantTx(ctx, t1.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM ballots WHERE election_id = $1`, e1.ID)
		return err
	}); err == nil {
		t.Fatal("expected DB trigger to block DELETE FROM ballots")
	}

	// Audit log append-only check
	_ = as.Append(ctx, t1.ID, &e1.ID, nil, "system", "TEST_EVENT", map[string]any{"k": "v"})
	if err := pool.WithTenantTx(ctx, t1.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE audit_logs SET action = 'FORGED' WHERE tenant_id = $1`, t1.ID)
		return err
	}); err == nil {
		t.Fatal("expected DB trigger to block UPDATE on audit_logs")
	}

	// Abstain tally (candidate_id IS NULL) upsert deduplication check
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
}
