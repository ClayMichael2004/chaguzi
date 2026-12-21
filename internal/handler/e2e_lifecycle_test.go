package handler

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/config"
	"github.com/ClayMichael2004/chaguzi/internal/db"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/service"
	"github.com/ClayMichael2004/chaguzi/internal/storage"
	"github.com/ClayMichael2004/chaguzi/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type captureMailer struct {
	mu   sync.Mutex
	msgs []mailer.OTPMessage
}

func (c *captureMailer) SendOTP(_ context.Context, msg mailer.OTPMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.msgs = append(c.msgs, msg)
	return nil
}

func (c *captureMailer) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.msgs = nil
}

func (c *captureMailer) latestCode(to string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.msgs) - 1; i >= 0; i-- {
		if strings.EqualFold(c.msgs[i].To, to) {
			return c.msgs[i].Code
		}
	}
	return ""
}

func (c *captureMailer) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.msgs)
}

type captureSMS struct {
	mu   sync.Mutex
	msgs []mailer.SMSMessage
}

func (c *captureSMS) SendOTPSMS(_ context.Context, msg mailer.SMSMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.msgs = append(c.msgs, msg)
	return nil
}

func (c *captureSMS) latestCode() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.msgs) == 0 {
		return ""
	}
	return c.msgs[len(c.msgs)-1].Code
}

type nodeBlindReq struct {
	ElectionPub string `json:"election_pub"`
	ElectionID  string `json:"election_id"`
	Positions   []struct {
		PositionID  string `json:"position_id"`
		ModulusB64  string `json:"modulus_b64"`
		CandidateID string `json:"candidate_id"`
		Abstain     bool   `json:"abstain"`
	} `json:"positions"`
}

type nodeBlindItem struct {
	PositionID    string `json:"position_id"`
	TokenB64      string `json:"token_b64"`
	BlindedMsgB64 string `json:"blinded_msg_b64"`
	InvDec        string `json:"inv_dec"`
	KLen          int    `json:"k_len"`
	NDec          string `json:"n_dec"`
	SealedB64     string `json:"sealed_b64"`
}

func runNodeBlindAndSeal(t *testing.T, repoRoot string, req nodeBlindReq) []nodeBlindItem {
	t.Helper()
	cryptoJS := filepath.Join(repoRoot, "web", "static", "js", "ballot-crypto.js")
	script := `
const fs = require('fs');
const cryptoMod = require(process.argv[1]);
const input = JSON.parse(fs.readFileSync(0, 'utf8'));
(async () => {
  const out = [];
  for (const p of input.positions) {
    const tokenBytes = cryptoMod.randomTokenBytes();
    const blind = await cryptoMod.blindToken(p.modulus_b64, tokenBytes);
    const sealed = await cryptoMod.sealBallot(
      input.election_pub,
      input.election_id,
      p.position_id,
      { position_id: p.position_id, candidate_id: p.abstain ? "" : p.candidate_id, abstain: Boolean(p.abstain) }
    );
    out.push({
      position_id: p.position_id,
      token_b64: cryptoMod.bytesToB64url(tokenBytes),
      blinded_msg_b64: blind.blindedMsgB64,
      inv_dec: blind.inv.toString(),
      k_len: blind.kLen,
      n_dec: blind.n.toString(),
      sealed_b64: sealed,
    });
  }
  process.stdout.write(JSON.stringify(out));
})().catch((e) => { console.error(e); process.exit(1); });
`
	inBytes, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal node blind request: %v", err)
	}
	cmd := exec.Command("node", "-e", script, cryptoJS)
	cmd.Stdin = bytes.NewReader(inBytes)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("node ballot-crypto blind/seal failed: %v\nstderr: %s", err, stderr.String())
	}
	var out []nodeBlindItem
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal node blind output: %v (raw=%s)", err, stdout.String())
	}
	return out
}

