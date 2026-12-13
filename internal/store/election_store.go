package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/db"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type ElectionStore struct {
	pool *db.Pool
}

func NewElectionStore(pool *db.Pool) *ElectionStore {
	return &ElectionStore{pool: pool}
}

func (s *ElectionStore) CreateElection(
	ctx context.Context,
	tenantID uuid.UUID,
	slug, title, description string,
	mode domain.EligibilityMode,
	isSandbox bool,
	retentionDays int,
	startsAt, endsAt *time.Time,
) (domain.Election, error) {
	if retentionDays <= 0 {
		retentionDays = 30
	}
	var e domain.Election
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			INSERT INTO elections (tenant_id, slug, title, description, eligibility_mode, is_sandbox, pii_retention_days, starts_at, ends_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			RETURNING id, tenant_id, slug, title, description, status, eligibility_mode, is_sandbox, voter_roll_hash, pii_retention_days, pii_purged_at, starts_at, ends_at, locked_at, opened_at, closed_at, certified_at, created_at, updated_at
		`, tenantID, strings.ToLower(strings.TrimSpace(slug)), strings.TrimSpace(title), strings.TrimSpace(description), string(mode), isSandbox, retentionDays, startsAt, endsAt).
			Scan(&e.ID, &e.TenantID, &e.Slug, &e.Title, &e.Description, &e.Status, &e.EligibilityMode, &e.IsSandbox, &e.VoterRollHash, &e.PIIRetentionDays, &e.PIIPurgedAt, &e.StartsAt, &e.EndsAt, &e.LockedAt, &e.OpenedAt, &e.ClosedAt, &e.CertifiedAt, &e.CreatedAt, &e.UpdatedAt)
	})
	return e, err
}

func (s *ElectionStore) ListElections(ctx context.Context, tenantID uuid.UUID) ([]domain.Election, error) {
	var out []domain.Election
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, slug, title, description, status, eligibility_mode, is_sandbox, voter_roll_hash, pii_retention_days, pii_purged_at, starts_at, ends_at, locked_at, opened_at, closed_at, certified_at, created_at, updated_at
			FROM elections WHERE tenant_id = $1 ORDER BY created_at DESC
		`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e domain.Election
			if err := rows.Scan(&e.ID, &e.TenantID, &e.Slug, &e.Title, &e.Description, &e.Status, &e.EligibilityMode, &e.IsSandbox, &e.VoterRollHash, &e.PIIRetentionDays, &e.PIIPurgedAt, &e.StartsAt, &e.EndsAt, &e.LockedAt, &e.OpenedAt, &e.ClosedAt, &e.CertifiedAt, &e.CreatedAt, &e.UpdatedAt); err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

func (s *ElectionStore) GetElectionBySlug(ctx context.Context, tenantID uuid.UUID, slug string) (domain.Election, error) {
	var e domain.Election
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, tenant_id, slug, title, description, status, eligibility_mode, is_sandbox, voter_roll_hash, pii_retention_days, pii_purged_at, starts_at, ends_at, locked_at, opened_at, closed_at, certified_at, created_at, updated_at
			FROM elections WHERE tenant_id = $1 AND slug = $2
		`, tenantID, strings.ToLower(strings.TrimSpace(slug))).
			Scan(&e.ID, &e.TenantID, &e.Slug, &e.Title, &e.Description, &e.Status, &e.EligibilityMode, &e.IsSandbox, &e.VoterRollHash, &e.PIIRetentionDays, &e.PIIPurgedAt, &e.StartsAt, &e.EndsAt, &e.LockedAt, &e.OpenedAt, &e.ClosedAt, &e.CertifiedAt, &e.CreatedAt, &e.UpdatedAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return e, ErrNotFound
	}
	return e, err
}

func (s *ElectionStore) GetElectionByID(ctx context.Context, tenantID, electionID uuid.UUID) (domain.Election, error) {
	var e domain.Election
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, tenant_id, slug, title, description, status, eligibility_mode, is_sandbox, voter_roll_hash, pii_retention_days, pii_purged_at, starts_at, ends_at, locked_at, opened_at, closed_at, certified_at, created_at, updated_at
			FROM elections WHERE tenant_id = $1 AND id = $2
		`, tenantID, electionID).
			Scan(&e.ID, &e.TenantID, &e.Slug, &e.Title, &e.Description, &e.Status, &e.EligibilityMode, &e.IsSandbox, &e.VoterRollHash, &e.PIIRetentionDays, &e.PIIPurgedAt, &e.StartsAt, &e.EndsAt, &e.LockedAt, &e.OpenedAt, &e.ClosedAt, &e.CertifiedAt, &e.CreatedAt, &e.UpdatedAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return e, ErrNotFound
	}
	return e, err
}

func (s *ElectionStore) UpdateDraftSettings(ctx context.Context, tenantID, electionID uuid.UUID, title, description string, mode domain.EligibilityMode, retentionDays int, startsAt, endsAt *time.Time) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE elections
			SET title = $3,
			    description = $4,
			    eligibility_mode = $5,
			    pii_retention_days = $6,
			    starts_at = $7,
			    ends_at = $8,
			    updated_at = NOW()
			WHERE tenant_id = $1 AND id = $2 AND status = 'DRAFT'
		`, tenantID, electionID, strings.TrimSpace(title), strings.TrimSpace(description), string(mode), retentionDays, startsAt, endsAt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errors.New("election settings can only be updated while in DRAFT")
		}
		return nil
	})
}

func (s *ElectionStore) TransitionLocked(ctx context.Context, tenantID, electionID uuid.UUID, rollHash string) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE elections
			SET status = 'LOCKED', voter_roll_hash = $3, locked_at = NOW(), updated_at = NOW()
			WHERE tenant_id = $1 AND id = $2 AND status = 'DRAFT'
		`, tenantID, electionID, rollHash)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errors.New("election must be in DRAFT to lock")
		}
		return nil
	})
}

func (s *ElectionStore) TransitionOpen(ctx context.Context, tenantID, electionID uuid.UUID) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE elections
			SET status = 'OPEN', opened_at = NOW(), updated_at = NOW()
			WHERE tenant_id = $1 AND id = $2 AND status = 'LOCKED'
		`, tenantID, electionID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errors.New("election must be LOCKED to open")
		}
		return nil
	})
}

func (s *ElectionStore) TransitionClosed(ctx context.Context, tenantID, electionID uuid.UUID) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE elections
			SET status = 'CLOSED', closed_at = NOW(), updated_at = NOW()
			WHERE tenant_id = $1 AND id = $2 AND status = 'OPEN'
		`, tenantID, electionID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errors.New("election must be OPEN to close")
		}
		return nil
	})
}

func (s *ElectionStore) TransitionCertified(ctx context.Context, tenantID, electionID uuid.UUID) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE elections
			SET status = 'CERTIFIED', certified_at = NOW(), updated_at = NOW()
			WHERE tenant_id = $1 AND id = $2 AND status = 'CLOSED'
		`, tenantID, electionID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errors.New("election must be CLOSED to certify")
		}
		return nil
	})
}
