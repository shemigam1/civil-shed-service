package mail

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Resend sends email through the Resend HTTP API (resend.com).
type Resend struct {
	apiKey  string
	from    string
	baseURL string
	http    *http.Client
}

// NewResend returns a Resend mailer. from is the sender, e.g.
// "Civil Shed <codes@yourdomain>", on a domain verified in Resend.
func NewResend(apiKey, from string) *Resend {
	return &Resend{
		apiKey:  apiKey,
		from:    from,
		baseURL: "https://api.resend.com",
		http:    &http.Client{Timeout: 15 * time.Second},
	}
}

type resendEmail struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Text    string   `json:"text"`
}

// SendError is a non-2xx response from the provider.
type SendError struct {
	Status  int
	Message string
}

func (e *SendError) Error() string {
	return fmt.Sprintf("mail: provider returned %d: %s", e.Status, e.Message)
}

// Permanent reports whether retrying can't help: a 4xx other than timeouts
// and rate limiting (bad address, unverified sender, invalid key).
func (e *SendError) Permanent() bool {
	return e.Status >= 400 && e.Status < 500 &&
		e.Status != http.StatusRequestTimeout && e.Status != http.StatusTooManyRequests
}

func (r *Resend) Send(ctx context.Context, msg Message) error {
	body, err := json.Marshal(resendEmail{
		From:    r.from,
		To:      []string{msg.To},
		Subject: msg.Subject,
		Text:    msg.Text,
	})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.baseURL+"/emails", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "civil-shed-service")
	if msg.IdempotencyKey != "" {
		req.Header.Set("Idempotency-Key", msg.IdempotencyKey)
	}

	resp, err := r.http.Do(req)
	if err != nil {
		return fmt.Errorf("mail: send: %w", err) // network error: retryable
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}

	// Resend explains errors as {"name": "...", "message": "..."}. Keep the
	// message for the logs; never log the request (it carries the code).
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &e) != nil || e.Message == "" {
		e.Message = string(raw)
	}
	return &SendError{Status: resp.StatusCode, Message: e.Message}
}
