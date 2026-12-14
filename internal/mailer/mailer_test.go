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
