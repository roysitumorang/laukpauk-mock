package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

// The mock keeps its state in a JSON file (MOCK_DATA_FILE, laukpauk-mock.json by default), so a restart (make run)
// doesn't forget the payments the backend still waits on. An empty MOCK_DATA_FILE keeps everything in memory only.

// changes counts every change of the state; the saver writes the file when it moved.
var changes atomic.Int64

type snapshot struct {
	Payments []*payment         `json:"payments"`
	Messages []*whatsappMessage `json:"whatsapp_messages"`
	Webhooks []webhookLog       `json:"webhooks"`
	Telegram struct {
		NextUpdateID  int64              `json:"next_update_id"`
		NextMessageID int64              `json:"next_message_id"`
		Messages      []*telegramMessage `json:"messages"`
		WebhookURL    string             `json:"webhook_url"`
		SecretToken   string             `json:"secret_token"`
	} `json:"telegram"`
}

func (s *server) snapshot() snapshot {
	var snap snapshot
	s.store.mu.Lock()
	snap.Payments, snap.Messages, snap.Webhooks = s.store.payments, s.store.messages, s.store.webhooks
	data, _ := json.Marshal(snap) // a deep copy taken under the lock
	s.store.mu.Unlock()
	snap = snapshot{}
	_ = json.Unmarshal(data, &snap)
	s.telegram.mu.Lock()
	snap.Telegram.NextUpdateID, snap.Telegram.NextMessageID = s.telegram.nextUpdateID, s.telegram.nextMessageID
	snap.Telegram.WebhookURL, snap.Telegram.SecretToken = s.telegram.webhookURL, s.telegram.secretToken
	for _, m := range s.telegram.messages {
		copied := *m
		snap.Telegram.Messages = append(snap.Telegram.Messages, &copied)
	}
	s.telegram.mu.Unlock()
	return snap
}

// save writes the state to a temporary file, then renames it over the data file.
func (s *server) save() error {
	data, err := json.Marshal(s.snapshot())
	if err != nil {
		return err
	}
	path := s.cfg.dataFile
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	if _, err = tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err = tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// load restores the state saved by a previous run; a missing file starts empty.
func (s *server) load() error {
	data, err := os.ReadFile(s.cfg.dataFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var snap snapshot
	if err = json.Unmarshal(data, &snap); err != nil {
		return err
	}
	s.store.payments, s.store.messages, s.store.webhooks = snap.Payments, snap.Messages, snap.Webhooks
	s.telegram.nextUpdateID, s.telegram.nextMessageID = snap.Telegram.NextUpdateID, snap.Telegram.NextMessageID
	s.telegram.messages = snap.Telegram.Messages
	// setWebhook's URL and secret win over the env ones, as before the restart
	if snap.Telegram.WebhookURL != "" {
		s.telegram.webhookURL, s.telegram.secretToken = snap.Telegram.WebhookURL, snap.Telegram.SecretToken
	}
	return nil
}

// saveLoop writes the state within a second of a change, and once more when the mock stops.
func (s *server) saveLoop(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	saved := changes.Load()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			if changes.Load() != saved {
				if err := s.save(); err != nil {
					s.logger.Warn("save state", "file", s.cfg.dataFile, "error", err)
				}
			}
			return
		case <-ticker.C:
			if current := changes.Load(); current != saved {
				if err := s.save(); err != nil {
					s.logger.Warn("save state", "file", s.cfg.dataFile, "error", err)
					continue
				}
				saved = current
			}
		}
	}
}
