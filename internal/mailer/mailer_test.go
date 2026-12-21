package mailer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateEmailAndEscaping(t *testing.T) {
	if _, err := ValidateEmail("bad\r\nBcc:evil@example.com"); err == nil {
		t.Fatal("expected CRLF injection to be rejected")
	}
	if _, err := ValidateEmail("bad\x00@example.com"); err == nil {
		t.Fatal("expected null byte to be rejected")
	}
	if _, err := ValidateEmail("Display <student@school.ac.ke>"); err == nil {
		t.Fatal("expected display-name format to be rejected")
	}
	if _, err := ValidateEmail("not-an-email"); err == nil {
		t.Fatal("expected invalid email to be rejected")
	}
	valid, err := ValidateEmail("  Student@School.AC.KE ")
	if err != nil || valid != "student@school.ac.ke" {
		t.Fatalf("unexpected validation result: %q %v", valid, err)
	}

	_, _, htmlBody := RenderOTPContent(OTPMessage{
		To:      valid,
		OrgName: `<script>alert(1)</script> Academy`,
		Purpose: "Voter Verification",
		Code:    "123456",
	})
	if strings.Contains(htmlBody, "<script>") {
		t.Fatal("expected HTML escaping on org name")
	}
	if !strings.Contains(htmlBody, "&lt;script&gt;") {
		t.Fatal("expected escaped script text in email body")
	}

	cs := NewConsoleSender()
	var defaultLog string
	cs.LogFunc = func(format string, args ...any) {
		defaultLog = fmt.Sprintf(format, args...)
	}
	if err := cs.SendOTP(context.Background(), OTPMessage{To: valid, OrgName: "Kabarak", Purpose: "Login", Code: "654321"}); err != nil {
		t.Fatalf("ConsoleSender failed: %v", err)
	}
	last, ok := cs.Last()
	if !ok || last.Code != "654321" {
		t.Fatal("expected ConsoleSender to capture sent OTP")
	}
	if strings.Contains(defaultLog, "654321") {
		t.Fatalf("expected PrintCode=false not to log OTP code, got %q", defaultLog)
	}

	var devLog string
	cs.PrintCode = true
	cs.LogFunc = func(format string, args ...any) {
		devLog = fmt.Sprintf(format, args...)
	}
	if err := cs.SendOTP(context.Background(), OTPMessage{To: valid, OrgName: "Kabarak", Purpose: "Login", Code: "654321"}); err != nil {
		t.Fatalf("ConsoleSender with PrintCode failed: %v", err)
	}
	if !strings.Contains(devLog, "654321") {
		t.Fatalf("expected PrintCode=true to log OTP code, got %q", devLog)
	}
	if strings.Contains(devLog, valid) || !strings.Contains(devLog, "st***@school.ac.ke") {
		t.Fatalf("expected PrintCode=true to keep email masked, got %q", devLog)
	}
}

func TestResendAndBrevoHTTPSenders(t *testing.T) {
	var gotResendAuth string
	var gotResendBody map[string]any
	resendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotResendAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotResendBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer resendSrv.Close()

	rs := NewResendSender("re_secret_key", "no-reply@mail.chaguzi.app", "Chaguzi")
	rs.endpoint = resendSrv.URL
	if err := rs.SendOTP(context.Background(), OTPMessage{
		To:      "voter@school.ac.ke",
		OrgName: "<b>School</b>",
		Purpose: "Login Code",
		Code:    "987654",
	}); err != nil {
		t.Fatalf("ResendSender failed: %v", err)
	}
	if gotResendAuth != "Bearer re_secret_key" {
		t.Fatalf("unexpected Resend auth header: %q", gotResendAuth)
	}
	if htmlStr, _ := gotResendBody["html"].(string); strings.Contains(htmlStr, "<b>School</b>") {
		t.Fatal("expected Resend HTML body to escape org name")
	}

	// Non-2xx from provider MUST return error
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("rate limited"))
	}))
	defer failSrv.Close()
	rs.endpoint = failSrv.URL
	if err := rs.SendOTP(context.Background(), OTPMessage{To: "voter@school.ac.ke", Code: "123456"}); err == nil {
		t.Fatal("expected HTTP 429 from Resend to return error")
	}

	// Brevo header & payload verification
	var gotBrevoKey string
	var gotBrevoBody map[string]any
	brevoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBrevoKey = r.Header.Get("api-key")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBrevoBody)
		w.WriteHeader(http.StatusCreated)
	}))
	defer brevoSrv.Close()

	bs := NewBrevoSender("xkeysib-test", "no-reply@mail.chaguzi.app", "Chaguzi")
	bs.endpoint = brevoSrv.URL
	if err := bs.SendOTP(context.Background(), OTPMessage{
		To:      "voter@school.ac.ke",
		OrgName: "School",
		Purpose: "Voter Code",
		Code:    "112233",
	}); err != nil {
		t.Fatalf("BrevoSender failed: %v", err)
	}
	if gotBrevoKey != "xkeysib-test" {
		t.Fatalf("unexpected Brevo api-key header: %q", gotBrevoKey)
	}
	if textStr, _ := gotBrevoBody["textContent"].(string); !strings.Contains(textStr, "112233") {
		t.Fatal("expected Brevo textContent to include OTP code")
	}
}

