-- 002_elections_ballot.sql
-- Elections, free-form categories & positions, candidates, voter roll, and blind token issuance tracking.

CREATE TABLE IF NOT EXISTS elections (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    slug TEXT NOT NULL CHECK (slug ~ '^[a-z0-9][a-z0-9-]{1,60}[a-z0-9]$'),
    title TEXT NOT NULL CHECK (char_length(title) BETWEEN 3 AND 160),
    description TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT', 'LOCKED', 'OPEN', 'CLOSED', 'CERTIFIED', 'ARCHIVED')),
    eligibility_mode TEXT NOT NULL DEFAULT 'ROLL_ONLY' CHECK (eligibility_mode IN ('ROLL_ONLY', 'DOMAIN_ONLY', 'HYBRID')),
    is_sandbox BOOLEAN NOT NULL DEFAULT FALSE,
    voter_roll_hash TEXT NOT NULL DEFAULT '',
    pii_retention_days INTEGER NOT NULL DEFAULT 30 CHECK (pii_retention_days BETWEEN 1 AND 3650),
    pii_purged_at TIMESTAMPTZ,
    starts_at TIMESTAMPTZ,
    ends_at TIMESTAMPTZ,
    locked_at TIMESTAMPTZ,
    opened_at TIMESTAMPTZ,
    closed_at TIMESTAMPTZ,
    certified_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, slug)
);

CREATE TABLE IF NOT EXISTS categories (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    election_id UUID NOT NULL,
    name TEXT NOT NULL CHECK (char_length(name) BETWEEN 2 AND 120),
    description TEXT NOT NULL DEFAULT '',
    display_order INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, election_id, name),
    FOREIGN KEY (tenant_id, election_id) REFERENCES elections(tenant_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS positions (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    election_id UUID NOT NULL,
    category_id UUID NOT NULL,
    title TEXT NOT NULL CHECK (char_length(title) BETWEEN 2 AND 120),
    description TEXT NOT NULL DEFAULT '',
    max_selections INTEGER NOT NULL DEFAULT 1 CHECK (max_selections BETWEEN 1 AND 10),
    allow_abstain BOOLEAN NOT NULL DEFAULT TRUE,
    randomize_order BOOLEAN NOT NULL DEFAULT TRUE,
    required_tags TEXT[] NOT NULL DEFAULT '{}',
    display_order INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, election_id, title),
    FOREIGN KEY (tenant_id, election_id) REFERENCES elections(tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, category_id) REFERENCES categories(tenant_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS candidates (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    election_id UUID NOT NULL,
    position_id UUID NOT NULL,
    full_name TEXT NOT NULL CHECK (char_length(full_name) BETWEEN 2 AND 120),
    department TEXT NOT NULL DEFAULT '',
    motto TEXT NOT NULL DEFAULT '',
    photo_key TEXT NOT NULL DEFAULT '',
    display_order INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, election_id) REFERENCES elections(tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, position_id) REFERENCES positions(tenant_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS voters (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    election_id UUID NOT NULL,
    email_hash TEXT NOT NULL,
    email_plain TEXT NOT NULL DEFAULT '',
    full_name TEXT NOT NULL DEFAULT '',
    tags TEXT[] NOT NULL DEFAULT '{}',
    token_issued BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, election_id, email_hash),
    FOREIGN KEY (tenant_id, election_id) REFERENCES elections(tenant_id, id) ON DELETE CASCADE
);

-- Stores idempotent blind-signature outputs keyed by voter and blinded message hash
-- so a network drop during /issue-tokens can safely retry without leaking the unblinded token.
CREATE TABLE IF NOT EXISTS voter_token_issuances (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    election_id UUID NOT NULL,
    voter_id UUID NOT NULL,
    position_id UUID NOT NULL,
    blinded_msg_hash TEXT NOT NULL,
    blind_signature BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, election_id, voter_id, position_id),
    FOREIGN KEY (tenant_id, election_id) REFERENCES elections(tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, voter_id) REFERENCES voters(tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, position_id) REFERENCES positions(tenant_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_elections_tenant_status ON elections (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_candidates_position ON candidates (tenant_id, position_id);
CREATE INDEX IF NOT EXISTS idx_voters_lookup ON voters (tenant_id, election_id, email_hash);
