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
- [ ] Fonts: Outfit (`font-display`) for headings and big figures, Inter for the rest, `font-variant-numeric:
      tabular-nums` on every money/energy/time figure (4 of 4 pages do this).
- [ ] **Look (owner's second instruction of 2026-12-15, level 1; it replaces the glass
      cards of the first).** White rounded sheets on a mint ground (`Backdrop`, parent
      `isolate`). Staff screens: one white frame holding the menu and a grey `bg-canvas`
      page. Content sits on flat white `Card`s and on pastel tiles (`tint`: mint, butter,
      lilac, sky, blush) with navy text. One dark `brand-panel` per screen holds its main
      figure or action; on sign-in and legal pages it is the hero. `glass` only for the
      floating top bar. Dialogs and menus are opaque white.
- [ ] **Page width (owner's rule): content is `page-width`, 11/12 of the screen and
      centred, on every page.** No `max-w-*` around a page; use columns. Only a text or a
      form inside it may be narrower.
- [ ] **Cards are not all the same size.** A screen has one leading block and smaller ones
      beside it; rows of a grid end level.
- [ ] Colour roles: green = brand, actions, "available", real figures; azure
      (`azure-600`) = second accent and the simulated series in charts; amber and
      red only for warnings and faults; navy for headings. Tile colours carry no meaning.
      Muted text is `text-slate-600` or darker, `text-slate-700` on a tile or the ground.
- [ ] Scroll: blocks below the fold come in with `Reveal`; the cable behind the page fills
      with green (`--scroll`, set by `useScroll`); the staff top bar turns to glass;
      `ScrollTop` shows how far down the page is; legal pages mark the current section.
      Figures count up (`CountUp`; screen readers only get the real value), rings, bars
      and `Sparkline`s draw when they come on screen. Nothing is hidden without motion:
      `still()` shows everything at once.
- [ ] Motion explains or welcomes, once: pages `animate-rise` (the shell does it),
      lists and tile grids `stagger`, menus and dialogs `animate-pop`, the drawer
      `animate-drawer`. Only live things loop: `LiveDot`, `Cable` while the server
      says charging, the scanner line. Everything stops under
      `prefers-reduced-motion`; nothing on a Leaflet map is animated.
- [ ] Icons: `lucide-react` only, always `aria-hidden` beside words. Import from
      `lucide-react` in the screen that uses the icon (it ships in that chunk).
      `IconTile` for an icon on a soft tile, `StatTile` for a dashboard figure,
      `Gauge`, `TickRing`, `RingStack` (shares) and `Donut` (what a total is made of), always
      beside the same figures as text. `ArrowLink` opens a tile's page, `Avatar` stands for
      a person, `Banner` is a message with something to do about it.
- [ ] Charts: one measure and one axis at a time; colours `#00a735` (real) and
      `#2a6fc9` (simulated) in that order, validated together; legend for two
      series, tooltip, and a table view. Revenue the role may not see is not
      offered, never drawn as 0.
- [ ] Spacing on the 4 px Tailwind scale. Legacy values map as: card padding
      14–20 px → `p-4`/`p-5`; gaps 6–10 px → `gap-2`/`gap-3`; section header
      margin 22/10 px → `mt-6 mb-3`.
- [ ] Radius: cards, tiles and panels `rounded-tile` (1.75rem), blocks inside them
      `rounded-3xl`, inputs `rounded-2xl`, buttons, badges and menu items `rounded-full`.
- [ ] Card surface: the shared `Card` component (`lift` when the card is a tile or
      a link), never a hand-written white box.

## Typography roles

- [ ] **Section header**: `SectionHeader`, `text-xl font-semibold` in Outfit, sentence
      case, with an optional count and something on its right. A real heading (`h2`).
- [ ] **KPI / big figure** (4 of 4): label (sm, muted) above a large
      tabular number in Outfit, unit in smaller muted text after it ("RWF", "kWh").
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
- [ ] PIN entry (Task 23): one `SecretInput kind="pin"` inside a `Field`
      (`PinField`): digits only, 4 at most, `inputmode="numeric"`,
      `autocomplete="off"`, show/hide button as above. The PIN lives only in
      component state: never in the address, storage or a log. (The legacy
      four boxes were dropped: one field keeps the one show/hide pattern.)
- [ ] Every password or PIN field has a show/hide button inside it:
      `components/SecretInput` (`kind="password"` or `"pin"`, used inside a
      `Field`). A real `<button type="button">` (never submits, one Tab stop, no
      trap). One convention for the show/hide toggle: the accessible name flips
      with the state ("Show password" / "Hide password", "Show PIN" / "Hide
      PIN"; the secret is never in the name) and the button has **no
      `aria-pressed`**. 44 px wide inside a field at least 44 px tall, visible
      focus ring. The field is masked again when its form is submitted or reset
      and when it unmounts. The input is `spellcheck="false"`,
      `autocapitalize="off"`, `autocorrect="off"` (the caller's `autoComplete`
      wins), a PIN asks for `inputmode="numeric"`, and Edge's own reveal/clear
      icons are hidden so they never sit under the eye. A four-box PIN uses one
      button with this same pattern for the whole group. No raw
      `type="password"` input outside `SecretInput` (a test fails if one
      appears).

## Key labels and messages (reuse these words)

- Buttons: "Continue", "Sign in", "Sign out", "Top up", "Pay", "Start
  charging", "Stop charging", "Charge again", "Try again", "Refresh", "Cancel",
  "Back".
- Status: Available / In use / Fault / Offline / Charging (guest `chargerBadge`);
  Task 22 adds Preparing, Finishing, Reserved, Unavailable and Live status
  unverified (see the status pill below).
- Stop reasons: Stopped by you / Wallet ran low / Cable unplugged / Charger
  fault / Charger offline / Could not start (guest `stopLabel`).
- Errors: "Enter your mobile number.", "Enter email and password.", "Could not
  reach the server.", "Something went wrong."
- Empty: "No sessions yet.", "No active charging sessions right now".
- Freshness: "Updated HH:MM:SS" in the dashboard header (3 of 4) — admin/partner
  pages show it next to a manual **Refresh** button.

## Layout and button placement

- [ ] Customer: 11/12 wide; from `xl` two columns (`Split`: the task beside a dark panel,
      or the wallet beside its activity), one column on a phone. The tabs are a floating
      navy dock on a phone and sit in the top bar from `xl`.
- [ ] Admin/partner: the menu folds to icons (saved on the device, `ebc.nav.slim`); the top
      bar has `QuickFind` (Ctrl+K: pages, and customers for roles that may read them; the
      words never go in the address). Things people pick from (stations, chargers,
      organizations, tariffs) are card grids; long records (sessions, customers, audit log)
      are a `DataTable`, whose rows become cards on a phone. Filters sit in `Filters`.
      Numeric columns right aligned with tabular figures.
- [ ] Sign-in: one sheet, the form left and a dark panel with three tinted points right;
      the form alone on a phone. Legal links under the form.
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

## Patterns added by Task 22 (customer map and station detail)

Tasks 23 and later reuse these instead of inventing their own. No new colour,
spacing or radius tokens were introduced; everything below uses the tokens above.

### Station card (`features/customer/StationCard`)

- [ ] A `Card`-style article (`rounded-tile p-5`, 4 px scale). The station name is the card's heading **and** a link to
      `/stations/:id`; the status pill sits at the top right.
- [ ] Facts, in this order: distance ("1.2 km away", only with a location), "n of
      m available", plug types (`GB/T AC · CCS2`), "Up to 22 kW · 350 RWF/kWh",
      open/closed now + hours, "Operated by …", amenity chips, then the
      Simulated badge and the reservation note.
- [ ] Actions row: **Details** (`outline`, sm), **Directions** (`secondary`, sm,
      external link), **Show on map** (`outline`, sm, when the card sits beside
      a map). Phones also get a plain-text "Open in maps app" `geo:` link.
- [ ] `compact` variant (selected station under the phone map) drops hours,
      amenities, operator and the reservation note.
- [ ] The selected card has `aria-current="true"` and a brand ring.

### Status pill (`features/customer/StatusBadge`)

- [ ] Always an icon **and** a word (never colour alone). Tones: Available
      `success`, In use / Preparing / Finishing `warning`, Reserved `info`,
      Offline / Unavailable / Live status unverified `neutral`, Fault `danger`.
- [ ] Status honesty: only the API status exactly `available` may say
      "Available". An unknown status is "Unavailable". `occupied` and `charging`
      both say "In use" and nothing promises when they free up; a page with an
      in-use connector shows "Availability is not confirmed until the charger
      reports it." A station with `status_verified=false` says "Live status
      unverified". Counts ("n of m") are recomputed from the connectors, never
      read from the API's own `available_connectors`.
- [ ] Live status is ordered: an event is never overwritten by an older response
      (a slow poll, or the snapshot asked for after subscribing), and an event
      whose `seq` is not above the last one on the connection is dropped
      (`liveStatus.ts`, `useStation`). A failed refresh that leaves older data on
      screen says so, politely and without blocking: "Couldn't refresh — showing
      the last known status (updated 12:00)." (`StaleNote`, an always-present
      `aria-live="polite"` region; the time is Kigali time).
- [ ] Map pins follow the same states with a glyph inside the pin; the brand
      green is used for `available` and for nothing else. Clusters are neutral
      navy with the count.

### Bottom sheet (`components/BottomSheet`)

- [ ] A modal that rises from the bottom edge on a phone and is centred from
      `md` up: `role="dialog"`, `aria-modal`, labelled by its title (an `h2`).
      Header: title left, a 44 px close button right. Body scrolls; the primary
      action is pinned in the footer (full width), the secondary below it.
- [ ] Focus moves to the title on open, Tab/Shift+Tab stay inside, Esc, the close
      button and the backdrop close it, focus returns to what opened it, and the
      page behind does not scroll. It rises once (`animate-sheet`).
- [ ] A sheet that edits values is a `<form>` (`onSubmit` prop): fields are a
      draft, applied together with the primary button or Enter; invalid fields
      keep the sheet open with a message on the field.

### Search, filters and location (map screen)

- [ ] The search field is a `type="search"` with a magnifier icon and a
      placeholder; its `<label>` is visually hidden (the one deliberate exception
      to "visible label": the icon and placeholder carry it on a crowded bar).
      Typing is debounced (300 ms) before it reaches the URL and the API.
- [ ] Filters are shareable: they live in the query string under the API's own
      parameter names (`q`, `connector_type`, `min_kw`, `max_price`,
      `available_now`, `radius_km`); values the API would refuse are ignored.
      The person's location is **never** in the URL, storage or a cookie.
- [ ] The filter button shows the count of active filters ("Filters (2)"); the
      result count ("12 stations · Nearest first") is a polite live region;
      **Clear all** resets the filters and the search box.
- [ ] A refused, unavailable or slow location is a non-blocking warning banner
      (`warning` tones, `role="status"`) with a retry button; the screen keeps
      working with the default centre and search.
- [ ] Lists that can grow use "Load more" with "Showing n of total"; loading is
      card-shaped skeletons, an empty list says why and offers Clear all when
      filters are on, a failed load is `ErrorState` with Try again.

### Layout

- [ ] A customer route that needs the whole screen sets `handle: { fullBleed:
      true }` in the route table; `CustomerShell` then drops the page's scroll
      and padding and fits the page between the top bar and the tab bar. The map
      is the only user so far: list as a side panel from `md`, a Map/List toggle
      and a bottom panel on phones.
- [ ] Anything that wraps Leaflet is `isolate` (its panes use z-index up to
      1000) and moves instantly (no decorative animation).
- [ ] Leaflet's own controls follow the app: the zoom buttons are a
      `ZoomControl` with translated titles, the credit prefix has a translated
      tooltip, and the map is keyed by the language (Leaflet reads its options
      once). The OpenStreetMap credit keeps its text and link, and every credit
      link opens with `target="_blank" rel="noopener noreferrer"`.
- [ ] Touch targets: Leaflet draws its zoom buttons 30 px and its credit as 12 px
      text, so `features/customer/map.css` (scoped by `.ebc-map`) makes the zoom
      buttons 44 x 44 and gives each credit link an invisible 44 px hit area
      (a `::before` that grows upward from the link, because the bar sits on the
      map's bottom edge). Measured in a browser: 44 x 44 buttons, 44 px-tall
      credit hit areas. Any other third-party widget gets the same treatment in
      its own scoped stylesheet.
- [ ] A lazy chunk that can fail to load sits in a local error boundary
      (`MapSlot`): the rest of the page keeps working and the slot shows a
      translated message with **Try again**, which imports the chunk again (a
      failed `React.lazy` stays failed, so every attempt is a new lazy component).
- [ ] Pins are stable: one memoised marker per station with a position array that
      changes only when the station moves, so typing, selecting or a refresh with
      the same data does not rebuild markers or collapse an opened cluster.
- [ ] Images from the API go through `lib/safeUrl.safeImageUrl`: absolute
      `https:` URLs or single-slash same-origin paths only.
- [ ] The map has a Map / Satellite switch (`MapLayerSwitch`): two native radio
      buttons styled as a segmented control (arrow keys move between them),
      each segment at least 44 px, top right over the map, above Leaflet's own
      controls. The choice is remembered on the device under `ebc.map.layer`
      (a display preference, written only when the person chooses; default Map).
      One base layer at a time, and its credit replaces the other's in the
      attribution control: OpenStreetMap's "© OpenStreetMap contributors", or on
      satellite "Tiles © Esri — Source: Esri, Maxar, Earthstar Geographics, and
      the GIS User Community" (translated; the provider names are not). The
      attribution control must be added before the base layer or Leaflet never
      removes the old credit. Tile URL and credit are build-time settings
      (`VITE_SATELLITE_TILE_URL`, `VITE_SATELLITE_ATTRIBUTION`, documented in
      `web/.env.example`); an invalid URL falls back to the default.
- [ ] Pins, clusters and the position dot carry a dark halo under their white
      outline so they read on satellite imagery as well as on the pale map (the
      pin's svg is `overflow-visible`, or the halo would be clipped at the crown
      and the tip).
- [ ] When tiles fail to load on the active base layer (three `tileerror`s in one
      layer session) a small polite notice appears over the map
      (`role="status"` live region, translated): "Satellite images could not be
      loaded." with a 44 px **Use the standard map** button, or "Map images could
      not be loaded." on the standard layer. Nothing switches by itself, and
      choosing a layer starts the count again.
- [ ] Links that leave the app (Directions) open in a new tab with
      `rel="noopener noreferrer"`, and their accessible name says "(opens in a
      new tab)". Directions go to Google Maps
      (`https://www.google.com/maps/dir/?api=1&destination=lat,lng`).

### Translations beside the feature

- [ ] Texts used only by one area live in that feature's `locales/{en,rw,fr}.json`
      and are merged into the app's `translation` namespace when the feature's
      first screen loads (`features/customer/i18n.ts`, which also re-exports
      `useTranslation`), so the sign-in and legal bundle does not carry them.
      The same rules apply: identical keys and `{{placeholders}}` in all three
      languages (`locales.parity.test.ts`), no key that collides with the
      app-wide catalogue, rw/fr are drafts for native review.
      The long Terms and Privacy texts follow the same pattern
      (`src/legal/locales`, `src/legal/i18n.ts`): only the legal pages download
      them.

## Patterns added by Task 23 (QR, wallet, top-up, charging, receipt)

- [ ] Money is whole RWF (`formatRwf`, no decimals); energy is kWh to 2
      decimals from Wh with integer steps (`formatKwh`); a big figure is `Kpi`
      (label above, number, unit smaller after it). Times are Kigali time.
- [ ] Money-moving POSTs carry one `Idempotency-Key` per intent (`IntentKey`):
      same key on a retry after no answer or a 5xx, a new one after a 4xx
      answer or when the request changes; one request at a time (`inFlight`).
- [ ] A result is shown only when the API says so: a top-up is "pending" until
      `GET /payments/:id` says `successful` (a `payment.updated` event only
      prompts a re-read); a session is "Completed" only when its `state` is
      `completed`; Stop shows "Stopping..." until then.
- [ ] Live resources use `useLiveResource`: WebSocket with the seq guard, a
      re-read on every (re)connect, a response never overwrites a later event,
      and a 5 s poll (paused in a hidden tab) while the socket is not open.
- [ ] Every API refusal is a translated message by `error.code`
      (`chargingErrorMessage`); `wrong_pin` shows the attempts left and is not a
      session expiry.
- [ ] A pin on the map, and a station card's **Charge here**, open
      `/stations/:id/charge` (R107); station details open only from the explicit
      **Details** button. The card's name is not a link.
- [ ] Files that need the person's token (the receipt PDF) are fetched with
      `api.blob` and saved with `saveBlob`: never a bare link.
- [ ] The live session and receipt screens are lazy chunks.

## Patterns added with the scanner and the staff passwords

- [ ] `/scan` (public): the camera starts on a tap, or at once when the browser
      says it was allowed before; it stops on leaving, on "Close the camera" and
      when the tab is hidden. Frames stay in the page (the privacy text says so).
      Only the token of a `/c/<token>` link is used, on this site; a scanned link
      is never opened. Blocked, missing and busy cameras each have their own
      message, and the code can always be typed.
- [ ] A password the API gives out is shown once in `SecretCard`, kept only in
      component state (`gcTime: 0` on the mutation).
- [ ] From `xl` up the customer tabs sit inside the top bar; below it they are the
      bottom bar.

## Cost of this read

4 project files opened (the legacy pages, scripts sampled with 3 searches),
plus this skill's main file. No theme existed in the legacy pages beyond
per-page `:root` variables; the brand theme is new (owner's constraint).
