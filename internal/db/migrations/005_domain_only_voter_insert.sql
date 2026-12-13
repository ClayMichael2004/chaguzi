-- 005_domain_only_voter_insert.sql
-- Permits verified domain voters to be recorded when an election is OPEN with DOMAIN_ONLY eligibility.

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
