import { formatRwf, intlLocale } from '../../lib/format'
import {
  CONNECTOR_STATUSES,
  WEEKDAYS,
  type ConnectorDto,
  type ConnectorStatus,
  type Coords,
  type OpeningHoursDto,
  type StationDto,
  type Weekday,
} from './stationTypes'

// ── Status honesty ──────────────────────────────────────────────────────────
//
// "Available" is shown only for the API status exactly `available`. Anything
// the app does not recognise is treated as `unavailable`.

const STATUS_SET: ReadonlySet<string> = new Set(CONNECTOR_STATUSES)

export function normalizeStatus(raw: unknown): ConnectorStatus {
  return typeof raw === 'string' && STATUS_SET.has(raw) ? (raw as ConnectorStatus) : 'unavailable'
}

/** A vehicle is plugged in or charging: shown as "In use", with no end time. */
export function isBusy(status: ConnectorStatus): boolean {
  return status === 'occupied' || status === 'preparing' || status === 'charging' || status === 'finishing'
}

/**
 * A connector the charging flow may offer to start: `available`, or `preparing`
 * (a plug is in but nothing has started; R101). Everything else is shown with
 * its status and no Start button.
 */
export function isStartable(status: ConnectorStatus): boolean {
  return status === 'available' || status === 'preparing'
}

/** The charger's label (R100), or '' when the API did not provide one. */
export function chargerLabel(c: Pick<ConnectorDto, 'charger_label'>): string {
  return typeof c.charger_label === 'string' ? c.charger_label.trim() : ''
}

export function countAvailable(connectors: readonly ConnectorDto[]): number {
  return connectors.filter((c) => c.status === 'available').length
}

/** What one marker or station badge says. `unverified`: the statuses are not live. */
export type StationState = 'available' | 'busy' | 'reserved' | 'offline' | 'faulted' | 'unavailable' | 'unverified'

/**
 * The station-level state from its connectors (never from the API's own
 * count, which could disagree after a live update). A station whose status
 * is not verified is never shown as available.
 */
export function stationState(s: Pick<StationDto, 'connectors' | 'status_verified'>): StationState {
  if (!s.status_verified) return 'unverified'
  const statuses = s.connectors.map((c) => normalizeStatus(c.status))
  if (statuses.includes('available')) return 'available'
  if (statuses.some(isBusy)) return 'busy'
  if (statuses.includes('reserved')) return 'reserved'
  if (statuses.includes('faulted')) return 'faulted'
  if (statuses.length > 0 && statuses.every((x) => x === 'offline')) return 'offline'
  return 'unavailable'
}

/** The station with one connector's status replaced (a `connector.status` event). */
export function applyConnectorStatus(s: StationDto, connectorId: string, status: unknown): StationDto {
  if (!s.connectors.some((c) => c.id === connectorId)) return s
  const connectors = s.connectors.map((c) => (c.id === connectorId ? { ...c, status: normalizeStatus(status) } : c))
  return { ...s, connectors, available_connectors: countAvailable(connectors) }
}

/**
 * Makes an API station safe to render: known statuses only, a verified flag
 * that is true only when the API says so, the available count recomputed from
 * the connectors, and arrays that are always arrays.
 */
export function normalizeStation(raw: StationDto): StationDto {
  const connectors = (raw.connectors ?? []).map((c) => ({ ...c, status: normalizeStatus(c.status), simulated: c.simulated === true }))
  return {
    ...raw,
    connectors,
    amenities: raw.amenities ?? [],
    photos: raw.photos ?? [],
    connector_types: raw.connector_types ?? [],
    opening_hours: raw.opening_hours ?? null,
    is_open_now: raw.is_open_now ?? null,
    status_verified: raw.status_verified === true,
    reservation_available: raw.reservation_available === true,
    available_connectors: countAvailable(connectors),
  }
}

// ── Numbers, distance, price (Intl, active locale) ──────────────────────────

const rwfNumber = (n: number, lng: string) => new Intl.NumberFormat(intlLocale(lng), { maximumFractionDigits: 0 }).format(n)

/** "850 m", "1.2 km", "12 km". Empty when there is no valid distance. */
export function formatDistance(meters: number | undefined, lng: string): string {
  if (meters === undefined || !Number.isFinite(meters) || meters < 0) return ''
  const loc = intlLocale(lng)
  if (meters < 999.5) return `${new Intl.NumberFormat(loc, { maximumFractionDigits: 0 }).format(Math.round(meters))} m`
  const km = meters / 1000
  return `${new Intl.NumberFormat(loc, { maximumFractionDigits: km < 10 ? 1 : 0 }).format(km)} km`
}

