package main

import (
	"bytes"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DOKU SNAP virtual accounts: what externals/doku_client.go calls, and the payment notification DOKU sends.

const dokuTimestamp = "2006-01-02T15:04:05-07:00"

var dokuWIB = time.FixedZone("WIB", 7*60*60)

func parseRSAPrivateKey(value string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(strings.ReplaceAll(strings.TrimSpace(value), `\n`, "\n")))
	if block == nil {
		return nil, errors.New("not a PEM key")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("not an RSA key")
	}
	return rsaKey, nil
}

func dokuError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"responseCode": code, "responseMessage": message})
}

// dokuAccessToken answers the backend's token request; the mock doesn't check the signature.
func (s *server) dokuAccessToken(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-CLIENT-KEY") == "" || r.Header.Get("X-SIGNATURE") == "" {
		dokuError(w, http.StatusUnauthorized, "4017300", "Unauthorized. [Signature]")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"responseCode":    "2007300",
		"responseMessage": "Successful",
		"accessToken":     "mock-doku-" + randomHex(16),
		"tokenType":       "Bearer",
		"expiresIn":       900,
		"additionalInfo":  map[string]any{},
	})
}

func dokuAuthorized(w http.ResponseWriter, r *http.Request, serviceCode string) bool {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || r.Header.Get("X-SIGNATURE") == "" {
		dokuError(w, http.StatusUnauthorized, "401"+serviceCode+"00", "Unauthorized. [Signature]")
		return false
	}
	return true
}

type dokuAmount struct {
	Value    string `json:"value"`
	Currency string `json:"currency"`
}

func (s *server) dokuCreateVA(w http.ResponseWriter, r *http.Request) {
	if !dokuAuthorized(w, r, "27") {
		return
	}
	var body struct {
		PartnerServiceID   string         `json:"partnerServiceId"`
		CustomerNo         string         `json:"customerNo"`
		VirtualAccountNo   string         `json:"virtualAccountNo"`
		VirtualAccountName string         `json:"virtualAccountName"`
		TrxID              string         `json:"trxId"`
		TotalAmount        dokuAmount     `json:"totalAmount"`
		AdditionalInfo     map[string]any `json:"additionalInfo"`
		ExpiredDate        string         `json:"expiredDate"`
	}
	if err := json.UnmarshalRead(r.Body, &body); err != nil {
		dokuError(w, http.StatusBadRequest, "4002701", "Invalid Field Format")
		return
	}
	whole, _, _ := strings.Cut(body.TotalAmount.Value, ".")
	amount, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || amount < 1 || body.TrxID == "" || body.VirtualAccountNo == "" {
		dokuError(w, http.StatusBadRequest, "4002702", "Invalid Mandatory Field")
		return
	}
	expiresAt, err := time.Parse(dokuTimestamp, body.ExpiredDate)
	if err != nil {
		expiresAt = time.Now().Add(24 * time.Hour)
	}
	channel, _ := body.AdditionalInfo["channel"].(string)
	p := &payment{
		Gateway:          gatewayDoku,
		OrderID:          body.TrxID,
		Reference:        body.VirtualAccountNo,
		ChannelCode:      channel,
		Amount:           amount,
		Customer:         body.VirtualAccountName,
		ExpiresAt:        expiresAt,
		Code:             strings.ReplaceAll(body.VirtualAccountNo, " ", ""),
		PartnerServiceID: body.PartnerServiceID,
		CustomerNo:       body.CustomerNo,
	}
	p.URL = s.cfg.publicURL + "/doku/how-to-pay/" + url.PathEscape(p.Code)
	p, _ = s.store.addPayment(p)
	writeJSON(w, http.StatusOK, map[string]any{
		"responseCode":    "2002700",
		"responseMessage": "Successful",
		"virtualAccountData": map[string]any{
			"partnerServiceId":   p.PartnerServiceID,
			"customerNo":         p.CustomerNo,
			"virtualAccountNo":   p.Reference,
			"virtualAccountName": p.Customer,
			"trxId":              p.OrderID,
			"totalAmount":        dokuAmount{Value: strconv.FormatInt(p.Amount, 10) + ".00", Currency: "IDR"},
			"expiredDate":        p.ExpiresAt.In(dokuWIB).Format(dokuTimestamp),
			"additionalInfo":     map[string]any{"channel": p.ChannelCode, "howToPayPage": p.URL},
		},
	})
}

