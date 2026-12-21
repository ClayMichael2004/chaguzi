-- 007_backend_qa_indexes.sql
-- Composite indexes supporting tenant-scoped list, ordering, turnout, and session queries.

CREATE INDEX IF NOT EXISTS idx_voters_tenant_election_created ON voters (tenant_id, election_id, created_at);
CREATE INDEX IF NOT EXISTS idx_categories_tenant_election ON categories (tenant_id, election_id, display_order);
CREATE INDEX IF NOT EXISTS idx_positions_tenant_election ON positions (tenant_id, election_id, display_order);
CREATE INDEX IF NOT EXISTS idx_candidates_tenant_election ON candidates (tenant_id, election_id, display_order);
CREATE INDEX IF NOT EXISTS idx_admin_sessions_tenant_user ON admin_sessions (tenant_id, user_id);
