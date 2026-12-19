package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Xendit Payments API v3 (api-version 2024-11-11): what externals/xendit_client.go calls.

type xenditPaymentRequestBody struct {
	ReferenceID       string `json:"reference_id"`
	Type              string `json:"type"`
	Country           string `json:"country"`
	Currency          string `json:"currency"`
	RequestAmount     int64  `json:"request_amount"`
	CaptureMethod     string `json:"capture_method"`
	ChannelCode       string `json:"channel_code"`
	ChannelProperties struct {
		DisplayName string     `json:"display_name"`
		ExpiresAt   *time.Time `json:"expires_at"`
	} `json:"channel_properties"`
	Description string `json:"description"`
}

type xenditAction struct {
	Type       string `json:"type"`
	Descriptor string `json:"descriptor"`
	Value      string `json:"value"`
}

func xenditError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error_code": code, "message": message})
}

func (s *server) xenditCreatePaymentRequest(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
		xenditError(w, http.StatusUnauthorized, "INVALID_API_KEY", "API key is not authorized for this API service")
		return
	}
	var body xenditPaymentRequestBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		xenditError(w, http.StatusBadRequest, "API_VALIDATION_ERROR", err.Error())
		return
	}
	if body.ReferenceID == "" || body.ChannelCode == "" || body.RequestAmount < 1 {
		xenditError(w, http.StatusBadRequest, "API_VALIDATION_ERROR", "reference_id, channel_code and request_amount are required")
		return
	}
	expiresAt := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	if body.ChannelProperties.ExpiresAt != nil {
		expiresAt = body.ChannelProperties.ExpiresAt.UTC()
	}
	p := &payment{
		Gateway:     gatewayXendit,
		OrderID:     body.ReferenceID,
		Reference:   "pr-" + randomHex(12),
		ChannelCode: body.ChannelCode,
		Amount:      body.RequestAmount,
		Customer:    body.ChannelProperties.DisplayName,
		Description: body.Description,
		ExpiresAt:   expiresAt,
	}
	action := xenditActionFor(body.ChannelCode)
	switch action.Descriptor {
	case "QR_STRING":
		p.Code = "00020101021226MOCKQRIS" + randomDigits(20) + "5303360540" + "6304MOCK"
	case "VIRTUAL_ACCOUNT_NUMBER":
		p.Code = "8808" + randomDigits(12)
	case "PAYMENT_CODE":
		p.Code = "MOCK" + randomDigits(8)
	}
	if action.Descriptor == "WEB_URL" {
		p.Token = randomHex(12)
		p.URL = s.cfg.publicURL + "/p/" + p.Token
	}
	p, _ = s.store.addPayment(p)
	action.Value = p.Code
	if action.Descriptor == "WEB_URL" {
		action.Value = p.URL
	}
	writeJSON(w, http.StatusCreated, xenditPaymentRequestResponse(p, []xenditAction{action}))
}

// xenditActionFor: QRIS gives a QR string, a virtual account a number, a retail outlet a code, the rest a page.
func xenditActionFor(channelCode string) xenditAction {
	code := strings.ToUpper(channelCode)
	switch {
	case code == "QRIS":
		return xenditAction{Type: "PRESENT_TO_CUSTOMER", Descriptor: "QR_STRING"}
	case strings.Contains(code, "VIRTUAL_ACCOUNT"):
		return xenditAction{Type: "PRESENT_TO_CUSTOMER", Descriptor: "VIRTUAL_ACCOUNT_NUMBER"}
	case code == "ALFAMART" || code == "INDOMARET":
		return xenditAction{Type: "PRESENT_TO_CUSTOMER", Descriptor: "PAYMENT_CODE"}
	default:
		return xenditAction{Type: "REDIRECT_CUSTOMER", Descriptor: "WEB_URL"}
	}
}

func xenditStatus(status string) string {
	switch status {
	case statusPaid:
		return "SUCCEEDED"
	case statusFailed:
		return "FAILED"
	case statusExpired:
		return "EXPIRED"
	case statusCanceled:
		return "CANCELED"
	}
	return "REQUIRES_ACTION"
}

func xenditPaymentRequestResponse(p *payment, actions []xenditAction) map[string]any {
	return map[string]any{
		"payment_request_id": p.Reference,
		"payment_token_id":   nil,
		"country":            "ID",
		"currency":           "IDR",
		"business_id":        "mock-business",
		"reference_id":       p.OrderID,
		"description":        p.Description,
		"created":            p.CreatedAt.UTC(),
		"updated":            time.Now().UTC(),
		"status":             xenditStatus(p.Status),
		"capture_method":     "AUTOMATIC",
		"channel_code":       p.ChannelCode,
		"request_amount":     p.Amount,
		"channel_properties": map[string]any{"display_name": p.Customer, "expires_at": p.ExpiresAt.UTC()},
		"type":               "PAY",
		"actions":            actions,
	}
}

// xenditCancelPaymentRequest cancels a pending payment request (the backend voids an order this way).
func (s *server) xenditCancelPaymentRequest(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.findPayment(func(p *payment) bool { return p.Gateway == gatewayXendit && p.Reference == r.PathValue("id") })
	if err != nil {
		xenditError(w, http.StatusNotFound, "DATA_NOT_FOUND", "payment request not found")
		return
	}
	if p, err = s.store.transition(p.ID, statusCanceled, ""); err != nil {
		xenditError(w, http.StatusConflict, "INVALID_PAYMENT_REQUEST_STATUS", "the payment request is "+xenditStatus(p.Status))
		return
	}
	writeJSON(w, http.StatusOK, xenditPaymentRequestResponse(p, nil))
}

// xenditCancelPayment: payments here are captured at once, so there is nothing left to cancel.
func (s *server) xenditCancelPayment(w http.ResponseWriter, r *http.Request) {
	xenditError(w, http.StatusConflict, "INVALID_PAYMENT_STATUS", "payment "+r.PathValue("id")+" cannot be canceled")
}

// xenditWebhook sends payment.capture, payment.failure or payment_request.expiry with x-callback-token.
func (s *server) xenditWebhook(p *payment) error {
	now := time.Now().UTC()
	data := map[string]any{
		"payment_request_id": p.Reference,
		"reference_id":       p.OrderID,
		"request_amount":     p.Amount,
		"status":             xenditStatus(p.Status),
		"channel_code":       p.ChannelCode,
		"created":            p.CreatedAt.UTC(),
		"updated":            now,
	}
	var event string
	switch p.Status {
	case statusPaid:
		event = "payment.capture"
		data["payment_id"] = "py-" + randomHex(12)
		data["captures"] = []map[string]any{{"capture_timestamp": now, "capture_id": "cptr-" + randomHex(8), "capture_amount": p.Amount}}
	case statusFailed:
		event = "payment.failure"
		data["payment_id"] = "py-" + randomHex(12)
		data["failure_code"] = p.FailureReason
	case statusExpired:
		event = "payment_request.expiry"
	default:
		return nil
	}
	body, _ := json.Marshal(map[string]any{"event": event, "business_id": "mock-business", "created": now, "data": data})
	_, _, err := s.webhooks.send(gatewayXendit, event, http.MethodPost, s.cfg.xenditWebhookURL,
		map[string]string{"x-callback-token": s.cfg.xenditWebhookToken}, body)
	return err
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