/** "7 kW", "7.4 kW" (kW is not an Intl unit, so the symbol is appended). */
export function formatKw(kw: number, lng: string): string {
  return `${new Intl.NumberFormat(intlLocale(lng), { maximumFractionDigits: 1 }).format(kw)} kW`
}

/** "350 RWF/kWh": whole RWF, grouped for the locale. */
export function formatPricePerKwh(price: number, lng: string): string {
  return `${formatRwf(price, lng)}/kWh`
}

/** One price, a "350–400 RWF/kWh" range, or null when no connector has a tariff. */
export function priceSummary(connectors: readonly ConnectorDto[], lng: string): string | null {
  const prices = connectors.map((c) => c.price_per_kwh).filter((p): p is number => typeof p === 'number' && Number.isFinite(p))
  if (prices.length === 0) return null
  const min = Math.min(...prices)
  const max = Math.max(...prices)
  return min === max ? formatPricePerKwh(min, lng) : `${rwfNumber(min, lng)}–${formatPricePerKwh(max, lng)}`
}

/** "12:00": a time of day in Rwanda (Africa/Kigali), 24-hour, for "updated at". */
export function formatClock(ms: number, lng: string): string {
  if (!Number.isFinite(ms)) return ''
  return new Intl.DateTimeFormat(intlLocale(lng), { hour: '2-digit', minute: '2-digit', hourCycle: 'h23', timeZone: 'Africa/Kigali' }).format(new Date(ms))
}

// ── Opening hours ───────────────────────────────────────────────────────────

const SHORT_DAY: Record<string, Weekday> = { Mon: 'mon', Tue: 'tue', Wed: 'wed', Thu: 'thu', Fri: 'fri', Sat: 'sat', Sun: 'sun' }

/** The weekday it is now in Rwanda (Africa/Kigali), which is where hours are read. */
export function todayKey(now: Date): Weekday {
  try {
    const short = new Intl.DateTimeFormat('en-US', { weekday: 'short', timeZone: 'Africa/Kigali' }).format(now)
    const key = SHORT_DAY[short]
    if (key) return key
  } catch {
    // fall through to the fixed offset: Rwanda has no daylight saving (UTC+2)
  }
  const day = new Date(now.getTime() + 2 * 3_600_000).getUTCDay() // 0 = Sunday
  return WEEKDAYS[(day + 6) % 7]!
}

export type OpeningSummary =
  | { kind: 'unknown' }
  | { kind: 'always' }
  | { kind: 'closedToday' }
  | { kind: 'today'; open: string; close: string }

export function openingSummary(hours: OpeningHoursDto | null, now: Date): OpeningSummary {
  if (!hours) return { kind: 'unknown' }
  if (hours['24h']) return { kind: 'always' }
  const today = hours[todayKey(now)]
  if (!today || today === 'closed') return { kind: 'closedToday' }
  return { kind: 'today', open: today.open, close: today.close }
}

// ── Navigation ──────────────────────────────────────────────────────────────

const coord = (n: number) => String(Number(n.toFixed(6)))
const finite = (a: number, b: number) => Number.isFinite(a) && Number.isFinite(b)

/** Google Maps directions to the station (opens the Maps app on a phone). Null for bad coordinates. */
export function directionsUrl(lat: number, lng: number): string | null {
  return finite(lat, lng) ? `https://www.google.com/maps/dir/?api=1&destination=${coord(lat)},${coord(lng)}` : null
}

/** A `geo:` URI for a phone's own maps app (Android). Null for bad coordinates. */
export function geoUri(lat: number, lng: number, name: string): string | null {
  if (!finite(lat, lng)) return null
  const label = encodeURIComponent(name).replace(/\(/g, '%28').replace(/\)/g, '%29')
  return `geo:${coord(lat)},${coord(lng)}?q=${coord(lat)},${coord(lng)}(${label})`
}

/** Great-circle distance in metres. */
export function haversineMeters(a: Coords, b: Coords): number {
  const R = 6_371_000
  const rad = (d: number) => (d * Math.PI) / 180
  const dLat = rad(b.lat - a.lat)
  const dLng = rad(b.lng - a.lng)
  const h = Math.sin(dLat / 2) ** 2 + Math.cos(rad(a.lat)) * Math.cos(rad(b.lat)) * Math.sin(dLng / 2) ** 2
  return 2 * R * Math.asin(Math.min(1, Math.sqrt(h)))
}
