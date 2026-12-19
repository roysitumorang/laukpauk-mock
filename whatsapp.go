package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// WhatsApp Cloud API: the messages endpoint externals/whatsapp_client.go calls, and the webhook Meta sends.

type whatsappSendBody struct {
	MessagingProduct string `json:"messaging_product"`
	To               string `json:"to"`
	Type             string `json:"type"`
	Text             *struct {
		Body string `json:"body"`
	} `json:"text"`
	Template *struct {
		Name     string `json:"name"`
		Language struct {
			Code string `json:"code"`
		} `json:"language"`
		Components []struct {
			Type       string `json:"type"`
			Parameters []struct {
				Text string `json:"text"`
			} `json:"parameters"`
		} `json:"components"`
	} `json:"template"`
}

func whatsappError(w http.ResponseWriter, status, code int, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{
		"message": message, "type": "OAuthException", "code": code, "error_subcode": 0, "fbtrace_id": "mock" + randomHex(6),
	}})
}

func (s *server) whatsappSendMessage(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		whatsappError(w, http.StatusUnauthorized, 190, "Invalid OAuth access token.")
		return
	}
	var body whatsappSendBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		whatsappError(w, http.StatusBadRequest, 100, "Invalid parameter: "+err.Error())
		return
	}
	if body.To == "" {
		whatsappError(w, http.StatusBadRequest, 100, "The parameter to is required.")
		return
	}
	message := &whatsappMessage{ID: "wamid.MOCK" + strings.ToUpper(randomHex(16)), Direction: "outbound", To: body.To, Type: body.Type, Status: "accepted"}
	switch {
	case body.Type == "text" && body.Text != nil:
		message.Text = body.Text.Body
	case body.Type == "template" && body.Template != nil:
		var parameters []string
		for _, component := range body.Template.Components {
			for _, parameter := range component.Parameters {
				parameters = append(parameters, parameter.Text)
			}
		}
		message.Text = body.Template.Name + " (" + body.Template.Language.Code + "): " + strings.Join(parameters, ", ")
	default:
		whatsappError(w, http.StatusBadRequest, 100, "Unsupported message type "+body.Type)
		return
	}
	s.store.addMessage(message)
	s.logger.Info("whatsapp message", "to", message.To, "text", message.Text)
	writeJSON(w, http.StatusOK, map[string]any{
		"messaging_product": "whatsapp",
		"contacts":          []map[string]string{{"input": body.To, "wa_id": body.To}},
		"messages":          []map[string]string{{"id": message.ID, "message_status": "accepted"}},
	})
	if s.cfg.whatsappAutoStatus {
		go func(id, to string) {
			for _, status := range []string{"sent", "delivered"} {
				time.Sleep(500 * time.Millisecond)
				if err := s.whatsappStatus(id, to, status); err != nil {
					s.logger.Warn("whatsapp status", "message", id, "error", err)
					return
				}
			}
		}(message.ID, message.To)
	}
}

// whatsappStatus tells the backend a message it sent is sent, delivered or read.
func (s *server) whatsappStatus(id, to, status string) error {
	s.store.setMessageStatus(id, status)
	return s.whatsappWebhook("status "+status, map[string]any{
		"statuses": []map[string]any{{
			"id":           id,
			"status":       status,
			"timestamp":    strconv.FormatInt(time.Now().Unix(), 10),
			"recipient_id": to,
		}},
	})
}

// whatsappInbound is a user sending the business number a text (a sign-in code, say).
func (s *server) whatsappInbound(from, text string) (whatsappMessage, error) {
	from = digitsOnly(from)
	if strings.HasPrefix(from, "0") {
		from = "62" + from[1:]
	}
	if from == "" || strings.TrimSpace(text) == "" {
		return whatsappMessage{}, errors.New("from and text are required")
	}
	message := s.store.addMessage(&whatsappMessage{
		ID: "wamid.MOCKIN" + strings.ToUpper(randomHex(14)), Direction: "inbound", From: from, Type: "text", Text: text, Status: "received",
	})
	err := s.whatsappWebhook("message", map[string]any{
		"contacts": []map[string]any{{"profile": map[string]string{"name": "Mock " + from}, "wa_id": from}},
		"messages": []map[string]any{{
			"from":      from,
			"id":        message.ID,
			"timestamp": strconv.FormatInt(message.CreatedAt.Unix(), 10),
			"type":      "text",
			"text":      map[string]string{"body": text},
		}},
	})
	return message, err
}

// whatsappWebhook posts a "messages" change, signed with X-Hub-Signature-256 (HMAC-SHA256 of the body, app secret).
func (s *server) whatsappWebhook(event string, value map[string]any) error {
	value["messaging_product"] = "whatsapp"
	value["metadata"] = map[string]string{
		"display_phone_number": s.cfg.whatsappDisplayNumber,
		"phone_number_id":      s.cfg.whatsappPhoneNumberID,
	}
	body, _ := json.Marshal(map[string]any{
		"object": "whatsapp_business_account",
		"entry": []map[string]any{{
			"id":      "mock-waba",
			"changes": []map[string]any{{"field": "messages", "value": value}},
		}},
	})
	mac := hmac.New(sha256.New, []byte(s.cfg.whatsappAppSecret))
	mac.Write(body)
	_, _, err := s.webhooks.send("whatsapp", event, http.MethodPost, s.cfg.whatsappWebhookURL,
		map[string]string{"X-Hub-Signature-256": "sha256=" + hex.EncodeToString(mac.Sum(nil))}, body)
	return err
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
