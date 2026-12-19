package main

import (
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The dashboard at / and the checkout page at /p/{token}: plain server-rendered pages with forms.

var pageFuncs = template.FuncMap{
	"rupiah": func(amount int64) string {
		digits := []byte(strconv.FormatInt(amount, 10))
		var out []byte
		for i, d := range digits {
			if i > 0 && (len(digits)-i)%3 == 0 {
				out = append(out, '.')
			}
			out = append(out, d)
		}
		return "Rp" + string(out)
	},
	"clock": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.Local().Format("02 Jan 15:04:05")
	},
	"pending": func(status string) bool { return status == statusPending },
	"ok":      func(status int) bool { return status >= 200 && status < 300 },
}

const pageStyle = `<style>
body{font-family:system-ui,sans-serif;margin:0;background:#F3F5F6;color:#17262A}
header{background:#18732D;color:#fff;padding:14px 20px;display:flex;justify-content:space-between;align-items:center}
header h1{font-size:18px;margin:0}main{padding:16px 20px;max-width:1200px}
section{background:#fff;border-radius:10px;padding:14px 16px;margin-bottom:16px}
h2{font-size:15px;margin:0 0 10px}table{width:100%;border-collapse:collapse;font-size:13px}
th,td{text-align:left;padding:6px 8px;border-bottom:1px solid #E3E7EA;vertical-align:top}
code{font-size:12px;word-break:break-all}.status{font-weight:600}
.pending{color:#8A4B00}.paid{color:#18732D}.failed,.expired,.canceled{color:#B3261E}
button{font:inherit;font-size:12px;border-radius:6px;border:1px solid #D5DBDF;background:#fff;padding:4px 10px;cursor:pointer}
button.primary{background:#18732D;border-color:#18732D;color:#fff}form.inline{display:inline}
input{font:inherit;font-size:13px;padding:6px 8px;border:1px solid #D5DBDF;border-radius:6px}
.flash{background:#E3F5EB;border-radius:8px;padding:10px 14px;margin-bottom:16px}.flash.error{background:#FBE7E7}
.muted{color:#5B6770}
</style>`

