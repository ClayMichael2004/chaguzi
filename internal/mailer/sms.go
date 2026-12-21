package mailer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var defaultPhoneCC atomic.Value

func init() {
	defaultPhoneCC.Store("254")
}

// SetDefaultPhoneCountryCode configures the digits-only country code used for local 07/01 numbers.
func SetDefaultPhoneCountryCode(code string) {
	var b strings.Builder
	for _, r := range strings.TrimSpace(code) {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	if s := b.String(); len(s) >= 1 && len(s) <= 4 {
		defaultPhoneCC.Store(s)
	}
}

// DefaultPhoneCountryCode returns the active default dialing prefix (defaults to "254").
func DefaultPhoneCountryCode() string {
	if v, ok := defaultPhoneCC.Load().(string); ok && v != "" {
		return v
	}
	return "254"
}

// SMSMessage describes a transactional OTP SMS message.
type SMSMessage struct {
	To        string
	OrgName   string
	Purpose   string
	Code      string
	ExpiresIn string
}

// SMSConfirmationMessage describes a privacy-safe post-vote confirmation SMS (zero ballot choices).
type SMSConfirmationMessage struct {
	To            string
	OrgName       string
	ElectionTitle string
	ReferenceCode string
}

// SMSSender delivers one-time verification codes over SMS.
type SMSSender interface {
	SendOTPSMS(ctx context.Context, msg SMSMessage) error
}

// ConfirmationSMSSender is optionally implemented by SMS senders supporting post-vote confirmations.
type ConfirmationSMSSender interface {
	SendVoteConfirmationSMS(ctx context.Context, msg SMSConfirmationMessage) error
}

// NormalizePhone validates and normalizes Kenyan local numbers (07/01) and E.164 numbers to +digits.
func NormalizePhone(raw string) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", errors.New("phone number is empty")
	}
	if strings.ContainsAny(cleaned, "\r\n\x00") {
		return "", errors.New("invalid phone characters")
	}

	var b strings.Builder
	for i, r := range cleaned {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && i == 0:
		case r == ' ' || r == '-' || r == '(' || r == ')':
		default:
			return "", errors.New("invalid phone number format")
		}
	}
	digits := b.String()
	if strings.HasPrefix(digits, "0") && len(digits) == 10 && (digits[1] == '7' || digits[1] == '1') {
		digits = DefaultPhoneCountryCode() + digits[1:]
	}
	if len(digits) < 10 || len(digits) > 15 {
		return "", errors.New("phone number must have 10 to 15 digits")
	}
	return "+" + digits, nil
}

// MaskPhone hides middle digits for safe logs.
func MaskPhone(phone string) string {
	if len(phone) <= 6 {
		return "***"
	}
	return phone[:4] + "****" + phone[len(phone)-2:]
}

// ConsoleSMSSender logs SMS OTP events locally and captures messages for tests.
type ConsoleSMSSender struct {
	mu            sync.Mutex
	Sent          []SMSMessage
	Confirmations []SMSConfirmationMessage
	PrintCode     bool
	LogFunc       func(format string, args ...any)
}

func NewConsoleSMSSender() *ConsoleSMSSender {
	return &ConsoleSMSSender{
		LogFunc: log.Printf,
	}
}

func (c *ConsoleSMSSender) SendOTPSMS(_ context.Context, msg SMSMessage) error {
	to, err := NormalizePhone(msg.To)
	if err != nil {
		return fmt.Errorf("validate phone: %w", err)
	}
	msg.To = to
	c.mu.Lock()
	c.Sent = append(c.Sent, msg)
	printCode := c.PrintCode
	c.mu.Unlock()

	if c.LogFunc != nil {
		if printCode {
			c.LogFunc("[sms:console] OTP dispatched to %s (%s) — DEV CODE: %s", MaskPhone(to), msg.Purpose, msg.Code)
		} else {
			c.LogFunc("[sms:console] OTP dispatched to %s (%s)", MaskPhone(to), msg.Purpose)
		}
	}
	return nil
}