func TestPhoneNormalizationAndSMSSenders(t *testing.T) {
	cases := map[string]string{
		"0712345678":      "+254712345678",
		"0112 345 678":    "+254112345678",
		"+254712-345-678": "+254712345678",
		"254712345678":    "+254712345678",
	}
	for in, want := range cases {
		got, err := NormalizePhone(in)
		if err != nil || got != want {
			t.Fatalf("NormalizePhone(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "abc", "12345", "071234\r\n890"} {
		if _, err := NormalizePhone(bad); err == nil {
			t.Fatalf("expected invalid phone %q to fail", bad)
		}
	}

	var logged []string
	cs := NewConsoleSMSSender()
	cs.LogFunc = func(format string, args ...any) {
		logged = append(logged, fmt.Sprintf(format, args...))
	}
	if err := cs.SendOTPSMS(context.Background(), SMSMessage{To: "0712345678", OrgName: "Kabarak", Purpose: "Vote", Code: "445566"}); err != nil {
		t.Fatalf("ConsoleSMSSender failed: %v", err)
	}
	if strings.Contains(logged[0], "445566") || strings.Contains(logged[0], "123456") {
		t.Fatalf("expected masked phone and hidden code when PrintCode=false, got %q", logged[0])
	}
	cs.PrintCode = true
	if err := cs.SendOTPSMS(context.Background(), SMSMessage{To: "0712345678", OrgName: "Kabarak", Purpose: "Vote", Code: "445566"}); err != nil {
		t.Fatalf("ConsoleSMSSender dev failed: %v", err)
	}
	if !strings.Contains(logged[1], "445566") {
		t.Fatalf("expected dev code in log when PrintCode=true, got %q", logged[1])
	}

	var gotKey string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("api-key")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	bs := NewBrevoSMSSender("xkeysib-sms", "ChaguziApp")
	bs.endpoint = srv.URL
	if err := bs.SendOTPSMS(context.Background(), SMSMessage{To: "0712345678", OrgName: "Kabarak", Code: "778899"}); err != nil {
		t.Fatalf("BrevoSMSSender failed: %v", err)
	}
	if gotKey != "xkeysib-sms" || gotBody["recipient"] != "254712345678" {
		t.Fatalf("unexpected Brevo SMS request: key=%q body=%+v", gotKey, gotBody)
	}
	if content, _ := gotBody["content"].(string); !strings.Contains(content, "778899") {
		t.Fatalf("expected OTP in SMS content, got %q", content)
	}
}

func TestMailerRetryOnTransientFailure(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		if attempts == 1 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("upstream blip"))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	rs := NewResendSender("re_key", "no-reply@mail.chaguzi.app", "Chaguzi")
	rs.endpoint = srv.URL
	rs.retryDelay = 5 * 1000000 // 5ms
	if err := rs.SendOTP(context.Background(), OTPMessage{To: "voter@school.ac.ke", Code: "123456"}); err != nil {
		t.Fatalf("expected retry to recover from transient 502, got %v", err)
	}
	if attempts != 2 {
		t.Fatalf("expected exactly 2 attempts, got %d", attempts)
	}

	// Persistent 429 must still fail after retry
	rateAttempts := 0
	srv429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rateAttempts++
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("rate limited"))
	}))
	defer srv429.Close()

	rs.endpoint = srv429.URL
	if err := rs.SendOTP(context.Background(), OTPMessage{To: "voter@school.ac.ke", Code: "123456"}); err == nil {
		t.Fatal("expected persistent 429 to return error")
	}
	if rateAttempts != 2 {
		t.Fatalf("expected 2 attempts on 429, got %d", rateAttempts)
	}
}

