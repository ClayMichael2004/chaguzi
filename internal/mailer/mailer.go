package mailer

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/mail"
	"strings"
)

// OTPMessage describes an OTP verification email with strict plain and HTML bodies.
type OTPMessage struct {
	To        string
	OrgName   string
	Purpose   string
	Code      string
	ExpiresIn string
}

// Sender sends transactional verification emails.
type Sender interface {
	SendOTP(ctx context.Context, msg OTPMessage) error
}

// ValidateEmail verifies an email address has no CR/LF header injection characters and parses cleanly.
func ValidateEmail(raw string) (string, error) {
	cleaned := strings.TrimSpace(strings.ToLower(raw))
	if cleaned == "" || len(cleaned) > 254 {
		return "", errors.New("invalid email length")
	}
	if strings.ContainsAny(cleaned, "\r\n\x00") {
		return "", errors.New("invalid email characters")
	}
	parsed, err := mail.ParseAddress(cleaned)
	if err != nil || parsed.Address != cleaned {
		return "", errors.New("invalid email format")
	}
	return cleaned, nil
}

// RenderOTPContent builds a clean, HTML-escaped subject, text body, and HTML body.
func RenderOTPContent(msg OTPMessage) (subject, textBody, htmlBody string) {
	org := strings.TrimSpace(msg.OrgName)
	if org == "" {
		org = "Chaguzi"
	}
	purpose := strings.TrimSpace(msg.Purpose)
	if purpose == "" {
		purpose = "Verification Code"
	}
	expires := strings.TrimSpace(msg.ExpiresIn)
	if expires == "" {
		expires = "10 minutes"
	}

	safeOrg := html.EscapeString(org)
	safePurpose := html.EscapeString(purpose)
	safeCode := html.EscapeString(msg.Code)
	safeExpires := html.EscapeString(expires)

	subject = fmt.Sprintf("%s: %s (%s)", org, purpose, msg.Code)
	textBody = fmt.Sprintf(
		"%s - %s\n\nYour verification code is: %s\nThis code expires in %s.\n\nIf you did not request this code, ignore this message.",
		org, purpose, msg.Code, expires,
	)
	htmlBody = fmt.Sprintf(
		`<div style="font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Arial,sans-serif;max-width:480px;margin:0 auto;padding:24px;border:1px solid #e4e4e7;border-radius:8px;background:#ffffff;color:#09090b;">`+
			`<p style="margin:0 0 6px;font-size:12px;color:#71717a;text-transform:uppercase;letter-spacing:0.05em;">%s</p>`+
			`<h2 style="margin:0 0 12px;font-size:18px;font-weight:700;">%s</h2>`+
			`<p style="margin:0 0 18px;font-size:14px;color:#71717a;line-height:1.5;">Enter the 6-digit code below to continue. It expires in %s.</p>`+
			`<div style="background:#f4f4f5;border:1px solid #e4e4e7;border-radius:6px;padding:16px;text-align:center;font-size:28px;font-weight:700;letter-spacing:0.25em;color:#09090b;">%s</div>`+
			`<p style="margin:18px 0 0;font-size:12px;color:#a1a1aa;">If you did not request this code, you can ignore this email.</p>`+
			`</div>`,
		safeOrg, safePurpose, safeExpires, safeCode,
	)
	return subject, textBody, htmlBody
}

// MaskEmail obscures local-part characters for safe audit/console logs.
func MaskEmail(email string) string {
	parts := strings.SplitN(email, "@", 2)
	if len(parts) != 2 || len(parts[0]) == 0 {
		return "***"
	}
	local := parts[0]
	if len(local) <= 2 {
		return local[:1] + "***@" + parts[1]
	}
	return local[:2] + "***@" + parts[1]
}
