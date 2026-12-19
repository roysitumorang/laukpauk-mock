// laukpauk-mock stands in for the outside services the laukpauk backend calls in development: the payment gateways
// Xendit, Kasera Pay and DOKU, the WhatsApp Cloud API and the Telegram Bot API. It answers their API calls, keeps what it was sent in
// memory, and sends their webhooks back to the backend, signed the way the backend checks them. A dashboard at / and a
// JSON API under /mock pay, fail or expire payments and send WhatsApp messages from a user.
package main

import (
	"cmp"
	"context"
	"crypto/rsa"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// config comes from the environment (see .env.example); the secrets must match the backend's.
type config struct {
	addr      string
	publicURL string // where browsers and phones reach this service (checkout and how-to-pay pages)

	xenditWebhookURL   string
	xenditWebhookToken string // backend XENDIT_WEBHOOK_TOKEN

	kaseraWebhookURL    string
	kaseraWebhookSecret string // backend KASERA_PAY_WEBHOOK_SECRET

	dokuNotificationURL string
	dokuTokenURL        string
	dokuClientID        string // backend DOKU_CLIENT_ID
	dokuSecretKey       string // backend DOKU_SECRET_KEY
	dokuPrivateKey      *rsa.PrivateKey

	whatsappWebhookURL    string
	whatsappAppSecret     string // backend WHATSAPP_APP_SECRET
	whatsappPhoneNumberID string // backend WHATSAPP_PHONE_NUMBER_ID
	whatsappDisplayNumber string
	whatsappAutoStatus    bool // send sent and delivered statuses for every message

	telegramWebhookURL  string
	telegramSecretToken string // backend TELEGRAM_WEBHOOK_SECRET_TOKEN

	autoExpire bool // expire pending payments past their expiry and tell the backend

	dataFile string // where the state is kept across restarts; empty: memory only
}

func loadConfig() (*config, error) {
	backendURL := strings.TrimRight(cmp.Or(os.Getenv("BACKEND_URL"), "http://localhost:8080"), "/")
	addr := cmp.Or(os.Getenv("MOCK_ADDR"), ":8090")
	c := &config{
		addr:                  addr,
		publicURL:             strings.TrimRight(cmp.Or(os.Getenv("MOCK_PUBLIC_URL"), "http://localhost"+portOf(addr)), "/"),
		xenditWebhookURL:      cmp.Or(os.Getenv("XENDIT_WEBHOOK_URL"), backendURL+"/v1/payments/xendit"),
		xenditWebhookToken:    os.Getenv("XENDIT_WEBHOOK_TOKEN"),
		kaseraWebhookURL:      cmp.Or(os.Getenv("KASERA_WEBHOOK_URL"), backendURL+"/v1/payments/kasera"),
		kaseraWebhookSecret:   os.Getenv("KASERA_WEBHOOK_SECRET"),
		dokuNotificationURL:   cmp.Or(os.Getenv("DOKU_NOTIFICATION_URL"), backendURL+"/v1/payments/doku"),
		dokuTokenURL:          cmp.Or(os.Getenv("DOKU_TOKEN_URL"), backendURL+"/v1/payments/doku/token"),
		dokuClientID:          os.Getenv("DOKU_CLIENT_ID"),
		dokuSecretKey:         os.Getenv("DOKU_SECRET_KEY"),
		whatsappWebhookURL:    cmp.Or(os.Getenv("WHATSAPP_WEBHOOK_URL"), backendURL+"/whatsapp/v1/webhook"),
		whatsappAppSecret:     os.Getenv("WHATSAPP_APP_SECRET"),
		whatsappPhoneNumberID: cmp.Or(os.Getenv("WHATSAPP_PHONE_NUMBER_ID"), "100000000000001"),
		whatsappDisplayNumber: cmp.Or(os.Getenv("WHATSAPP_DISPLAY_PHONE_NUMBER"), "6281100000000"),
		whatsappAutoStatus:    os.Getenv("WHATSAPP_AUTO_STATUS") != "0",
		telegramWebhookURL:    cmp.Or(os.Getenv("TELEGRAM_WEBHOOK_URL"), backendURL+"/v1/telegram/webhook"),
		telegramSecretToken:   os.Getenv("TELEGRAM_WEBHOOK_SECRET_TOKEN"),
		autoExpire:            os.Getenv("AUTO_EXPIRE") != "0",
		dataFile:              "laukpauk-mock.json",
	}
	if value, ok := os.LookupEnv("MOCK_DATA_FILE"); ok {
		c.dataFile = value
	}
	if value := os.Getenv("DOKU_PRIVATE_KEY"); value != "" {
		key, err := parseRSAPrivateKey(value)
		if err != nil {
			return nil, errors.New("DOKU_PRIVATE_KEY: " + err.Error())
		}
		c.dokuPrivateKey = key
	} else if path := os.Getenv("DOKU_PRIVATE_KEY_FILE"); path != "" {
		// a missing file only leaves DOKU notifications off (warned at startup); run make keys to create it
		data, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("DOKU_PRIVATE_KEY_FILE: " + err.Error())
		}
		if err == nil {
			key, err := parseRSAPrivateKey(string(data))
			if err != nil {
				return nil, errors.New("DOKU_PRIVATE_KEY_FILE: " + err.Error())
			}
			c.dokuPrivateKey = key
		}
	}
	return c, nil
}

