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

	// Cross-tenant RLS read check: tenant B must see 0 elections when querying inside WithTenantTx(t2.ID)
	listB, err := es.ListElections(ctx, t2.ID)
	if err != nil {
		t.Fatalf("list elections for tenant B: %v", err)
	}
	if len(listB) != 0 {
		t.Fatalf("RLS breach: tenant B saw %d elections from tenant A", len(listB))
	}

	// Draft config works, then LOCKED blocks edits via DB trigger
	if _, err := bcs.CreateCategory(ctx, t1.ID, e1.ID, "Executive", "", 0); err != nil {
		t.Fatalf("create category in DRAFT: %v", err)
	}
	if err := pool.WithTenantTx(ctx, t1.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE elections SET status = 'LOCKED' WHERE id = $1`, e1.ID)
		return err
	}); err != nil {
		t.Fatalf("lock election: %v", err)
	}
	if _, err := bcs.CreateCategory(ctx, t1.ID, e1.ID, "Late Category", "", 1); err == nil {
		t.Fatal("expected DB trigger to block category creation after DRAFT")
	}
}