func (c *ConsoleSMSSender) SendVoteConfirmationSMS(_ context.Context, msg SMSConfirmationMessage) error {
	to, err := NormalizePhone(msg.To)
	if err != nil {
		return fmt.Errorf("validate phone: %w", err)
	}
	msg.To = to
	c.mu.Lock()
	c.Confirmations = append(c.Confirmations, msg)
	c.mu.Unlock()
	if c.LogFunc != nil {
		c.LogFunc("[sms:console] vote confirmation dispatched to %s (%s, ref %s)", MaskPhone(to), msg.ElectionTitle, msg.ReferenceCode)
	}
	return nil
}

func (c *ConsoleSMSSender) Last() (SMSMessage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.Sent) == 0 {
		return SMSMessage{}, false
	}
	return c.Sent[len(c.Sent)-1], true
}

// BrevoSMSSender sends transactional OTP SMS via Brevo v3 HTTPS API.
type BrevoSMSSender struct {
	apiKey     string
	sender     string
	endpoint   string
	client     *http.Client
	retryDelay time.Duration
}

func NewBrevoSMSSender(apiKey, sender string) *BrevoSMSSender {
	s := strings.TrimSpace(sender)
	if s == "" {
		s = "Chaguzi"
	}
	if len(s) > 11 {
		s = s[:11]
	}
	return &BrevoSMSSender{
		apiKey:     apiKey,
		sender:     s,
		endpoint:   "https://api.brevo.com/v3/transactionalSMS/sms",
		client:     newMailerHTTPClient(),
		retryDelay: 250 * time.Millisecond,
	}
}

// SetEndpoint overrides the Brevo transactional SMS API endpoint when non-empty.
func (s *BrevoSMSSender) SetEndpoint(url string) {
	if u := strings.TrimSpace(url); u != "" {
		s.endpoint = u
	}
}

func (s *BrevoSMSSender) SendOTPSMS(ctx context.Context, msg SMSMessage) error {
	to, err := NormalizePhone(msg.To)
	if err != nil {
		return fmt.Errorf("validate phone: %w", err)
	}
	expires := strings.TrimSpace(msg.ExpiresIn)
	if expires == "" {
		expires = "10 minutes"
	}
	org := strings.TrimSpace(msg.OrgName)
	if org == "" {
		org = "Chaguzi"
	}
	content := fmt.Sprintf("%s: Your voting verification code is %s. Expires in %s.", org, msg.Code, expires)

	payload := map[string]any{
		"sender":    s.sender,
		"recipient": strings.TrimPrefix(to, "+"),
		"content":   content,
		"type":      "transactional",
	}
	return httpPostJSON(ctx, s.client, "brevo sms", s.endpoint, map[string]string{
		"api-key": s.apiKey,
	}, payload, s.retryDelay)
}

func (s *BrevoSMSSender) SendVoteConfirmationSMS(ctx context.Context, msg SMSConfirmationMessage) error {
	to, err := NormalizePhone(msg.To)
	if err != nil {
		return fmt.Errorf("validate phone: %w", err)
	}
	org := strings.TrimSpace(msg.OrgName)
	if org == "" {
		org = "Chaguzi"
	}
	election := strings.TrimSpace(msg.ElectionTitle)
	if election == "" {
		election = "election"
	}
	ref := strings.TrimSpace(msg.ReferenceCode)
	if ref == "" {
		ref = "RECORDED"
	}
	content := fmt.Sprintf("%s: Your anonymous vote in %s has been recorded. Ref: %s.", org, election, ref)

	payload := map[string]any{
		"sender":    s.sender,
		"recipient": strings.TrimPrefix(to, "+"),
		"content":   content,
		"type":      "transactional",
	}
	return httpPostJSON(ctx, s.client, "brevo sms", s.endpoint, map[string]string{
		"api-key": s.apiKey,
	}, payload, s.retryDelay)
}
