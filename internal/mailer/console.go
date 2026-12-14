package mailer

import (
	"context"
	"fmt"
	"log"
	"sync"
)

// ConsoleSender records masked send logs for local development and exposes sent messages to unit tests.
type ConsoleSender struct {
	mu        sync.Mutex
	Sent      []OTPMessage
	PrintCode bool
	LogFunc   func(format string, args ...any)
}

func NewConsoleSender() *ConsoleSender {
	return &ConsoleSender{
		LogFunc: log.Printf,
	}
}

func (c *ConsoleSender) SendOTP(_ context.Context, msg OTPMessage) error {
	to, err := ValidateEmail(msg.To)
	if err != nil {
		return fmt.Errorf("validate recipient: %w", err)
	}
	msg.To = to
	c.mu.Lock()
	c.Sent = append(c.Sent, msg)
	c.mu.Unlock()

	if c.LogFunc != nil {
		if c.PrintCode {
			c.LogFunc("[mailer:console] OTP dispatched to %s (%s) — DEV CODE: %s", MaskEmail(to), msg.Purpose, msg.Code)
		} else {
			c.LogFunc("[mailer:console] OTP dispatched to %s (%s)", MaskEmail(to), msg.Purpose)
		}
	}
	return nil
}

// Last returns the most recent message captured by ConsoleSender (for tests/dev).
func (c *ConsoleSender) Last() (OTPMessage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.Sent) == 0 {
		return OTPMessage{}, false
	}
	return c.Sent[len(c.Sent)-1], true
}
