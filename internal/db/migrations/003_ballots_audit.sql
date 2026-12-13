-- 003_ballots_audit.sql
-- Anonymous ballot box (zero PII, zero timestamps), cryptographic key vaults, tallies, and audit chain.

CREATE TABLE IF NOT EXISTS election_keys (
    tenant_id UUID NOT NULL,
    election_id UUID NOT NULL,
    public_key_b64 TEXT NOT NULL,
    private_key_enc BYTEA NOT NULL,
    threshold_k INTEGER NOT NULL DEFAULT 1,
    threshold_n INTEGER NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, election_id),
    FOREIGN KEY (tenant_id, election_id) REFERENCES elections(tenant_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS position_keys (
    tenant_id UUID NOT NULL,
    election_id UUID NOT NULL,
    position_id UUID NOT NULL,
    rsa_public_der BYTEA NOT NULL,
    rsa_private_enc BYTEA, -- Set to NULL / wiped when election moves OPEN -> CLOSED
    destroyed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, position_id),
    FOREIGN KEY (tenant_id, election_id) REFERENCES elections(tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, position_id) REFERENCES positions(tenant_id, id) ON DELETE CASCADE
);

-- Deliberately contains NO voter_id, NO email, NO IP, NO user-agent, and NO created_at timestamp
-- to prevent timing correlation attacks.
CREATE TABLE IF NOT EXISTS ballots (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    election_id UUID NOT NULL,
    position_id UUID NOT NULL,
    token_hash TEXT NOT NULL,
    sealed_payload BYTEA NOT NULL,
    UNIQUE (tenant_id, position_id, token_hash),
    FOREIGN KEY (tenant_id, election_id) REFERENCES elections(tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, position_id) REFERENCES positions(tenant_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS tallies (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    election_id UUID NOT NULL,
    position_id UUID NOT NULL,
    candidate_id UUID, -- NULL represents an explicit Abstain vote
    vote_count INTEGER NOT NULL CHECK (vote_count >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, election_id, position_id, candidate_id),
    FOREIGN KEY (tenant_id, election_id) REFERENCES elections(tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, position_id) REFERENCES positions(tenant_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS certified_manifests (
    tenant_id UUID NOT NULL,
    election_id UUID NOT NULL,
    eligible_count INTEGER NOT NULL,
    turnout_count INTEGER NOT NULL,
    ballots_counted INTEGER NOT NULL,
    manifest_hash TEXT NOT NULL,
    pdf_object_key TEXT NOT NULL DEFAULT '',
    certified_by UUID NOT NULL,
    certified_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, election_id),
    FOREIGN KEY (tenant_id, election_id) REFERENCES elections(tenant_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS audit_logs (
    id BIGSERIAL PRIMARY KEY,
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    election_id UUID,
    actor_id UUID,
    actor_role TEXT NOT NULL DEFAULT 'system',
    action TEXT NOT NULL,
    details JSONB NOT NULL DEFAULT '{}'::jsonb,
    prev_hash TEXT NOT NULL,
    entry_hash TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_ballots_election ON ballots (tenant_id, election_id);
CREATE INDEX IF NOT EXISTS idx_audit_logs_tenant_id ON audit_logs (tenant_id, id);
