package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"sync"
	"time"
)

const (
	gatewayXendit = "xendit"
	gatewayKasera = "kasera"
	gatewayDoku   = "doku"

	statusPending  = "pending"
	statusPaid     = "paid"
	statusFailed   = "failed"
	statusExpired  = "expired"
	statusCanceled = "canceled"
)

var (
	errNotFound   = errors.New("not found")
	errNotPayable = errors.New("the payment is not pending")
)

// payment is one payment a gateway was asked to create.
type payment struct {
	ID          string    `json:"id"`           // the mock's id, used by the dashboard and /mock
	Gateway     string    `json:"gateway"`      // xendit, kasera or doku
	OrderID     string    `json:"order_id"`     // the backend's id: reference_id, external_id or trxId
	Reference   string    `json:"reference"`    // the gateway's id: payment request, transaction or VA number
	ChannelCode string    `json:"channel_code"` // as the backend sent it
	Amount      int64     `json:"amount"`
	Status      string    `json:"status"`
	Code        string    `json:"code,omitempty"` // VA number, payment code or QR string
	URL         string    `json:"url,omitempty"`  // checkout or how-to-pay page
	Customer    string    `json:"customer,omitempty"`
	Description string    `json:"description,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	ExpiresAt   time.Time `json:"expires_at"`
	SettledAt   time.Time `json:"settled_at,omitzero"`
	// gateway details: Kasera's checkout token, DOKU's partner service id and customer number
	Token            string `json:"token,omitempty"`
	PartnerServiceID string `json:"partner_service_id,omitempty"`
	CustomerNo       string `json:"customer_no,omitempty"`
	FailureReason    string `json:"failure_reason,omitempty"`
}

// whatsappMessage is a message the backend sent (outbound) or a user sent the business number (inbound).
type whatsappMessage struct {
	ID        string    `json:"id"`
	Direction string    `json:"direction"` // outbound or inbound
	To        string    `json:"to,omitempty"`
	From      string    `json:"from,omitempty"`
	Type      string    `json:"type"`           // text or template
	Text      string    `json:"text,omitempty"` // the text, or a template's name and parameters
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// webhookLog is one webhook the mock sent the backend, and how it answered.
type webhookLog struct {
	At       time.Time `json:"at"`
	Gateway  string    `json:"gateway"`
	Event    string    `json:"event"`
	URL      string    `json:"url"`
	Status   int       `json:"status"`
	Response string    `json:"response,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// store keeps everything in memory; a restart starts empty.
type store struct {
	mu       sync.Mutex
	payments []*payment
	messages []*whatsappMessage
	webhooks []webhookLog
}

func newStore() *store {
	return &store{}
}

func randomHex(bytes int) string {
	b := make([]byte, bytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomDigits(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = '0' + b[i]%10
	}
	return string(b)
}

// addPayment stores a new payment, or answers the one already made for the same gateway and order (idempotency).
func (q *store) addPayment(p *payment) (*payment, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	changes.Add(1)
	for _, existing := range q.payments {
		if existing.Gateway == p.Gateway && existing.OrderID == p.OrderID && existing.Status == statusPending {
			copied := *existing
			return &copied, false
		}
	}
	p.ID = "pay_" + randomHex(8)
	p.Status = statusPending
	p.CreatedAt = time.Now()
	q.payments = append(q.payments, p)
	copied := *p
	return &copied, true
}

func (q *store) payment(id string) (*payment, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, p := range q.payments {
		if p.ID == id {
			copied := *p
			return &copied, nil
		}
	}
	return nil, errNotFound
}

// findPayment finds a payment by a gateway's own key (reference or checkout token).
func (q *store) findPayment(match func(*payment) bool) (*payment, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, v := range slices.Backward(q.payments) {
		if match(v) {
			copied := *v
			return &copied, nil
		}
	}
	return nil, errNotFound
}

// transition moves a pending payment to status; it answers errNotPayable when the payment is no longer pending.
func (q *store) transition(id, status, failureReason string) (*payment, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	changes.Add(1)
	for _, p := range q.payments {
		if p.ID != id {
			continue
		}
		if p.Status != statusPending {
			copied := *p
			return &copied, errNotPayable
		}
		p.Status = status
		p.SettledAt = time.Now()
		p.FailureReason = failureReason
		copied := *p
		return &copied, nil
	}
	return nil, errNotFound
}

// revert puts a payment settled by transition back to pending (the backend didn't take its webhook).
func (q *store) revert(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	changes.Add(1)
	for _, p := range q.payments {
		if p.ID == id {
			p.Status, p.SettledAt, p.FailureReason = statusPending, time.Time{}, ""
		}
	}
}

func (q *store) allPayments() []payment {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := make([]payment, 0, len(q.payments))
	for _, v := range slices.Backward(q.payments) {
		list = append(list, *v)
	}
	return list
}

func (q *store) pendingExpired(now time.Time) []payment {
	q.mu.Lock()
	defer q.mu.Unlock()
	var list []payment
	for _, p := range q.payments {
		if p.Status == statusPending && !p.ExpiresAt.IsZero() && now.After(p.ExpiresAt) {
			list = append(list, *p)
		}
	}
	return list
}

func (q *store) addMessage(m *whatsappMessage) whatsappMessage {
	q.mu.Lock()
	defer q.mu.Unlock()
	changes.Add(1)
	m.CreatedAt = time.Now()
	q.messages = append(q.messages, m)
	return *m
}

func (q *store) setMessageStatus(id, status string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	changes.Add(1)
	for _, m := range q.messages {
		if m.ID == id {
			m.Status = status
		}
	}
}

// allMessages answers the newest first; with phone, only those to or from it.
func (q *store) allMessages(phone string) []whatsappMessage {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := make([]whatsappMessage, 0, len(q.messages))
	for _, m := range slices.Backward(q.messages) {

		if phone != "" && m.To != phone && m.From != phone {
			continue
		}
		list = append(list, *m)
	}
	return list
}

func (q *store) addWebhook(entry webhookLog) {
	q.mu.Lock()
	defer q.mu.Unlock()
	changes.Add(1)
	q.webhooks = append(q.webhooks, entry)
	if len(q.webhooks) > 500 {
		q.webhooks = slices.Clone(q.webhooks[len(q.webhooks)-500:])
	}
}

func (q *store) allWebhooks() []webhookLog {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := make([]webhookLog, 0, len(q.webhooks))
	for _, v := range slices.Backward(q.webhooks) {
		list = append(list, v)
	}
	return list
}

func (q *store) reset() {
	q.mu.Lock()
	defer q.mu.Unlock()
	changes.Add(1)
	q.payments, q.messages, q.webhooks = nil, nil, nil
}
