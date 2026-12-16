package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Resend sends through the Resend REST API with plain net/http. The official
// Go SDK (resend-go) would add a dependency for one POST.
//
// API as documented on 9 Dec 2026 (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/M1-notes.md section 3):
// https://resend.com/docs/api-reference/emails/send-email
//   - POST https://api.resend.com/emails, Authorization: Bearer <key>
//   - a User-Agent header is mandatory: requests without one get a 403
//   - Idempotency-Key: at most 256 characters, kept 24 hours
//   - response {"id": "..."}; 429 on rate limit or quota
type Resend struct {
	APIKey    Secret
	From      string // e.g. "Nōmiso <signin@send.example.com>"
	UserAgent string // e.g. "nomisod/1.2.3"
	Endpoint  string // defaults to https://api.resend.com/emails; tests override it
	Client    *http.Client
}

const resendEndpoint = "https://api.resend.com/emails"

type resendRequest struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Text    string   `json:"text"`
	HTML    string   `json:"html,omitempty"`
}

// Send posts one message. Errors carry the HTTP status and Resend's error
// name, never the message body.
func (r *Resend) Send(ctx context.Context, m Message) error {
	if r.APIKey == "" || r.From == "" {
		return ErrNotConfigured
	}
	if len(m.IdempotencyKey) > 256 {
		return fmt.Errorf("mail: idempotency key longer than 256 characters")
	}
	body, err := json.Marshal(resendRequest{From: r.From, To: []string{m.To}, Subject: m.Subject, Text: m.Text, HTML: m.HTML})
	if err != nil {
		return fmt.Errorf("mail: encode: %w", err)
	}
	endpoint := r.Endpoint
	if endpoint == "" {
		endpoint = resendEndpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("mail: request: %w", err)
	}
	ua := r.UserAgent
	if ua == "" {
		ua = "nomisod"
	}
	req.Header.Set("Authorization", "Bearer "+string(r.APIKey))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ua)
	if m.IdempotencyKey != "" {
		req.Header.Set("Idempotency-Key", m.IdempotencyKey)
	}
	client := r.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("mail: send: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 == 2 {
		return nil
	}
	var e struct {
		Name    string `json:"name"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &e)
	if e.Name == "" {
		e.Name = "unknown"
	}
	return fmt.Errorf("mail: resend returned %d (%s)", resp.StatusCode, e.Name)
}