func runNodeUnblind(t *testing.T, repoRoot string, item nodeBlindItem, blindSigB64 string) string {
	t.Helper()
	cryptoJS := filepath.Join(repoRoot, "web", "static", "js", "ballot-crypto.js")
	script := `
const fs = require('fs');
const cryptoMod = require(process.argv[1]);
const input = JSON.parse(fs.readFileSync(0, 'utf8'));
const unblinded = cryptoMod.finalizeBlindSignature(
  { inv: BigInt(input.inv_dec), kLen: input.k_len, n: BigInt(input.n_dec) },
  input.blind_sig_b64
);
process.stdout.write(unblinded);
`
	inBytes, _ := json.Marshal(map[string]any{
		"inv_dec":       item.InvDec,
		"k_len":         item.KLen,
		"n_dec":         item.NDec,
		"blind_sig_b64": blindSigB64,
	})
	cmd := exec.Command("node", "-e", script, cryptoJS)
	cmd.Stdin = bytes.NewReader(inBytes)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("node ballot-crypto unblind failed: %v\nstderr: %s", err, stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

func makeValidPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 11, G: 61, B: 44, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func extractCSRF(t *testing.T, body string) string {
	t.Helper()
	re := regexp.MustCompile(`<meta name="csrf-token" content="([^"]+)"`)
	if m := re.FindStringSubmatch(body); len(m) == 2 {
		return m[1]
	}
	re2 := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)
	if m := re2.FindStringSubmatch(body); len(m) == 2 {
		return m[1]
	}
	t.Fatalf("could not find csrf token in page")
	return ""
}

func extractUUIDByLabel(t *testing.T, body, pattern string) string {
	t.Helper()
	re := regexp.MustCompile(pattern)
	m := re.FindStringSubmatch(body)
	if len(m) < 2 {
		t.Fatalf("failed to match %q in HTML", pattern)
	}
	return m[1]
}

func newBrowserClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

func mustGetBody(t *testing.T, c *http.Client, targetURL string) (*http.Response, string) {
	t.Helper()
	resp, err := c.Get(targetURL)
	if err != nil {
		t.Fatalf("GET %s failed: %v", targetURL, err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, string(b)
}

func postFormCSRF(t *testing.T, c *http.Client, targetURL, csrf string, vals url.Values) (*http.Response, string) {
	t.Helper()
	if vals == nil {
		vals = url.Values{}
	}
	vals.Set("csrf_token", csrf)
	req, err := http.NewRequest(http.MethodPost, targetURL, strings.NewReader(vals.Encode()))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("POST %s failed: %v", targetURL, err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, string(b)
}

func postMultipartCSRF(t *testing.T, c *http.Client, targetURL, csrf string, fields map[string]string, fileField, fileName string, fileBytes []byte) (*http.Response, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("csrf_token", csrf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if fileField != "" {
		fw, err := mw.CreateFormFile(fileField, fileName)
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		_, _ = fw.Write(fileBytes)
	}
	_ = mw.Close()

	req, err := http.NewRequest(http.MethodPost, targetURL, &buf)
	if err != nil {
		t.Fatalf("new multipart request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("POST multipart %s failed: %v", targetURL, err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, string(b)
}

func TestFullEndToEndElectionLifecycle(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping fullstack E2E election lifecycle test")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed; skipping JS blind-crypto E2E test")
	}

	ctx := context.Background()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	defer pool.Close()
	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	kek := make([]byte, 32)
	if _, err := rand.Read(kek); err != nil {
		t.Fatalf("generate kek: %v", err)
	}
	cfg := &config.Config{
		Env:              "test",
		BaseURL:          "http://127.0.0.1",
		DatabaseURL:      dsn,
		SessionSecret:    []byte("e2e-session-secret-0123456789abcdef0123456789"),
		OTPPepper:        []byte("e2e-otp-pepper-0123456789abcdef0123456789ab"),
		KeyEncryptionKey: kek,
		CookieSecure:     false,
		EmailProvider:    "console",
		StorageProvider:  "local",
		LocalStorageDir:  t.TempDir(),
	}

	mailCap := &captureMailer{}
	smsCap := &captureSMS{}
	memCache := cache.NewMemoryStore()
	defer memCache.Close()
	localObj, err := storage.NewLocalStore(cfg.LocalStorageDir, "/media")
	if err != nil {
		t.Fatalf("create local storage: %v", err)
	}

	tenantStore := store.NewTenantStore(pool)
	electionStore := store.NewElectionStore(pool)
	ballotConfigStore := store.NewBallotConfigStore(pool)
	voterStore := store.NewVoterStore(pool)
	tokenStore := store.NewTokenStore(pool)
	boxStore := store.NewBallotStore(pool)
	tallyStore := store.NewTallyStore(pool)
	auditStore := store.NewAuditStore(pool)
	purgeSvc := service.NewPurgeService(voterStore, 0)

	router := NewRouter(RouterDeps{
		Config:        cfg,
		DB:            pool,
		Cache:         memCache,
		Mailer:        mailCap,
		SMSSender:     smsCap,
		Storage:       localObj,
		TenantStore:   tenantStore,
		ElectionStore: electionStore,
		BallotStore:   ballotConfigStore,
		VoterStore:    voterStore,
		TokenStore:    tokenStore,
		BoxStore:      boxStore,
		TallyStore:    tallyStore,
		AuditStore:    auditStore,
		PurgeService:  purgeSvc,
	})
	srv := httptest.NewServer(router)
	defer srv.Close()

	suffix := uuid.NewString()[:8]
	orgSlug := "e2e-org-" + suffix
	electionSlug := "guild-" + suffix
	ownerEmail := "owner-" + suffix + "@e2e.ac.ke"
	ownerPassword := "StrongPass!2026"

	t.Cleanup(func() {
		_ = pool.WithSystemTx(context.Background(), func(tx pgx.Tx) error {
			_, _ = tx.Exec(context.Background(), `DELETE FROM tenants WHERE slug = $1`, orgSlug)
			return nil
		})
	})

	// 1. Health, Readiness, Landing & Gzip CSS verification
	if resp, body := mustGetBody(t, srv.Client(), srv.URL+"/healthz"); resp.StatusCode != 200 || body != "ok" {
		t.Fatalf("expected /healthz 200 ok, got %d %q", resp.StatusCode, body)
	}
	if resp, body := mustGetBody(t, srv.Client(), srv.URL+"/readyz"); resp.StatusCode != 200 || !strings.Contains(body, `"status":"ready"`) {
		t.Fatalf("expected /readyz ready, got %d %s", resp.StatusCode, body)
	}
	cssReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/static/css/style.css", nil)
	cssReq.Header.Set("Accept-Encoding", "gzip")
	cssResp, err := srv.Client().Do(cssReq)
	if err != nil {
		t.Fatalf("GET style.css failed: %v", err)
	}
	if cssResp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected style.css Content-Encoding: gzip, got %q", cssResp.Header.Get("Content-Encoding"))
	}
	gr, err := gzip.NewReader(cssResp.Body)
	if err != nil {
		t.Fatalf("open gzip reader: %v", err)
	}
	cssBytes, err := io.ReadAll(gr)
	_ = gr.Close()
	_ = cssResp.Body.Close()
	if err != nil || !strings.Contains(string(cssBytes), "--accent: #059669") {
		t.Fatalf("expected decompressed CSS to contain --accent: #059669, err=%v", err)
	}

	// 2. Organization Setup
	adminClient := newBrowserClient()
	_, landingHTML := mustGetBody(t, adminClient, srv.URL+"/")
	csrf := extractCSRF(t, landingHTML)

	resp, _ := postFormCSRF(t, adminClient, srv.URL+"/setup", csrf, url.Values{
		"org_name":       {"E2E University " + suffix},
		"org_slug":       {orgSlug},
		"allowed_domain": {""},
		"owner_name":     {"Original Owner"},
		"owner_email":    {ownerEmail},
		"password":       {ownerPassword},
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Request.URL.Path, "/admin/login") {
		t.Fatalf("expected setup to redirect to admin login, got status=%d path=%s", resp.StatusCode, resp.Request.URL.Path)
	}

	// 3. Admin Login + Email 2FA OTP + Read-Only-First Profile check
	_, loginHTML := mustGetBody(t, adminClient, srv.URL+"/o/"+orgSlug+"/admin/login")
	csrf = extractCSRF(t, loginHTML)
	mailCap.reset()
	_, verifyPageHTML := postFormCSRF(t, adminClient, srv.URL+"/o/"+orgSlug+"/admin/login", csrf, url.Values{
		"email":    {ownerEmail},
		"password": {ownerPassword},
	})
	adminOTP := mailCap.latestCode(ownerEmail)
	if len(adminOTP) != 6 {
		t.Fatalf("expected 6-digit admin 2FA OTP, got %q", adminOTP)
	}
	csrf = extractCSRF(t, verifyPageHTML)
	dashResp, dashHTML := postFormCSRF(t, adminClient, srv.URL+"/o/"+orgSlug+"/admin/verify-otp", csrf, url.Values{
		"otp_code": {adminOTP},
	})
	if dashResp.StatusCode != http.StatusOK || !strings.Contains(dashResp.Request.URL.Path, "/admin") {
		t.Fatalf("expected admin dashboard after OTP, got status=%d path=%s", dashResp.StatusCode, dashResp.Request.URL.Path)
	}
	if !strings.Contains(dashHTML, `id="profileViewPane"`) || !strings.Contains(dashHTML, `id="profileEditForm" class="hidden"`) {
		t.Fatal("expected profile modal to render read-only view pane with hidden edit form by default")
	}

	// 4. Update Admin Profile (real multipart/form-data as sent by the browser form)
	csrf = extractCSRF(t, dashHTML)
	_, updatedDashHTML := postMultipartCSRF(t, adminClient, srv.URL+"/o/"+orgSlug+"/admin/profile", csrf, map[string]string{
		"full_name": "Updated Returning Officer",
		"email":     ownerEmail,
	}, "", "", nil)
	if !strings.Contains(updatedDashHTML, "Updated Returning Officer") {
		t.Fatal("expected updated owner name on admin dashboard after profile save")
	}

	// 5. Create Election in DRAFT
	csrf = extractCSRF(t, updatedDashHTML)
	elResp, _ := postFormCSRF(t, adminClient, srv.URL+"/o/"+orgSlug+"/admin/elections", csrf, url.Values{
		"title":            {"E2E Guild Elections"},
		"slug":             {electionSlug},
		"description":      {"Full end-to-end verification ballot"},
		"eligibility_mode": {"ROLL_ONLY"},
	})
	if elResp.StatusCode != http.StatusOK {
		t.Fatalf("create election failed with status %d", elResp.StatusCode)
	}

	tenant, err := tenantStore.GetTenantBySlug(ctx, orgSlug)
	if err != nil {
		t.Fatalf("lookup tenant: %v", err)
	}
	election, err := electionStore.GetElectionBySlug(ctx, tenant.ID, electionSlug)
	if err != nil {
		t.Fatalf("lookup election: %v", err)
	}
	elBase := srv.URL + "/o/" + orgSlug + "/admin/elections/" + election.ID.String()

	// 6. Create 2 Categories & 3 Positions (President open, Engineering Rep tag-restricted, Ladies Rep female-only)
	_, builderHTML := mustGetBody(t, adminClient, elBase+"/builder")
	csrf = extractCSRF(t, builderHTML)
	_, builderHTML = postFormCSRF(t, adminClient, elBase+"/categories", csrf, url.Values{
		"name":        {"Executive"},
		"description": {"University-wide leadership"},
	})
	_, builderHTML = postFormCSRF(t, adminClient, elBase+"/categories", csrf, url.Values{
		"name":        {"School of Engineering"},
		"description": {"Faculty representatives"},
	})
	cats, err := ballotConfigStore.ListCategories(ctx, tenant.ID, election.ID)
	if err != nil || len(cats) != 2 {
		t.Fatalf("expected 2 categories, got len=%d err=%v", len(cats), err)
	}
	execCatID := cats[0].ID.String()
	engCatID := cats[1].ID.String()
	if cats[0].Name != "Executive" {
		execCatID, engCatID = engCatID, execCatID
	}

	_, _ = postFormCSRF(t, adminClient, elBase+"/positions", csrf, url.Values{
		"category_id":   {execCatID},
		"title":         {"President"},
		"allow_abstain": {"1"},
	})
	_, _ = postFormCSRF(t, adminClient, elBase+"/positions", csrf, url.Values{
		"category_id":   {engCatID},
		"title":         {"Engineering Representative"},
		"required_tags": {"engineering"},
		"allow_abstain": {"1"},
	})
	_, _ = postFormCSRF(t, adminClient, elBase+"/positions", csrf, url.Values{
		"category_id":        {execCatID},
		"title":              {"Ladies Representative"},
		"gender_restriction": {"female"},
		"allow_abstain":      {"1"},
	})
	positions, err := ballotConfigStore.ListPositions(ctx, tenant.ID, election.ID)
	if err != nil || len(positions) != 3 {
		t.Fatalf("expected 3 positions, got len=%d err=%v", len(positions), err)
	}
	var presPosID, engPosID, ladiesPosID string
	for _, p := range positions {
		switch p.Title {
		case "President":
			presPosID = p.ID.String()
		case "Engineering Representative":
			engPosID = p.ID.String()
		case "Ladies Representative":
			ladiesPosID = p.ID.String()
		}
	}

	// 7. Candidates: valid PNG upload succeeds & serves with nosniff; SVG upload is blocked
	_, candPageHTML := mustGetBody(t, adminClient, elBase+"/candidates")
	csrf = extractCSRF(t, candPageHTML)
	validPNG := makeValidPNG(t)

	_, _ = postMultipartCSRF(t, adminClient, elBase+"/candidates", csrf, map[string]string{
		"position_id": presPosID,
		"full_name":   "Candidate A",
		"department":  "Law",
		"motto":       "Integrity first",
	}, "photo", "candidate_a.png", validPNG)

	// Malicious SVG candidate upload must be rejected (candidate NOT created)
	_, _ = postMultipartCSRF(t, adminClient, elBase+"/candidates", csrf, map[string]string{
		"position_id": presPosID,
		"full_name":   "Blocked SVG Candidate",
		"department":  "Evil",
	}, "photo", "xss.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))

	_, _ = postMultipartCSRF(t, adminClient, elBase+"/candidates", csrf, map[string]string{
		"position_id": engPosID,
		"full_name":   "Engineering Candidate",
		"department":  "Civil Engineering",
		"motto":       "Better labs",
	}, "", "", nil)

	_, _ = postMultipartCSRF(t, adminClient, elBase+"/candidates", csrf, map[string]string{
		"position_id": ladiesPosID,
		"full_name":   "Ladies Candidate",
		"department":  "Medicine",
		"motto":       "Equal voice",
	}, "", "", nil)

	cands, err := ballotConfigStore.ListCandidates(ctx, tenant.ID, election.ID)
	if err != nil {
		t.Fatalf("list candidates: %v", err)
	}
	if len(cands) != 3 {
		t.Fatalf("expected exactly 3 candidates (SVG rejected), got %d", len(cands))
	}
	var candAID, engCandID, ladiesCandID, candAPhotoKey string
	for _, c := range cands {
		if c.FullName == "Candidate A" {
			candAID = c.ID.String()
			candAPhotoKey = c.PhotoKey
		} else if c.FullName == "Engineering Candidate" {
			engCandID = c.ID.String()
		} else if c.FullName == "Ladies Candidate" {
			ladiesCandID = c.ID.String()
		} else {
			t.Fatalf("unexpected candidate created: %s", c.FullName)
		}
	}
	_ = ladiesCandID
	if candAPhotoKey == "" {
		t.Fatal("expected Candidate A PNG photo key to be saved")
	}
	mediaResp, _ := mustGetBody(t, srv.Client(), srv.URL+localObj.PublicURL(candAPhotoKey))
	if mediaResp.StatusCode != http.StatusOK || mediaResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected uploaded PNG served 200 with nosniff, got status=%d nosniff=%q", mediaResp.StatusCode, mediaResp.Header.Get("X-Content-Type-Options"))
	}

	// 8. Import Voter Roll CSV (Alice: Female, PWD, engineering + formula-injection name) + single voter Bob (Male, SMS)
	aliceEmail := "alice-" + suffix + "@e2e.ac.ke"
	bobEmail := "bob-" + suffix + "@e2e.ac.ke"
	csvData := "email,full_name,gender,pwd,tags\n" +
		aliceEmail + ",Alice Mwangi,Female,yes,engineering\n" +
		"formula-" + suffix + "@e2e.ac.ke,\"=SUM(1,2)\",Female,no,general\n"

	_, votersPageHTML := mustGetBody(t, adminClient, elBase+"/voters")
	csrf = extractCSRF(t, votersPageHTML)
	_, _ = postMultipartCSRF(t, adminClient, elBase+"/voters/csv", csrf, nil, "csv_file", "roll.csv", []byte(csvData))
	_, _ = postFormCSRF(t, adminClient, elBase+"/voters", csrf, url.Values{
		"email":     {bobEmail},
		"full_name": {"Bob Otieno"},
		"gender":    {"male"},
		"tags":      {""},
	})

	// 9. Lock election -> verify mutation while LOCKED fails -> Open election
	_, _ = postFormCSRF(t, adminClient, elBase+"/lock", csrf, nil)
	_, _ = postMultipartCSRF(t, adminClient, elBase+"/candidates", csrf, map[string]string{
		"position_id": presPosID,
		"full_name":   "Illegal Late Candidate",
	}, "", "", nil)
	if candsAfterLock, _ := ballotConfigStore.ListCandidates(ctx, tenant.ID, election.ID); len(candsAfterLock) != 3 {
		t.Fatalf("expected LOCKED election to reject new candidate, got %d", len(candsAfterLock))
	}
	_, _ = postFormCSRF(t, adminClient, elBase+"/open", csrf, nil)

	// 10. Org Hub & Voter Portal (lazy loading check)
	_, hubHTML := mustGetBody(t, srv.Client(), srv.URL+"/o/"+orgSlug)
	if !strings.Contains(hubHTML, "E2E Guild Elections") {
		t.Fatal("expected election listed on org hub")
	}
	portalURL := srv.URL + "/o/" + orgSlug + "/e/" + electionSlug
	_, portalHTML := mustGetBody(t, srv.Client(), portalURL)
	if !strings.Contains(portalHTML, `loading="lazy"`) {
		t.Fatal("expected candidate photo on voter portal to use loading=\"lazy\"")
	}

	// 11. Voter 1 (Alice, Email OTP, engineering tag -> sees BOTH positions)
	aliceClient := newBrowserClient()
	_, aPortal := mustGetBody(t, aliceClient, portalURL)
	aliceCSRF := extractCSRF(t, aPortal)

	// Wrong name anti-enumeration check: 0 emails sent
	mailCap.reset()
	_, _ = postFormCSRF(t, aliceClient, portalURL+"/request-otp", aliceCSRF, url.Values{
		"full_name": {"Wrong Name"},
		"email":     {aliceEmail},
	})
	if mailCap.count() != 0 {
		t.Fatalf("anti-enumeration breach: expected 0 emails for wrong full name, got %d", mailCap.count())
	}

	// Correct request -> email OTP delivered
	_, aVerifyPage := postFormCSRF(t, aliceClient, portalURL+"/request-otp", aliceCSRF, url.Values{
		"full_name": {"Alice Mwangi"},
		"email":     {aliceEmail},
	})
	aliceOTP := mailCap.latestCode(aliceEmail)
	if len(aliceOTP) != 6 {
		t.Fatalf("expected 6-digit email OTP for Alice, got %q", aliceOTP)
	}
	aliceCSRF = extractCSRF(t, aVerifyPage)
	_, aBallotHTML := postFormCSRF(t, aliceClient, portalURL+"/verify-otp", aliceCSRF, url.Values{
		"otp_code": {aliceOTP},
	})
	if !strings.Contains(aBallotHTML, "President") || !strings.Contains(aBallotHTML, "Engineering Representative") || !strings.Contains(aBallotHTML, "Ladies Representative") {
		t.Fatal("expected Alice (female + engineering tag) to see President, Engineering Representative, and Ladies Representative")
	}
	aliceBallotCSRF := extractCSRF(t, aBallotHTML)
	electionPub := extractUUIDByLabel(t, aBallotHTML, `data-election-pub="([^"]+)"`)
	presMod := extractUUIDByLabel(t, aBallotHTML, `data-position-id="`+presPosID+`"[^>]*data-rsa-modulus="([^"]+)"`)
	engMod := extractUUIDByLabel(t, aBallotHTML, `data-position-id="`+engPosID+`"[^>]*data-rsa-modulus="([^"]+)"`)
	ladiesMod := extractUUIDByLabel(t, aBallotHTML, `data-position-id="`+ladiesPosID+`"[^>]*data-rsa-modulus="([^"]+)"`)

	aliceItems := runNodeBlindAndSeal(t, repoRoot, nodeBlindReq{
		ElectionPub: electionPub,
		ElectionID:  election.ID.String(),
		Positions: []struct {
			PositionID  string `json:"position_id"`
			ModulusB64  string `json:"modulus_b64"`
			CandidateID string `json:"candidate_id"`
			Abstain     bool   `json:"abstain"`
		}{
			{PositionID: presPosID, ModulusB64: presMod, CandidateID: candAID},
			{PositionID: engPosID, ModulusB64: engMod, CandidateID: engCandID},
			{PositionID: ladiesPosID, ModulusB64: ladiesMod, CandidateID: ladiesCandID},
		},
	})

	postJSON := func(client *http.Client, targetURL string, headers map[string]string, payload any) (int, map[string]any, string) {
		raw, _ := json.Marshal(payload)
		req, _ := http.NewRequest(http.MethodPost, targetURL, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("POST JSON %s failed: %v", targetURL, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return resp.StatusCode, m, string(b)
	}

	issuePayload := map[string]any{
		"items": []map[string]string{
			{"position_id": aliceItems[0].PositionID, "blinded_msg": aliceItems[0].BlindedMsgB64},
			{"position_id": aliceItems[1].PositionID, "blinded_msg": aliceItems[1].BlindedMsgB64},
			{"position_id": aliceItems[2].PositionID, "blinded_msg": aliceItems[2].BlindedMsgB64},
		},
	}
	status, issueResp1, raw1 := postJSON(aliceClient, portalURL+"/ballot/issue-tokens", map[string]string{"X-CSRF-Token": aliceBallotCSRF}, issuePayload)
	if status != 200 {
		t.Fatalf("Alice issue-tokens failed: %d %s", status, raw1)
	}
	// Idempotent retry returns identical signatures
	status, issueResp2, raw2 := postJSON(aliceClient, portalURL+"/ballot/issue-tokens", map[string]string{"X-CSRF-Token": aliceBallotCSRF}, issuePayload)
	if status != 200 || raw1 != raw2 {
		t.Fatalf("expected idempotent issue-tokens retry, status=%d raw1=%s raw2=%s", status, raw1, raw2)
	}
	// Modified blinded_msg replay must be blocked
	tamperedIssue := map[string]any{
		"items": []map[string]string{
			{"position_id": aliceItems[0].PositionID, "blinded_msg": base64.RawURLEncoding.EncodeToString([]byte("tampered-blinded-msg"))},
			{"position_id": aliceItems[1].PositionID, "blinded_msg": aliceItems[1].BlindedMsgB64},
		},
	}
	if tStatus, _, _ := postJSON(aliceClient, portalURL+"/ballot/issue-tokens", map[string]string{"X-CSRF-Token": aliceBallotCSRF}, tamperedIssue); tStatus == 200 {
		t.Fatal("expected modified blinded_msg replay to be rejected")
	}

	_ = issueResp2
	sigs := issueResp1["signatures"].([]any)
	sigByPos := map[string]string{}
	for _, s := range sigs {
		sm := s.(map[string]any)
		sigByPos[sm["position_id"].(string)] = sm["blind_signature"].(string)
	}

	aliceCastItems := make([]map[string]string, 0, 2)
	for _, it := range aliceItems {
		unblinded := runNodeUnblind(t, repoRoot, it, sigByPos[it.PositionID])
		aliceCastItems = append(aliceCastItems, map[string]string{
			"position_id":   it.PositionID,
			"token":         it.TokenB64,
			"signature":     unblinded,
			"sealed_ballot": it.SealedB64,
		})
	}

	// Zero-cookie anonymous cast client
	anonClient := &http.Client{}
	castStatus, castResp1, castRaw1 := postJSON(anonClient, portalURL+"/ballot/cast", nil, map[string]any{"items": aliceCastItems})
	if castStatus != 200 {
		t.Fatalf("Alice anonymous ballot cast failed: %d %s", castStatus, castRaw1)
	}
	receipt1 := castResp1["receipt_hash"].(string)
	if receipt1 == "" {
		t.Fatal("expected non-empty receipt hash for Alice")
	}

	// Exact identical retry simulates dropped Kenyan 3G response -> MUST succeed with identical receipt hash
	retryStatus, castRespRetry, castRawRetry := postJSON(anonClient, portalURL+"/ballot/cast", nil, map[string]any{"items": aliceCastItems})
	if retryStatus != 200 || castRespRetry["receipt_hash"] != receipt1 {
		t.Fatalf("expected identical ballot cast retry 200 with same receipt, got status=%d raw=%s want=%s", retryStatus, castRawRetry, receipt1)
	}

	// Tampered replay (flip 1 byte inside sealed_ballot) -> MUST fail
	sealedBytes, _ := base64.RawURLEncoding.DecodeString(aliceCastItems[0]["sealed_ballot"])
	sealedBytes[len(sealedBytes)-1] ^= 0xff
	tamperedCast := []map[string]string{
		{
			"position_id":   aliceCastItems[0]["position_id"],
			"token":         aliceCastItems[0]["token"],
			"signature":     aliceCastItems[0]["signature"],
			"sealed_ballot": base64.RawURLEncoding.EncodeToString(sealedBytes),
		},
		aliceCastItems[1],
	}
	if badStatus, _, _ := postJSON(anonClient, portalURL+"/ballot/cast", nil, map[string]any{"items": tamperedCast}); badStatus == 200 {
		t.Fatal("SECURITY FAILURE: tampered ballot cast replay succeeded")
	}

	_, receiptHTML := mustGetBody(t, anonClient, portalURL+"/receipt?hash="+url.QueryEscape(receipt1))
	if !strings.Contains(receiptHTML, receipt1) {
		t.Fatalf("expected receipt page technical details to retain full hash %s", receipt1)
	}

	// Post-vote confirmation endpoint (email-only Alice) succeeds with zero ballot choices
	confStatus, confResp, confRaw := postJSON(aliceClient, portalURL+"/ballot/confirm-participation", map[string]string{"X-CSRF-Token": aliceBallotCSRF}, map[string]string{"receipt_hash": receipt1})
	if confStatus != 200 || confResp["sent"] != true {
		t.Fatalf("expected confirmation endpoint 200 sent=true, got %d %s", confStatus, confRaw)
	}

	// Already-voted voter trying Step 1 again gets explicit feedback immediately (never OTP step)
	reAliceClient := newBrowserClient()
	_, rePortal := mustGetBody(t, reAliceClient, portalURL)
	reCSRF := extractCSRF(t, rePortal)
	_, reRespBody := postFormCSRF(t, reAliceClient, portalURL+"/request-otp", reCSRF, url.Values{
		"full_name": {"Alice Mwangi"},
		"email":     {aliceEmail},
	})
	if !strings.Contains(strings.ToLower(reRespBody), "already voted") {
		t.Fatalf("expected already-voted feedback modal on repeat Step 1 request for Alice")
	}

	// 12. Voter 2 (Bob, SMS OTP, no engineering tag -> sees ONLY President, casts Abstain)
	bobClient := newBrowserClient()
	_, bPortal := mustGetBody(t, bobClient, portalURL)
	bobCSRF := extractCSRF(t, bPortal)
	_, bVerifyPage := postFormCSRF(t, bobClient, portalURL+"/request-otp", bobCSRF, url.Values{
		"full_name": {"Bob Otieno"},
		"email":     {bobEmail},
		"phone":     {"+254712345678"},
	})
	bobSMSOTP := smsCap.latestCode()
	if len(bobSMSOTP) != 6 {
		t.Fatalf("expected 6-digit SMS OTP for Bob, got %q", bobSMSOTP)
	}
	bobCSRF = extractCSRF(t, bVerifyPage)
	_, bBallotHTML := postFormCSRF(t, bobClient, portalURL+"/verify-otp", bobCSRF, url.Values{
		"otp_code": {bobSMSOTP},
	})
	if !strings.Contains(bBallotHTML, "President") || strings.Contains(bBallotHTML, "Engineering Representative") || strings.Contains(bBallotHTML, "Ladies Representative") {
		t.Fatal("expected Bob (male, no engineering tag) to see ONLY President and NOT Engineering/Ladies Representative")
	}
	bobBallotCSRF := extractCSRF(t, bBallotHTML)
	// Bob (male) attempting to request a blind token for Ladies Representative MUST be blocked
	if badTokStatus, _, _ := postJSON(bobClient, portalURL+"/ballot/issue-tokens", map[string]string{"X-CSRF-Token": bobBallotCSRF}, map[string]any{
		"items": []map[string]string{{"position_id": ladiesPosID, "blinded_msg": aliceItems[2].BlindedMsgB64}},
	}); badTokStatus == 200 {
		t.Fatal("SECURITY FAILURE: male voter obtained blind token for Ladies Representative")
	}
	bobItems := runNodeBlindAndSeal(t, repoRoot, nodeBlindReq{
		ElectionPub: electionPub,
		ElectionID:  election.ID.String(),
		Positions: []struct {
			PositionID  string `json:"position_id"`
			ModulusB64  string `json:"modulus_b64"`
			CandidateID string `json:"candidate_id"`
			Abstain     bool   `json:"abstain"`
		}{
			{PositionID: presPosID, ModulusB64: presMod, Abstain: true},
		},
	})
	bIssueStatus, bIssueResp, bIssueRaw := postJSON(bobClient, portalURL+"/ballot/issue-tokens", map[string]string{"X-CSRF-Token": bobBallotCSRF}, map[string]any{
		"items": []map[string]string{{"position_id": bobItems[0].PositionID, "blinded_msg": bobItems[0].BlindedMsgB64}},
	})
	if bIssueStatus != 200 {
		t.Fatalf("Bob issue-tokens failed: %d %s", bIssueStatus, bIssueRaw)
	}
	bSig := bIssueResp["signatures"].([]any)[0].(map[string]any)["blind_signature"].(string)
	bUnblinded := runNodeUnblind(t, repoRoot, bobItems[0], bSig)
	bCastStatus, bCastResp, bCastRaw := postJSON(anonClient, portalURL+"/ballot/cast", nil, map[string]any{
		"items": []map[string]string{{
			"position_id":   bobItems[0].PositionID,
			"token":         bobItems[0].TokenB64,
			"signature":     bUnblinded,
			"sealed_ballot": bobItems[0].SealedB64,
		}},
	})
	if bCastStatus != 200 || bCastResp["receipt_hash"] == "" {
		t.Fatalf("Bob anonymous abstain cast failed: %d %s", bCastStatus, bCastRaw)
	}

	// 13. Close election (verify late cast blocked) -> Certify
	_, dashAfterVotes := mustGetBody(t, adminClient, srv.URL+"/o/"+orgSlug+"/admin?election="+election.ID.String())
	csrf = extractCSRF(t, dashAfterVotes)
	_, _ = postFormCSRF(t, adminClient, elBase+"/close", csrf, nil)

	if lateStatus, _, _ := postJSON(anonClient, portalURL+"/ballot/cast", nil, map[string]any{"items": aliceCastItems}); lateStatus == 200 {
		t.Fatal("expected late ballot cast after CLOSE to be rejected")
	}

	_, _ = postFormCSRF(t, adminClient, elBase+"/certify", csrf, nil)

	// 14. Verify Public Results HTML (view-only, NO PDF/CSV links), Public export 403 block, and Admin Reports & Downloads
	resResp, resHTML := mustGetBody(t, srv.Client(), portalURL+"/results")
	if resResp.StatusCode != 200 {
		t.Fatalf("expected results page 200, got %d", resResp.StatusCode)
	}
	if !strings.Contains(resHTML, "Candidate A") || !strings.Contains(resHTML, "Engineering Candidate") || !strings.Contains(resHTML, "Ladies Candidate") {
		t.Fatal("expected all three winners in certified results HTML")
	}
	if !strings.Contains(resHTML, "Abstentions: 1") {
		t.Fatal("expected 1 abstention shown on certified results HTML")
	}
	if !strings.Contains(resHTML, "Did Not Vote (Absent)") {
		t.Fatal("expected Did Not Vote (Absent) accounting shown on certified results HTML")
	}
	if strings.Contains(resHTML, "results.pdf") || strings.Contains(resHTML, "turnout.csv") {
		t.Fatal("SECURITY FAILURE: public results page exposed PDF/CSV download links")
	}

	for _, pubBlocked := range []string{portalURL + "/results.pdf", portalURL + "/turnout.csv"} {
		bResp, _ := mustGetBody(t, srv.Client(), pubBlocked)
		if bResp.StatusCode != http.StatusForbidden {
			t.Fatalf("SECURITY FAILURE: expected public %s to return 403 Forbidden, got %d", pubBlocked, bResp.StatusCode)
		}
	}

	// Admin Reports page & chart endpoint
	repResp, repHTML := mustGetBody(t, adminClient, srv.URL+"/o/"+orgSlug+"/admin/reports?election="+election.ID.String())
	if repResp.StatusCode != 200 || !strings.Contains(repHTML, "Female") || !strings.Contains(repHTML, "PWD") {
		t.Fatalf("expected admin reports page 200 with Female and PWD breakdown, got %d", repResp.StatusCode)
	}
	chartResp, _ := mustGetBody(t, adminClient, srv.URL+"/o/"+orgSlug+"/admin/reports/chart/participation_pie?election="+election.ID.String())
	if chartResp.StatusCode != 200 {
		t.Fatalf("expected admin report chart 200, got %d", chartResp.StatusCode)
	}

	pdfReq, _ := http.NewRequest(http.MethodGet, elBase+"/reports/results.pdf", nil)
	pdfReq.Header.Set("Accept-Encoding", "gzip")
	pdfResp, err := adminClient.Do(pdfReq)
	if err != nil {
		t.Fatalf("GET admin results.pdf failed: %v", err)
	}
	pdfBytes, _ := io.ReadAll(pdfResp.Body)
	_ = pdfResp.Body.Close()
	if pdfResp.StatusCode != 200 || !strings.Contains(pdfResp.Header.Get("Content-Type"), "application/pdf") {
		t.Fatalf("expected valid admin PDF response, got status=%d ct=%q", pdfResp.StatusCode, pdfResp.Header.Get("Content-Type"))
	}
	if pdfResp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("expected PDF response to NOT be gzipped, got %q", pdfResp.Header.Get("Content-Encoding"))
	}
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF-")) {
		t.Fatalf("expected PDF magic header %%PDF-, got %q", string(pdfBytes[:min(8, len(pdfBytes))]))
	}

	csvResp, csvBody := mustGetBody(t, adminClient, elBase+"/reports/turnout.csv")
	if csvResp.StatusCode != 200 {
		t.Fatalf("expected admin turnout.csv 200, got %d", csvResp.StatusCode)
	}
	if !strings.Contains(csvBody, "Alice Mwangi") || !strings.Contains(csvBody, "Bob Otieno") {
		t.Fatalf("expected Alice and Bob in turnout CSV, got:\n%s", csvBody)
	}
	if !strings.Contains(csvBody, "Female") || !strings.Contains(csvBody, "Male") {
		t.Fatalf("expected gender column values in admin turnout CSV, got:\n%s", csvBody)
	}
	if !strings.Contains(csvBody, "'=SUM(1,2)") {
		t.Fatalf("expected formula-injection name to be neutralized as '=SUM(1,2), got:\n%s", csvBody)
	}

	demoResp, demoBody := mustGetBody(t, adminClient, elBase+"/reports/demographics.csv")
	if demoResp.StatusCode != 200 || !strings.Contains(demoBody, "gender:female") || !strings.Contains(demoBody, "group:pwd") {
		t.Fatalf("expected admin demographics.csv 200 with gender:female and group:pwd, got status=%d body=%s", demoResp.StatusCode, demoBody)
	}

	auditResp, auditHTML := mustGetBody(t, adminClient, srv.URL+"/o/"+orgSlug+"/admin/audit")
	if auditResp.StatusCode != 200 || !strings.Contains(auditHTML, "ELECTION_CERTIFIED") {
		t.Fatalf("expected admin audit page 200 containing ELECTION_CERTIFIED, got %d", auditResp.StatusCode)
	}
	validChain, totalEvents, err := auditStore.VerifyTenantChain(ctx, tenant.ID)
	if err != nil || !validChain || totalEvents < 4 {
		t.Fatalf("expected valid SHA-256 audit chain with >=4 events, got valid=%v total=%d err=%v", validChain, totalEvents, err)
	}
}
