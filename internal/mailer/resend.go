package mailer

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// ResendSender delivers OTP emails via the Resend HTTPS API.
type ResendSender struct {
	apiKey     string
	from       string
	fromName   string
	endpoint   string
	client     *http.Client
	retryDelay time.Duration
}

func NewResendSender(apiKey, from, fromName string) *ResendSender {
	return &ResendSender{
		apiKey:     apiKey,
		from:       from,
		fromName:   fromName,
		endpoint:   "https://api.resend.com/emails",
		client:     newMailerHTTPClient(),
		retryDelay: 250 * time.Millisecond,
	}
}

// SetEndpoint overrides the Resend API endpoint when non-empty.
func (s *ResendSender) SetEndpoint(url string) {
	if u := strings.TrimSpace(url); u != "" {
		s.endpoint = u
	}
}

func (s *ResendSender) SendOTP(ctx context.Context, msg OTPMessage) error {
	to, err := ValidateEmail(msg.To)
	if err != nil {
		return fmt.Errorf("validate recipient: %w", err)
	}
	subject, textBody, htmlBody := RenderOTPContent(msg)

	payload := map[string]any{
		"from":    fmt.Sprintf("%s <%s>", s.fromName, s.from),
		"to":      []string{to},
		"subject": subject,
		"text":    textBody,
		"html":    htmlBody,
	}
	return httpPostJSON(ctx, s.client, "resend", s.endpoint, map[string]string{
		"Authorization": "Bearer " + s.apiKey,
	}, payload, s.retryDelay)
}

func (s *ResendSender) SendVoteConfirmation(ctx context.Context, msg VoteConfirmationMessage) error {
	to, err := ValidateEmail(msg.To)
	if err != nil {
		return fmt.Errorf("validate recipient: %w", err)
	}
	subject, textBody, htmlBody := RenderVoteConfirmationContent(msg)

	payload := map[string]any{
		"from":    fmt.Sprintf("%s <%s>", s.fromName, s.from),
		"to":      []string{to},
		"subject": subject,
		"text":    textBody,
		"html":    htmlBody,
	}
	return httpPostJSON(ctx, s.client, "resend", s.endpoint, map[string]string{
		"Authorization": "Bearer " + s.apiKey,
	}, payload, s.retryDelay)
}
