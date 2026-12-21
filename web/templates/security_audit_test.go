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
	adminUser := domain.OrgUser{ID: uuid.New(), TenantID: org.ID, FullName: "Admin " + xssScript, Email: "a@school.test", Role: domain.RoleOwner}
	counts := SetupCounts{Categories: 1, Positions: 1, Candidates: 1, Voters: 1}
	meta.Sidebar = &AdminSidebar{
		OrgSlug:       org.Slug,
		OrgName:       org.Name,
		ActiveSection: "dashboard",
		Role:          domain.RoleOwner,
		AdminName:     adminUser.FullName,
		ActiveElection: &SidebarElection{
			ID:     el.ID.String(),
			Title:  el.Title,
			Slug:   el.Slug,
			Status: el.Status,
		},
	}

	pos := []VoterPortalPosition{
		{
			Position: domain.Position{ID: uuid.New(), Title: "President " + xssScript, CategoryName: "Exec"},
			Candidates: []domain.Candidate{
				{ID: uuid.New(), FullName: "Cand " + xssScript, Department: "Dept " + xssAttr, Motto: xssScript},
			},
		},
	}

	assertSafe := func(name, htmlOut string) {
		t.Helper()
		if strings.Contains(htmlOut, "<script>alert") {
			t.Fatalf("XSS FAILURE: unescaped <script> tag found in rendered %s", name)
		}
		if strings.Contains(htmlOut, `" onmouseover="alert`) {
			t.Fatalf("XSS FAILURE: unescaped attribute handler found in rendered %s", name)
		}
	}

	var buf bytes.Buffer
	if err := VoterPortalPage(meta, org, el, pos, "", false, xssScript, nil).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render VoterPortalPage failed: %v", err)
	}
	assertSafe("VoterPortalPage", buf.String())

	buf.Reset()
	logs := []domain.AuditLog{{
		ID: 1, TenantID: org.ID, ActorRole: "owner", Action: "TEST", Details: xssScript,
		EntryHash: "abc123", CreatedAt: time.Now(),
	}}
	if err := AdminAuditPage(meta, org, adminUser, true, 1, logs).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render AdminAuditPage failed: %v", err)
	}
	assertSafe("AdminAuditPage", buf.String())

	buf.Reset()
	cats := []domain.Category{{ID: uuid.New(), Name: "Cat " + xssScript, Description: xssAttr}}
	dpos := []domain.Position{{ID: uuid.New(), Title: "Pos " + xssScript, CategoryName: "Cat " + xssAttr, RequiredTags: []string{"tag:" + xssScript}}}
	if err := AdminBuilderPage(meta, org, adminUser, el, cats, dpos, counts).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render AdminBuilderPage failed: %v", err)
	}
	assertSafe("AdminBuilderPage", buf.String())

	buf.Reset()
	cands := []domain.Candidate{{ID: uuid.New(), FullName: "Cand " + xssScript, PositionName: "Pos " + xssAttr, Department: "Dept " + xssScript, Motto: xssScript}}
	if err := AdminCandidatesPage(meta, org, adminUser, el, dpos, cands, counts, nil).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render AdminCandidatesPage failed: %v", err)
	}
	assertSafe("AdminCandidatesPage", buf.String())

	buf.Reset()
	voters := []domain.Voter{{ID: uuid.New(), EmailPlain: "v@school.test", FullName: "Voter " + xssScript, Tags: []string{xssAttr}}}
	if err := AdminVotersPage(meta, org, adminUser, el, voters, counts).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render AdminVotersPage failed: %v", err)
	}
	assertSafe("AdminVotersPage", buf.String())

	buf.Reset()
	summary := ElectionSummary{Election: el, EligibleCount: 1, TurnoutCount: 0, CategoriesCount: 1, PositionsCount: 1, CandidatesCount: 1}
	if err := AdminDashboardPage(meta, org, adminUser, "", []ElectionSummary{summary}, &summary).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render AdminDashboardPage failed: %v", err)
	}
	assertSafe("AdminDashboardPage", buf.String())

	buf.Reset()
	hubMeta := meta
	hubMeta.Sidebar = nil
	if err := OrgVoterHubPage(hubMeta, org, []domain.Election{el}, nil, nil).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render OrgVoterHubPage failed: %v", err)
	}
	assertSafe("OrgVoterHubPage", buf.String())

	buf.Reset()
	if err := ErrorPage(hubMeta, 500, "Error "+xssScript, "Msg "+xssAttr, "req-"+xssScript, "/"+xssAttr, "Back "+xssScript).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render ErrorPage failed: %v", err)
	}
	assertSafe("ErrorPage", buf.String())
}

func TestTemplatesHaveZeroInlineJSZeroInlineStyleNoTemplRawAndNoPulseAnimation(t *testing.T) {
	templFiles, err := filepath.Glob("*.templ")
	if err != nil || len(templFiles) == 0 {
		t.Fatalf("failed to glob *.templ files: %v", err)
	}

	forbiddenTempl := regexp.MustCompile(`(?i)\b(onclick|onsubmit|onkeyup|onerror|onload|style)\s*=|templ\.Raw\(`)
	for _, f := range templFiles {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if loc := forbiddenTempl.FindString(string(raw)); loc != "" {
			t.Fatalf("security/UI policy violation in %s: found forbidden pattern %q", f, loc)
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
