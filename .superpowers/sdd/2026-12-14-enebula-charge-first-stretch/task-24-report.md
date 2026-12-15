# Task 24/25 report: admin command center and partner portal (web)

Status: done for the screens in the briefs. Commits on track-adminui; lint, tsc, build and full suite clean (729 tests; with 3 workers, under heavy machine load 52 timed out at the default 5 s).

Built: admin Dashboard (recharts chart in its own chunk), Stations (add, enable, QR sticker PNG), Chargers, ChargerDetail (remote stop, reset, connector availability), Sessions (+CSV), Payments (finance summary, reconciliation), Customers (search, wallet adjust with Idempotency-Key, suspend, PIN reset), Organizations (+partner staff accounts), AuditLog; partner Summary, Chargers, Sessions. Catalogues: features/admin/locales and features/partner/locales (en, rw, fr drafts).

Assumptions the UI makes beyond the API:
- docs/admin-api.md had not yet received the fix round: not built yet are the separate simulated figures on dashboard/finance, adjustment/unreversed-refund/unfinished-session totals, the truncated-CSV/reconciliation notice, staff suspend. Done: null revenue hides cards; 409 insufficient_funds shows held and available if the error carries `held_rwf` and `available_rwf` (field names guessed).
- Part 2 routes (stations, organizations) refuse `reason`, so those confirm dialogs have no reason field.
- Partner client follows docs/partner-api.md (t19). Real amount owed = total minus simulated.total; simulated shown apart.
- Not built: tariffs UI, charger/connector create, remote start, session resolve, alert acknowledge.
- Added api.postBlob in lib/api.ts (QR PNG is a POST).
