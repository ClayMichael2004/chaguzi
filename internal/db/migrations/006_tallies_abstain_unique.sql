-- 006_tallies_abstain_unique.sql
-- Ensure abstain tally rows (candidate_id IS NULL) are deduplicated on upsert.

DO $$
DECLARE
    constraint_name TEXT;
BEGIN
    SELECT c.conname INTO constraint_name
    FROM pg_constraint c
    JOIN pg_class t ON t.oid = c.conrelid
    WHERE t.relname = 'tallies'
      AND c.contype = 'u'
    LIMIT 1;

    IF constraint_name IS NOT NULL THEN
        EXECUTE format('ALTER TABLE tallies DROP CONSTRAINT %I', constraint_name);
    END IF;
END $$;

ALTER TABLE tallies
    ADD CONSTRAINT uq_tallies_election_position_candidate
    UNIQUE NULLS NOT DISTINCT (tenant_id, election_id, position_id, candidate_id);
