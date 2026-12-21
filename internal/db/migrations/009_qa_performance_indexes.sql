-- 009_qa_performance_indexes.sql
-- Production query-plan indexes and redundant index cleanup identified during Fullstack & System Design QA.

-- Index-only turnout counts per election
CREATE INDEX IF NOT EXISTS idx_voters_tenant_election_issued ON voters (tenant_id, election_id, token_issued);

-- Fast array containment checks for restricted position eligibility and demographic queries
CREATE INDEX IF NOT EXISTS idx_voters_tags_gin ON voters USING GIN (tags);

-- Eliminate tenant-wide scans when listing position keys or tallies for a single election
CREATE INDEX IF NOT EXISTS idx_position_keys_election ON position_keys (tenant_id, election_id);
CREATE INDEX IF NOT EXISTS idx_tallies_election ON tallies (tenant_id, election_id);

-- Fast periodic cleanup sweeps of expired admin sessions
CREATE INDEX IF NOT EXISTS idx_admin_sessions_expires ON admin_sessions (expires_at);

-- Drop duplicate index identically covered by UNIQUE (tenant_id, election_id, email_hash)
DROP INDEX IF EXISTS idx_voters_lookup;
