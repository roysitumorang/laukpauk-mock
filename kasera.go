package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Kasera Pay: what externals/kasera_client.go calls.

type kaseraMethod struct {
	Code        string `json:"code"`
	DisplayName string `json:"display_name"`
	Type        string `json:"type"` // qr, payment_code or redirect
	Bank        string `json:"-"`
	MinAmount   int64  `json:"min_amount"`
	MaxAmount   int64  `json:"max_amount"`
}

// kaseraMethods is what GET /v1/payment_methods answers (`laukpauk payment_channel sync` stores them).
var kaseraMethods = []kaseraMethod{
	{Code: "qris", DisplayName: "QRIS", Type: "qr", MinAmount: 1, MaxAmount: 10_000_000},
	{Code: "bca_va", DisplayName: "BCA Virtual Account", Type: "payment_code", Bank: "BCA", MinAmount: 10_000, MaxAmount: 50_000_000},
	{Code: "bni_va", DisplayName: "BNI Virtual Account", Type: "payment_code", Bank: "BNI", MinAmount: 10_000, MaxAmount: 50_000_000},
	{Code: "bri_va", DisplayName: "BRI Virtual Account", Type: "payment_code", Bank: "BRI", MinAmount: 10_000, MaxAmount: 50_000_000},
	{Code: "mandiri_va", DisplayName: "Mandiri Virtual Account", Type: "payment_code", Bank: "Mandiri", MinAmount: 10_000, MaxAmount: 50_000_000},
	{Code: "dana", DisplayName: "DANA", Type: "redirect", MinAmount: 1_000, MaxAmount: 10_000_000},
}

func kaseraError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func kaseraAuthorized(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		kaseraError(w, http.StatusUnauthorized, "unauthorized", "missing API key")
		return false
	}
	return true
}

