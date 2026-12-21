package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/db"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var ErrNotFound = errors.New("record not found")

type TenantStore struct {
	pool *db.Pool
}

func NewTenantStore(pool *db.Pool) *TenantStore {
	return &TenantStore{pool: pool}
}

func (s *TenantStore) CreateOrganizationWithOwner(
	ctx context.Context,
	slug, name, allowedDomain string,
	ownerName, ownerEmail, passwordHash string,
) (domain.Tenant, domain.OrgUser, error) {
	var tenant domain.Tenant
	var user domain.OrgUser

	err := s.pool.WithSystemTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			INSERT INTO tenants (slug, name, allowed_email_domain)
			VALUES ($1, $2, $3)
			RETURNING id, slug, name, allowed_email_domain, logo_key, created_at, updated_at
		`, strings.ToLower(strings.TrimSpace(slug)), strings.TrimSpace(name), strings.ToLower(strings.TrimSpace(allowedDomain))).
			Scan(&tenant.ID, &tenant.Slug, &tenant.Name, &tenant.AllowedEmailDomain, &tenant.LogoKey, &tenant.CreatedAt, &tenant.UpdatedAt)
		if err != nil {
			return fmt.Errorf("insert tenant: %w", err)
		}

		if _, err := tx.Exec(ctx, "SELECT set_config('app.current_tenant_id', $1, true)", tenant.ID.String()); err != nil {
			return err
		}

		err = tx.QueryRow(ctx, `
			INSERT INTO org_users (tenant_id, full_name, email, password_hash, role)
			VALUES ($1, $2, $3, $4, 'owner')
			RETURNING id, tenant_id, full_name, email, password_hash, role, avatar_key, is_active, created_at, updated_at
		`, tenant.ID, strings.TrimSpace(ownerName), strings.ToLower(strings.TrimSpace(ownerEmail)), passwordHash).
			Scan(&user.ID, &user.TenantID, &user.FullName, &user.Email, &user.PasswordHash, &user.Role, &user.AvatarKey, &user.IsActive, &user.CreatedAt, &user.UpdatedAt)
		if err != nil {
			return fmt.Errorf("insert owner user: %w", err)
		}
		return nil
	})
	return tenant, user, err
}

func (s *TenantStore) GetTenantBySlug(ctx context.Context, slug string) (domain.Tenant, error) {
	var t domain.Tenant
	err := s.pool.WithSystemTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, slug, name, allowed_email_domain, logo_key, created_at, updated_at
			FROM tenants WHERE slug = $1
		`, strings.ToLower(strings.TrimSpace(slug))).
			Scan(&t.ID, &t.Slug, &t.Name, &t.AllowedEmailDomain, &t.LogoKey, &t.CreatedAt, &t.UpdatedAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func (s *TenantStore) GetTenantByID(ctx context.Context, id uuid.UUID) (domain.Tenant, error) {
	var t domain.Tenant
	err := s.pool.WithSystemTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, slug, name, allowed_email_domain, logo_key, created_at, updated_at
			FROM tenants WHERE id = $1
		`, id).
			Scan(&t.ID, &t.Slug, &t.Name, &t.AllowedEmailDomain, &t.LogoKey, &t.CreatedAt, &t.UpdatedAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func (s *TenantStore) UpdateTenantSettings(ctx context.Context, tenantID uuid.UUID, name, allowedDomain, logoKey string) error {
	return s.pool.WithSystemTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE tenants
			SET name = $2,
			    allowed_email_domain = $3,
			    logo_key = CASE WHEN $4 <> '' THEN $4 ELSE logo_key END,
			    updated_at = NOW()
			WHERE id = $1
		`, tenantID, strings.TrimSpace(name), strings.ToLower(strings.TrimSpace(allowedDomain)), logoKey)
		return err
	})
}