var dashboardTemplate = template.Must(template.New("dashboard").Funcs(pageFuncs).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>laukpauk-mock</title>` + pageStyle + `</head><body>
<header><h1>laukpauk-mock</h1><form class="inline" method="post" action="/dashboard/reset"><button>Clear everything</button></form></header>
<main>
{{if .Flash}}<div class="flash{{if .FlashError}} error{{end}}">{{.Flash}}</div>{{end}}
<section><h2>Payments</h2>
{{if .Payments}}<table><tr><th>Created</th><th>Gateway</th><th>Order</th><th>Channel</th><th>Amount</th><th>Pay with</th><th>Expires</th><th>Status</th><th></th></tr>
{{range .Payments}}<tr>
<td>{{clock .CreatedAt}}</td><td>{{.Gateway}}</td><td><code>{{.OrderID}}</code><div class="muted">{{.Customer}}</div></td>
<td>{{.ChannelCode}}</td><td>{{rupiah .Amount}}</td>
<td>{{if .Code}}<code>{{.Code}}</code>{{end}}{{if .URL}}<div><a href="{{.URL}}">page</a></div>{{end}}</td>
<td>{{clock .ExpiresAt}}</td>
<td class="status {{.Status}}">{{.Status}}{{if .FailureReason}}<div class="muted">{{.FailureReason}}</div>{{end}}</td>
<td>{{if pending .Status}}
<form class="inline" method="post" action="/dashboard/payments/{{.ID}}/pay"><button class="primary">Pay</button></form>
{{if ne .Gateway "doku"}}<form class="inline" method="post" action="/dashboard/payments/{{.ID}}/fail"><button>Fail</button></form>{{end}}
<form class="inline" method="post" action="/dashboard/payments/{{.ID}}/expire"><button>Expire</button></form>
{{end}}</td></tr>{{end}}</table>
{{else}}<p class="muted">No payments yet. Place an order in the app with the backend pointed at this service.</p>{{end}}
</section>

<section><h2>WhatsApp</h2>
<form method="post" action="/dashboard/whatsapp/inbound">
<p class="muted">Send the business number a text as a user (for example a sign-in code from the app).</p>
<input name="from" placeholder="From, e.g. 6281234567890" required>
<input name="text" placeholder="Text" size="40" required>
<button class="primary">Send to backend</button></form>
{{if .Messages}}<table style="margin-top:12px"><tr><th>Time</th><th>Direction</th><th>Phone</th><th>Text</th><th>Status</th></tr>
{{range .Messages}}<tr><td>{{clock .CreatedAt}}</td><td>{{.Direction}}</td><td>{{if .To}}{{.To}}{{else}}{{.From}}{{end}}</td>
<td>{{.Text}}</td><td>{{.Status}}</td></tr>{{end}}</table>{{end}}
</section>

<section><h2>Telegram</h2>
<form method="post" action="/dashboard/telegram/inbound">
<p class="muted">Write to the bot as a user: the code from the app (or <code>/start 123456</code>), then share the contact when the bot asks.</p>
<input name="phone" placeholder="Phone, e.g. 6281234567890" required>
<input name="text" placeholder="Text, e.g. /start 123456" size="30">
<button class="primary">Send text</button>
<button name="share_contact" value="1">Share contact</button></form>
{{if .Telegram}}<table style="margin-top:12px"><tr><th>Time</th><th>Direction</th><th>Phone</th><th>Text</th></tr>
{{range .Telegram}}<tr><td>{{clock .CreatedAt}}</td><td>{{.Direction}}</td><td>{{.Phone}}</td>
<td>{{if .Contact}}shared contact {{.Contact}}{{else}}{{.Text}}{{end}}{{if .AsksContact}} <span class="muted">[button: {{.ButtonText}}]</span>{{end}}{{if .WebhookError}}<div class="status failed">{{.WebhookError}}</div>{{end}}</td></tr>{{end}}</table>{{end}}
</section>

<section><h2>Webhooks sent to the backend</h2>
{{if .Webhooks}}<table><tr><th>Time</th><th>Service</th><th>Event</th><th>URL</th><th>Answer</th></tr>
{{range .Webhooks}}<tr><td>{{clock .At}}</td><td>{{.Gateway}}</td><td>{{.Event}}</td><td><code>{{.URL}}</code></td>
<td class="status {{if ok .Status}}paid{{else}}failed{{end}}">{{if .Error}}{{.Error}}{{else}}{{.Status}}{{end}}{{if .Response}}<div class="muted"><code>{{.Response}}</code></div>{{end}}</td></tr>{{end}}</table>
{{else}}<p class="muted">None yet.</p>{{end}}
</section>
</main></body></html>`))

func (s *server) dashboard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = dashboardTemplate.Execute(w, map[string]any{
		"Flash":      r.URL.Query().Get("msg"),
		"FlashError": r.URL.Query().Get("error") == "1",
		"Payments":   s.store.allPayments(),
		"Messages":   s.store.allMessages(""),
		"Telegram":   s.telegram.all(""),
		"Webhooks":   s.store.allWebhooks(),
	})
}

// redirectBack returns to the page the form was on (the dashboard, or a checkout page) with a message.
func redirectBack(w http.ResponseWriter, r *http.Request, message string, failed bool) {
	back := r.FormValue("back")
	if !strings.HasPrefix(back, "/") || strings.HasPrefix(back, "//") {
		back = "/"
	}
	query := url.Values{"msg": {message}}
	if failed {
		query.Set("error", "1")
	}
	http.Redirect(w, r, back+"?"+query.Encode(), http.StatusSeeOther)
}

func (s *server) dashboardPaymentAction(w http.ResponseWriter, r *http.Request) {
	status, ok := paymentActions[r.PathValue("action")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	err := s.settle(r.PathValue("id"), status, "")
	switch {
	case err == nil:
		redirectBack(w, r, "Payment "+status+"; the backend took the webhook.", false)
	case errors.Is(err, errNotFound), errors.Is(err, errNotPayable):
		redirectBack(w, r, err.Error(), true)
	default:
		if p, _ := s.store.payment(r.PathValue("id")); p != nil && p.Status == status {
			redirectBack(w, r, "Payment "+status+", but the webhook failed: "+err.Error(), true)
			return
		}
		redirectBack(w, r, err.Error(), true)
	}
}

func (s *server) dashboardWhatsappInbound(w http.ResponseWriter, r *http.Request) {
	message, err := s.whatsappInbound(r.FormValue("from"), r.FormValue("text"))
	switch {
	case message.ID == "":
		redirectBack(w, r, err.Error(), true)
	case err != nil:
		redirectBack(w, r, "Sent, but the webhook failed: "+err.Error(), true)
	default:
		redirectBack(w, r, "Sent to the backend.", false)
	}
}

func (s *server) dashboardReset(w http.ResponseWriter, r *http.Request) {
	s.store.reset()
	s.telegram.reset()
	redirectBack(w, r, "Cleared.", false)
}

var checkoutTemplate = template.Must(template.New("checkout").Funcs(pageFuncs).Parse(`<!doctype html>
<html lang="id"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Bayar</title>` + pageStyle + `</head><body>
<header><h1>{{.P.Gateway}} (mock)</h1></header><main>
{{if .Flash}}<div class="flash{{if .FlashError}} error{{end}}">{{.Flash}}</div>{{end}}
<section><h2>{{rupiah .P.Amount}}</h2>
<p>{{.P.Description}}</p><p class="muted">{{.P.ChannelCode}} · bayar sebelum {{clock .P.ExpiresAt}}</p>
{{if .P.Code}}<p><code>{{.P.Code}}</code></p>{{end}}
<p class="status {{.P.Status}}">{{.P.Status}}</p>
{{if pending .P.Status}}
<form class="inline" method="post" action="/dashboard/payments/{{.P.ID}}/pay"><input type="hidden" name="back" value="{{.Back}}"><button class="primary">Bayar</button></form>
<form class="inline" method="post" action="/dashboard/payments/{{.P.ID}}/fail"><input type="hidden" name="back" value="{{.Back}}"><button>Gagal</button></form>
{{end}}</section></main></body></html>`))

// checkoutPage is a payment's page to open (Kasera's checkout_url, Xendit's WEB_URL): pay or fail it.
func (s *server) checkoutPage(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.findPayment(func(p *payment) bool { return p.Token == r.PathValue("token") })
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = checkoutTemplate.Execute(w, map[string]any{
		"P":          p,
		"Back":       r.URL.Path,
		"Flash":      r.URL.Query().Get("msg"),
		"FlashError": r.URL.Query().Get("error") == "1",
	})
}
