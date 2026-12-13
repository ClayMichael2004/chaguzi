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

// ResendSender delivers OTP emails via the Resend HTTPS API.
type ResendSender struct {
	apiKey   string
	from     string
	fromName string
	endpoint string
	client   *http.Client
}

func NewResendSender(apiKey, from, fromName string) *ResendSender {
	return &ResendSender{
		apiKey:   apiKey,
		from:     from,
		fromName: fromName,
		endpoint: "https://api.resend.com/emails",
		client:   &http.Client{Timeout: 10 * time.Second},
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
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("resend request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("resend status %d: %s", resp.StatusCode, string(raw))
	}
	return nil
}