func (s *TenantStore) GetUserByEmail(ctx context.Context, tenantID uuid.UUID, email string) (domain.OrgUser, error) {
	var u domain.OrgUser
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, tenant_id, full_name, email, password_hash, role, avatar_key, is_active, created_at, updated_at
			FROM org_users WHERE tenant_id = $1 AND lower(email) = $2
		`, tenantID, strings.ToLower(strings.TrimSpace(email))).
			Scan(&u.ID, &u.TenantID, &u.FullName, &u.Email, &u.PasswordHash, &u.Role, &u.AvatarKey, &u.IsActive, &u.CreatedAt, &u.UpdatedAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

func (s *TenantStore) GetUserByID(ctx context.Context, tenantID, userID uuid.UUID) (domain.OrgUser, error) {
	var u domain.OrgUser
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, tenant_id, full_name, email, password_hash, role, avatar_key, is_active, created_at, updated_at
			FROM org_users WHERE tenant_id = $1 AND id = $2
		`, tenantID, userID).
			Scan(&u.ID, &u.TenantID, &u.FullName, &u.Email, &u.PasswordHash, &u.Role, &u.AvatarKey, &u.IsActive, &u.CreatedAt, &u.UpdatedAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

func (s *TenantStore) ListUsers(ctx context.Context, tenantID uuid.UUID) ([]domain.OrgUser, error) {
	var out []domain.OrgUser
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, full_name, email, password_hash, role, avatar_key, is_active, created_at, updated_at
			FROM org_users WHERE tenant_id = $1 ORDER BY created_at ASC
		`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var u domain.OrgUser
			if err := rows.Scan(&u.ID, &u.TenantID, &u.FullName, &u.Email, &u.PasswordHash, &u.Role, &u.AvatarKey, &u.IsActive, &u.CreatedAt, &u.UpdatedAt); err != nil {
				return err
			}
			out = append(out, u)
		}
		return rows.Err()
	})
	return out, err
}

func (s *TenantStore) UpdateUserProfile(ctx context.Context, tenantID, userID uuid.UUID, fullName, email, avatarKey, passwordHash string) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE org_users
			SET full_name = $3,
			    email = $4,
			    avatar_key = CASE WHEN $5 <> '' THEN $5 ELSE avatar_key END,
			    password_hash = CASE WHEN $6 <> '' THEN $6 ELSE password_hash END,
			    updated_at = NOW()
			WHERE tenant_id = $1 AND id = $2
		`, tenantID, userID, strings.TrimSpace(fullName), strings.ToLower(strings.TrimSpace(email)), avatarKey, passwordHash)
		return err
	})
}

func (s *TenantStore) UpdateUserPassword(ctx context.Context, tenantID, userID uuid.UUID, passwordHash string) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE org_users SET password_hash = $3, updated_at = NOW()
			WHERE tenant_id = $1 AND id = $2
		`, tenantID, userID, passwordHash)
		return err
	})
}

func (s *TenantStore) CreateInvitation(ctx context.Context, tenantID uuid.UUID, email string, role domain.OrgRole, tokenHash string, expiresAt time.Time) (domain.OrgInvitation, error) {
	var inv domain.OrgInvitation
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			INSERT INTO org_invitations (tenant_id, email, role, token_hash, expires_at)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id, tenant_id, email, role, token_hash, expires_at, accepted_at, created_at
		`, tenantID, strings.ToLower(strings.TrimSpace(email)), string(role), tokenHash, expiresAt).
			Scan(&inv.ID, &inv.TenantID, &inv.Email, &inv.Role, &inv.TokenHash, &inv.ExpiresAt, &inv.AcceptedAt, &inv.CreatedAt)
	})
	return inv, err
}

func (s *TenantStore) AcceptInvitation(ctx context.Context, tenantID uuid.UUID, tokenHash, fullName, passwordHash string) (domain.OrgUser, error) {
	var u domain.OrgUser
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var inv domain.OrgInvitation
		err := tx.QueryRow(ctx, `
			SELECT id, tenant_id, email, role, token_hash, expires_at, accepted_at, created_at
			FROM org_invitations
			WHERE tenant_id = $1 AND token_hash = $2
			FOR UPDATE
		`, tenantID, tokenHash).
			Scan(&inv.ID, &inv.TenantID, &inv.Email, &inv.Role, &inv.TokenHash, &inv.ExpiresAt, &inv.AcceptedAt, &inv.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if inv.AcceptedAt != nil || time.Now().After(inv.ExpiresAt) {
			return errors.New("invitation expired or already accepted")
		}

		err = tx.QueryRow(ctx, `
			INSERT INTO org_users (tenant_id, full_name, email, password_hash, role)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id, tenant_id, full_name, email, password_hash, role, avatar_key, is_active, created_at, updated_at
		`, tenantID, strings.TrimSpace(fullName), inv.Email, passwordHash, string(inv.Role)).
			Scan(&u.ID, &u.TenantID, &u.FullName, &u.Email, &u.PasswordHash, &u.Role, &u.AvatarKey, &u.IsActive, &u.CreatedAt, &u.UpdatedAt)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE org_invitations SET accepted_at = NOW() WHERE tenant_id = $1 AND id = $2`, tenantID, inv.ID)
		return err
	})
	return u, err
}

func (s *TenantStore) UpdateUserRole(ctx context.Context, tenantID, userID uuid.UUID, role domain.OrgRole, active bool) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE org_users SET role = $3, is_active = $4, updated_at = NOW()
			WHERE tenant_id = $1 AND id = $2
		`, tenantID, userID, string(role), active)
		return err
	})
}

