package store

import (
	"bytes"
	"context"
	"errors"

	"github.com/ClayMichael2004/chaguzi/internal/db"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type BallotCastItem struct {
	PositionID    uuid.UUID
	TokenHash     string
	SealedPayload []byte
}

type BallotStore struct {
	pool *db.Pool
}

func NewBallotStore(pool *db.Pool) *BallotStore {
	return &BallotStore{pool: pool}
}

// InsertBallots atomically inserts anonymous sealed ballots.
// If a network retry hits a unique violation (23505) after an earlier commit succeeded,
// it verifies that every single submitted (position_id, token_hash) already exists with
// the exact byte-for-byte identical sealed_payload. Any partial match or tampered payload
// is rejected as a duplicate ballot token.
func (s *BallotStore) InsertBallots(ctx context.Context, tenantID, electionID uuid.UUID, items []BallotCastItem) error {
	if len(items) == 0 {
		return errors.New("empty ballot submission")
	}
	seenPositions := make(map[uuid.UUID]struct{}, len(items))
	seenTokens := make(map[string]struct{}, len(items))
	for _, item := range items {
		if _, dup := seenPositions[item.PositionID]; dup {
			return errors.New("duplicate ballot token detected")
		}
		if _, dup := seenTokens[item.TokenHash]; dup {
			return errors.New("duplicate ballot token detected")
		}
		seenPositions[item.PositionID] = struct{}{}
		seenTokens[item.TokenHash] = struct{}{}
	}

	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}
		for _, item := range items {
			batch.Queue(`
				INSERT INTO ballots (tenant_id, election_id, position_id, token_hash, sealed_payload)
				VALUES ($1, $2, $3, $4, $5)
			`, tenantID, electionID, item.PositionID, item.TokenHash, item.SealedPayload)
		}
		br := tx.SendBatch(ctx, batch)
		defer br.Close()
		for range items {
			if _, err := br.Exec(); err != nil {
				return err
			}
		}
		return br.Close()
	})
	if err == nil {
		return nil
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return err
	}

	// Verify exact byte-for-byte idempotent retry in a clean transaction.
	allMatch := true
	verifyErr := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		for _, item := range items {
			var existingPayload []byte
			qErr := tx.QueryRow(ctx, `
				SELECT sealed_payload
				FROM ballots
				WHERE tenant_id = $1 AND election_id = $2 AND position_id = $3 AND token_hash = $4
			`, tenantID, electionID, item.PositionID, item.TokenHash).Scan(&existingPayload)
			if qErr != nil {
				if errors.Is(qErr, pgx.ErrNoRows) {
					allMatch = false
					return nil
				}
				return qErr
			}
			if !bytes.Equal(existingPayload, item.SealedPayload) {
				allMatch = false
				return nil
			}
		}
		return nil
	})
	if verifyErr != nil {
		return verifyErr
	}
	if allMatch {
		return nil
	}
	return errors.New("duplicate ballot token detected")
}

func (s *BallotStore) ListSealedBallots(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.SealedBallot, error) {
	var out []domain.SealedBallot
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, election_id, position_id, token_hash, sealed_payload
			FROM ballots WHERE tenant_id = $1 AND election_id = $2
			ORDER BY id ASC
		`, tenantID, electionID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b domain.SealedBallot
			if err := rows.Scan(&b.ID, &b.TenantID, &b.ElectionID, &b.PositionID, &b.TokenHash, &b.SealedPayload); err != nil {
				return err
			}
			out = append(out, b)
		}
		return rows.Err()
	})
	return out, err
}

func (s *BallotStore) CountBallots(ctx context.Context, tenantID, electionID uuid.UUID) (int, error) {
	var count int
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT COUNT(*) FROM ballots WHERE tenant_id = $1 AND election_id = $2
		`, tenantID, electionID).Scan(&count)
	})
	return count, err
}
