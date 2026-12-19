package main

import (
	"encoding/json/v2"
	"errors"
	"net/http"
)

// The mock's own JSON API under /mock, for scripts and end-to-end tests.

var paymentActions = map[string]string{"pay": statusPaid, "fail": statusFailed, "expire": statusExpired}

func (s *server) apiPayments(w http.ResponseWriter, r *http.Request) {
	list := s.store.allPayments()
	filtered := list[:0]
	for _, p := range list {
		if (r.URL.Query().Get("order_id") == "" || p.OrderID == r.URL.Query().Get("order_id")) &&
			(r.URL.Query().Get("gateway") == "" || p.Gateway == r.URL.Query().Get("gateway")) &&
			(r.URL.Query().Get("status") == "" || p.Status == r.URL.Query().Get("status")) {
			filtered = append(filtered, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": filtered})
}

func (s *server) apiPayment(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.payment(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "payment not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": p})
}

// apiPaymentAction pays, fails or expires a pending payment and sends the webhook: 200 with the payment, and
// 502 when the backend didn't take the webhook (the payment stays pending); 409 when it's no longer pending.
func (s *server) apiPaymentAction(w http.ResponseWriter, r *http.Request) {
	status, ok := paymentActions[r.PathValue("action")]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "action: pay, fail or expire"})
		return
	}
	var body struct {
		FailureReason string `json:"failure_reason"`
	}
	_ = json.UnmarshalRead(r.Body, &body)
	err := s.settle(r.PathValue("id"), status, body.FailureReason)
	switch {
	case errors.Is(err, errNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "payment not found"})
		return
	case errors.Is(err, errNotPayable):
		writeJSON(w, http.StatusConflict, map[string]string{"message": err.Error()})
		return
	}
	if errors.Is(err, errWebhookRefused) {
		writeJSON(w, http.StatusBadGateway, map[string]string{"message": err.Error()})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	p, _ := s.store.payment(r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]any{"data": p})
}

func (s *server) apiWhatsappMessages(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"data": s.store.allMessages(digitsOnly(r.URL.Query().Get("phone")))})
}

// apiWhatsappInbound sends the backend a text from a user: {"from": "6281234567890", "text": "LP-123456"}.
func (s *server) apiWhatsappInbound(w http.ResponseWriter, r *http.Request) {
	var body struct {
		From string `json:"from"`
		Text string `json:"text"`
	}
	if err := json.UnmarshalRead(r.Body, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	message, err := s.whatsappInbound(body.From, body.Text)
	if message.ID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	response := map[string]any{"data": message}
	if err != nil {
		response["webhook_error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *server) apiWebhooks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"data": s.store.allWebhooks()})
}

func (s *server) apiReset(w http.ResponseWriter, _ *http.Request) {
	s.store.reset()
	s.telegram.reset()
	w.WriteHeader(http.StatusNoContent)
}