func (s *TenantStore) CreateAdminSession(ctx context.Context, tenantID, userID uuid.UUID, tokenHash string, expiresAt time.Time) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO admin_sessions (tenant_id, user_id, token_hash, expires_at)
			VALUES ($1, $2, $3, $4)
		`, tenantID, userID, tokenHash, expiresAt)
		return err
	})
}

func (s *TenantStore) GetAdminSession(ctx context.Context, tenantID uuid.UUID, tokenHash string) (domain.AdminSession, error) {
	var sess domain.AdminSession
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, tenant_id, user_id, token_hash, expires_at, created_at
			FROM admin_sessions
			WHERE tenant_id = $1 AND token_hash = $2 AND expires_at > NOW()
		`, tenantID, tokenHash).
			Scan(&sess.ID, &sess.TenantID, &sess.UserID, &sess.TokenHash, &sess.ExpiresAt, &sess.CreatedAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return sess, ErrNotFound
	}
	return sess, err
}

// GetAdminSessionWithUser fetches both the active admin session and the linked organization user
// in a single tenant-scoped JOIN query, cutting admin authentication round-trips in half.
func (s *TenantStore) GetAdminSessionWithUser(ctx context.Context, tenantID uuid.UUID, tokenHash string) (domain.AdminSession, domain.OrgUser, error) {
	var sess domain.AdminSession
	var u domain.OrgUser
	err := s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT s.id, s.tenant_id, s.user_id, s.token_hash, s.expires_at, s.created_at,
			       u.id, u.tenant_id, u.full_name, u.email, u.password_hash, u.role, u.avatar_key, u.is_active, u.created_at, u.updated_at
			FROM admin_sessions s
			INNER JOIN org_users u ON u.tenant_id = s.tenant_id AND u.id = s.user_id
			WHERE s.tenant_id = $1 AND s.token_hash = $2 AND s.expires_at > NOW()
		`, tenantID, tokenHash).
			Scan(
				&sess.ID, &sess.TenantID, &sess.UserID, &sess.TokenHash, &sess.ExpiresAt, &sess.CreatedAt,
				&u.ID, &u.TenantID, &u.FullName, &u.Email, &u.PasswordHash, &u.Role, &u.AvatarKey, &u.IsActive, &u.CreatedAt, &u.UpdatedAt,
			)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return sess, u, ErrNotFound
	}
	return sess, u, err
}

func (s *TenantStore) DeleteAdminSession(ctx context.Context, tenantID uuid.UUID, tokenHash string) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE tenant_id = $1 AND token_hash = $2`, tenantID, tokenHash)
		return err
	})
}

// DeleteUserSessions revokes all active sessions for a specific user (e.g. password reset or deactivation).
func (s *TenantStore) DeleteUserSessions(ctx context.Context, tenantID, userID uuid.UUID) error {
	return s.pool.WithTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE tenant_id = $1 AND user_id = $2`, tenantID, userID)
		return err
	})
}

// CleanupExpiredSessions deletes expired admin sessions across all tenants during periodic maintenance.
func (s *TenantStore) CleanupExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	var deleted int64
	err := s.pool.WithSystemTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE expires_at <= $1`, now)
		if err != nil {
			return err
		}
		deleted = tag.RowsAffected()
		return nil
	})
	return deleted, err
}
