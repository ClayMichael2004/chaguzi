package store

import (
	"context"
	"errors"
	"strings"

	"github.com/ClayMichael2004/chaguzi/internal/db"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type BallotConfigStore struct {
	pool *db.Pool
}

func NewBallotConfigStore(pool *db.Pool) *BallotConfigStore {
	return &BallotConfigStore{pool: pool}
}

func (s *BallotConfigStore) CreateCategory(ctx context.Context, tenantID, electionID uuid.UUID, name, description string, displayOrder int) (domain.Category, error) {
	var c domain.Category
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			INSERT INTO categories (tenant_id, election_id, name, description, display_order)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id, tenant_id, election_id, name, description, display_order, created_at
		`, tenantID, electionID, strings.TrimSpace(name), strings.TrimSpace(description), displayOrder).
			Scan(&c.ID, &c.TenantID, &c.ElectionID, &c.Name, &c.Description, &c.DisplayOrder, &c.CreatedAt)
	})
	return c, err
}

func (s *BallotConfigStore) UpdateCategory(ctx context.Context, tenantID, categoryID uuid.UUID, name, description string) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE categories SET name = $3, description = $4
			WHERE tenant_id = $1 AND id = $2
		`, tenantID, categoryID, strings.TrimSpace(name), strings.TrimSpace(description))
		return err
	})
}

func (s *BallotConfigStore) DeleteCategory(ctx context.Context, tenantID, categoryID uuid.UUID) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM categories WHERE tenant_id = $1 AND id = $2`, tenantID, categoryID)
		return err
	})
}

func (s *BallotConfigStore) ListCategories(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Category, error) {
	var out []domain.Category
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, election_id, name, description, display_order, created_at
			FROM categories WHERE tenant_id = $1 AND election_id = $2
			ORDER BY display_order ASC, created_at ASC
		`, tenantID, electionID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c domain.Category
			if err := rows.Scan(&c.ID, &c.TenantID, &c.ElectionID, &c.Name, &c.Description, &c.DisplayOrder, &c.CreatedAt); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

func (s *BallotConfigStore) CreatePosition(
	ctx context.Context,
	tenantID, electionID, categoryID uuid.UUID,
	title, description string,
	maxSelections int,
	allowAbstain, randomizeOrder bool,
	requiredTags []string,
	displayOrder int,
) (domain.Position, error) {
	if maxSelections < 1 {
		maxSelections = 1
	}
	if requiredTags == nil {
		requiredTags = []string{}
	}
	var p domain.Position
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			INSERT INTO positions (tenant_id, election_id, category_id, title, description, max_selections, allow_abstain, randomize_order, required_tags, display_order)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			RETURNING id, tenant_id, election_id, category_id, title, description, max_selections, allow_abstain, randomize_order, required_tags, display_order, created_at
		`, tenantID, electionID, categoryID, strings.TrimSpace(title), strings.TrimSpace(description), maxSelections, allowAbstain, randomizeOrder, requiredTags, displayOrder).
			Scan(&p.ID, &p.TenantID, &p.ElectionID, &p.CategoryID, &p.Title, &p.Description, &p.MaxSelections, &p.AllowAbstain, &p.RandomizeOrder, &p.RequiredTags, &p.DisplayOrder, &p.CreatedAt)
	})
	return p, err
}

func (s *BallotConfigStore) DeletePosition(ctx context.Context, tenantID, positionID uuid.UUID) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM positions WHERE tenant_id = $1 AND id = $2`, tenantID, positionID)
		return err
	})
}

func (s *BallotConfigStore) ListPositions(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Position, error) {
	var out []domain.Position
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT p.id, p.tenant_id, p.election_id, p.category_id, c.name, p.title, p.description, p.max_selections, p.allow_abstain, p.randomize_order, p.required_tags, p.display_order, p.created_at
			FROM positions p
			JOIN categories c ON c.tenant_id = p.tenant_id AND c.id = p.category_id
			WHERE p.tenant_id = $1 AND p.election_id = $2
			ORDER BY c.display_order ASC, p.display_order ASC, p.created_at ASC
		`, tenantID, electionID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p domain.Position
			if err := rows.Scan(&p.ID, &p.TenantID, &p.ElectionID, &p.CategoryID, &p.CategoryName, &p.Title, &p.Description, &p.MaxSelections, &p.AllowAbstain, &p.RandomizeOrder, &p.RequiredTags, &p.DisplayOrder, &p.CreatedAt); err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, err
}

func (s *BallotConfigStore) CreateCandidate(
	ctx context.Context,
	tenantID, electionID, positionID uuid.UUID,
	fullName, department, motto, photoKey string,
	displayOrder int,
) (domain.Candidate, error) {
	var c domain.Candidate
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			INSERT INTO candidates (tenant_id, election_id, position_id, full_name, department, motto, photo_key, display_order)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING id, tenant_id, election_id, position_id, full_name, department, motto, photo_key, display_order, created_at
		`, tenantID, electionID, positionID, strings.TrimSpace(fullName), strings.TrimSpace(department), strings.TrimSpace(motto), photoKey, displayOrder).
			Scan(&c.ID, &c.TenantID, &c.ElectionID, &c.PositionID, &c.FullName, &c.Department, &c.Motto, &c.PhotoKey, &c.DisplayOrder, &c.CreatedAt)
	})
	return c, err
}

func (s *BallotConfigStore) DeleteCandidate(ctx context.Context, tenantID, candidateID uuid.UUID) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM candidates WHERE tenant_id = $1 AND id = $2`, tenantID, candidateID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errors.New("candidate not found")
		}
		return nil
	})
}

func (s *BallotConfigStore) ListCandidates(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.Candidate, error) {
	var out []domain.Candidate
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT cand.id, cand.tenant_id, cand.election_id, cand.position_id, pos.title, cand.full_name, cand.department, cand.motto, cand.photo_key, cand.display_order, cand.created_at
			FROM candidates cand
			JOIN positions pos ON pos.tenant_id = cand.tenant_id AND pos.id = cand.position_id
			WHERE cand.tenant_id = $1 AND cand.election_id = $2
			ORDER BY pos.display_order ASC, cand.display_order ASC, cand.created_at ASC
		`, tenantID, electionID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c domain.Candidate
			if err := rows.Scan(&c.ID, &c.TenantID, &c.ElectionID, &c.PositionID, &c.PositionName, &c.FullName, &c.Department, &c.Motto, &c.PhotoKey, &c.DisplayOrder, &c.CreatedAt); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}