func TestVoteConfirmationFormattingAndSenders(t *testing.T) {
	code := FormatConfirmationCode("a1b2c3d4e5f67890abcdef")
	if code != "A1B2-C3D4-E5F6" {
		t.Fatalf("FormatConfirmationCode unexpected value: %q", code)
	}
	if got := FormatConfirmationCode(""); got != "RECORDED" {
		t.Fatalf("expected empty hash to yield RECORDED, got %q", got)
	}

	subj, textBody, htmlBody := RenderVoteConfirmationContent(VoteConfirmationMessage{
		To:            "voter@school.ac.ke",
		OrgName:       `<script>x</script> Uni`,
		ElectionTitle: "Guild 2026",
		ReferenceCode: code,
		CastAtUTC:     "2026-12-21 15:00 UTC",
	})
	if !strings.Contains(subj, "Guild 2026") || !strings.Contains(textBody, code) {
		t.Fatalf("unexpected confirmation text/subject: subj=%q text=%q", subj, textBody)
	}
	if strings.Contains(htmlBody, "<script>") || !strings.Contains(htmlBody, "&lt;script&gt;") {
		t.Fatal("expected confirmation HTML body to escape org name")
	}

	ce := NewConsoleSender()
	if err := ce.SendVoteConfirmation(context.Background(), VoteConfirmationMessage{
		To: "voter@school.ac.ke", OrgName: "Kabarak", ElectionTitle: "Guild 2026", ReferenceCode: code,
	}); err != nil {
		t.Fatalf("ConsoleSender.SendVoteConfirmation failed: %v", err)
	}
	if len(ce.Confirmations) != 1 || ce.Confirmations[0].ReferenceCode != code {
		t.Fatalf("expected captured confirmation email, got %+v", ce.Confirmations)
	}

	csms := NewConsoleSMSSender()
	if err := csms.SendVoteConfirmationSMS(context.Background(), SMSConfirmationMessage{
		To: "0712345678", OrgName: "Kabarak", ElectionTitle: "Guild 2026", ReferenceCode: code,
	}); err != nil {
		t.Fatalf("ConsoleSMSSender.SendVoteConfirmationSMS failed: %v", err)
	}
	if len(csms.Confirmations) != 1 || csms.Confirmations[0].To != "+254712345678" {
		t.Fatalf("expected captured confirmation SMS, got %+v", csms.Confirmations)
	}

	var gotBrevoBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBrevoBody)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	bs := NewBrevoSender("k", "from@chaguzi.app", "Chaguzi")
	bs.endpoint = srv.URL
	if err := bs.SendVoteConfirmation(context.Background(), VoteConfirmationMessage{
		To: "voter@school.ac.ke", OrgName: "Kabarak", ElectionTitle: "Guild 2026", ReferenceCode: code,
	}); err != nil {
		t.Fatalf("BrevoSender.SendVoteConfirmation failed: %v", err)
	}
	if txt, _ := gotBrevoBody["textContent"].(string); !strings.Contains(txt, code) {
		t.Fatalf("expected Brevo confirmation email to include code, got %q", txt)
	}

	bsms := NewBrevoSMSSender("k", "Chaguzi")
	bsms.endpoint = srv.URL
	if err := bsms.SendVoteConfirmationSMS(context.Background(), SMSConfirmationMessage{
		To: "0712345678", OrgName: "Kabarak", ElectionTitle: "Guild 2026", ReferenceCode: code,
	}); err != nil {
		t.Fatalf("BrevoSMSSender.SendVoteConfirmationSMS failed: %v", err)
	}
	if content, _ := gotBrevoBody["content"].(string); !strings.Contains(content, code) {
		t.Fatalf("expected Brevo confirmation SMS to include code, got %q", content)
	}
}

func TestConfigurablePhoneCountryCodeAndEndpoints(t *testing.T) {
	orig := DefaultPhoneCountryCode()
	t.Cleanup(func() { SetDefaultPhoneCountryCode(orig) })

	SetDefaultPhoneCountryCode("+256")
	got, err := NormalizePhone("0712345678")
	if err != nil || got != "+256712345678" {
		t.Fatalf("expected +256712345678 with country code 256, got %q (%v)", got, err)
	}

	bs := NewBrevoSender("k", "from@example.org", "Org")
	bs.SetEndpoint("https://proxy.example.org/brevo")
	if bs.endpoint != "https://proxy.example.org/brevo" {
		t.Fatalf("expected Brevo endpoint override, got %q", bs.endpoint)
	}
}
