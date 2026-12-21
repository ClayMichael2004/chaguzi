package store

import (
	"context"
	"errors"

	"github.com/ClayMichael2004/chaguzi/internal/db"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type TallyStore struct {
	pool *db.Pool
}

func NewTallyStore(pool *db.Pool) *TallyStore {
	return &TallyStore{pool: pool}
}

func (s *TallyStore) SaveCertifiedTallies(ctx context.Context, tenantID, electionID uuid.UUID, rows []domain.TallyRow, manifest domain.CertifiedManifest) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if len(rows) > 0 {
			batch := &pgx.Batch{}
			for _, r := range rows {
				batch.Queue(`
					INSERT INTO tallies (tenant_id, election_id, position_id, candidate_id, vote_count)
					VALUES ($1, $2, $3, $4, $5)
					ON CONFLICT (tenant_id, election_id, position_id, candidate_id)
					DO UPDATE SET vote_count = EXCLUDED.vote_count
				`, tenantID, electionID, r.PositionID, r.CandidateID, r.VoteCount)
			}
			br := tx.SendBatch(ctx, batch)
			for range rows {
				if _, err := br.Exec(); err != nil {
					_ = br.Close()
					return err
				}
			}
			if err := br.Close(); err != nil {
				return err
			}
		}

		_, err := tx.Exec(ctx, `
			INSERT INTO certified_manifests (tenant_id, election_id, eligible_count, turnout_count, ballots_counted, manifest_hash, pdf_object_key, certified_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		`, tenantID, electionID, manifest.EligibleCount, manifest.TurnoutCount, manifest.BallotsCounted, manifest.ManifestHash, manifest.PDFObjectKey, manifest.CertifiedBy)
		return err
	})
}

func (s *TallyStore) ListTallies(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.TallyRow, error) {
	var out []domain.TallyRow
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, election_id, position_id, candidate_id, vote_count
			FROM tallies WHERE tenant_id = $1 AND election_id = $2
		`, tenantID, electionID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r domain.TallyRow
			if err := rows.Scan(&r.ID, &r.TenantID, &r.ElectionID, &r.PositionID, &r.CandidateID, &r.VoteCount); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

func (s *TallyStore) GetManifest(ctx context.Context, tenantID, electionID uuid.UUID) (domain.CertifiedManifest, error) {
	var m domain.CertifiedManifest
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT tenant_id, election_id, eligible_count, turnout_count, ballots_counted, manifest_hash, pdf_object_key, certified_by, certified_at
			FROM certified_manifests WHERE tenant_id = $1 AND election_id = $2
		`, tenantID, electionID).
			Scan(&m.TenantID, &m.ElectionID, &m.EligibleCount, &m.TurnoutCount, &m.BallotsCounted, &m.ManifestHash, &m.PDFObjectKey, &m.CertifiedBy, &m.CertifiedAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

// ListManifestsByTenant loads all certified manifests for a tenant in a single query.
func (s *TallyStore) ListManifestsByTenant(ctx context.Context, tenantID uuid.UUID) (map[uuid.UUID]domain.CertifiedManifest, error) {
	out := make(map[uuid.UUID]domain.CertifiedManifest)
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT tenant_id, election_id, eligible_count, turnout_count, ballots_counted, manifest_hash, pdf_object_key, certified_by, certified_at
			FROM certified_manifests WHERE tenant_id = $1
		`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m domain.CertifiedManifest
			if err := rows.Scan(&m.TenantID, &m.ElectionID, &m.EligibleCount, &m.TurnoutCount, &m.BallotsCounted, &m.ManifestHash, &m.PDFObjectKey, &m.CertifiedBy, &m.CertifiedAt); err != nil {
				return err
			}
			out[m.ElectionID] = m
		}
		return rows.Err()
	})
	return out, err
}
