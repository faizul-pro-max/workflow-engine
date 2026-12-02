package outbox

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/faizulg/workflow-engine/internal/domain"
)

// UserAgent is sent with every webhook request.
const UserAgent = "workflow-engine-relay/1"

// maxErrorBody bounds how much of a non-2xx response body ends up in the error.
const maxErrorBody = 4 << 10

// Sender delivers one outbox message. A nil error means the receiver accepted it.
type Sender interface {
	Send(ctx context.Context, msg domain.OutboxMessage) error
}

// WebhookSender POSTs the raw payload bytes to URL, signed with Secret.
type WebhookSender struct {
	URL    string
	Secret []byte
	Client *http.Client // nil => http.DefaultClient (the relay bounds each send with a ctx timeout)
}

var _ Sender = (*WebhookSender)(nil)

// Send POSTs msg.Payload exactly as stored. Any non-2xx status is an error that
// includes at most 4 KiB of the response body.
func (s *WebhookSender) Send(ctx context.Context, msg domain.OutboxMessage) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL, bytes.NewReader(msg.Payload))
	if err != nil {
		return fmt.Errorf("build webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("X-Event-ID", msg.MessageID)
	req.Header.Set("X-Event-Type", msg.EventType)
	req.Header.Set("X-Signature-256", Sign(s.Secret, msg.Payload))

	client := s.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("webhook request: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	// Drain a little more so the connection can be reused; ignore errors.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if len(body) > 0 {
			return fmt.Errorf("webhook returned HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(body))
		}
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}
