package db

import (
	"strings"
	"testing"
)

func TestLoadMigrationsOrderAndGuards(t *testing.T) {
	migrations, err := LoadMigrations()
	if err != nil {
		t.Fatalf("LoadMigrations failed: %v", err)
	}
	expected := []string{
		"001_core_tenants.sql",
		"002_elections_ballot.sql",
		"003_ballots_audit.sql",
		"004_rls_and_guards.sql",
		"005_domain_only_voter_insert.sql",
		"006_tallies_abstain_unique.sql",
		"007_backend_qa_indexes.sql",
		"008_security_guards_hardening.sql",
		"009_qa_performance_indexes.sql",
	}
	if len(migrations) != len(expected) {
		t.Fatalf("expected %d migrations, got %d", len(expected), len(migrations))
	}
	for i, name := range expected {
		if migrations[i].Name != name {
			t.Fatalf("migration[%d] = %s, want %s", i, migrations[i].Name, name)
		}
		if strings.TrimSpace(migrations[i].SQL) == "" {
			t.Fatalf("migration %s is empty", name)
		}
	}

	rlsSQL := migrations[3].SQL
	for _, mustHave := range []string{
		"ENABLE ROW LEVEL SECURITY",
		"FORCE ROW LEVEL SECURITY",
		"trg_ballots_no_update_delete",
		"trg_audit_logs_no_update_delete",
		"trg_candidates_draft_only",
		"trg_elections_lifecycle",
	} {
		if !strings.Contains(rlsSQL, mustHave) {
			t.Fatalf("004_rls_and_guards.sql missing %q", mustHave)
		}
	}

	if !strings.Contains(migrations[5].SQL, "UNIQUE NULLS NOT DISTINCT") {
		t.Fatalf("006_tallies_abstain_unique.sql missing UNIQUE NULLS NOT DISTINCT")
	}

	secSQL := migrations[7].SQL
	for _, mustHave := range []string{
		"trg_ballots_open_only",
		"trg_tallies_closed_only",
		"trg_manifests_closed_only",
		"trg_position_keys_no_restore",
	} {
		if !strings.Contains(secSQL, mustHave) {
			t.Fatalf("008_security_guards_hardening.sql missing %q", mustHave)
		}
	}

	perfSQL := migrations[8].SQL
	for _, mustHave := range []string{
		"idx_voters_tenant_election_issued",
		"idx_voters_tags_gin",
		"idx_position_keys_election",
		"idx_tallies_election",
		"idx_admin_sessions_expires",
		"DROP INDEX IF EXISTS idx_voters_lookup",
	} {
		if !strings.Contains(perfSQL, mustHave) {
			t.Fatalf("009_qa_performance_indexes.sql missing %q", mustHave)
		}
	}
}
