# laukpauk-mock

A stand-in for the outside services the [laukpauk](https://github.com/roysitumorang/laukpauk) backend calls, for
development and testing:

| Service | What the mock answers | Webhooks it sends the backend |
| --- | --- | --- |
| Xendit (Payments API v3) | create and cancel payment requests | `payment.capture`, `payment.failure`, `payment_request.expiry`, with `x-callback-token` |
| Kasera Pay | payment methods, transactions, test-mode simulate payment | `payment.paid`, `payment.failed`, `payment.expired`, signed with `Kasera-Signature-V1` |
| DOKU (SNAP virtual accounts) | access token, create and delete VA | the payment notification, after getting a token from the backend, signed as DOKU signs |
| WhatsApp Cloud API | send a text or template message | `sent` and `delivered` statuses, and texts from users, signed with `X-Hub-Signature-256` |
| Telegram Bot API | `sendMessage` (with the "share contact" button), `setWebhook`, `getMe` | users' texts and shared contacts, with `X-Telegram-Bot-Api-Secret-Token` |

Nothing leaves your machine and nothing costs money. Payments stay pending until you pay, fail or expire them from
the dashboard (or the JSON API). Pending payments also expire on their own once their time is up. Payments and messages
are kept in `laukpauk-mock.json`, so a restart (`make run` restarts the mock) still knows the orders placed before it.
**Clear everything** on the dashboard empties it.

## Install

You need Go 1.27 or newer (the mock uses `encoding/json/v2`) (or Docker) and `openssl`.

```sh
git clone -b dev https://github.com/roysitumorang/laukpauk-mock.git
cd laukpauk-mock
cp .env.example .env
make keys
```

`make keys` writes three keys to `keys/` (ignored by git):

- `doku_private.pem` signs the mock's DOKU notifications.
- `doku_public.pem` goes into the backend's `DOKU_PUBLIC_KEY`.
- `backend_private.pem` goes into the backend's `DOKU_PRIVATE_KEY`.

## Run

Pick one:

```sh
make run            # build, stop the running mock if any, start it in the background
make logs           # follow its output (laukpauk-mock.log)
make stop           # stop it
docker compose up   # or in Docker; the backend on the host is reached at host.docker.internal
```

The mock reads `.env` from the folder it runs in (`MOCK_ENV_FILE` names another file), so `go run .` and
`./laukpauk-mock` (in the foreground) work too. A variable already set in the environment wins over the file. It listens on `:8090`; the
dashboard is at http://localhost:8090/.

## Point the backend at the mock

Set these in the backend's `.env` and restart it. Each secret must equal the mock's value in its `.env`. The values
below are the defaults in `.env.example`.

```sh
# payment gateway: pick one of xendit, kasera or doku; each gateway with a key is available
PAYMENT_GATEWAY=kasera

XENDIT_BASE_URL=http://localhost:8090
XENDIT_API_KEY=xnd_development_mock
XENDIT_WEBHOOK_TOKEN=mock-xendit-webhook-token

KASERA_PAY_BASE_URL=http://localhost:8090
KASERA_PAY_KEY=kp_test_mock              # kp_test_ turns on the app's "simulate payment"
KASERA_PAY_WEBHOOK_SECRET=mock-kasera-webhook-secret

DOKU_BASE_URL=http://localhost:8090
DOKU_CLIENT_ID=MOCK-DOKU-CLIENT
DOKU_SECRET_KEY=mock-doku-secret-key
DOKU_PRIVATE_KEY="<keys/backend_private.pem, newlines written as \n>"
DOKU_PUBLIC_KEY="<keys/doku_public.pem, newlines written as \n>"

# WhatsApp
MESSAGING_CHANNEL=whatsapp
WHATSAPP_BASE_URL=http://localhost:8090
WHATSAPP_ACCESS_TOKEN=mock-whatsapp-token
WHATSAPP_PHONE_NUMBER_ID=100000000000001
WHATSAPP_APP_SECRET=mock-whatsapp-app-secret

# or Telegram (the backend's test channel) instead of WhatsApp
MESSAGING_CHANNEL=telegram
TELEGRAM_BASE_URL=http://localhost:8090
TELEGRAM_BOT_TOKEN=123456:mock-telegram-token
TELEGRAM_BOT_USERNAME=laukpauk_mock_bot
TELEGRAM_WEBHOOK_SECRET_TOKEN=mock-telegram-secret-token
```

`MESSAGING_CHANNEL` takes one value: keep either the WhatsApp or the Telegram line.

To put a PEM file on one line: `awk 'NF {printf "%s\\n", $0}' keys/doku_public.pem`.

The backend runs on port 8080 in the example. If yours uses another port, set `BACKEND_URL` in the mock's `.env`. The
mock sends:

- payment webhooks to `<BACKEND_URL>/v1/payments/<gateway>`
- DOKU's token request to `<BACKEND_URL>/v1/payments/doku/token`
- WhatsApp webhooks to `<BACKEND_URL>/whatsapp/v1/webhook`
- Telegram updates to `<BACKEND_URL>/v1/telegram/webhook`, or to the URL the backend's `telegram set_webhook` sets

Each URL can also be set on its own (see `.env.example`).

With Kasera, run the backend's `payment_channel sync` once to store the mock's payment methods:

- QRIS
- BCA, BNI, BRI and Mandiri virtual accounts
- DANA

Xendit's channels are seeded by the backend's migrations. A DOKU channel code is `<channel>:<partnerServiceId>`, e.g.
`VIRTUAL_ACCOUNT_BCA:12345`.

### Testing from a phone

The app opens checkout pages (Kasera, Xendit e-wallets) and DOKU's how-to-pay page from the mock. For a phone on the
same Wi-Fi, set `MOCK_PUBLIC_URL` to this computer's LAN address, e.g. `http://192.168.1.10:8090`, and point the app at
the backend the same way.

## Use

### Pay for an order

1. Place an order in the app. The backend asks the mock for a payment, and the mock answers with a VA number, a QR
   string or a page to open, depending on the channel.
2. On the dashboard, press **Pay**, **Fail** or **Expire** next to the payment. Or open its page and press **Bayar**.
   Kasera's test-mode "simulate payment" in the app works too.
3. The mock sends the gateway's webhook and shows the backend's answer under **Webhooks sent to the backend**. A paid
   order turns paid in the app.

Notes by gateway:

- DOKU has no failed payments, and sends nothing when a VA expires; the backend expires those orders itself.
- When the backend doesn't take a webhook (wrong `BACKEND_URL`, a secret that doesn't match, the backend down), the
  payment stays pending and the error shows on the dashboard; the app's "simulate payment" shows it too. Fix the
  setting and try again. Payments that expire on their own stay expired: the backend expires its orders anyway.
