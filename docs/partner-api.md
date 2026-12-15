# Partner (hotel) API

Read-only endpoints for the hotel dashboard, under `/api/v1/partner`. Every route needs a bearer access token whose role
holds `partner:read` (`partner_admin`, `partner_staff`; also `super_admin` and `enebula_admin`). Others get 403
`forbidden`.

- **Scope.** A partner sees only its own organization. A partner account with no organization gets empty lists and zero
  totals, not an error. Enebula admins see the whole network.
- **Units.** Money is whole RWF (`*_rwf`), energy is Wh (`energy_wh`); both are integers. Times are RFC 3339 UTC.
- **Envelope.** `{"data": ..., "meta": ...}`, errors `{"error": {"code", "message", "request_id"}}`. Lists take `limit`
  (default 20, max 100) and `offset`; `meta` is `{"total", "limit", "offset"}`.

## What the hotel is owed

For each **completed** session, on the terms copied onto the session when it was authorized (later agreement changes
never alter it):

```
utility_rwf       = round(energy_kWh x buy price x (1 + VAT))
host_fee_rwf      = the fixed fee per session
revenue_share_rwf = round(what the customer paid x share %)
total_rwf         = utility_rwf + host_fee_rwf + revenue_share_rwf
```

VAT here is the rate in the hotel's own partner agreement (it can be 0), not the VAT in the customer's price. Sessions
authorized before the agreement's rate was copied onto sessions use the customer tariff's rate.

Each amount is rounded half up per session, and totals are sums of the rounded rows, so the rows add up to the total.
"What the customer paid" excludes any part of the cost that could not be collected.

**The sell price.** No response has a field for the customer's price, the session cost, the share percentage or the
tariff terms. A hotel that knows its own contracted percentage can still work the price out from `revenue_share_rwf` and
`energy_wh`. This is accepted: the price per kWh is already public (`price_per_kwh` in `GET /api/v1/stations`), and a
hotel must be able to see what it is owed, per session and in total.

## GET /partner/summary

Periods start at midnight in Kigali (UTC+2): today, this week (from Monday), this month, this year. A session belongs to
the period in which it stopped.

```json
{
  "data": {
    "as_of": "2026-12-14T10:00:00Z",
    "timezone": "Africa/Kigali",
    "today": {
      "from": "2026-12-13T22:00:00Z",
      "sessions": 2,
      "energy_wh": 20000,
      "utility_rwf": 3540,
      "host_fee_rwf": 1000,
      "revenue_share_rwf": 2100,
      "total_rwf": 6640,
      "simulated": {
        "sessions": 1,
        "energy_wh": 10000,
        "utility_rwf": 1770,
        "host_fee_rwf": 500,
        "revenue_share_rwf": 1050,
        "total_rwf": 3320
      }
    },
    "week": {}, "month": {}, "year": {}
  }
}
```

`week`, `month` and `year` have the same shape as `today`. The period's own figures **include** simulated sessions;
`simulated` is the part of them that came from simulated chargers (test data, always present, zeros when none). Real
money owed is `total_rwf - simulated.total_rwf`: show that as the amount owed, and label the simulated part.

## GET /partner/chargers?limit&offset

Sorted by `identity`.

```json
{
  "data": [
    {
      "id": "0197...",
      "identity": "DOVE-01",
      "name": "Parking A",
      "station_id": "0197...",
      "station_name": "Dove Hotel",
      "rated_kw": 7,
      "simulated": false,
      "online": true,
      "last_seen_at": "2026-12-14T09:59:50Z",
      "connectors": [
        {
          "id": "0197...",
          "connector_no": 1,
          "type": "GBT_AC",
          "status": "charging",
          "active_session": {
            "id": "0197...",
            "state": "charging",
            "customer_phone": "+250 78* *** 123",
            "energy_wh": 4200,
            "started_at": "2026-12-14T09:20:00Z"
          }
        }
      ]
    }
  ],
  "meta": { "total": 1, "limit": 20, "offset": 0 }
}
```

`status` is one of `available`, `occupied`, `reserved`, `preparing`, `charging`, `finishing`, `offline`, `faulted`,
`unavailable`. `active_session` is null when the connector has no unfinished session. `last_seen_at`, `started_at` can be null.

## GET /partner/sessions?limit&offset

Every session at the hotel's chargers, newest first.

```json
{
  "data": [
    {
      "id": "0197...",
      "state": "completed",
      "station_name": "Dove Hotel",
      "charger_identity": "DOVE-01",
      "charger_name": "Parking A",
      "connector_no": 1,
      "customer_phone": "+250 78* *** 123",
      "energy_wh": 10000,
      "billing": {
        "utility_rwf": 1770,
        "host_fee_rwf": 500,
        "revenue_share_rwf": 1050,
        "total_rwf": 3320
      },
      "simulated": false,
      "stop_reason": "Local",
      "started_at": "2026-12-14T08:00:00Z",
      "stopped_at": "2026-12-14T09:30:00Z",
      "created_at": "2026-12-14T07:59:30Z"
    }
  ],
  "meta": { "total": 1, "limit": 20, "offset": 0 }
}
```

`billing` is null unless `state` is `completed`: nothing is owed for a session that is still running, failed or is
waiting for staff. `simulated` marks test sessions; no real money is owed for them. `stop_reason`, `started_at` and
`stopped_at` can be null, and `customer_phone` is `""` when the customer has none. The states are `created`,
`payment_pending`, `authorized`, `start_requested`, `starting`, `charging`, `stop_requested`, `stopping`, `completed`,
`failed`, `interrupted`, `reconciliation_pending`.
