# Realtime updates (client WebSocket)

Last updated: 2026-12-15 (Task 16). Code: `backend/internal/realtime`.

Signed-in clients get live charging sessions, payments and station connector statuses over one WebSocket. The REST
resources stay the authority: an event is a hint, and the web app refetches the REST resource on every (re)connect and
polls while the socket is not open (ruling R85).

## Contract

1. `POST /api/v1/ws/ticket` with the bearer access token (any role; a suspended user gets 403 `account_suspended`)
   answers `{"data":{"ticket":"…"}}`. The ticket is single use, valid 30 s (`WS_TICKET_TTL`), bound to the user and
   role, and limited to 30 requests per user per minute. Redis (DB 7) stores only its SHA-256 under
   `ebc:ws:ticket:<hash>`; the ticket is never logged (the request log records the route pattern only).
2. `GET /api/v1/ws?ticket=<ticket>` upgrades to a WebSocket. The access token is never put in a URL. Refusals are JSON
   errors before the upgrade: 426 `upgrade_required`, 403 `forbidden_origin` (checked before the ticket is used),
   401 `invalid_ticket` (unknown, used, expired, or issued for another role), 401/403 from identity (user gone or
   suspended), 429 `too_many_connections`, 503 `realtime_busy`, 503 `realtime_unavailable` (no Redis).
3. The client sends `{"op":"subscribe","topic":"…"}` and `{"op":"unsubscribe","topic":"…"}`. The server answers
   `{"type":"subscribed"|"unsubscribed","seq":n,"data":{"topic":"…"}}` or
   `{"type":"error","seq":n,"data":{"code":"…"[,"topic":"…"]}}`. Acknowledgements and errors carry no top-level
   `topic`, so a client filtering events by topic ignores them.
4. Events: `{"topic":"…","type":"…","seq":n,"data":{…}}`. `seq` grows by exactly one on every frame of a connection
   (it is allocated by the connection's writer) and starts again at 1 on a new connection.

| Topic | Who may subscribe | Events |
|---|---|---|
| `user:<id>` | that user only | `payment.updated`: the payment exactly as `GET /payments/:id` returns it |
| `session:<id>` | the session's customer (full resource); staff holding `chargers:read` whose scope covers the session's station (`stations.ScopeFor`), who get the resource without the owner's `wallet` | `session.updated`: the session exactly as `GET /charging/sessions/:id` returns it |
| `station:<id>` | any signed-in user, for a public (enabled) station | `connector.status`: `{connector_id, station_id, status, number, type, max_power_kw, price_per_kwh, simulated, status_verified}`, the public connector card's mapped status |

A forbidden, unknown or malformed topic gets an `error` frame with code `forbidden_topic`; the connection stays open.
Other error codes: `too_many_subscriptions`, `rate_limited`, `bad_request`, `internal_error`.

## Where events come from

- Sessions: the sessions service calls `Options.OnChange(id)` after every committed state change and billed tick
  (authorize, start, RemoteStart outcome, StartTransaction, meter sample, stop, RemoteStop outcome, StopTransaction,
  interruption, watchdog, reconciler, stalled-start expiry). The hook only queues the id; a relay goroutine reads the
  session after the commit and publishes it. Notices are coalesced per session, so a burst publishes the latest state.
- Payments: `Options.OnStatusChange(p)` after every committed status change (webhook, poll, reconciler, submit,
  simulator); published at once on `user:<owner>`.
- Connectors: the OCPP gateway's session sink is wrapped (`Bridge.Sink`): after the sessions service handled a
  StatusNotification, connect or disconnect (the gateway has committed its row by then), the charger's connectors
  are read through the public station card and published on `station:<id>`. A charger going stale without a
  disconnect (silence under 90 s) is not an event; the web polls the station every few seconds anyway.

Producers never block: the hook enqueues, the relay holds at most 10,000 distinct waiting keys (more are dropped and
counted; clients catch up by refetching), and `Publish` copies into bounded per-connection queues.

## Limits

| Limit | Value |
|---|---|
| Sockets per user | 5 (`WS_MAX_CONNS_PER_USER`), then 429 |
| Sockets per process | 10,000 (`WS_MAX_CONNS`), then 503 |
| Connection lifetime | 1 h (`WS_MAX_LIFETIME`, checked every minute), then close 1000 `reconnect` |
| Ping / dead peer | ping every 30 s; a peer silent for 60 s (no pong, no message) is dropped |
| Inbound message | 4 KiB (close 1009 above it), text JSON only |
| Inbound rate | 5 messages/s sustained, burst 20 (`rate_limited` error frame) |
| Subscriptions | 50 per connection |
| Queue | 64 frames per connection; a full queue closes the connection with 1008 `too slow` |
| Write deadline | 10 s per frame |

Close codes: 1000 `reconnect` (lifetime), 1001 `server shutting down`, 1008 `too slow` / `account inactive` /
`account changed`, 1009 (message too big), 1011 `internal error` (a panic in that connection's writer), 1013
`try again`. Reasons never contain a token, ticket or identifier.

## Sign-out and suspension

An open socket re-reads its user every minute: a suspended or deleted user is closed with 1008 `account inactive`, a
changed role or organization with 1008 `account changed` (the client reconnects and every topic is authorised again).
A database error during the check keeps the socket. Sign-out revokes the refresh token, not the access token, so the
server cannot tell a signed-out user's socket from a live one: the web app closes its sockets on sign-out, and the
exposure is otherwise bounded by the ticket lifetime (30 s) plus the connection lifetime (1 h). Nothing is sent on a
socket that the REST resources would not show the same user.

## Shutdown

Upgraded sockets are no longer the HTTP server's: after the server stops, `cmd/api` closes every socket with 1001 and
waits (5 s at most) for their goroutines, then stops the relay, before the gateway and the database pool close.

## Single instance

The hub is in-process: an event reaches the sockets of the process that produced it. The system runs one API process
per database (`docs/safety-policy.md`, section 8). Running several needs Redis pub/sub fan-out behind
`realtime.Publisher` (the producers and the client contract do not change).
