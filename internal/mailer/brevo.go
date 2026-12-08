package mailer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// BrevoSender delivers OTP emails via the Brevo v3 transactional SMTP HTTPS API.
type BrevoSender struct {
	apiKey   string
	from     string
	fromName string
	endpoint string
	client   *http.Client
}

func NewBrevoSender(apiKey, from, fromName string) *BrevoSender {
	return &BrevoSender{
		apiKey:   apiKey,
		from:     from,
		fromName: fromName,
		endpoint: "https://api.brevo.com/v3/smtp/email",
		client:   &http.Client{Timeout: 10 * time.Second},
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
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("api-key", s.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("brevo request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("brevo status %d: %s", resp.StatusCode, string(raw))
	}
	return nil
}
