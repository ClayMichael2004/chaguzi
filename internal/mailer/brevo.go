package mailer

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// BrevoSender delivers OTP emails via the Brevo v3 transactional SMTP HTTPS API.
type BrevoSender struct {
	apiKey     string
	from       string
	fromName   string
	endpoint   string
	client     *http.Client
	retryDelay time.Duration
}

func NewBrevoSender(apiKey, from, fromName string) *BrevoSender {
	return &BrevoSender{
		apiKey:     apiKey,
		from:       from,
		fromName:   fromName,
		endpoint:   "https://api.brevo.com/v3/smtp/email",
		client:     newMailerHTTPClient(),
		retryDelay: 250 * time.Millisecond,
	}
}

func (s *BrevoSender) SendOTP(ctx context.Context, msg OTPMessage) error {
	to, err := ValidateEmail(msg.To)
	if err != nil {
		return fmt.Errorf("validate recipient: %w", err)
	}
	subject, textBody, htmlBody := RenderOTPContent(msg)

	payload := map[string]any{
		"sender":      map[string]string{"name": s.fromName, "email": s.from},
		"to":          []map[string]string{{"email": to}},
		"subject":     subject,
		"textContent": textBody,
		"htmlContent": htmlBody,
	}
	return httpPostJSON(ctx, s.client, "brevo", s.endpoint, map[string]string{
		"api-key": s.apiKey,
	}, payload, s.retryDelay)
}

func (s *BrevoSender) SendVoteConfirmation(ctx context.Context, msg VoteConfirmationMessage) error {
	to, err := ValidateEmail(msg.To)
	if err != nil {
		return fmt.Errorf("validate recipient: %w", err)
	}
	subject, textBody, htmlBody := RenderVoteConfirmationContent(msg)

	payload := map[string]any{
		"sender":      map[string]string{"name": s.fromName, "email": s.from},
		"to":          []map[string]string{{"email": to}},
		"subject":     subject,
		"textContent": textBody,
		"htmlContent": htmlBody,
	}
	return httpPostJSON(ctx, s.client, "brevo", s.endpoint, map[string]string{
		"api-key": s.apiKey,
	}, payload, s.retryDelay)
}
