# UI checklist — Enebula Charge web app

Written by Task 21 (web foundation) from a read of the four legacy pages
`legacy/app/static/{guest,hotel,ops,dashboard}.html` (3,459 lines, all read in
the parts that carry markup and styles; the scripts sampled for validation,
error and loading behaviour). Later UI tasks (22–25) build against this list and
the verifier checks pages against it.

The legacy pages are the source of **interaction patterns**, not of visual
values. The brand in the plan's Global Constraints overrides the legacy colours
and fonts (legacy green `#1a7a4a`, system font stack) — the decision is level 1
(the plan/owner's instruction) over level 6 (what the legacy pages count).

## How this was decided

- **Reference** (chosen, level 7): `guest.html` for the customer app (the only
  customer page; mobile-first, newest flow), `ops.html` for admin (most
  complete: login, KPIs, tables, modals, forms), `hotel.html` for partner.
- **Family**: 4 pages, all members (no route table, no shared code — each page
  inlines its own CSS and JS). Nothing is shared by import; every pattern below
  is a *by-copy* pattern counted across the pages and is now extracted once into
  `web/src/components` (the foundation's job).
- **Counts** are "n of 4 pages" unless stated.

## Theme (single source: `web/src/styles/theme.css`)

- [ ] Colours only through theme tokens: brand `--color-brand-600 #00a735`
      (green ramp 50–950 from the Tailwind green scale, 600 replaced by the
      logo green), navy `--color-navy-900 #0b1d3a`, slate neutrals, white
      surfaces, semantic `danger` (red), `warning` (amber), `success` (= brand).
      No literal hex values in components.
- [ ] Font: Inter (`@fontsource-variable/inter`), `font-variant-numeric:
      tabular-nums` on every money/energy/time figure (4 of 4 pages do this).
- [ ] No gradients, no decorative animation (legacy `section` slide-in and
      pulse dots are dropped). Spinners/skeletons are allowed as state signals;
      respect `prefers-reduced-motion`.
- [ ] Spacing on the 4 px Tailwind scale. Legacy values map as: card padding
      14–20 px → `p-4`/`p-5`; gaps 6–10 px → `gap-2`/`gap-3`; section header
      margin 22/10 px → `mt-6 mb-3`.
- [ ] Radius: cards and dialogs `rounded-xl` (legacy 10–14 px, 4 of 4),
      inputs and buttons `rounded-lg` (legacy 7–10 px, 4 of 4), badges/pills
      `rounded-full` (4 of 4).
- [ ] Card surface: white, 1 px slate border or `shadow-sm` (legacy
      `0 1px 2px rgba(0,0,0,.05), 0 0 0 1px rgba(0,0,0,.04)`, 4 of 4) — use the
      shared `Card` component.

## Typography roles

- [ ] **Section header** (4 of 4): small uppercase label, `text-xs font-semibold
      uppercase tracking-wider text-slate-500`, optional count to its right in
      normal case. Rendered as a real heading (`h2`) — legacy used `div`.
- [ ] **KPI / big figure** (4 of 4): label (uppercase, xs, muted) above a large
      bold tabular number, unit in smaller muted text after it ("RWF", "kWh").
- [ ] **Key/value row** (4 of 4): muted key left, semibold value right, baseline
      aligned.
- [ ] Page title is an `h1` (legacy had none; the logo stood in) — one per page.

## Shared components (all from `web/src/components`)

| Role | Component | Legacy evidence |
|---|---|---|
| Buttons | `Button` variants `primary` (brand), `secondary` (brand-50 bg, brand text), `danger` (red), `ghost` (link-like) | `.btn-g/.btn-s/.btn-d/.btn-gh` guest; `.btn-login`, `.btn-submit-prop` ops/hotel |
| Status pill | `Badge` tones `success`, `brand` (solid, "charging"), `warning`, `danger`, `neutral` | `.badge .b-ok/.b-chg/.b-bad/.b-off` 4 of 4 |
| Surface | `Card` | `.card`, `.sum-card`, `.kpi`, `.prop-card` 4 of 4 |
| Form field | `Field` (label + control + hint + error) and `PhoneInput` (+250 default) | `.field`/`.login-field`/`.ff` 4 of 4 |
| Loading | `Skeleton` (lists/tables/cards); `Spinner` only inside a button or a full-screen boot | "Loading…" text in 4 of 4; guest `.spin` |
| Empty | `EmptyState` (title + optional hint + optional action) | "No sessions yet." 3 of 4; "No active charging sessions right now" ops |
| Error | `ErrorState` with a **Retry** button for failed loads; inline `role="alert"` text for form errors | `.err` / `.err-banner` / `.alert` 4 of 4; guest "Try again" |
| Notice | `Toast` (aria-live) for success/async results | ops `.modal-ok` inline success line |
| Confirm | `ConfirmDialog` (modal, focus-trapped, Esc closes) | ops `.modal` overlay; `alert()` in ops replaced |

## Forms, validation and errors

- [ ] Every input has a visible `<label for>` (4 of 4) — optional fields say
      "(optional)" in muted text (guest `label .opt`). Required fields are
      validated on submit, not marked with `*` (ops used `*`; guest/hotel did
      not — 3 of 4 pages' wording wins).
- [ ] Validation runs on submit; the first error is shown inline under the form
      in a red alert (`role="alert"`) — 4 of 4 used one error line per form.
      Field-specific messages go on the field (`aria-invalid`,
      `aria-describedby`).
- [ ] Submit button: disabled while the request is in flight and its label
      changes to the progressive verb ("Signing in…", "Requesting…",
      "Starting…", "Stopping…", "Looking up…", "Applying…") — 4 of 4.
      Disabled look = reduced opacity, default cursor.
- [ ] Enter submits (forms are real `<form>` elements; legacy wired keydown on
      the password field, 2 of 4).
- [ ] Server errors: show the API's `error.message` (envelope
      `{"error":{"code","message","request_id"}}`), mapped to a translated
      string by `error.code` when one exists; network failure → "Could not reach
      the server." (hotel/ops wording).
- [ ] 401 `unauthorized`/`token_expired` → silent refresh once, then sign-out to
      the sign-in page (legacy: `signOut()` on 401 in 3 of 4). Domain 401s
      (`wrong_pin`, `otp_invalid`) are shown inline, never sign the user out.
- [ ] Phone numbers: one `PhoneInput`, `type="tel"`, `inputmode="tel"`,
      `autocomplete="tel"`, default `+250`, placeholder "078 812 3456"
      (guest: "e.g. 0788 123 456"); normalisation happens server-side.
- [ ] Money inputs: `inputmode="numeric"`, whole RWF, minimum comes from server
      config (legacy hardcoded 5000 — not allowed here).
- [ ] PIN entry: 4 separate digit boxes, auto-advance, backspace moves back,
      `type="password"`, `inputmode="numeric"` (guest). Later task builds it.

## Key labels and messages (reuse these words)

- Buttons: "Continue", "Sign in", "Sign out", "Top up", "Pay", "Start
  charging", "Stop charging", "Charge again", "Try again", "Refresh", "Cancel",
  "Back".
- Status: Available / In use / Fault / Offline / Charging (guest `chargerBadge`).
- Stop reasons: Stopped by you / Wallet ran low / Cable unplugged / Charger
  fault / Charger offline / Could not start (guest `stopLabel`).
- Errors: "Enter your mobile number.", "Enter email and password.", "Could not
  reach the server.", "Something went wrong."
- Empty: "No sessions yet.", "No active charging sessions right now".
- Freshness: "Updated HH:MM:SS" in the dashboard header (3 of 4) — admin/partner
  pages show it next to a manual **Refresh** button.

## Layout and button placement

- [ ] Customer: single column, max width ~420 px (legacy 400), primary action
      full-width at the bottom of the card, secondary below it, ghost "Back"
      last (guest, every screen). Bottom tab bar replaces legacy page stacking.
- [ ] Admin/partner: content max width ~1280/1100 px, page padding 20 px,
      KPI grid 5→3→2 columns (ops) / 3→2 (hotel), tables in a card with
      horizontal scroll, header row uppercase muted, numeric columns right
      aligned with tabular figures, totals in a muted footer row.
- [ ] Sign-in: centered card, max width ~380 px, logo + one-line subtitle,
      fields, inline error, full-width primary button (hotel, ops). Legal links
      (Terms, Privacy) under the card — new requirement.
- [ ] Dialog: header with title left and close button right (ops), sections
      separated by small uppercase sub-headers, primary action full-width at the
      bottom. Close via Esc, overlay click and the close button.

## States

- [ ] Loading: skeleton in the shape of the content; never an empty screen.
- [ ] Empty: `EmptyState` inside the same card the data would fill.
- [ ] Failed load: `ErrorState` with Retry, inside the card; the page frame and
      navigation stay usable.
- [ ] Live data (session, dashboards): WebSocket via `connectWs` with re-fetch
      on reconnect; legacy polled every 3 s / 30 s.

## Accessibility (project requirement: keyboard + screen reader basics)

- [ ] Visible focus ring on every interactive element (`focus-visible:ring-2
      ring-brand-600 ring-offset-2`). Legacy removed outlines (4 of 4) — not
      copied.
- [ ] Clickable things are `<button>`/`<a>`, never `div` (legacy period tabs and
      channel toggles were `div` — not copied).
- [ ] Toasts in an `aria-live="polite"` region; errors `role="alert"`.
- [ ] Dialogs: `role="dialog"`/`alertdialog`, `aria-modal`, labelled by the
      title, focus moved in and restored on close.
- [ ] Every string through i18next (en/rw/fr).

## Cost of this read

4 project files opened (the legacy pages, scripts sampled with 3 searches),
plus this skill's main file. No theme existed in the legacy pages beyond
per-page `:root` variables; the brand theme is new (owner's constraint).
