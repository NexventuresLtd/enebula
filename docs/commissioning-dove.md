# Commissioning the Dove Hotel chargers

Last updated: 2026-12-15.

Read this before connecting the real chargers at Dove Hotel Kigali. It says what must be checked on the hardware and
how.

**Nothing here has been verified on real charger hardware.** Until now the platform has only been run against the
built-in simulator (`ocpp-sim`), which behaves the way the OCPP 1.6 specification says a charger should. Real units,
and the WiFi module that would connect them, may behave differently. Every item below starts as **not verified on
hardware**. Fill in the Result column on site, with the date and who did it.

The two chargers in the seed (`DOVE-01`, `DOVE-02`) are marked as simulated. Before the first real test, an
administrator must replace them with real chargers (or add the real ones), using the identity (Pile Number) printed on
each unit, and give each its own password. See `docs/admin-guide.md`.

## Before you go to site

- Send the manufacturer questionnaire in `docs/02-hardware-compatibility-report.md` section 6 and wait for the answers.
  The most important question is whether a unit can be made to start only on a command from the platform
  (no plug-and-charge, no free mode). If it cannot, prepayment cannot be enforced (criterion 5).
- Confirm the real rating of each unit (7 kW or 22 kW) and update the charger record.
- Use the real coordinates of the hotel. The seed uses a placeholder in central Kigali.
- Use a test wallet with real money only after the NexPay live key is enabled; before that, test with the sandbox
  numbers (`docs/01-nexpay-integration-report.md`).
- Bring a calibrated energy meter or a known load to compare readings (criterion 8), a phone with the customer app,
  and the printed QR sticker for each connector.

## The 20 acceptance criteria

All 20 must pass before the chargers are opened to the public. Status of every row today: **not verified on hardware**.

| # | What must be true | Exact test to perform on the Dove chargers | Result |
|---|---|---|---|
| 1 | The charger connects to the platform over `wss` with its own password. | Configure the unit with the platform address, its Pile Number and its password. In the admin charger list, it shows as connected within one minute. | Not verified on hardware |
| 2 | A wrong password, or an unknown identity, is refused. | Change one character of the password on the unit and reconnect. The unit does not appear as connected, and the platform log shows a refused sign-in. Restore the password. | Not verified on hardware |
| 3 | The unit registers (BootNotification) and keeps in touch (Heartbeat). It shows offline after 90 seconds of silence. | Power on and watch the charger record: last boot and last seen update. Unplug the unit's network for two minutes: it becomes offline after about 90 seconds and connected again when the network returns. | Not verified on hardware |
| 4 | The connector status on the map matches the unit. | Walk through: nothing plugged (Available), cable plugged in (Preparing), charging, cable unplugged (Finishing, then Available). Compare the app and the unit at each step. | Not verified on hardware |
| 5 | **Plugging in does not deliver power without a payment.** This is the most important check. | With a car plugged in and no session started in the app, wait five minutes. The unit must not start charging. Also try any card or tag on the unit, if it has a reader. | Not verified on hardware |
| 6 | Starting from the app starts charging. | With funds in the wallet, scan the sticker, enter the PIN, start. The unit starts, and the app moves from Starting to Charging only after the unit reports the start. | Not verified on hardware |
| 7 | A start with no car plugged in ends cleanly. | Start a session with nothing plugged in. After the waiting time the session shows as failed, the wallet balance is unchanged and nothing stays held. | Not verified on hardware |
| 8 | The energy reading is right (and in the right unit). | Charge a known load, or use a calibrated meter in line. The energy in the app, the unit's display and the independent meter agree within the meter's accuracy. Note whether the unit reports Wh or kWh. | Not verified on hardware |
| 9 | The customer is billed exactly for the energy, at the tariff. | After a session: cost = energy in kWh x price per kWh, rounded down to the franc. The wallet history shows the same amount and the receipt shows the same figures. | Not verified on hardware |
| 10 | Charging stops by itself when the wallet runs low. | Top up the smallest amount, start, and let it run. The session stops when about 100 RWF is left, and the balance never goes below zero. | Not verified on hardware |
| 11 | The customer can stop from the app. | Press Stop charging. The unit stops, and the session shows Completed only after the unit confirms. | Not verified on hardware |
| 12 | Unplugging the cable ends the session. | Unplug during charging. The session completes with the reason "Cable unplugged" and a receipt is issued. | Not verified on hardware |
| 13 | The time and energy limits stop a session. | Temporarily set a very small limit on the tariff (for example 1 kWh or 5 minutes), charge, and confirm the stop and its reason. Restore the limits. | Not verified on hardware |
| 14 | A short network loss in the middle of a session is handled. | During charging, cut the unit's network for 30 seconds, then restore it. The session continues or settles; the customer is billed once for the energy delivered, never twice. | Not verified on hardware |
| 15 | A power cut or reboot of the unit in the middle of a session is handled. | During charging, switch the unit off and on. Energy never goes down or negative; the session ends with the correct energy and no double billing. If the meter restarts from zero, staff see a meter anomaly. | Not verified on hardware |
| 16 | A platform restart in the middle of a session is handled. | During charging, restart the platform (as in a deploy). The session shows Connection interrupted and resumes at the next meter reading. Nothing is lost or double billed. | Not verified on hardware |
| 17 | A charger fault stops the session safely. | Create a fault the unit can report (for example the emergency stop, if safe to do). The session stops with the reason "Charger fault" and the customer is billed only for energy delivered. | Not verified on hardware |
| 18 | Only one customer can use a connector at a time. | Start a session in the app and double-tap Start: one session only. Try to start a second customer on the same connector: it is refused. | Not verified on hardware |
| 19 | The receipt is correct. | Open the receipt and its PDF: number, station, connector, times, energy, price, total, and the VAT line only if the business is VAT-registered. The phone number is masked. | Not verified on hardware |
| 20 | The unit keeps working behind the real proxy over a long idle time, and next to the manufacturer's own app. | With the production nginx, leave the unit connected and idle for two hours: it stays connected. Then check whether the manufacturer's app and the platform can work at the same time, or one blocks the other. | Not verified on hardware |

## Open items from the hardware report

These are questions the hardware report (`docs/02-hardware-compatibility-report.md`, sections 5 and 6) could not
answer without the manufacturer or the real units. All are open.

- Whether the module can send HTTP Basic credentials, and use `wss`; which security profile it supports (criteria 1, 2).
- Whether the Pile Number can be the last part of the address, and which characters it allows.
- The exact messages the module supports and how it numbers connectors; whether it asks for `connectorId` on a remote start.
- Whether the unit can require a remote authorisation (criteria 5, 6).
- Which energy measure it sends, the unit (Wh or kWh), the interval, and whether it sends the final reading when it
  stops (criteria 8, 9).
- Whether its energy meter is certified for billing in Rwanda (the regulator requires certified class 1 meters;
  see `docs/03-rwanda-regulatory-report.md`). If it is not, a separate certified meter may be required.
- What the unit does when the connection drops: keep charging, stop, or queue messages (criteria 14, 15).
- Whether the WiFi module fits these exact units and the units' firmware is recent enough.
- WiFi bands, DHCP or fixed address, and the outbound ports needed.

## What to do if a criterion fails

Do not open the charger to customers. Note exactly what happened (time, screenshots, the platform's log lines for
that charger), stop the session if one is running, and tell the platform maintainer. For criterion 5, do not
continue until the manufacturer has confirmed a configuration that requires a remote start.
