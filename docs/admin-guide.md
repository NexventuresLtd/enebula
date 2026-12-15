# Running the network: guide for operators and hotel staff

Last updated: 2026-12-15. For Enebula staff (administrators, operations) and hotel partner staff.

Every task below has its page in the admin console or the partner portal; the interface behind it is in
`docs/admin-api.md` and `docs/partner-api.md`. Nothing in this guide has been verified on the real chargers
(`docs/commissioning-dove.md`).

## 1. Sign in as staff

Open the app at `/staff/signin` and use your email and password. The first administrator is created from the
`OPS_ADMIN_EMAIL` and `OPS_ADMIN_PASSWORD` settings when the system starts. What each role may do is in
`docs/security.md`. Hotel managers see customer phone numbers masked.

A new staff account gets a password that is shown once and must be changed at the first sign-in. Change your own
password any time from the account menu, top right. The administrator from the settings above is the exception: its
password is changed in those settings.

### Add and manage users

Super admins and Enebula admins have a **Users** page (permission `orgs:write`) with every staff account: the Enebula
team and the staff of hotels and stations. Customers stay on their own page.

- **Add user**: name, email, role, and the organization for hotel and station staff. The temporary password is shown
  once: hand it over privately.
- **Role**, **Password**, **Suspend** on each card: each needs a reason, kept in the audit log, and signs the person out
  everywhere. You cannot do these to yourself, only a super admin can touch a super admin, and the last active super
  admin cannot be demoted or suspended.
- Click a role at the top to see only the people who have it.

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

- The top bar: type in **Find a page** (or press Ctrl+K) to open a page, or to search for a customer. The button at the
  bottom of the menu folds it to icons.
- Dashboard: revenue, energy, chargers online and the last 14 days. Simulated test activity is shown in blue and never
  counted in the totals.
- Chargers: connected or offline, last seen time, connector status.
- Sessions: anything "interrupted" or "reconciliation pending" needs a look. Interrupted ones normally settle by
  themselves when the charger reports back. If one stays pending, check the charger on site; the held money stays held
  until the session is settled.
- Payments: a top-up still pending is checked again automatically every few minutes; compare with NexPay if a customer
  complains.
- Alerts: the number beside Alerts in the menu is how many are open. Open one to see its session or charger, and
  acknowledge it with a reason when it is dealt with.

## 5. When a customer has a problem

1. Find the customer by phone (permission `customers:read`) and look at their payments, wallet history and sessions.
2. A top-up that was taken but not credited: check the payment status; if the provider confirms it as successful the
   wallet is credited automatically. If not, contact NexPay with the reference.
3. A wrong charge: the wallet ledger shows every movement. Corrections are ledger adjustments by an administrator
   (`wallet:adjust`) and are written to the audit log; always write the reason.
4. A stuck session: open it under Sessions and stop it there (permission `chargers:control`), or stop it on site.
5. A forgotten password: **check who is asking first**, then open the customer and press Reset password with a reason
   (permission `wallet:adjust`). The customer is signed out everywhere; the temporary password is shown to you once and
   must be changed at the next sign-in. Staff accounts are reset under Users (`orgs:write`).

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
