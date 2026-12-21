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

type VoterStore struct {
	pool *db.Pool
}

func NewVoterStore(pool *db.Pool) *VoterStore {
	return &VoterStore{pool: pool}
}

func (s *VoterStore) UpsertRoll(ctx context.Context, tenantID, electionID uuid.UUID, rows []domain.ParsedVoterRow) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	const chunkSize = 500
	inserted := 0
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		for start := 0; start < len(rows); start += chunkSize {
			end := start + chunkSize
			if end > len(rows) {
				end = len(rows)
			}
			batch := &pgx.Batch{}
			for _, r := range rows[start:end] {
				tags := r.Tags
				if tags == nil {
					tags = []string{}
				}
				batch.Queue(`
					INSERT INTO voters (tenant_id, election_id, email_hash, email_plain, full_name, tags)
					VALUES ($1, $2, $3, $4, $5, $6)
					ON CONFLICT (tenant_id, election_id, email_hash)
					DO UPDATE SET email_plain = EXCLUDED.email_plain,
					              full_name = EXCLUDED.full_name,
					              tags = EXCLUDED.tags
				`, tenantID, electionID, r.EmailHash, r.Email, r.FullName, tags)
			}
			br := tx.SendBatch(ctx, batch)
			for i := start; i < end; i++ {
				if _, err := br.Exec(); err != nil {
					_ = br.Close()
					return err
				}
				inserted++
			}
			if err := br.Close(); err != nil {
				return err
			}
		}
		return nil
	})
	return inserted, err
}

func (s *VoterStore) DeleteVoter(ctx context.Context, tenantID, electionID, voterID uuid.UUID) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			DELETE FROM voters WHERE tenant_id = $1 AND election_id = $2 AND id = $3
		`, tenantID, electionID, voterID)
		return err
	})
}

func (s *VoterStore) ListVoters(ctx context.Context, tenantID, electionID uuid.UUID, limit int) ([]domain.Voter, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	var out []domain.Voter
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, election_id, email_hash, email_plain, full_name, tags, token_issued, created_at
			FROM voters WHERE tenant_id = $1 AND election_id = $2
			ORDER BY created_at ASC LIMIT $3
		`, tenantID, electionID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v domain.Voter
			if err := rows.Scan(&v.ID, &v.TenantID, &v.ElectionID, &v.EmailHash, &v.EmailPlain, &v.FullName, &v.Tags, &v.TokenIssued, &v.CreatedAt); err != nil {
				return err
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	return out, err
}

func (s *VoterStore) ListAllVotersForHash(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Voter, error) {
	var out []domain.Voter
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, election_id, email_hash, email_plain, full_name, tags, token_issued, created_at
			FROM voters WHERE tenant_id = $1 AND election_id = $2
			ORDER BY email_hash ASC
		`, tenantID, electionID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v domain.Voter
			if err := rows.Scan(&v.ID, &v.TenantID, &v.ElectionID, &v.EmailHash, &v.EmailPlain, &v.FullName, &v.Tags, &v.TokenIssued, &v.CreatedAt); err != nil {
				return err
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	return out, err
}

func (s *VoterStore) FindByEmailHash(ctx context.Context, tenantID, electionID uuid.UUID, emailHash string) (domain.Voter, error) {
	var v domain.Voter
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, tenant_id, election_id, email_hash, email_plain, full_name, tags, token_issued, created_at
			FROM voters WHERE tenant_id = $1 AND election_id = $2 AND email_hash = $3
		`, tenantID, electionID, emailHash).
			Scan(&v.ID, &v.TenantID, &v.ElectionID, &v.EmailHash, &v.EmailPlain, &v.FullName, &v.Tags, &v.TokenIssued, &v.CreatedAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}

