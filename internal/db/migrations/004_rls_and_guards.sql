-- 004_rls_and_guards.sql
-- Row-Level Security (RLS), election lifecycle immutability triggers, and append-only protections.

CREATE OR REPLACE FUNCTION chaguzi_tenant_matches(row_tenant_id UUID) RETURNS BOOLEAN AS $$
BEGIN
    IF current_setting('app.bypass_rls', true) = 'on' THEN
        RETURN TRUE;
    END IF;
    RETURN NULLIF(current_setting('app.current_tenant_id', true), '')::uuid = row_tenant_id;
EXCEPTION WHEN OTHERS THEN
    RETURN FALSE;
END;
$$ LANGUAGE plpgsql STABLE;

-- Enable & force RLS on all tenant-owned tables
DO $$
DECLARE
    tbl TEXT;
BEGIN
    FOREACH tbl IN ARRAY ARRAY[
        'org_users', 'org_invitations', 'admin_sessions',
        'elections', 'categories', 'positions', 'candidates',
        'voters', 'voter_token_issuances', 'election_keys',
        'position_keys', 'ballots', 'tallies', 'certified_manifests',
        'audit_logs'
    ]
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', tbl);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', tbl);
        EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I', tbl);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I USING (chaguzi_tenant_matches(tenant_id)) WITH CHECK (chaguzi_tenant_matches(tenant_id))',
            tbl
        );
    END LOOP;
END $$;

-- Guard 1: Ballots and Audit Logs are strictly append-only (no UPDATE or DELETE allowed)
CREATE OR REPLACE FUNCTION chaguzi_block_mutation() RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'Table % is append-only; % operations are prohibited by electoral policy', TG_TABLE_NAME, TG_OP;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_ballots_no_update_delete ON ballots;
CREATE TRIGGER trg_ballots_no_update_delete
BEFORE UPDATE OR DELETE ON ballots
FOR EACH ROW EXECUTE FUNCTION chaguzi_block_mutation();

DROP TRIGGER IF EXISTS trg_audit_logs_no_update_delete ON audit_logs;
CREATE TRIGGER trg_audit_logs_no_update_delete
BEFORE UPDATE OR DELETE ON audit_logs
FOR EACH ROW EXECUTE FUNCTION chaguzi_block_mutation();

-- Guard 2: Ballot configuration (categories, positions, candidates) is immutable once election leaves DRAFT
CREATE OR REPLACE FUNCTION chaguzi_enforce_draft_config() RETURNS TRIGGER AS $$
DECLARE
    v_tenant UUID;
    v_election UUID;
    v_status TEXT;
BEGIN
    IF TG_OP = 'DELETE' THEN
        v_tenant := OLD.tenant_id;
        v_election := OLD.election_id;
    ELSE
        v_tenant := NEW.tenant_id;
        v_election := NEW.election_id;
    END IF;

    SELECT status INTO v_status
    FROM elections
    WHERE tenant_id = v_tenant AND id = v_election;

    IF v_status IS DISTINCT FROM 'DRAFT' THEN
        RAISE EXCEPTION 'Election configuration is locked (status=%); modifications are only permitted in DRAFT', v_status;
    END IF;

    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_categories_draft_only ON categories;
CREATE TRIGGER trg_categories_draft_only
BEFORE INSERT OR UPDATE OR DELETE ON categories
FOR EACH ROW EXECUTE FUNCTION chaguzi_enforce_draft_config();

DROP TRIGGER IF EXISTS trg_positions_draft_only ON positions;
CREATE TRIGGER trg_positions_draft_only
BEFORE INSERT OR UPDATE OR DELETE ON positions
FOR EACH ROW EXECUTE FUNCTION chaguzi_enforce_draft_config();

DROP TRIGGER IF EXISTS trg_candidates_draft_only ON candidates;
CREATE TRIGGER trg_candidates_draft_only
BEFORE INSERT OR UPDATE OR DELETE ON candidates
FOR EACH ROW EXECUTE FUNCTION chaguzi_enforce_draft_config();

