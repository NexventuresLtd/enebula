# Running the network: guide for operators and hotel staff

Last updated: 2026-12-15. For Enebula staff (administrators, operations) and hotel partner staff.

**What exists today.** The staff web pages (admin and partner dashboards) are being finished: some pages in this
version of the app show "coming soon". Every task below is therefore described both ways where it matters: the page
(when it is there) and the interface behind it. Nothing in this guide has been verified on the real chargers
(`docs/commissioning-dove.md`).

## 1. Sign in as staff

Open the app at `/staff/signin` and use your email and password. The first administrator is created from the
`OPS_ADMIN_EMAIL` and `OPS_ADMIN_PASSWORD` settings when the system starts. What each role may do is in
`docs/security.md`. Hotel managers see customer phone numbers masked.

## 2. Set up a station and its chargers

Done by an administrator or operations manager (permission `stations:write`).

1. Create the organization that owns the site (a partner hotel has a partner agreement: revenue share, the energy buy
   price and an optional fee per session).
2. Create the station: name, address, real coordinates, opening hours, amenities.
3. Create each charger: its **identity is the Pile Number printed on the unit, exactly as printed** (capital letters
   matter). The system shows its password **once**. Write it into the unit's configuration and into your password store.
4. Create the connectors (number, type, power).
5. Issue the QR sticker for each connector. The sticker is made once and cannot be read back later: print it right
   away.

Charger passwords can be replaced (rotated) at any time. The charger is disconnected and must be given the new one.

The interface behind this is `/api/v1/admin/...` (organizations, stations, chargers, connectors) and
`POST /api/v1/admin/connectors/<id>/qr`.

## 3. Prices

A tariff has versions. Each version has the price per kWh (VAT included), the VAT rate, the longest session
(minutes) and the largest energy per session (Wh). A session keeps the price and limits it started with, so a price
change never alters a running session. Change prices under `tariffs`; ask the accountant before changing how VAT is
shown (`VAT_REGISTERED` controls whether receipts print a VAT line).

## 4. Daily checks

- Chargers: connected or offline, last seen time, connector status.
- Sessions: anything "interrupted" or "reconciliation pending" needs a look. Interrupted ones normally settle by
  themselves when the charger reports back. If one stays pending, check the charger on site; the held money stays held
  until the session is settled.
- Payments: a top-up still pending is checked again automatically every few minutes; compare with NexPay if a customer
  complains.
- Alerts the system raises (for example a charger that will not stop) are written to the API log; ask the engineer how they reach you.

## 5. When a customer has a problem

1. Find the customer by phone (permission `customers:read`) and look at their payments, wallet history and sessions.
2. A top-up that was taken but not credited: check the payment status; if the provider confirms it as successful the
   wallet is credited automatically. If not, contact NexPay with the reference.
3. A wrong charge: the wallet ledger shows every movement. Corrections are ledger adjustments by an administrator
   (`wallet:adjust`) and are written to the audit log; always write the reason.
4. A stuck session: ask the engineer to stop it (the permission is `chargers:control`; a staff page for this is not built yet), or stop it on site.

## 6. For hotel partners

The partner dashboard shows the sessions, energy and the amount owed to the hotel for the period under the agreement.
Periods run from midnight to midnight Kigali time. Paying the hotel is not done by the system yet: this stretch only
reports what is owed. Customer phone numbers are masked.

## 7. Starting, stopping and updating the system

See the README for the commands, and read its runbook first. The three rules to remember:

- Exactly **one** API process may run against a database.
- A restart or deploy interrupts every live charging session until the charger's next meter reading. Pick a quiet time.
- Never delete the database volume. Back up first (`docs/backup-recovery.md`).

## 8. People's data

You handle customers' phone numbers and payments. Look only at what you need for the task, never share them outside
the company, and do not copy them into chat or email. Requests from customers to see or delete their data go to
info@enebularw.com and are handled under Law N° 058/2021.
