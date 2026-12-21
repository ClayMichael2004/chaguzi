package domain

import (
	"strings"
	"testing"
)

func TestParseVoterRollCSVAndTags(t *testing.T) {
	csvData := "email,full_name,tags\n" +
		"Alice@School.ac.ke,Alice Wanjiku,\"faculty:computing; group:pwd\"\n" +
		"bob@school.ac.ke,Bob Otieno,faculty:engineering\n" +
		"alice@school.ac.ke,Alice Wanjiku Updated,faculty:computing\n"

	pepper := []byte("roll-pepper")
	rows, err := ParseVoterRollCSV(strings.NewReader(csvData), pepper)
	if err != nil {
		t.Fatalf("ParseVoterRollCSV failed: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 deduplicated rows, got %d", len(rows))
	}

	if !VoterEligibleForPosition([]string{"faculty:computing", "group:pwd"}, []string{"group:pwd"}) {
		t.Fatal("expected voter with group:pwd to be eligible")
	}
	if VoterEligibleForPosition([]string{"faculty:engineering"}, []string{"group:pwd"}) {
		t.Fatal("expected voter without group:pwd to be ineligible")
	}
}

func TestParseVoterRollCSVDemographicColumns(t *testing.T) {
	csvData := "email,full_name,gender,pwd,faculty,year,tags\n" +
		"jane@school.ac.ke,Jane Doe,Female,yes,School of Computing,Year 3,\n" +
		"john@school.ac.ke,John Doe,M,no,Engineering,2,club:chess\n"

	rows, err := ParseVoterRollCSV(strings.NewReader(csvData), []byte("pepper"))
	if err != nil {
		t.Fatalf("ParseVoterRollCSV with demographics failed: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
	var jane, john ParsedVoterRow
	for _, r := range rows {
		if r.Email == "jane@school.ac.ke" {
			jane = r
		} else if r.Email == "john@school.ac.ke" {
			john = r
		}
	}
	if !VoterEligibleForPosition(jane.Tags, []string{"gender:female", "group:pwd", "faculty:school-of-computing", "year:year-3"}) {
		t.Fatalf("unexpected tags for Jane: %v", jane.Tags)
	}
	if VoterEligibleForPosition(john.Tags, []string{"gender:female"}) || VoterEligibleForPosition(john.Tags, []string{"group:pwd"}) {
		t.Fatalf("male non-PWD voter MUST NOT hold female or pwd tags: %v", john.Tags)
	}
	if !VoterEligibleForPosition(john.Tags, []string{"gender:male", "faculty:engineering", "year:2", "club:chess"}) {
		t.Fatalf("unexpected tags for John: %v", john.Tags)
	}
}

func TestComputeVoterRollHashDeterministic(t *testing.T) {
	v1 := Voter{EmailHash: "aaa", Tags: []string{"b", "a"}}
	v2 := Voter{EmailHash: "bbb", Tags: []string{"c"}}

	h1 := ComputeVoterRollHash([]Voter{v1, v2})
	h2 := ComputeVoterRollHash([]Voter{v2, {EmailHash: "aaa", Tags: []string{"a", "b"}}})
	if h1 != h2 {
		t.Fatalf("roll hash should be order-independent: %s vs %s", h1, h2)
	}
}

func TestNeutralizeCSVCell(t *testing.T) {
	cases := map[string]string{
		"=CMD|' /C calc'!A0": "'=CMD|' /C calc'!A0",
		"+SUM(1,2)":          "'+SUM(1,2)",
		"-1+1":               "'-1+1",
		"@SUM(A1)":           "'@SUM(A1)",
		"Normal Name":        "Normal Name",
	}
	for in, want := range cases {
		if got := NeutralizeCSVCell(in); got != want {
			t.Fatalf("NeutralizeCSVCell(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestVoterEligibleForPositionZeroAllocAndLargeSet(t *testing.T) {
	voterTags := []string{" faculty:computing ", "Gender:Female", "group:pwd", "year:3"}
	reqTags := []string{"gender:female", " GROUP:PWD ", ""}

	if !VoterEligibleForPosition(voterTags, nil) {
		t.Fatal("empty required tags must always be eligible")
	}
	if !VoterEligibleForPosition(voterTags, reqTags) {
		t.Fatal("expected trimmed case-insensitive match to be eligible")
	}
	if VoterEligibleForPosition(voterTags, []string{"gender:male"}) {
		t.Fatal("expected mismatching tag to be ineligible")
	}

	allocs := testing.AllocsPerRun(100, func() {
		if !VoterEligibleForPosition(voterTags, reqTags) {
			t.Fatal("unexpected ineligible result")
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocations for typical VoterEligibleForPosition call, got %.2f", allocs)
	}

	// Verify >16 tags map fallback path
	largeTags := make([]string, 20)
	for i := range largeTags {
		largeTags[i] = "club:c" + strings.Repeat("x", i+1)
	}
	largeTags[18] = " Gender:Female "
	if !VoterEligibleForPosition(largeTags, []string{"gender:female"}) {
		t.Fatal("expected >16 tags fallback to match gender:female")
	}
	if VoterEligibleForPosition(largeTags, []string{"group:pwd"}) {
		t.Fatal("expected >16 tags fallback to reject missing group:pwd")
	}
}

func BenchmarkVoterEligibleForPosition(b *testing.B) {
	voterTags := []string{"faculty:computing", "gender:female", "group:pwd", "year:3"}
	reqTags := []string{"gender:female", "group:pwd"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = VoterEligibleForPosition(voterTags, reqTags)
	}
}
