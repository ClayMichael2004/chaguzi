package domain

import (
	"sort"
	"strings"
	"unicode"
)

// NormalizeGenderTag maps common human inputs into canonical gender tags.
func NormalizeGenderTag(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "female", "f", "lady", "ladies", "woman", "women", "gender:female":
		return "gender:female"
	case "male", "m", "man", "men", "gender:male":
		return "gender:male"
	case "nonbinary", "non-binary", "nb", "other", "gender:nonbinary":
		return "gender:nonbinary"
	default:
		return ""
	}
}

// NormalizeBoolFlag recognizes common truthy CSV/form values.
func NormalizeBoolFlag(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "yes", "y", "true", "1", "pwd", "on":
		return true
	default:
		return false
	}
}

// SlugifyTagValue converts free-text cohort values (e.g. "School of Computing") into compact lowercase tokens.
func SlugifyTagValue(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// normalizeCanonicalTag upgrades bare demographic aliases to canonical namespaced tags.
func normalizeCanonicalTag(raw string) string {
	t := strings.ToLower(strings.TrimSpace(raw))
	if t == "" {
		return ""
	}
	switch t {
	case "female", "lady", "ladies", "woman", "women":
		return "gender:female"
	case "male", "man", "men":
		return "gender:male"
	case "nonbinary", "non-binary":
		return "gender:nonbinary"
	case "pwd", "disability":
		return "group:pwd"
	default:
		return t
	}
}

// MergeDemographicTags merges a gender selection, optional PWD flag, and freeform tags
// into a canonical, deduplicated, deterministically sorted tag slice.
// Enforces mutual exclusivity on gender:* tags (explicit genderRaw wins; otherwise first gender:* in rawExtra)
// so a voter is never double-counted in gender turnout totals.
func MergeDemographicTags(genderRaw string, isPWD bool, rawExtra string) []string {
	seen := make(map[string]bool)
	hasGender := false
	out := make([]string, 0, 4)

	add := func(tag string) {
		if tag == "" || seen[tag] {
			return
		}
		if strings.HasPrefix(tag, "gender:") {
			if hasGender {
				return
			}
			hasGender = true
		}
		seen[tag] = true
		out = append(out, tag)
	}

	if g := NormalizeGenderTag(genderRaw); g != "" {
		add(g)
	}
	if isPWD {
		add("group:pwd")
	}
	for _, t := range ParseTags(rawExtra) {
		add(normalizeCanonicalTag(t))
	}
	sort.Strings(out)
	return out
}

// ClassifyTag splits a canonical tag into a display dimension group and cohort label.
func ClassifyTag(tag string) (group string, label string) {
	t := normalizeCanonicalTag(tag)
	switch t {
	case "gender:female":
		return "Gender", "Female"
	case "gender:male":
		return "Gender", "Male"
	case "gender:nonbinary":
		return "Gender", "Non-Binary / Other"
	case "group:pwd":
		return "Inclusion & Accessibility", "PWD"
	}

	parts := strings.SplitN(t, ":", 2)
	if len(parts) == 2 {
		prefix, val := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		lbl := titleWords(strings.ReplaceAll(val, "-", " "))
		switch prefix {
		case "gender":
			return "Gender", lbl
		case "faculty", "school", "department", "dept":
			return "Faculty / School", lbl
		case "year", "cohort":
			return "Cohort / Year", lbl
		case "group":
			return "Special Groups", lbl
		default:
			return titleWords(strings.ReplaceAll(prefix, "-", " ")), lbl
		}
	}
	return "Other Groups", titleWords(strings.ReplaceAll(t, "-", " "))
}

// HumanTagLabel returns a short, readable badge label for voter roll entries.
func HumanTagLabel(tag string) string {
	group, label := ClassifyTag(tag)
	switch group {
	case "Gender", "Inclusion & Accessibility":
		return label
	case "Other Groups":
		return label
	default:
		return group + ": " + label
	}
}

// HumanRestrictionLabel returns a clear eligibility badge label for restricted positions.
func HumanRestrictionLabel(tag string) string {
	t := normalizeCanonicalTag(tag)
	switch t {
	case "gender:female":
		return "Female Voters Only"
	case "gender:male":
		return "Male Voters Only"
	case "gender:nonbinary":
		return "Non-Binary Voters Only"
	case "group:pwd":
		return "PWD Voters Only"
	}
	return HumanTagLabel(t) + " Only"
}

// ExtractGenderLabel returns the human gender label for CSV exports, or "" if unspecified.
func ExtractGenderLabel(tags []string) string {
	for _, raw := range tags {
		g, lbl := ClassifyTag(raw)
		if g == "Gender" {
			return lbl
		}
	}
	return ""
}

// HasPWDTag reports whether a voter holds the canonical PWD tag.
func HasPWDTag(tags []string) bool {
	for _, raw := range tags {
		if normalizeCanonicalTag(raw) == "group:pwd" {
			return true
		}
	}
	return false
}

func titleWords(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		if w == "" {
			continue
		}
		if len(w) <= 3 && strings.ToLower(w) == "pwd" {
			words[i] = "PWD"
			continue
		}
		runes := []rune(w)
		runes[0] = unicode.ToUpper(runes[0])
		words[i] = string(runes)
	}
	return strings.Join(words, " ")
}
