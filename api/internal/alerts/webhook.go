package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/local/mtn-fibrex/api/internal/store"
)

const (
	webhookTimeout    = 5 * time.Second
	webhookRetryDelay = time.Second
	webhookAttempts   = 2
)

// Webhook posts alert transitions as JSON to one fixed URL.
//
// SECURITY: webhook URLs usually carry a secret in their path or query, so errors returned
// from here never contain the URL.
type Webhook struct {
	url        string
	client     *http.Client
	retryDelay time.Duration
}

// WebhookPayload is the JSON body posted for each transition.
type WebhookPayload struct {
	// Event is EventOpened or EventResolved.
	Event  string      `json:"event"`
	SentAt time.Time   `json:"sentAt"`
	Alert  store.Alert `json:"alert"`
}

// NewWebhook returns a notifier that posts to url.
func NewWebhook(url string) *Webhook {
	return &Webhook{
		url: url,
		client: &http.Client{
			Timeout: webhookTimeout,
			// Do not forward alert details to a host the operator did not configure.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		retryDelay: webhookRetryDelay,
	}
}

// Notify posts the alert, retrying once. Any 2xx response is success.
func (w *Webhook) Notify(ctx context.Context, event string, alert store.Alert) error {
	body, err := json.Marshal(WebhookPayload{Event: event, SentAt: time.Now().UTC(), Alert: alert})
	if err != nil {
		return fmt.Errorf("encode webhook payload: %w", err)
	}
	for attempt := 1; ; attempt++ {
		err = w.post(ctx, body)
		if err == nil || attempt == webhookAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(w.retryDelay):
		}
	}
}

func (w *Webhook) post(ctx context.Context, body []byte) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, w.url, bytes.NewReader(body))
	if err != nil {
		return errors.New("build webhook request: invalid URL")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "FibreXWatch")
	response, err := w.client.Do(request)
	if err != nil {
		// *url.Error includes the full URL; keep only its cause.
		var urlError *url.Error
		if errors.As(err, &urlError) {
			err = urlError.Err
		}
		return fmt.Errorf("post webhook: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("post webhook: status %d", response.StatusCode)
	}
	return nil
}