func (s *server) dokuDeleteVA(w http.ResponseWriter, r *http.Request) {
	if !dokuAuthorized(w, r, "31") {
		return
	}
	var body struct {
		VirtualAccountNo string `json:"virtualAccountNo"`
		TrxID            string `json:"trxId"`
	}
	if err := json.UnmarshalRead(r.Body, &body); err != nil {
		dokuError(w, http.StatusBadRequest, "4003101", "Invalid Field Format")
		return
	}
	p, err := s.store.findPayment(func(p *payment) bool {
		return p.Gateway == gatewayDoku && p.Reference == body.VirtualAccountNo && p.OrderID == body.TrxID
	})
	if err != nil {
		dokuError(w, http.StatusNotFound, "4043112", "Invalid Bill/Virtual Account [Not Found]")
		return
	}
	if _, err = s.store.transition(p.ID, statusCanceled, ""); err != nil {
		dokuError(w, http.StatusNotFound, "4043112", "Invalid Bill/Virtual Account [Not Pending]")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"responseCode":       "2003100",
		"responseMessage":    "Successful",
		"virtualAccountData": map[string]any{"virtualAccountNo": p.Reference, "trxId": p.OrderID},
	})
}

var howToPayTemplate = template.Must(template.New("how-to-pay").Parse(`<!doctype html>
<html lang="id"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Cara bayar</title><style>body{font-family:system-ui,sans-serif;margin:24px;color:#17262A}code{font-size:20px}</style></head>
<body><h1>Cara bayar (DOKU mock)</h1><p>Virtual account <code>{{.Code}}</code></p>
<ol><li>Buka mobile banking.</li><li>Pilih Transfer &gt; Virtual Account.</li><li>Masukkan nomor di atas, lalu bayar.</li></ol>
<p>Ini layanan tiruan: bayar dari <a href="/">dasbor laukpauk-mock</a>.</p></body></html>`))

func (s *server) dokuHowToPay(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = howToPayTemplate.Execute(w, map[string]string{"Code": r.PathValue("va")})
}

// dokuNotify tells the backend a VA was paid, as DOKU does: an access token from the backend's token URL (signed
// with DOKU's private key), then the notification signed with the shared secret key.
func (s *server) dokuNotify(p *payment) error {
	if s.cfg.dokuPrivateKey == nil || s.cfg.dokuClientID == "" || s.cfg.dokuSecretKey == "" {
		return errors.New("DOKU_CLIENT_ID, DOKU_SECRET_KEY and DOKU_PRIVATE_KEY(_FILE) are needed to notify DOKU payments")
	}
	timestamp := time.Now().In(dokuWIB).Format(dokuTimestamp)
	digest := sha256.Sum256([]byte(s.cfg.dokuClientID + "|" + timestamp))
	signature, err := rsa.SignPKCS1v15(rand.Reader, s.cfg.dokuPrivateKey, crypto.SHA256, digest[:])
	if err != nil {
		return err
	}
	_, answer, err := s.webhooks.send(gatewayDoku, "access-token", http.MethodPost, s.cfg.dokuTokenURL, map[string]string{
		"X-CLIENT-KEY": s.cfg.dokuClientID,
		"X-TIMESTAMP":  timestamp,
		"X-SIGNATURE":  base64.StdEncoding.EncodeToString(signature),
	}, []byte(`{"grantType":"client_credentials"}`))
	if err != nil {
		return err
	}
	var token struct {
		AccessToken string `json:"accessToken"`
	}
	if err = json.Unmarshal(answer, &token); err != nil || token.AccessToken == "" {
		return fmt.Errorf("the backend's DOKU token answer has no accessToken: %s", truncate(string(answer), 200))
	}
	body, _ := json.Marshal(map[string]any{
		"partnerServiceId":   p.PartnerServiceID,
		"customerNo":         p.CustomerNo,
		"virtualAccountNo":   p.Reference,
		"virtualAccountName": p.Customer,
		"trxId":              p.OrderID,
		"paymentRequestId":   "pr" + randomDigits(16),
		"paidAmount":         dokuAmount{Value: strconv.FormatInt(p.Amount, 10) + ".00", Currency: "IDR"},
		"trxDateTime":        p.SettledAt.In(dokuWIB).Format(dokuTimestamp),
		"additionalInfo":     map[string]any{"channel": p.ChannelCode},
	})
	notifyURL, err := url.Parse(s.cfg.dokuNotificationURL)
	if err != nil {
		return err
	}
	timestamp = time.Now().In(dokuWIB).Format(dokuTimestamp)
	minified := jsontext.Value(bytes.Clone(body))
	_ = minified.Compact()
	bodyDigest := sha256.Sum256(minified)
	mac := hmac.New(sha512.New, []byte(s.cfg.dokuSecretKey))
	mac.Write([]byte(http.MethodPost + ":" + notifyURL.Path + ":" + token.AccessToken + ":" + hex.EncodeToString(bodyDigest[:]) + ":" + timestamp))
	_, _, err = s.webhooks.send(gatewayDoku, "payment-notification", http.MethodPost, s.cfg.dokuNotificationURL, map[string]string{
		"Authorization": "Bearer " + token.AccessToken,
		"X-TIMESTAMP":   timestamp,
		"X-SIGNATURE":   base64.StdEncoding.EncodeToString(mac.Sum(nil)),
		"X-PARTNER-ID":  s.cfg.dokuClientID,
		"X-EXTERNAL-ID": randomDigits(18),
		"CHANNEL-ID":    "95221",
	}, body)
	return err
}
