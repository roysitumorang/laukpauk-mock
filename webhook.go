package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// webhookSender posts webhooks to the backend and logs how it answered.
type webhookSender struct {
	store  *store
	client *http.Client
	logger *slog.Logger
}

func newWebhookSender(s *store, logger *slog.Logger) *webhookSender {
	return &webhookSender{store: s, client: &http.Client{Timeout: 15 * time.Second}, logger: logger}
}

// send posts body to url with headers; it answers the backend's status code and body, and an error unless 2xx.
func (q *webhookSender) send(gateway, event, method, url string, headers map[string]string, body []byte) (int, []byte, error) {
	entry := webhookLog{At: time.Now(), Gateway: gateway, Event: event, URL: url}
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		entry.Error = err.Error()
		q.store.addWebhook(entry)
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := q.client.Do(req)
	if err != nil {
		entry.Error = err.Error()
		q.store.addWebhook(entry)
		q.logger.Warn("webhook", "gateway", gateway, "event", event, "error", err)
		return 0, nil, err
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	entry.Status = resp.StatusCode
	entry.Response = truncate(string(answer), 500)
	q.store.addWebhook(entry)
	q.logger.Info("webhook", "gateway", gateway, "event", event, "status", resp.StatusCode)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// the URL and the answer's body tell a wrong BACKEND_URL (another server, an empty body) from the backend's refusal
		body := strings.TrimSpace(truncate(string(answer), 200))
		if body == "" {
			body = "(empty body: is BACKEND_URL the laukpauk backend?)"
		}
		return resp.StatusCode, answer, fmt.Errorf("%s %s answered %d: %s", method, url, resp.StatusCode, body)
	}
	return resp.StatusCode, answer, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// errWebhookRefused wraps a webhook the backend didn't take: the payment stays pending, so it can be tried again
// once the backend or the settings are fixed.
var errWebhookRefused = errors.New("the backend didn't take the webhook, so the payment stays pending")

// settle moves a pending payment to status (paid, failed or expired) and sends the gateway's webhook for it. When
// the backend doesn't take the webhook, the payment goes back to pending and the error wraps errWebhookRefused.
func (s *server) settle(id, status, failureReason string) error {
	err := s.settleAndNotify(id, status, failureReason)
	var refused webhookError
	if errors.As(err, &refused) {
		s.store.revert(id)
		return fmt.Errorf("%w: %s", errWebhookRefused, refused.err)
	}
	return err
}

// webhookError is a webhook that failed to reach the backend or that the backend refused.
type webhookError struct{ err error }

func (q webhookError) Error() string { return q.err.Error() }

func (s *server) settleAndNotify(id, status, failureReason string) error {
	current, err := s.store.payment(id)
	if err != nil {
		return err
	}
	if current.Gateway == gatewayDoku && status == statusFailed {
		return errors.New("DOKU virtual accounts have no failed payment; expire it instead")
	}
	if status == statusFailed && failureReason == "" {
		failureReason = "PAYMENT_DECLINED"
	}
	p, err := s.store.transition(id, status, failureReason)
	if err != nil {
		return err
	}
	switch p.Gateway {
	case gatewayXendit:
		err = s.xenditWebhook(p)
	case gatewayKasera:
		err = s.kaseraWebhook(p)
	case gatewayDoku:
		if p.Status == statusPaid {
			err = s.dokuNotify(p) // DOKU sends nothing when a VA expires; the backend expires the order itself
		}
	}
	if err != nil {
		return webhookError{err}
	}
	return nil
}
