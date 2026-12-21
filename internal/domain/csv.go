package domain

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
)

// ParsedVoterRow holds a normalized voter entry parsed from CSV.
type ParsedVoterRow struct {
	Email      string
	EmailHash  string
	FullName   string
	Tags       []string
}

// ParseTags splits comma/semicolon-separated eligibility tags (e.g. "faculty:computing; group:pwd"),
// normalizes them to lowercase, deduplicates, and sorts them deterministically.
func ParseTags(raw string) []string {
	raw = strings.ReplaceAll(raw, ";", ",")
	parts := strings.Split(raw, ",")
	seen := make(map[string]bool)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		tag := strings.ToLower(strings.TrimSpace(p))
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
	}
	sort.Strings(out)
	return out
}

// VoterEligibleForPosition returns true when a voter holds every tag required by a position.
// Uses a zero-allocation linear scan for typical tag sets (<= 16 tags) and a map lookup beyond that.
func VoterEligibleForPosition(voterTags, requiredTags []string) bool {
	if len(requiredTags) == 0 {
		return true
	}
	if len(voterTags) <= 16 {
		for _, req := range requiredTags {
			req = strings.TrimSpace(req)
			if req == "" {
				continue
			}
			found := false
			for _, vt := range voterTags {
				if strings.EqualFold(strings.TrimSpace(vt), req) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}
	held := make(map[string]struct{}, len(voterTags))
	for _, t := range voterTags {
		held[strings.ToLower(strings.TrimSpace(t))] = struct{}{}
	}
	for _, req := range requiredTags {
		req = strings.ToLower(strings.TrimSpace(req))
		if req == "" {
			continue
		}
		if _, ok := held[req]; !ok {
			return false
		}
	}
	return true
}

// ParseVoterRollCSV parses CSV records into deduplicated, validated voter entries.
// Supports headers: email, full_name (or name), tags (optional). Also works headerless if column 0 is an email.
func ParseVoterRollCSV(r io.Reader, pepper []byte) ([]ParsedVoterRow, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true

	records, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read csv: %w", err)
	}
	if len(records) == 0 {
		return nil, errors.New("csv file is empty")
	}

	emailIdx, nameIdx, tagsIdx := 0, 1, 2
	genderIdx, pwdIdx, facultyIdx, yearIdx := -1, -1, -1, -1
	startRow := 0

	firstCol := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(records[0][0], "\xef\xbb\xbf")))
	if !strings.Contains(firstCol, "@") {
		startRow = 1
		emailIdx, nameIdx, tagsIdx = -1, -1, -1
		for idx, h := range records[0] {
			col := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\xef\xbb\xbf")))
			switch col {
			case "email", "email_address", "voter_email":
				emailIdx = idx
			case "full_name", "name", "voter_name":
				nameIdx = idx
			case "tags", "groups", "eligibility_tags":
				tagsIdx = idx
			case "gender", "sex":
				genderIdx = idx
			case "pwd", "disability", "is_pwd":
				pwdIdx = idx
			case "faculty", "department", "school", "dept":
				facultyIdx = idx
			case "year", "cohort", "class_year":
				yearIdx = idx
			}
		}
		if emailIdx == -1 {
			return nil, errors.New("csv header must include an 'email' column")
		}
	}

	byEmail := make(map[string]ParsedVoterRow)
	for rowNum := startRow; rowNum < len(records); rowNum++ {
		row := records[rowNum]
		if len(row) == 0 || (len(row) == 1 && strings.TrimSpace(row[0]) == "") {
			continue
		}
		if emailIdx >= len(row) {
			return nil, fmt.Errorf("row %d missing email column", rowNum+1)
		}
		email, err := mailer.ValidateEmail(row[emailIdx])
		if err != nil {
			return nil, fmt.Errorf("row %d invalid email %q: %w", rowNum+1, row[emailIdx], err)
		}
		fullName := ""
		if nameIdx >= 0 && nameIdx < len(row) {
			fullName = strings.TrimSpace(row[nameIdx])
		}
		extraRaw := ""
		if tagsIdx >= 0 && tagsIdx < len(row) {
			extraRaw = row[tagsIdx]
		}
		genderRaw := ""
		if genderIdx >= 0 && genderIdx < len(row) {
			genderRaw = row[genderIdx]
		}
		isPWD := false
		if pwdIdx >= 0 && pwdIdx < len(row) {
			isPWD = NormalizeBoolFlag(row[pwdIdx])
		}
		if facultyIdx >= 0 && facultyIdx < len(row) {
			if fSlug := SlugifyTagValue(row[facultyIdx]); fSlug != "" {
				extraRaw += ",faculty:" + fSlug
			}
		}
		if yearIdx >= 0 && yearIdx < len(row) {
			if ySlug := SlugifyTagValue(row[yearIdx]); ySlug != "" {
				extraRaw += ",year:" + ySlug
			}
		}
		tags := MergeDemographicTags(genderRaw, isPWD, extraRaw)
		byEmail[email] = ParsedVoterRow{
			Email:     email,
			EmailHash: crypto.HashIdentifier(pepper, email),
			FullName:  fullName,
			Tags:      tags,
		}
	}

	out := make([]ParsedVoterRow, 0, len(byEmail))
	for _, v := range byEmail {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].EmailHash < out[j].EmailHash
	})
	return out, nil
}

// ComputeVoterRollHash calculates a deterministic SHA-256 commitment over all voter email hashes and tags.
func ComputeVoterRollHash(voters []Voter) string {
	lines := make([]string, len(voters))
	for i, v := range voters {
		tags := append([]string(nil), v.Tags...)
		sort.Strings(tags)
		lines[i] = v.EmailHash + ":" + strings.Join(tags, ",")
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// NeutralizeCSVCell prevents Excel/LibreOffice formula injection when exporting CSV reports.
func NeutralizeCSVCell(val string) string {
	trimmed := strings.TrimLeft(val, " \t\r\n")
	if trimmed == "" {
		return val
	}
	switch trimmed[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + val
	default:
		return val
	}
}
