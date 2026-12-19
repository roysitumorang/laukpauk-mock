package main

import (
	"encoding/json/v2"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Telegram Bot API: the methods externals/telegram_client.go calls (sendMessage, setWebhook), and the updates
// Telegram sends the bot's webhook (MESSAGING_CHANNEL=telegram).

// telegramMessage is a message the bot sent a chat (outbound) or a user sent the bot (inbound).
type telegramMessage struct {
	ID           int64     `json:"id"`
	Direction    string    `json:"direction"` // outbound or inbound
	ChatID       int64     `json:"chat_id"`
	Phone        string    `json:"phone"`
	Text         string    `json:"text,omitempty"`
	Contact      string    `json:"contact,omitempty"`      // the phone number a user shared
	AsksContact  bool      `json:"asks_contact,omitempty"` // the bot showed a "share contact" button
	ButtonText   string    `json:"button_text,omitempty"`  // that button's text
	CreatedAt    time.Time `json:"created_at"`
	WebhookError string    `json:"webhook_error,omitempty"` // inbound: the backend refused the update
}

// telegramBot keeps the bot's chats: each test user's chat id comes from their phone number.
type telegramBot struct {
	mu            sync.Mutex
	nextUpdateID  int64
	nextMessageID int64
	messages      []*telegramMessage
	webhookURL    string // set by setWebhook, else TELEGRAM_WEBHOOK_URL
	secretToken   string // set by setWebhook, else TELEGRAM_WEBHOOK_SECRET_TOKEN
}

// telegramChatID is a test user's chat (and user) id: their number's digits, so it stays the same across restarts.
func telegramChatID(phone string) int64 {
	id, _ := strconv.ParseInt(strings.TrimLeft(phone, "0"), 10, 64)
	return id
}

func normalizePhone(phone string) string {
	phone = digitsOnly(phone)
	if strings.HasPrefix(phone, "0") {
		phone = "62" + phone[1:]
	}
	return phone
}

func (q *telegramBot) add(m *telegramMessage) telegramMessage {
	q.mu.Lock()
	defer q.mu.Unlock()
	changes.Add(1)
	q.nextMessageID++
	m.ID = q.nextMessageID
	m.CreatedAt = time.Now()
	q.messages = append(q.messages, m)
	return *m
}

func (q *telegramBot) setWebhookError(id int64, message string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	changes.Add(1)
	for _, m := range q.messages {
		if m.ID == id {
			m.WebhookError = message
		}
	}
}

// all answers the newest first; with phone, only that user's chat.
func (q *telegramBot) all(phone string) []telegramMessage {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := make([]telegramMessage, 0, len(q.messages))
	for _, v := range slices.Backward(q.messages) {
		if phone == "" || v.Phone == phone {
			list = append(list, *v)
		}
	}
	return list
}

func (q *telegramBot) phoneOf(chatID int64) string {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, m := range q.messages {
		if m.ChatID == chatID {
			return m.Phone
		}
	}
	return strconv.FormatInt(chatID, 10)
}

func (q *telegramBot) webhook() (url, secret string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.webhookURL, q.secretToken
}

func (q *telegramBot) reset() {
	q.mu.Lock()
	defer q.mu.Unlock()
	changes.Add(1)
	q.messages = nil
}

func telegramError(w http.ResponseWriter, status int, description string) {
	writeJSON(w, status, map[string]any{"ok": false, "error_code": status, "description": description})
}

// telegramMethod is POST /bot<token>/<method>.
func (s *server) telegramMethod(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.PathValue("bot"), "bot") || len(r.PathValue("bot")) == len("bot") {
		telegramError(w, http.StatusNotFound, "Not Found")
		return
	}
	switch r.PathValue("method") {
	case "sendMessage":
		s.telegramSendMessage(w, r)
	case "setWebhook":
		var body struct {
			URL         string `json:"url"`
			SecretToken string `json:"secret_token"`
		}
		if err := json.UnmarshalRead(r.Body, &body); err != nil || body.URL == "" {
			telegramError(w, http.StatusBadRequest, "Bad Request: bad webhook: an HTTPS URL must be provided for webhook")
			return
		}
		s.telegram.mu.Lock()
		s.telegram.webhookURL, s.telegram.secretToken = body.URL, body.SecretToken
		s.telegram.mu.Unlock()
		changes.Add(1)
		s.logger.Info("telegram setWebhook", "url", body.URL)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": true, "description": "Webhook was set"})
	case "getMe":
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": map[string]any{
			"id": 1, "is_bot": true, "first_name": "Laukpauk (mock)", "username": "laukpauk_mock_bot",
		}})
	default:
		telegramError(w, http.StatusNotFound, "Not Found: method not found")
	}
}

