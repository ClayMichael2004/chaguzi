package mailer

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"time"
)

func newMailerHTTPClient() *http.Client {
	tr := &http.Transport{
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		MaxIdleConns:        20,
		MaxIdleConnsPerHost: 10,
		IdleConnTimeout:     60 * time.Second,
	}
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: tr,
	}
}

// httpPostJSON sends a JSON POST request with bounded body draining for connection reuse
// and retries once on transient network errors, HTTP 429, or HTTP 5xx responses.
func httpPostJSON(
	ctx context.Context,
	client *http.Client,
	provider string,
	endpoint string,
	headers map[string]string,
	payload any,
	retryDelay time.Duration,
) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if retryDelay <= 0 {
		retryDelay = 250 * time.Millisecond
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			jitter := time.Duration(rand.Int63n(int64(retryDelay/2 + 1)))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(retryDelay + jitter):
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}

		resp, err := client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("%s request: %w", provider, err)
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()

		if resp.StatusCode < 300 {
			return nil
		}
		snippet := string(raw)
		if len(snippet) > 512 {
			snippet = snippet[:512]
		}
		lastErr = fmt.Errorf("%s status %d: %s", provider, resp.StatusCode, snippet)
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			continue
		}
		return lastErr
	}
	return lastErr
}