func (s *server) kaseraPaymentMethods(w http.ResponseWriter, r *http.Request) {
	if !kaseraAuthorized(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": kaseraMethods})
}

func (s *server) kaseraCreateTransaction(w http.ResponseWriter, r *http.Request) {
	if !kaseraAuthorized(w, r) {
		return
	}
	var body struct {
		Amount           int64    `json:"amount"`
		Description      string   `json:"description"`
		ExternalID       string   `json:"external_id"`
		MerchantRef      string   `json:"merchant_ref"`
		PaymentMethods   []string `json:"payment_methods"`
		ExpiresInMinutes int64    `json:"expires_in_minutes"`
		Customer         *struct {
			Name  string `json:"name"`
			Phone string `json:"phone"`
		} `json:"customer"`
	}
	if err := json.UnmarshalRead(r.Body, &body); err != nil {
		kaseraError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if body.Amount < 1 || body.ExternalID == "" {
		kaseraError(w, http.StatusBadRequest, "invalid_request", "amount and external_id are required")
		return
	}
	method := kaseraMethods[0]
	if len(body.PaymentMethods) > 0 {
		found := false
		for _, m := range kaseraMethods {
			if m.Code == body.PaymentMethods[0] {
				method, found = m, true
			}
		}
		if !found {
			kaseraError(w, http.StatusBadRequest, "invalid_payment_method", "unknown payment method "+body.PaymentMethods[0])
			return
		}
	}
	expiresIn := body.ExpiresInMinutes
	if expiresIn < 1 {
		expiresIn = 60
	}
	p := &payment{
		Gateway:     gatewayKasera,
		OrderID:     body.ExternalID,
		Reference:   "txn_" + randomHex(10),
		ChannelCode: method.Code,
		Amount:      body.Amount,
		Description: body.Description,
		ExpiresAt:   time.Now().Add(time.Duration(expiresIn) * time.Minute).Truncate(time.Second),
		Token:       randomHex(12),
	}
	if body.Customer != nil {
		p.Customer = body.Customer.Name
	}
	switch method.Type {
	case "qr":
		p.Code = "00020101021226MOCKKASERA" + randomDigits(20) + "6304MOCK"
	case "payment_code":
		p.Code = "7007" + randomDigits(12)
	}
	p.URL = s.cfg.publicURL + "/p/" + p.Token
	p, _ = s.store.addPayment(p)
	writeJSON(w, http.StatusCreated, kaseraTransaction(p, method))
}

func kaseraTransaction(p *payment, method kaseraMethod) map[string]any {
	paymentInfo := map[string]any{"type": method.Type, "display_name": method.DisplayName}
	var steps []string
	switch method.Type {
	case "qr":
		paymentInfo["qr_string"] = p.Code
		steps = []string{"Buka aplikasi e-wallet atau mobile banking.", "Pindai kode QR.", "Periksa jumlahnya, lalu bayar."}
	case "payment_code":
		paymentInfo["payment_code"] = p.Code
		paymentInfo["bank"] = method.Bank
		steps = []string{"Buka mobile banking " + method.Bank + ".", "Pilih Transfer > Virtual Account.", "Masukkan nomor " + p.Code + ".", "Periksa jumlahnya, lalu bayar."}
	default:
		paymentInfo["redirect_url"] = p.URL
		steps = []string{"Tekan Bayar sekarang.", "Selesaikan pembayaran di halaman yang terbuka."}
	}
	status := p.Status
	if status == statusPending {
		status = "pending"
	}
	return map[string]any{
		"id":             p.Reference,
		"status":         status,
		"amount":         p.Amount,
		"fee":            0,
		"checkout_url":   p.URL,
		"payment_method": method.Code,
		"payment":        paymentInfo,
		"instructions":   map[string]any{"title": "Cara bayar dengan " + method.DisplayName, "steps": steps},
		"expires_at":     p.ExpiresAt,
		"external_id":    p.OrderID,
		"livemode":       false,
	}
}

// kaseraSimulatePayment is Kasera's test-mode "pay this checkout" (the backend's simulate_payment calls it).
func (s *server) kaseraSimulatePayment(w http.ResponseWriter, r *http.Request) {
	if !kaseraAuthorized(w, r) {
		return
	}
	var body struct {
		Outcome string `json:"outcome"`
	}
	_ = json.UnmarshalRead(r.Body, &body)
	p, err := s.store.findPayment(func(p *payment) bool { return p.Gateway == gatewayKasera && p.Token == r.PathValue("token") })
	if err != nil {
		kaseraError(w, http.StatusNotFound, "not_found", "checkout not found")
		return
	}
	status := statusPaid
	if body.Outcome == "failed" {
		status = statusFailed
	}
	err = s.settle(p.ID, status, "")
	switch {
	case errors.Is(err, errNotPayable):
		kaseraError(w, http.StatusConflict, "not_payable", "the checkout is no longer payable")
		return
	case err != nil:
		// the backend gets this as the simulation's error, so the app shows why
		s.logger.Warn("kasera simulate payment", "error", err)
		kaseraError(w, http.StatusBadGateway, "webhook_failed", "laukpauk-mock: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": status})
}

func kaseraStatus(status string) string {
	switch status {
	case statusPaid:
		return "paid"
	case statusFailed:
		return "failed"
	case statusExpired:
		return "expired"
	}
	return status
}

// kaseraWebhook sends payment.paid, payment.failed or payment.expired, signed with Kasera-Signature-V1:
// t=<unix seconds>,v1=<hex HMAC-SHA256 of "<t>.<body>">.
func (s *server) kaseraWebhook(p *payment) error {
	eventID := "evt_" + randomHex(10)
	data := map[string]any{
		"payment_request_id": p.Reference,
		"amount":             p.Amount,
		"fee":                0,
		"external_id":        p.OrderID,
		"status":             kaseraStatus(p.Status),
	}
	event := "payment." + kaseraStatus(p.Status)
	switch p.Status {
	case statusPaid:
		data["paid_at"] = p.SettledAt
	case statusFailed:
		data["failure_reason"] = p.FailureReason
	case statusExpired:
	default:
		return nil
	}
	body, _ := json.Marshal(map[string]any{"id": eventID, "type": event, "livemode": false, "data": data})
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(s.cfg.kaseraWebhookSecret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	_, _, err := s.webhooks.send(gatewayKasera, event, http.MethodPost, s.cfg.kaseraWebhookURL, map[string]string{
		"Kasera-Signature-V1": "t=" + timestamp + ",v1=" + hex.EncodeToString(mac.Sum(nil)),
		"Kasera-Event-Id":     eventID,
	}, body)
	return err
}
