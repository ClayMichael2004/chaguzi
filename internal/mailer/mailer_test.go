package mailer

import (
	"context"
	"strings"
	"testing"
)

func TestValidateEmailAndEscaping(t *testing.T) {
	if _, err := ValidateEmail("bad\r\nBcc:evil@example.com"); err == nil {
		t.Fatal("expected CRLF injection to be rejected")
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
	if err := cs.SendOTP(context.Background(), OTPMessage{To: valid, OrgName: "Kabarak", Code: "654321"}); err != nil {
		t.Fatalf("ConsoleSender failed: %v", err)
	}
	last, ok := cs.Last()
	if !ok || last.Code != "654321" {
		t.Fatal("expected ConsoleSender to capture sent OTP")
	}
}
