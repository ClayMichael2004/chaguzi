-- 008_security_guards_hardening.sql
-- Hardens database-level immutability invariants required for high-assurance elections:
--   1. Ballots can only be inserted while election status = 'OPEN'.
--   2. Tallies and certified manifests can only be written while election status = 'CLOSED'.
--   3. Destroyed RSA blind-signing private keys can never be restored.
--   4. Voter rows cannot be reparented across tenants or elections.

CREATE OR REPLACE FUNCTION chaguzi_enforce_ballot_insert_open() RETURNS TRIGGER AS $$
DECLARE
    v_status TEXT;
BEGIN
    SELECT status INTO v_status
    FROM elections
    WHERE tenant_id = NEW.tenant_id AND id = NEW.election_id;

    IF v_status IS DISTINCT FROM 'OPEN' THEN
        RAISE EXCEPTION 'Ballots can only be accepted while election is OPEN (status=%)', v_status;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_ballots_open_only ON ballots;
CREATE TRIGGER trg_ballots_open_only
BEFORE INSERT ON ballots
FOR EACH ROW EXECUTE FUNCTION chaguzi_enforce_ballot_insert_open();

CREATE OR REPLACE FUNCTION chaguzi_enforce_closed_only_results() RETURNS TRIGGER AS $$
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

    IF v_status IS DISTINCT FROM 'CLOSED' THEN
        RAISE EXCEPTION 'Table % can only be modified while election is CLOSED (status=%)', TG_TABLE_NAME, v_status;
    END IF;

    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_tallies_closed_only ON tallies;
CREATE TRIGGER trg_tallies_closed_only
BEFORE INSERT OR UPDATE OR DELETE ON tallies
FOR EACH ROW EXECUTE FUNCTION chaguzi_enforce_closed_only_results();

DROP TRIGGER IF EXISTS trg_manifests_closed_only ON certified_manifests;
CREATE TRIGGER trg_manifests_closed_only
BEFORE INSERT OR UPDATE OR DELETE ON certified_manifests
FOR EACH ROW EXECUTE FUNCTION chaguzi_enforce_closed_only_results();

CREATE OR REPLACE FUNCTION chaguzi_block_key_restore() RETURNS TRIGGER AS $$
BEGIN
    IF OLD.destroyed_at IS NOT NULL OR OLD.rsa_private_enc IS NULL THEN
        IF NEW.rsa_private_enc IS NOT NULL OR NEW.destroyed_at IS NULL THEN
            RAISE EXCEPTION 'Destroyed blind-signing private key cannot be restored';
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_position_keys_no_restore ON position_keys;
CREATE TRIGGER trg_position_keys_no_restore
BEFORE UPDATE ON position_keys
FOR EACH ROW EXECUTE FUNCTION chaguzi_block_key_restore();

CREATE OR REPLACE FUNCTION chaguzi_enforce_voter_roll_policy() RETURNS TRIGGER AS $$
DECLARE
    v_status TEXT;
    v_mode TEXT;
BEGIN
    IF TG_OP = 'DELETE' THEN
        SELECT status INTO v_status FROM elections WHERE tenant_id = OLD.tenant_id AND id = OLD.election_id;
        IF v_status IS DISTINCT FROM 'DRAFT' THEN
            RAISE EXCEPTION 'Cannot delete voters after election leaves DRAFT (status=%)', v_status;
        END IF;
        RETURN OLD;
    END IF;

    IF TG_OP = 'UPDATE' AND (OLD.tenant_id IS DISTINCT FROM NEW.tenant_id OR OLD.election_id IS DISTINCT FROM NEW.election_id) THEN
        RAISE EXCEPTION 'Voter records cannot be moved across tenants or elections';
    END IF;

    SELECT status, eligibility_mode INTO v_status, v_mode
    FROM elections WHERE tenant_id = NEW.tenant_id AND id = NEW.election_id;

    IF TG_OP = 'INSERT' THEN
        IF v_status = 'DRAFT' THEN
            RETURN NEW;
        END IF;
        IF v_status = 'OPEN' AND v_mode = 'DOMAIN_ONLY' THEN
            RETURN NEW;
        END IF;
        RAISE EXCEPTION 'Cannot add voters after election leaves DRAFT (status=%, mode=%)', v_status, v_mode;
    END IF;

    IF v_status = 'DRAFT' THEN
        RETURN NEW;
    END IF;

    IF v_status = 'OPEN' THEN
        IF OLD.email_hash IS DISTINCT FROM NEW.email_hash
           OR OLD.tags IS DISTINCT FROM NEW.tags
           OR (OLD.token_issued = TRUE AND NEW.token_issued = FALSE) THEN
            RAISE EXCEPTION 'Voter identity/eligibility cannot be altered during OPEN election';
        END IF;
        RETURN NEW;
    END IF;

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