func (s *server) telegramSendMessage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID      int64  `json:"chat_id"`
		Text        string `json:"text"`
		ReplyMarkup *struct {
			Keyboard [][]struct {
				Text           string `json:"text"`
				RequestContact bool   `json:"request_contact"`
			} `json:"keyboard"`
		} `json:"reply_markup"`
	}
	if err := json.UnmarshalRead(r.Body, &body); err != nil {
		telegramError(w, http.StatusBadRequest, "Bad Request: "+err.Error())
		return
	}
	if body.ChatID == 0 || strings.TrimSpace(body.Text) == "" {
		telegramError(w, http.StatusBadRequest, "Bad Request: chat_id and text are required")
		return
	}
	message := &telegramMessage{Direction: "outbound", ChatID: body.ChatID, Phone: s.telegram.phoneOf(body.ChatID), Text: body.Text}
	if body.ReplyMarkup != nil {
		for _, row := range body.ReplyMarkup.Keyboard {
			for _, button := range row {
				if button.RequestContact {
					message.AsksContact, message.ButtonText = true, button.Text
				}
			}
		}
	}
	sent := s.telegram.add(message)
	s.logger.Info("telegram message", "chat", sent.ChatID, "text", sent.Text)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": map[string]any{
		"message_id": sent.ID,
		"date":       sent.CreatedAt.Unix(),
		"chat":       map[string]any{"id": sent.ChatID, "type": "private"},
		"text":       sent.Text,
	}})
}

// telegramInbound is a user writing to the bot: a text (a code, or "/start <code>" from the app's link), or, with
// shareContact, sharing their own contact (the bot's "share contact" button).
func (s *server) telegramInbound(phone, text string, shareContact bool) (telegramMessage, error) {
	phone = normalizePhone(phone)
	if phone == "" || (!shareContact && strings.TrimSpace(text) == "") {
		return telegramMessage{}, errors.New("phone and text are required")
	}
	chatID := telegramChatID(phone)
	message := &telegramMessage{Direction: "inbound", ChatID: chatID, Phone: phone, Text: text}
	update := map[string]any{
		"message_id": 0,
		"from":       map[string]any{"id": chatID, "is_bot": false, "first_name": "Mock " + phone},
		"chat":       map[string]any{"id": chatID, "type": "private"},
		"date":       time.Now().Unix(),
	}
	if shareContact {
		message.Text, message.Contact = "", "+"+phone
		update["contact"] = map[string]any{"phone_number": "+" + phone, "first_name": "Mock " + phone, "user_id": chatID}
	} else {
		update["text"] = text
	}
	saved := s.telegram.add(message)
	update["message_id"] = saved.ID
	s.telegram.mu.Lock()
	s.telegram.nextUpdateID++
	updateID := s.telegram.nextUpdateID
	s.telegram.mu.Unlock()
	changes.Add(1)
	body, _ := json.Marshal(map[string]any{"update_id": updateID, "message": update})
	url, secret := s.telegram.webhook()
	event := "text"
	if shareContact {
		event = "contact"
	}
	_, _, err := s.webhooks.send("telegram", event, http.MethodPost, url, map[string]string{"X-Telegram-Bot-Api-Secret-Token": secret}, body)
	if err != nil {
		s.telegram.setWebhookError(saved.ID, err.Error())
		saved.WebhookError = err.Error()
	}
	return saved, err
}

func (s *server) apiTelegramMessages(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"data": s.telegram.all(normalizePhone(r.URL.Query().Get("phone")))})
}

// apiTelegramInbound: {"phone": "6281234567890", "text": "/start 123456"}, or {"phone": "...", "share_contact": true}.
func (s *server) apiTelegramInbound(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Phone        string `json:"phone"`
		Text         string `json:"text"`
		ShareContact bool   `json:"share_contact"`
	}
	if err := json.UnmarshalRead(r.Body, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	message, err := s.telegramInbound(body.Phone, body.Text, body.ShareContact)
	if message.ID == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	response := map[string]any{"data": message}
	if err != nil {
		response["webhook_error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *server) dashboardTelegramInbound(w http.ResponseWriter, r *http.Request) {
	message, err := s.telegramInbound(r.FormValue("phone"), r.FormValue("text"), r.FormValue("share_contact") != "")
	switch {
	case message.ID == 0:
		redirectBack(w, r, err.Error(), true)
	case err != nil:
		redirectBack(w, r, "Sent, but the webhook failed: "+err.Error(), true)
	default:
		redirectBack(w, r, "Sent to the backend.", false)
	}
}