-- Guard 3: Voter roll additions/deletions only in DRAFT; once LOCKED/OPEN only token_issued or PII purge updates allowed
CREATE OR REPLACE FUNCTION chaguzi_enforce_voter_roll_policy() RETURNS TRIGGER AS $$
DECLARE
    v_status TEXT;
BEGIN
    IF TG_OP = 'DELETE' THEN
        SELECT status INTO v_status FROM elections WHERE tenant_id = OLD.tenant_id AND id = OLD.election_id;
        IF v_status IS DISTINCT FROM 'DRAFT' THEN
            RAISE EXCEPTION 'Cannot delete voters after election leaves DRAFT (status=%)', v_status;
        END IF;
        RETURN OLD;
    END IF;

    SELECT status INTO v_status FROM elections WHERE tenant_id = NEW.tenant_id AND id = NEW.election_id;

    IF TG_OP = 'INSERT' THEN
        IF v_status IS DISTINCT FROM 'DRAFT' THEN
            RAISE EXCEPTION 'Cannot add voters after election leaves DRAFT (status=%)', v_status;
        END IF;
        RETURN NEW;
    END IF;

    -- TG_OP = 'UPDATE'
    IF v_status = 'DRAFT' THEN
        RETURN NEW;
    END IF;

    -- During OPEN, only false -> true transition on token_issued is permitted
    IF v_status = 'OPEN' THEN
        IF OLD.email_hash IS DISTINCT FROM NEW.email_hash
           OR OLD.tags IS DISTINCT FROM NEW.tags
           OR (OLD.token_issued = TRUE AND NEW.token_issued = FALSE) THEN
            RAISE EXCEPTION 'Voter identity/eligibility cannot be altered during OPEN election';
        END IF;
        RETURN NEW;
    END IF;

    -- During CERTIFIED / ARCHIVED, only PII erasure (clearing email_plain and full_name) is permitted
    IF v_status IN ('CERTIFIED', 'ARCHIVED') THEN
        IF OLD.email_hash IS DISTINCT FROM NEW.email_hash
           OR OLD.token_issued IS DISTINCT FROM NEW.token_issued
           OR NEW.email_plain <> ''
           OR NEW.full_name <> '' THEN
            RAISE EXCEPTION 'Only PII purge updates are allowed after certification';
        END IF;
        RETURN NEW;
    END IF;

    RAISE EXCEPTION 'Voter roll updates are not permitted in status %', v_status;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_voters_policy ON voters;
CREATE TRIGGER trg_voters_policy
BEFORE INSERT OR UPDATE OR DELETE ON voters
FOR EACH ROW EXECUTE FUNCTION chaguzi_enforce_voter_roll_policy();

-- Guard 4: Election status transitions must strictly move forward
CREATE OR REPLACE FUNCTION chaguzi_enforce_election_transitions() RETURNS TRIGGER AS $$
BEGIN
    IF OLD.status IS NOT DISTINCT FROM NEW.status THEN
        RETURN NEW;
    END IF;

    IF (OLD.status = 'DRAFT' AND NEW.status = 'LOCKED')
       OR (OLD.status = 'LOCKED' AND NEW.status = 'OPEN')
       OR (OLD.status = 'OPEN' AND NEW.status = 'CLOSED')
       OR (OLD.status = 'CLOSED' AND NEW.status = 'CERTIFIED')
       OR (OLD.status = 'CERTIFIED' AND NEW.status = 'ARCHIVED') THEN
        RETURN NEW;
    END IF;

    RAISE EXCEPTION 'Invalid election status transition from % to %', OLD.status, NEW.status;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_elections_lifecycle ON elections;
CREATE TRIGGER trg_elections_lifecycle
BEFORE UPDATE ON elections
FOR EACH ROW EXECUTE FUNCTION chaguzi_enforce_election_transitions();
