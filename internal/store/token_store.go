package store

import (
	"context"
	"errors"

	"github.com/ClayMichael2004/chaguzi/internal/db"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type BlindIssueRequest struct {
	PositionID     uuid.UUID
	BlindedMsg     []byte
	BlindedMsgHash string
}

type BlindIssueResult struct {
	PositionID     uuid.UUID
	BlindSignature []byte
}

type TokenStore struct {
	pool *db.Pool
}

func NewTokenStore(pool *db.Pool) *TokenStore {
	return &TokenStore{pool: pool}
}

func (s *TokenStore) SaveElectionKeys(ctx context.Context, tenantID, electionID uuid.UUID, pubB64 string, privEnc []byte, k, n int) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO election_keys (tenant_id, election_id, public_key_b64, private_key_enc, threshold_k, threshold_n)
			VALUES ($1, $2, $3, $4, $5, $6)
		`, tenantID, electionID, pubB64, privEnc, k, n)
		return err
	})
}

func (s *TokenStore) GetElectionKeys(ctx context.Context, tenantID, electionID uuid.UUID) (pubB64 string, privEnc []byte, err error) {
	err = s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT public_key_b64, private_key_enc
			FROM election_keys WHERE tenant_id = $1 AND election_id = $2
		`, tenantID, electionID).Scan(&pubB64, &privEnc)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, ErrNotFound
	}
	return pubB64, privEnc, err
}

func (s *TokenStore) SavePositionKey(ctx context.Context, key domain.PositionKey) error {
	return s.pool.WithTenantTx(ctx, key.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO position_keys (tenant_id, election_id, position_id, rsa_public_der, rsa_private_enc)
			VALUES ($1, $2, $3, $4, $5)
		`, key.TenantID, key.ElectionID, key.PositionID, key.RSAPublicDER, key.RSAPrivateEnc)
		return err
	})
}

func (s *TokenStore) ListPositionKeys(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.PositionKey, error) {
	var out []domain.PositionKey
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT tenant_id, election_id, position_id, rsa_public_der, rsa_private_enc, destroyed_at
			FROM position_keys WHERE tenant_id = $1 AND election_id = $2
		`, tenantID, electionID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k domain.PositionKey
			if err := rows.Scan(&k.TenantID, &k.ElectionID, &k.PositionID, &k.RSAPublicDER, &k.RSAPrivateEnc, &k.DestroyedAt); err != nil {
				return err
			}
			out = append(out, k)
		}
		return rows.Err()
	})
	return out, err
}

func (s *TokenStore) GetPositionKey(ctx context.Context, tenantID, electionID, positionID uuid.UUID) (domain.PositionKey, error) {
	var k domain.PositionKey
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT tenant_id, election_id, position_id, rsa_public_der, rsa_private_enc, destroyed_at
			FROM position_keys WHERE tenant_id = $1 AND election_id = $2 AND position_id = $3
		`, tenantID, electionID, positionID).Scan(&k.TenantID, &k.ElectionID, &k.PositionID, &k.RSAPublicDER, &k.RSAPrivateEnc, &k.DestroyedAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return k, ErrNotFound
	}
	return k, err
}

// IssueTokensIdempotent atomically marks voter.token_issued = true and signs blinded messages,
// or returns previously signed outputs if the voter retries with the exact same blinded_msg_hash.
func (s *TokenStore) IssueTokensIdempotent(
	ctx context.Context,
	tenantID, electionID, voterID uuid.UUID,
	reqs []BlindIssueRequest,
	signFn func(positionID uuid.UUID, blindedMsg []byte) ([]byte, error),
) ([]BlindIssueResult, error) {
	var results []BlindIssueResult

	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var alreadyIssued bool
		err := tx.QueryRow(ctx, `
			SELECT token_issued FROM voters
			WHERE tenant_id = $1 AND election_id = $2 AND id = $3
			FOR UPDATE
		`, tenantID, electionID, voterID).Scan(&alreadyIssued)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}

		if alreadyIssued {
			// Idempotent retry check: load all existing issuances in a single query
			// and verify every requested position matches the exact previously blinded_msg_hash.
			type existingIssuance struct {
				hash string
				sig  []byte
			}
			rows, err := tx.Query(ctx, `
				SELECT position_id, blinded_msg_hash, blind_signature
				FROM voter_token_issuances
				WHERE tenant_id = $1 AND election_id = $2 AND voter_id = $3
			`, tenantID, electionID, voterID)
			if err != nil {
				return err
			}
			existing := make(map[uuid.UUID]existingIssuance, len(reqs))
			for rows.Next() {
				var posID uuid.UUID
				var item existingIssuance
				if err := rows.Scan(&posID, &item.hash, &item.sig); err != nil {
					rows.Close()
					return err
				}
				existing[posID] = item
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			results = make([]BlindIssueResult, 0, len(reqs))
			for _, req := range reqs {
				item, ok := existing[req.PositionID]
				if !ok || item.hash != req.BlindedMsgHash {
					return errors.New("ballot tokens have already been issued for this voter")
				}
				results = append(results, BlindIssueResult{
					PositionID:     req.PositionID,
					BlindSignature: item.sig,
				})
			}
			return nil
		}

		if _, err := tx.Exec(ctx, `
			UPDATE voters SET token_issued = TRUE
			WHERE tenant_id = $1 AND election_id = $2 AND id = $3 AND token_issued = FALSE
		`, tenantID, electionID, voterID); err != nil {
			return err
		}

		results = make([]BlindIssueResult, 0, len(reqs))
		batch := &pgx.Batch{}
		for _, req := range reqs {
			sig, err := signFn(req.PositionID, req.BlindedMsg)
			if err != nil {
				return err
			}
			batch.Queue(`
				INSERT INTO voter_token_issuances (tenant_id, election_id, voter_id, position_id, blinded_msg_hash, blind_signature)
				VALUES ($1, $2, $3, $4, $5, $6)
			`, tenantID, electionID, voterID, req.PositionID, req.BlindedMsgHash, sig)
			results = append(results, BlindIssueResult{
				PositionID:     req.PositionID,
				BlindSignature: sig,
			})
		}
		br := tx.SendBatch(ctx, batch)
		for range reqs {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return err
			}
		}
		return br.Close()
	})
	return results, err
}

// DestroyPositionSigningKeys wipes all private RSA blind-signing keys on poll close.
func (s *TokenStore) DestroyPositionSigningKeys(ctx context.Context, tenantID, electionID uuid.UUID) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE position_keys
			SET rsa_private_enc = NULL, destroyed_at = NOW()
			WHERE tenant_id = $1 AND election_id = $2 AND rsa_private_enc IS NOT NULL
		`, tenantID, electionID)
		return err
	})
}
