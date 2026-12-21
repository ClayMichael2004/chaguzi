package db

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Pool wraps pgxpool.Pool with tenant-scoped and administrative transaction helpers.
type Pool struct {
	Raw *pgxpool.Pool
}

// Connect establishes a PostgreSQL connection pool with default maxConns=30 and verifies connectivity.
func Connect(ctx context.Context, databaseURL string) (*Pool, error) {
	return ConnectWithMaxConns(ctx, databaseURL, 30)
}

// ConnectWithMaxConns establishes a PostgreSQL connection pool with an explicit max connection cap.
func ConnectWithMaxConns(ctx context.Context, databaseURL string, maxConns int32) (*Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	if maxConns < 5 {
		maxConns = 5
	}
	if maxConns > 200 {
		maxConns = 200
	}
	cfg.MaxConns = maxConns
	cfg.MinConns = min(4, maxConns)
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	// Use unnamed extended-protocol execution so parameterized queries work safely on
	// Supabase PgBouncer Transaction Pooler (port 6543), AWS RDS Proxy, Neon, and direct Postgres.
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pgx pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return &Pool{Raw: pool}, nil
}

// Ping verifies database pool connectivity for readiness checks.
func (p *Pool) Ping(ctx context.Context) error {
	if p == nil || p.Raw == nil {
		return fmt.Errorf("database pool is not initialized")
	}
	return p.Raw.Ping(ctx)
}

// Close closes the underlying database pool.
func (p *Pool) Close() {
	if p != nil && p.Raw != nil {
		p.Raw.Close()
	}
}

// WithTenantTx runs fn inside a transaction with app.current_tenant_id set locally for PostgreSQL RLS.
func (p *Pool) WithTenantTx(ctx context.Context, tenantID uuid.UUID, fn func(tx pgx.Tx) error) error {
	if tenantID == uuid.Nil {
		return fmt.Errorf("tenant id is required")
	}
	tx, err := p.Raw.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("begin tenant tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, "SELECT set_config('app.current_tenant_id', $1, true), set_config('app.bypass_rls', 'off', true)", tenantID.String()); err != nil {
		return fmt.Errorf("set tenant rls context: %w", err)
	}

	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit tenant tx: %w", err)
	}
	return nil
}

// WithSystemTx runs fn inside a transaction with RLS bypass enabled for cross-tenant platform tasks
// such as tenant onboarding, slug lookup, and scheduled PII retention purges.
func (p *Pool) WithSystemTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := p.Raw.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("begin system tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, "SELECT set_config('app.bypass_rls', 'on', true)"); err != nil {
		return fmt.Errorf("set rls bypass: %w", err)
	}

	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit system tx: %w", err)
	}
	return nil
}
