import { CONNECTOR_TYPES, type ConnectorType, type Coords } from './stationTypes'

export const DEFAULT_RADIUS_KM = 25
export const MAX_RADIUS_KM = 200
export const MAX_QUERY_LENGTH = 100
/** The API accepts min_kw up to 99999.99. */
const MAX_MIN_KW = 99_999.99
/** Stations per request ("load more" fetches the next page). The API allows up to 100. */
export const PAGE_SIZE = 50

export interface Filters {
  /** Name or address text. */
  q: string
  connectorType: ConnectorType | null
  minKw: number | null
  /** Whole RWF per kWh. */
  maxPrice: number | null
  availableNow: boolean
  radiusKm: number
}

export const DEFAULT_FILTERS: Filters = { q: '', connectorType: null, minKw: null, maxPrice: null, availableNow: false, radiusKm: DEFAULT_RADIUS_KM }

const DECIMAL = /^\d+(\.\d+)?$/
const INTEGER = /^\d+$/

/**
 * Reads the shareable filters from the URL. Values the API would refuse are
 * ignored, so a hand-edited link never turns into a 400 error.
 */
export function parseFilters(sp: URLSearchParams): Filters {
  const q = (sp.get('q') ?? '').trim().slice(0, MAX_QUERY_LENGTH)

  const type = (sp.get('connector_type') ?? '').trim().toUpperCase()
  const connectorType = (CONNECTOR_TYPES as readonly string[]).includes(type) ? (type as ConnectorType) : null

  const kwRaw = (sp.get('min_kw') ?? '').trim()
  const kw = DECIMAL.test(kwRaw) ? Number(kwRaw) : NaN
  const minKw = Number.isFinite(kw) && kw <= MAX_MIN_KW ? kw : null

  const priceRaw = (sp.get('max_price') ?? '').trim()
  const price = INTEGER.test(priceRaw) ? Number(priceRaw) : NaN
  const maxPrice = Number.isSafeInteger(price) ? price : null

  const now = (sp.get('available_now') ?? '').trim().toLowerCase()
  const availableNow = now === 'true' || now === '1'

  const radiusRaw = (sp.get('radius_km') ?? '').trim()
  const radius = DECIMAL.test(radiusRaw) ? Number(radiusRaw) : NaN
  const radiusKm = Number.isFinite(radius) && radius > 0 ? Math.min(radius, MAX_RADIUS_KM) : DEFAULT_RADIUS_KM

  return { q, connectorType, minKw, maxPrice, availableNow, radiusKm }
}

/** The URL form of the filters: only what differs from the defaults, and never a location. */
export function filtersToSearchParams(f: Filters): URLSearchParams {
  const sp = new URLSearchParams()
  if (f.q.trim()) sp.set('q', f.q.trim().slice(0, MAX_QUERY_LENGTH))
  if (f.connectorType) sp.set('connector_type', f.connectorType)
  if (f.minKw !== null) sp.set('min_kw', String(f.minKw))
  if (f.maxPrice !== null) sp.set('max_price', String(f.maxPrice))
  if (f.availableNow) sp.set('available_now', 'true')
  if (f.radiusKm !== DEFAULT_RADIUS_KM) sp.set('radius_km', String(f.radiusKm))
  return sp
}

/** How many of the sheet's filters are on (the search box is separate). */
export function activeFilterCount(f: Filters): number {
  return [f.connectorType !== null, f.minKw !== null, f.maxPrice !== null, f.availableNow, f.radiusKm !== DEFAULT_RADIUS_KM].filter(Boolean).length
}

/** The location, rounded to about 10 m: precise enough for distance, stable against GPS jitter. */
export function roundCoords(c: Coords): Coords | undefined {
  if (!Number.isFinite(c.lat) || !Number.isFinite(c.lng) || Math.abs(c.lat) > 90 || Math.abs(c.lng) > 180) return undefined
  return { lat: Number(c.lat.toFixed(4)), lng: Number(c.lng.toFixed(4)) }
}

/**
 * The query string for GET /stations. The location (and with it the radius)
 * is sent only when the caller passes coordinates, which it does only when the
 * browser granted permission.
 */
export function stationsQuery(f: Filters, coords: Coords | undefined, page: { limit: number; offset: number }): string {
  const sp = new URLSearchParams()
  const at = coords ? roundCoords(coords) : undefined
  if (at) {
    sp.set('lat', String(at.lat))
    sp.set('lng', String(at.lng))
    sp.set('radius_km', String(f.radiusKm))
  }
  if (f.connectorType) sp.set('connector_type', f.connectorType)
  if (f.minKw !== null) sp.set('min_kw', String(f.minKw))
  if (f.maxPrice !== null) sp.set('max_price', String(f.maxPrice))
  if (f.availableNow) sp.set('available_now', 'true')
  const q = f.q.trim().slice(0, MAX_QUERY_LENGTH)
  if (q) sp.set('q', q)
  sp.set('limit', String(page.limit))
  sp.set('offset', String(page.offset))
  return sp.toString()
}