func (s *VoterStore) FindByID(ctx context.Context, tenantID, electionID, voterID uuid.UUID) (domain.Voter, error) {
	var v domain.Voter
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, tenant_id, election_id, email_hash, email_plain, full_name, tags, token_issued, created_at
			FROM voters WHERE tenant_id = $1 AND election_id = $2 AND id = $3
		`, tenantID, electionID, voterID).
			Scan(&v.ID, &v.TenantID, &v.ElectionID, &v.EmailHash, &v.EmailPlain, &v.FullName, &v.Tags, &v.TokenIssued, &v.CreatedAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}

// FindOrCreateDomainVoter looks up or registers a verified domain voter when an election uses DOMAIN_ONLY.
func (s *VoterStore) FindOrCreateDomainVoter(ctx context.Context, tenantID, electionID uuid.UUID, emailHash, emailPlain, fullName string) (domain.Voter, error) {
	var v domain.Voter
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO voters (tenant_id, election_id, email_hash, email_plain, full_name, tags)
			VALUES ($1, $2, $3, $4, $5, '{}')
			ON CONFLICT (tenant_id, election_id, email_hash) DO NOTHING
		`, tenantID, electionID, emailHash, emailPlain, strings.TrimSpace(fullName))
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			SELECT id, tenant_id, election_id, email_hash, email_plain, full_name, tags, token_issued, created_at
			FROM voters WHERE tenant_id = $1 AND election_id = $2 AND email_hash = $3
		`, tenantID, electionID, emailHash).
			Scan(&v.ID, &v.TenantID, &v.ElectionID, &v.EmailHash, &v.EmailPlain, &v.FullName, &v.Tags, &v.TokenIssued, &v.CreatedAt)
	})
	return v, err
}

func (s *VoterStore) CountTurnout(ctx context.Context, tenantID, electionID uuid.UUID) (eligible int, issued int, err error) {
	err = s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT COUNT(*), COUNT(*) FILTER (WHERE token_issued = TRUE)
			FROM voters WHERE tenant_id = $1 AND election_id = $2
		`, tenantID, electionID).Scan(&eligible, &issued)
	})
	return eligible, issued, err
}

// CountTurnoutByTenant fetches eligible and issued counts for every election in a single query.
func (s *VoterStore) CountTurnoutByTenant(ctx context.Context, tenantID uuid.UUID) (map[uuid.UUID][2]int, error) {
	out := make(map[uuid.UUID][2]int)
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT election_id, COUNT(*), COUNT(*) FILTER (WHERE token_issued = TRUE)
			FROM voters
			WHERE tenant_id = $1
			GROUP BY election_id
		`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var elID uuid.UUID
			var eligible, issued int
			if err := rows.Scan(&elID, &eligible, &issued); err != nil {
				return err
			}
			out[elID] = [2]int{eligible, issued}
		}
		return rows.Err()
	})
	return out, err
}

// AggregateTagTurnoutByTenant returns zero-PII eligible/voted counts per eligibility tag
// across every election for the tenant in a single SQL query (remains valid after PII purge).
func (s *VoterStore) AggregateTagTurnoutByTenant(ctx context.Context, tenantID uuid.UUID) (map[uuid.UUID][]domain.TagTurnout, error) {
	out := make(map[uuid.UUID][]domain.TagTurnout)
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT election_id, tag, COUNT(*), COUNT(*) FILTER (WHERE token_issued = TRUE)
			FROM voters, LATERAL unnest(tags) AS tag
			WHERE tenant_id = $1
			GROUP BY election_id, tag
			ORDER BY election_id, tag
		`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var elID uuid.UUID
			var tt domain.TagTurnout
			if err := rows.Scan(&elID, &tt.Tag, &tt.Eligible, &tt.Voted); err != nil {
				return err
			}
			out[elID] = append(out[elID], tt)
		}
		return rows.Err()
	})
	return out, err
}

// PurgeDueElections erases voter email_plain and full_name for certified elections whose retention period elapsed.
func (s *VoterStore) PurgeDueElections(ctx context.Context, now time.Time) (int, error) {
	purgedElections := 0
	err := s.pool.WithSystemTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT tenant_id, id
			FROM elections
			WHERE status = 'CERTIFIED'
			  AND pii_purged_at IS NULL
			  AND certified_at IS NOT NULL
			  AND certified_at + (pii_retention_days || ' days')::interval <= $1
		`, now)
		if err != nil {
			return err
		}
		type target struct {
			tenantID   uuid.UUID
			electionID uuid.UUID
		}
		var targets []target
		for rows.Next() {
			var t target
			if err := rows.Scan(&t.tenantID, &t.electionID); err != nil {
				rows.Close()
				return err
			}
			targets = append(targets, t)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		for _, t := range targets {
			if _, err := tx.Exec(ctx, "SELECT set_config('app.current_tenant_id', $1, true)", t.tenantID.String()); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE voters SET email_plain = '', full_name = ''
				WHERE tenant_id = $1 AND election_id = $2
			`, t.tenantID, t.electionID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE elections SET pii_purged_at = $3, updated_at = NOW()
				WHERE tenant_id = $1 AND id = $2
			`, t.tenantID, t.electionID, now); err != nil {
				return err
			}
			purgedElections++
		}
		return nil
	})
	return purgedElections, err
}

// EmailDomain extracts the lowercase domain part of a validated email address.
func EmailDomain(email string) string {
	parts := strings.SplitN(strings.ToLower(strings.TrimSpace(email)), "@", 2)
	if len(parts) != 2 {
		return ""
	}
	return parts[1]
}
