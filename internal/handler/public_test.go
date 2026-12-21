package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/google/uuid"
)

type fakeOrgCreator struct {
	created int
}

func (f *fakeOrgCreator) CreateOrganizationWithOwner(_ context.Context, slug, name, _, ownerName, ownerEmail, _ string) (domain.Tenant, domain.OrgUser, error) {
	f.created++
	return domain.Tenant{ID: uuid.New(), Slug: slug, Name: name},
		domain.OrgUser{ID: uuid.New(), FullName: ownerName, Email: ownerEmail, Role: domain.RoleOwner},
		nil
}

func TestPublicLandingAndSetupAccessCodeGate(t *testing.T) {
	orgs := &fakeOrgCreator{}
	pub := NewPublicHandler(orgs, nil, false)

	// 1. Open mode (no SETUP_ACCESS_CODE): no setup_code field, jungle-green brand banner rendered
	getRec := httptest.NewRecorder()
	pub.Landing(getRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /, got %d", getRec.Code)
	}
	htmlOpen := getRec.Body.String()
	if !strings.Contains(htmlOpen, "hero-banner-brand") {
		t.Fatal("expected landing page hero to include hero-banner-brand")
	}
	if strings.Contains(htmlOpen, `name="setup_code"`) {
		t.Fatal("did not expect setup_code input when SETUP_ACCESS_CODE is empty")
	}

	makeSetupReq := func(slug, code string) *http.Request {
		v := url.Values{
			"org_name":    {"Test School"},
			"org_slug":    {slug},
			"owner_name":  {"Grace Wanjiku"},
			"owner_email": {"grace@testschool.ac.ke"},
			"password":    {"StrongPass!2026"},
		}
		if code != "" {
			v.Set("setup_code", code)
		}
		req := httptest.NewRequest(http.MethodPost, "/setup", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req
	}

	// Open signup succeeds
	openRec := httptest.NewRecorder()
	pub.SetupOrg(openRec, makeSetupReq("open-school", ""))
	if openRec.Code != http.StatusSeeOther || orgs.created != 1 {
		t.Fatalf("expected open setup 303 & created=1, got code=%d created=%d", openRec.Code, orgs.created)
	}

	// 2. Gated mode (SETUP_ACCESS_CODE configured)
	pub.SetSetupAccessCode("invite-secret-2026")
	gatedGet := httptest.NewRecorder()
	pub.Landing(gatedGet, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(gatedGet.Body.String(), `name="setup_code"`) {
		t.Fatal("expected setup_code input when SETUP_ACCESS_CODE is configured")
	}

	// Missing code -> 403
	missRec := httptest.NewRecorder()
	pub.SetupOrg(missRec, makeSetupReq("blocked-one", ""))
	if missRec.Code != http.StatusForbidden || orgs.created != 1 {
		t.Fatalf("expected missing setup_code to return 403, got %d created=%d", missRec.Code, orgs.created)
	}

	// Wrong code -> 403
	wrongRec := httptest.NewRecorder()
	pub.SetupOrg(wrongRec, makeSetupReq("blocked-two", "wrong-code"))
	if wrongRec.Code != http.StatusForbidden || orgs.created != 1 {
		t.Fatalf("expected wrong setup_code to return 403, got %d created=%d", wrongRec.Code, orgs.created)
	}

	// Correct code -> 303
	okRec := httptest.NewRecorder()
	pub.SetupOrg(okRec, makeSetupReq("verified-school", "invite-secret-2026"))
	if okRec.Code != http.StatusSeeOther || orgs.created != 2 {
		t.Fatalf("expected valid setup_code to succeed 303, got code=%d created=%d", okRec.Code, orgs.created)
	}
}
