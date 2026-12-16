# Security notes

Last updated: 2026-12-15. For the people who run the system. Items that have not been checked on real hardware or by an
independent reviewer are marked.

## Who can do what (RBAC)

Access is decided on the server, never only in the app. Each role holds a fixed set of permissions; anything not
listed is refused. Source: `backend/internal/identity/rbac.go`.

| Permission | What it allows | Super admin, Enebula admin | Operations manager | Station manager | Partner admin / staff | Support agent | Customer |
|---|---|---|---|---|---|---|---|
| `stations:write` | Create and edit stations, chargers, connectors, tariffs; issue QR stickers | yes | yes | no | no | no | no |
| `chargers:read` | See stations, chargers, connectors | yes | yes | yes | yes | yes | no |
| `chargers:control` | Send commands to chargers | yes | yes | yes | no | no | no |
| `tariffs:write` | Change prices and partner agreements | yes | yes | no | no | no | no |
| `customers:read` | See customers | yes | yes | no | no | yes | no |
| `wallet:adjust` | Adjust a customer's wallet | yes | no | no | no | no | no |
| `finance:read` | See payments and finance | yes | yes | no | no | no | no |
| `orgs:write` | Create and edit organizations | yes | no | no | no | no | no |
| `audit:read` | Read the audit log | yes | yes | no | no | no | no |
| `partner:read` | The partner (hotel) dashboard | yes | no | no | yes | no | no |
| `sessions:start`, `sessions:read_own` | Start and see one's own charging sessions | yes | no | no | no | no | yes |

Partner roles and station managers also see only their own organization's data. Hotel managers see customer phone
numbers masked. Customers sign in with a phone number and a one-time code; staff sign in with email and password.

## How the system defends itself

- **Sign-in.** One-time codes: 6 digits, valid 5 minutes, 5 tries, 5 requests per phone per hour. Staff login and code
  checking are rate limited per address. Access tokens last 15 minutes; the refresh token (30 days) is kept in an
  HttpOnly, SameSite=Strict cookie and a refresh needs the `X-EBC-CSRF` header.
- **Wallet.** Money is whole RWF, kept in an append-only ledger. A top-up is credited exactly once, only when the
  payment provider confirms. A wallet never goes below zero; a charging session holds money before it starts.
  A four-digit PIN is required to start charging, with attempt limits and a lock.
- **Payment webhooks.** NexPay events are checked by signature and timestamp (5 minutes). IntouchPay's callback must
  carry a secret.
- **Chargers.** Each charger has its own password (HTTP Basic over `wss`). The OCPP port is not exposed directly:
  only nginx is, over TLS. Rotating a charger's password drops its connection.
- **Client address behind nginx.** The rate limits use the caller's address. Behind nginx, every caller would look like
  nginx, so the API reads `X-Forwarded-For` only from the proxies listed in `TRUSTED_PROXIES`. From anyone else the
  header is ignored, so a caller cannot pick its own address. Leave `TRUSTED_PROXIES` empty if there is no proxy.
- **Start-up checks.** In production the API refuses to start with a development secret, the simulator, simulated
  chargers, the one-time-code echo or insecure charger access switched on. It also refuses `MIN_TOPUP_RWF` below 1 and
  `TOKEN_RETENTION` shorter than the 30-day sign-in lifetime (live sign-ins would be deleted).
- **Web headers (nginx).** TLS 1.2 or 1.3, HSTS, a Content-Security-Policy that allows images only from the app itself
  and the OpenStreetMap and Esri map-tile servers, `X-Content-Type-Options`, `X-Frame-Options: DENY`,
  `Referrer-Policy: strict-origin-when-cross-origin` (OpenStreetMap needs the referrer), no caching of `/api`.
- **Logs.** The API logs no request bodies, headers or query strings. nginx logs omit the query for the live-update
  socket (`/api/v1/ws`, whose address carries a one-time ticket) and the IntouchPay callback (which carries a secret).
- **Data kept.** One-time codes and expired sign-in tokens are deleted on a schedule (`OTP_RETENTION`,
  `TOKEN_RETENTION`). A customer's position is used for the nearby search and never stored.

## Threats considered

| Threat | What is in place | Left to do |
|---|---|---|
| Someone guesses a customer's code or PIN | Attempt limits, short life, lock | none known |
| Someone fakes a payment confirmation | Signed webhooks, replay window, the amount is taken from our own record | Test against the real NexPay in sandbox (needs the owner's key) |
| A stray or repeated payment event changes a wallet | Idempotent credit; only the first success credits; a late "expired" never debits | none known |
| Someone charges without paying | Start needs a funded wallet, a PIN and a remote start; session limits | Plug-and-charge on the real unit: **not verified on hardware** (`docs/commissioning-dove.md`, criterion 5) |
| A charger's meter resets or repeats | Energy never decreases; duplicates ignored; anomalies recorded | **Not verified on hardware** |
| Someone pretends to be a charger | Per-charger password; TLS at nginx | Whether the real module can send credentials: **not verified on hardware** |
| One caller floods the API | Per-address rate limits (needs `TRUSTED_PROXIES` behind nginx) | Behaviour behind the real nginx has not been tested here |
| A stolen backup | Backups hold personal data and balances | Encrypt and restrict the backup copies (`docs/backup-recovery.md`) |
| Two API processes on one database | Would double-bill and run workers twice | Run exactly one (README, runbook) |

An independent security review has **not** been done.

## Secrets

- Secrets are never committed: `.env`, `.env.local`, `*.pem`, `deploy/.env`, `deploy/secrets/` and `deploy/certs/` are
  git-ignored (add `backend/.env.p` to `.gitignore` too: it is the production environment file). The repository contains only
  `backend/.env.p.example` and `deploy/env.example`, with placeholders.
- Production secrets: the database password, `JWT_SECRET` (32 characters or more, random), the ops admin password,
  the NexPay private key and webhook key, the IntouchPay password and callback secret, charger passwords. Generate them
  with `openssl rand -hex 32` and keep them in the host's `/opt/enebula/backend/.env` (native install: mode 640, owner root, group `enebula`; the NexPay key in
  `/etc/enebula/nexpay.pem`, same mode) or, for Docker Compose, `deploy/.env` (mode 600).
- Charger passwords are shown once, when the charger is created or its password rotated. Store them in the same
  place you keep the other secrets.
- Rotate a secret by changing it in `backend/.env.p` and redeploying (`sudo bash deploy/deploy.sh`; Compose: `deploy/.env`)
  and restarting the API (this interrupts live sessions until the next
  meter reading). Rotate a charger password from the admin API, then update the unit.
- The development helper (`scripts/dev.sh`) writes its throwaway passwords to `.env.local` (mode 600) and its
  fake-payment keys to `.dev/`. They are for local use only.
- The configuration prints itself with secrets hidden. Do not paste `.env` files into tickets or chat.

## Email codes and passkeys

- A six-digit code sent by email signs a customer in, resets a password (customers and staff, not the
  `OPS_ADMIN_EMAIL` account) or proves an address before it is put on an account. Codes are stored hashed, last five
  minutes, allow five wrong tries and are rate limited per address and per IP. A request never says whether an address
  has an account.
- A passkey (WebAuthn, user verification required) signs in customers and staff. Adding one needs the current password.
  Resetting a password by email, or by an administrator, removes the account's passkeys. The relying party is the host
  of `PUBLIC_BASE_URL`: changing that domain invalidates every passkey.
- Mail is sent only over TLS (port 465) or after STARTTLS; settings are the `EMAIL_*` variables in
  `backend/.env.p.example`.
