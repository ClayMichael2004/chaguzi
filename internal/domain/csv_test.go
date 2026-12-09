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