func portOf(addr string) string {
	if i := strings.LastIndexByte(addr, ':'); i >= 0 {
		return addr[i:]
	}
	return ":" + addr
}

type server struct {
	cfg      *config
	store    *store
	webhooks *webhookSender
	telegram *telegramBot
	logger   *slog.Logger
}

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	// .env in the working directory, or the file MOCK_ENV_FILE names
	envFile := cmp.Or(os.Getenv("MOCK_ENV_FILE"), ".env")
	if err := loadDotEnv(envFile); err != nil {
		logger.Error(envFile + ": " + err.Error())
		os.Exit(1)
	}
	cfg, err := loadConfig()
	if err != nil {
		logger.Error(err.Error())
		os.Exit(1)
	}
	s := &server{cfg: cfg, store: newStore(), logger: logger}
	s.telegram = &telegramBot{webhookURL: cfg.telegramWebhookURL, secretToken: cfg.telegramSecretToken}
	s.webhooks = newWebhookSender(s.store, logger)
	if cfg.dataFile != "" {
		if err := s.load(); err != nil {
			logger.Error("MOCK_DATA_FILE " + cfg.dataFile + ": " + err.Error())
			os.Exit(1)
		}
	}
	for _, warning := range s.configWarnings() {
		logger.Warn(warning)
	}

	mux := http.NewServeMux()
	s.routes(mux)
	httpServer := &http.Server{
		Addr:              cfg.addr,
		Handler:           s.logRequests(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if cfg.autoExpire {
		go s.expireLoop(ctx)
	}
	saved := make(chan struct{})
	if cfg.dataFile != "" {
		go s.saveLoop(ctx, saved)
	} else {
		close(saved)
	}
	go func() {
		logger.Info("laukpauk-mock listening", "addr", cfg.addr, "dashboard", cfg.publicURL+"/")
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error(err.Error())
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	<-saved
}

// configWarnings names the secrets left empty: the backend rejects the webhooks signed without them.
func (s *server) configWarnings() []string {
	var warnings []string
	if s.cfg.xenditWebhookToken == "" {
		warnings = append(warnings, "XENDIT_WEBHOOK_TOKEN is empty: the backend will refuse Xendit webhooks")
	}
	if s.cfg.kaseraWebhookSecret == "" {
		warnings = append(warnings, "KASERA_WEBHOOK_SECRET is empty: the backend will refuse Kasera webhooks")
	}
	if s.cfg.dokuClientID == "" || s.cfg.dokuSecretKey == "" || s.cfg.dokuPrivateKey == nil {
		warnings = append(warnings, "DOKU_CLIENT_ID, DOKU_SECRET_KEY and DOKU_PRIVATE_KEY(_FILE) are needed to notify DOKU payments (make keys creates the key file)")
	}
	if s.cfg.whatsappAppSecret == "" {
		warnings = append(warnings, "WHATSAPP_APP_SECRET is empty: the backend will refuse WhatsApp webhooks")
	}
	if s.cfg.telegramSecretToken == "" {
		warnings = append(warnings, "TELEGRAM_WEBHOOK_SECRET_TOKEN is empty: the backend will refuse Telegram updates until its set_webhook sets one")
	}
	return warnings
}

func (s *server) routes(mux *http.ServeMux) {
	// Xendit Payments API v3
	mux.HandleFunc("POST /v3/payment_requests", s.xenditCreatePaymentRequest)
	mux.HandleFunc("POST /v3/payment_requests/{id}/cancel", s.xenditCancelPaymentRequest)
	mux.HandleFunc("POST /v3/payments/{id}/cancel", s.xenditCancelPayment)

	// Kasera Pay
	mux.HandleFunc("GET /v1/payment_methods", s.kaseraPaymentMethods)
	mux.HandleFunc("POST /v1/transactions", s.kaseraCreateTransaction)
	mux.HandleFunc("POST /api/v1/checkout/{token}/simulate-payment", s.kaseraSimulatePayment)
	mux.HandleFunc("GET /p/{token}", s.checkoutPage)

	// DOKU SNAP virtual accounts
	mux.HandleFunc("POST /authorization/v1/access-token/b2b", s.dokuAccessToken)
	mux.HandleFunc("POST /virtual-accounts/bi-snap-va/v1.1/transfer-va/create-va", s.dokuCreateVA)
	mux.HandleFunc("DELETE /virtual-accounts/bi-snap-va/v1.1/transfer-va/delete-va", s.dokuDeleteVA)
	mux.HandleFunc("GET /doku/how-to-pay/{va}", s.dokuHowToPay)

	// WhatsApp Cloud API
	mux.HandleFunc("POST /{version}/{phoneNumberID}/messages", s.whatsappSendMessage)

	// Telegram Bot API (POST /bot<token>/<method>)
	mux.HandleFunc("POST /{bot}/{method}", s.telegramMethod)

	// the mock's own API and dashboard
	mux.HandleFunc("GET /mock/payments", s.apiPayments)
	mux.HandleFunc("GET /mock/payments/{id}", s.apiPayment)
	mux.HandleFunc("POST /mock/payments/{id}/{action}", s.apiPaymentAction)
	mux.HandleFunc("GET /mock/whatsapp/messages", s.apiWhatsappMessages)
	mux.HandleFunc("POST /mock/whatsapp/inbound", s.apiWhatsappInbound)
	mux.HandleFunc("GET /mock/telegram/messages", s.apiTelegramMessages)
	mux.HandleFunc("POST /mock/telegram/inbound", s.apiTelegramInbound)
	mux.HandleFunc("GET /mock/webhooks", s.apiWebhooks)
	mux.HandleFunc("POST /mock/reset", s.apiReset)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("GET /{$}", s.dashboard)
	mux.HandleFunc("POST /dashboard/payments/{id}/{action}", s.dashboardPaymentAction)
	mux.HandleFunc("POST /dashboard/whatsapp/inbound", s.dashboardWhatsappInbound)
	mux.HandleFunc("POST /dashboard/telegram/inbound", s.dashboardTelegramInbound)
	mux.HandleFunc("POST /dashboard/reset", s.dashboardReset)
}

func (s *server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/mock/") && r.URL.Path != "/healthz" && r.URL.Path != "/" {
			s.logger.Info("request", "method", r.Method, "path", r.URL.Path)
		}
		next.ServeHTTP(w, r)
	})
}

// expireLoop expires pending payments past their expiry every few seconds, sending the gateway's expiry webhook.
func (s *server) expireLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			for _, payment := range s.store.pendingExpired(now) {
				// expired stays expired even when the backend misses the webhook: it expires its orders itself
				if err := s.settleAndNotify(payment.ID, statusExpired, ""); err != nil {
					s.logger.Warn("auto expire", "payment", payment.ID, "error", err)
				}
			}
		}
	}
}