- When the backend cancels an order, Xendit payment requests and DOKU VAs show as `canceled`.

### WhatsApp

Every message the backend sends shows under **WhatsApp**, including codes and order notifications. To act as a user
texting the business number (for example, sending the sign-in code the app shows), enter the phone number and the
text, then press **Send to backend**.

### Telegram

With `MESSAGING_CHANNEL=telegram`, the app shows a code and a link to the bot. To act as the user, go to
**Telegram** on the dashboard:

1. Enter the phone number and the code (or `/start <code>`), then press **Send text**.
2. The first time a number writes, the bot asks for the contact (shown with its button). Press **Share contact** with
   the same number.

The backend's replies show in the same list.

### JSON API

The same actions are available for scripts and end-to-end tests:

| Request | Does |
| --- | --- |
| `GET /mock/payments?order_id=&gateway=&status=` | lists payments, newest first |
| `GET /mock/payments/{id}` | one payment |
| `POST /mock/payments/{id}/pay`, `/fail`, `/expire` | settles a pending payment and sends the webhook; `{"failure_reason": "..."}` optional for fail. 409 when it's no longer pending; 502 when the backend didn't take the webhook (the payment stays pending, so you can try again) |
| `GET /mock/whatsapp/messages?phone=6281234567890` | messages to or from a number, newest first |
| `POST /mock/whatsapp/inbound` `{"from": "6281234567890", "text": "..."}` | a user's text to the business number |
| `GET /mock/telegram/messages?phone=6281234567890` | that user's chat with the bot, newest first |
| `POST /mock/telegram/inbound` `{"phone": "6281234567890", "text": "/start 123456"}` | a user's text to the bot; `{"phone": "...", "share_contact": true}` shares their contact |
| `GET /mock/webhooks` | the webhooks sent and the backend's answers |
| `POST /mock/reset` | clears everything |
| `GET /healthz` | `ok` |

Example: pay the newest pending payment of an order.

```sh
id=$(curl -s 'localhost:8090/mock/payments?order_id=<transaction id>&status=pending' | jq -r '.data[0].id')
curl -s -X POST localhost:8090/mock/payments/$id/pay | jq
```

## Settings

| Variable | Default | Meaning |
| --- | --- | --- |
| `MOCK_ADDR` | `:8090` | where the mock listens |
| `MOCK_PUBLIC_URL` | `http://localhost:8090` | the address in checkout and how-to-pay links |
| `BACKEND_URL` | `http://localhost:8080` | the backend that gets the webhooks |
| `XENDIT_WEBHOOK_TOKEN` | | the backend's `XENDIT_WEBHOOK_TOKEN` |
| `KASERA_WEBHOOK_SECRET` | | the backend's `KASERA_PAY_WEBHOOK_SECRET` |
| `DOKU_CLIENT_ID`, `DOKU_SECRET_KEY` | | the backend's values of the same name |
| `DOKU_PRIVATE_KEY_FILE` or `DOKU_PRIVATE_KEY` | | DOKU's private key (PEM); its public key is the backend's `DOKU_PUBLIC_KEY` |
| `WHATSAPP_APP_SECRET` | | the backend's `WHATSAPP_APP_SECRET` |
| `WHATSAPP_PHONE_NUMBER_ID` | `100000000000001` | the phone number id in webhooks |
| `TELEGRAM_WEBHOOK_SECRET_TOKEN` | | the backend's `TELEGRAM_WEBHOOK_SECRET_TOKEN`; `setWebhook` replaces it |
| `WHATSAPP_AUTO_STATUS` | `1` | `0`: don't send `sent` and `delivered` after each message |
| `AUTO_EXPIRE` | `1` | `0`: leave pending payments past their time alone |
| `MOCK_DATA_FILE` | `laukpauk-mock.json` | where payments and messages are kept across restarts; empty: memory only |
| `XENDIT_WEBHOOK_URL`, `KASERA_WEBHOOK_URL`, `DOKU_NOTIFICATION_URL`, `DOKU_TOKEN_URL`, `WHATSAPP_WEBHOOK_URL`, `TELEGRAM_WEBHOOK_URL` | from `BACKEND_URL` | one webhook URL on its own |

The mock warns at startup about each secret left empty, since the backend refuses webhooks without them.

## Limits

- The mock accepts any API key and doesn't check the backend's request signatures.
- Amounts, channels and fields follow what the backend sends and reads, not every option of the real APIs.
- Only the calls the backend makes are mocked. A new call in the backend needs a matching handler here.
