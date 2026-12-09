package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/db"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type AuditStore struct {
	pool *db.Pool
}

func NewAuditStore(pool *db.Pool) *AuditStore {
	return &AuditStore{pool: pool}
}

// Append writes a tamper-evident hash-chained audit entry scoped to a tenant.
func (s *AuditStore) Append(
	ctx context.Context,
	tenantID uuid.UUID,
	electionID *uuid.UUID,
	actorID *uuid.UUID,
	actorRole, action string,
	details map[string]any,
) error {
	if details == nil {
		details = map[string]any{}
	}
	detailsJSON, err := json.Marshal(details)
	if err != nil {
		return err
	}

	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		// Serialize audit appends per tenant to prevent chain forks under concurrency.
		if _, err := tx.Exec(ctx, "SELECT id FROM tenants WHERE id = $1 FOR UPDATE", tenantID); err != nil {
			return err
		}

		prevHash := crypto.AuditGenesisHash
		err := tx.QueryRow(ctx, `
			SELECT entry_hash FROM audit_logs WHERE tenant_id = $1 ORDER BY id DESC LIMIT 1
		`, tenantID).Scan(&prevHash)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		now := time.Now().UTC().Truncate(time.Microsecond)
		elecStr := ""
		if electionID != nil {
			elecStr = electionID.String()
		}
		actorStr := ""
		if actorID != nil {
			actorStr = actorID.String()
		}
		entryHash := crypto.ComputeAuditHash(crypto.AuditEntryInput{
			TenantID:   tenantID.String(),
			ElectionID: elecStr,
			ActorID:    actorStr,
			ActorRole:  actorRole,
			Action:     action,
			Details:    string(detailsJSON),
			PrevHash:   prevHash,
			CreatedAt:  now.Format(time.RFC3339Nano),
		})

		_, err = tx.Exec(ctx, `
			INSERT INTO audit_logs (tenant_id, election_id, actor_id, actor_role, action, details, prev_hash, entry_hash, created_at)
			VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9)
		`, tenantID, electionID, actorID, actorRole, action, string(detailsJSON), prevHash, entryHash, now)
		return err
	})
}

func (s *AuditStore) List(ctx context.Context, tenantID uuid.UUID, electionID *uuid.UUID, limit int) ([]domain.AuditLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	var out []domain.AuditLog
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var rows pgx.Rows
		var err error
		if electionID != nil {
			rows, err = tx.Query(ctx, `
				SELECT id, tenant_id, election_id, actor_id, actor_role, action, details::text, prev_hash, entry_hash, created_at
				FROM audit_logs WHERE tenant_id = $1 AND (election_id = $2 OR election_id IS NULL)
				ORDER BY id ASC LIMIT $3
			`, tenantID, *electionID, limit)
		} else {
			rows, err = tx.Query(ctx, `
				SELECT id, tenant_id, election_id, actor_id, actor_role, action, details::text, prev_hash, entry_hash, created_at
				FROM audit_logs WHERE tenant_id = $1
				ORDER BY id ASC LIMIT $2
			`, tenantID, limit)
		}
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a domain.AuditLog
			if err := rows.Scan(&a.ID, &a.TenantID, &a.ElectionID, &a.ActorID, &a.ActorRole, &a.Action, &a.Details, &a.PrevHash, &a.EntryHash, &a.CreatedAt); err != nil {
				return err
			}
			out = append(out, a)
		}
		return rows.Err()
	})
	return out, err
}

// VerifyTenantChain verifies all audit logs of a tenant from genesis to latest.
func (s *AuditStore) VerifyTenantChain(ctx context.Context, tenantID uuid.UUID) (bool, int, error) {
	var logs []domain.AuditLog
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, election_id, actor_id, actor_role, action, details::text, prev_hash, entry_hash, created_at
			FROM audit_logs WHERE tenant_id = $1 ORDER BY id ASC
		`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a domain.AuditLog
			if err := rows.Scan(&a.ID, &a.TenantID, &a.ElectionID, &a.ActorID, &a.ActorRole, &a.Action, &a.Details, &a.PrevHash, &a.EntryHash, &a.CreatedAt); err != nil {
				return err
			}
			logs = append(logs, a)
		}
		return rows.Err()
	})
	if err != nil {
		return false, 0, err
	}
	if len(logs) == 0 {
		return true, 0, nil
	}

	inputs := make([]crypto.AuditEntryInput, len(logs))
	hashes := make([]string, len(logs))
	for i, l := range logs {
		elecStr := ""
		if l.ElectionID != nil {
			elecStr = l.ElectionID.String()
		}
		actorStr := ""
		if l.ActorID != nil {
			actorStr = l.ActorID.String()
		}
		// Normalize JSON spacing via map round-trip or use stored canonical details if needed:
		var m map[string]any
		canonDetails := l.Details
		if json.Unmarshal([]byte(l.Details), &m) == nil {
			if b, err := json.Marshal(m); err == nil {
				canonDetails = string(b)
			}
		}
		inputs[i] = crypto.AuditEntryInput{
			TenantID:   l.TenantID.String(),
			ElectionID: elecStr,
			ActorID:    actorStr,
			ActorRole:  l.ActorRole,
			Action:     l.Action,
			Details:    canonDetails,
			PrevHash:   l.PrevHash,
			CreatedAt:  l.CreatedAt.UTC().Format(time.RFC3339Nano),
		}
		hashes[i] = l.EntryHash
	}
	ok, _ := crypto.VerifyAuditChain(inputs, hashes)
	return ok, len(logs), nil
}
