package domain

import (
	"reflect"
	"testing"
)

func TestDemographicTagNormalizationAndLabels(t *testing.T) {
	if got := NormalizeGenderTag("Ladies"); got != "gender:female" {
		t.Fatalf("expected gender:female, got %q", got)
	}
	if got := NormalizeGenderTag("F"); got != "gender:female" {
		t.Fatalf("expected gender:female for F, got %q", got)
	}
	if got := NormalizeGenderTag("Male"); got != "gender:male" {
		t.Fatalf("expected gender:male, got %q", got)
	}
	if got := NormalizeGenderTag("non-binary"); got != "gender:nonbinary" {
		t.Fatalf("expected gender:nonbinary, got %q", got)
	}
	if got := NormalizeGenderTag("unknown"); got != "" {
		t.Fatalf("expected empty for unknown gender, got %q", got)
	}

	merged := MergeDemographicTags("woman", true, "pwd, faculty:computing, female")
	want := []string{"faculty:computing", "gender:female", "group:pwd"}
	if !reflect.DeepEqual(merged, want) {
		t.Fatalf("MergeDemographicTags = %v, want %v", merged, want)
	}

	if lbl := HumanRestrictionLabel("gender:female"); lbl != "Female Voters Only" {
		t.Fatalf("unexpected restriction label: %q", lbl)
	}
	if lbl := HumanRestrictionLabel("group:pwd"); lbl != "PWD Voters Only" {
		t.Fatalf("unexpected PWD restriction label: %q", lbl)
	}
	if lbl := HumanTagLabel("gender:female"); lbl != "Female" {
		t.Fatalf("unexpected tag label: %q", lbl)
	}
	if ExtractGenderLabel(merged) != "Female" || !HasPWDTag(merged) {
		t.Fatalf("expected ExtractGenderLabel=Female and HasPWDTag=true for %v", merged)
	}

	if !VoterEligibleForPosition(merged, []string{"gender:female"}) {
		t.Fatal("expected female voter to be eligible for gender:female post")
	}
	maleTags := MergeDemographicTags("male", false, "faculty:computing")
	if VoterEligibleForPosition(maleTags, []string{"gender:female"}) {
		t.Fatal("male voter MUST NOT be eligible for Female Voters Only post")
	}
	if VoterEligibleForPosition(maleTags, []string{"group:pwd"}) {
		t.Fatal("non-PWD voter MUST NOT be eligible for PWD Voters Only post")
	}
}
