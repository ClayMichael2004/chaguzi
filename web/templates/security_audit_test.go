package templates

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
)

func TestTemplatesEscapeXSSPayloads(t *testing.T) {
	xssScript := `<script>alert('xss')</script>`
	xssAttr := `" onmouseover="alert(1)`
	meta := PageMeta{
		Title:     "Test " + xssScript,
		OrgName:   "School " + xssScript,
		OrgSlug:   "school-a",
		FlashType: "info",
		FlashMsg:  xssScript,
	}

	org := domain.Tenant{ID: uuid.New(), Slug: "school-a", Name: "School " + xssScript}
	el := domain.Election{ID: uuid.New(), Slug: "elec-1", Title: "Election " + xssAttr, Description: xssScript, Status: domain.StatusOpen}
	pos := []VoterPortalPosition{
		{
			Position: domain.Position{ID: uuid.New(), Title: "President " + xssScript, CategoryName: "Exec"},
			Candidates: []domain.Candidate{
				{ID: uuid.New(), FullName: "Cand " + xssScript, Department: "Dept " + xssAttr, Motto: xssScript},
			},
		},
	}

	var buf bytes.Buffer
	if err := VoterPortalPage(meta, org, el, pos, "", false, xssScript, nil).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render VoterPortalPage failed: %v", err)
	}
	htmlOut := buf.String()
	if strings.Contains(htmlOut, "<script>alert") {
		t.Fatal("XSS FAILURE: unescaped <script> tag found in rendered VoterPortalPage")
	}
	if strings.Contains(htmlOut, `" onmouseover="alert`) {
		t.Fatal("XSS FAILURE: unescaped attribute handler found in rendered VoterPortalPage")
	}

	// Also audit AdminAuditPage with hostile details JSON
	buf.Reset()
	logs := []domain.AuditLog{{
		ID: 1, TenantID: org.ID, ActorRole: "owner", Action: "TEST", Details: xssScript,
		EntryHash: "abc123", CreatedAt: time.Now(),
	}}
	if err := AdminAuditPage(meta, org, domain.OrgUser{Role: domain.RoleOwner}, true, 1, logs).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render AdminAuditPage failed: %v", err)
	}
	if strings.Contains(buf.String(), "<script>alert") {
		t.Fatal("XSS FAILURE: unescaped <script> tag found in rendered AdminAuditPage")
	}
}

func TestTemplatesHaveZeroInlineJSNoTemplRawAndNoPulseAnimation(t *testing.T) {
	templFiles, err := filepath.Glob("*.templ")
	if err != nil || len(templFiles) == 0 {
		t.Fatalf("failed to glob *.templ files: %v", err)
	}

	forbiddenTempl := regexp.MustCompile(`(?i)\b(onclick|onsubmit|onkeyup|onerror|onload)\s*=|templ\.Raw\(`)
	for _, f := range templFiles {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if loc := forbiddenTempl.FindString(string(raw)); loc != "" {
			t.Fatalf("security policy violation in %s: found forbidden pattern %q", f, loc)
		}
	}

	cssRaw, err := os.ReadFile(filepath.Join("..", "static", "css", "style.css"))
	if err != nil {
		t.Fatalf("read style.css: %v", err)
	}
	if strings.Contains(strings.ToLower(string(cssRaw)), "animation: pulse") || strings.Contains(strings.ToLower(string(cssRaw)), "@keyframes pulse") {
		t.Fatal("UI policy violation: pulsing animation found in style.css")
	}
}
