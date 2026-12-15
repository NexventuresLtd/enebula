import type { Coords } from './stationTypes'

/**
 * Driving routes for the in-app directions. The route is asked of the public
 * OSRM service (router.project-osrm.org, OpenStreetMap data, CORS enabled), the
 * same data as the map under it. Only two coordinates leave the browser: where
 * the person is now and where the station is. Nothing is stored.
 */
export const ROUTING_ORIGIN = 'https://router.project-osrm.org'

/** A drawn route: the line, how far and how long. */
export interface Route {
  /** The line as [lat, lng] pairs (Leaflet order). */
  points: [number, number][]
  distanceM: number
  durationS: number
}

/** More vertices than any real drive needs; a hostile or broken answer cannot make the map draw millions. */
const MAX_POINTS = 20_000
const TIMEOUT_MS = 15_000

const finite = (n: unknown): n is number => typeof n === 'number' && Number.isFinite(n)

/** The request URL: OSRM takes longitude first. */
export function routeUrl(from: Coords, to: Coords): string {
  const c = (p: Coords) => `${p.lng.toFixed(6)},${p.lat.toFixed(6)}`
  return `${ROUTING_ORIGIN}/route/v1/driving/${c(from)};${c(to)}?overview=full&geometries=geojson&alternatives=false&steps=false`
}

/** The route in an OSRM answer, or null when it is not a usable one. */
export function parseRoute(body: unknown): Route | null {
  if (typeof body !== 'object' || body === null) return null
  const b = body as { code?: unknown; routes?: unknown }
  if (b.code !== 'Ok' || !Array.isArray(b.routes) || b.routes.length === 0) return null
  const r = b.routes[0] as { distance?: unknown; duration?: unknown; geometry?: { coordinates?: unknown } } | null
  const coords = r?.geometry?.coordinates
  if (!r || !finite(r.distance) || !finite(r.duration) || !Array.isArray(coords) || coords.length < 2 || coords.length > MAX_POINTS) return null
  const points: [number, number][] = []
  for (const c of coords) {
    if (!Array.isArray(c) || !finite(c[0]) || !finite(c[1]) || Math.abs(c[1]) > 90 || Math.abs(c[0]) > 180) return null
    points.push([c[1], c[0]])
  }
  return { points, distanceM: r.distance, durationS: r.duration }
}

/** Asks for the route; rejects when the service is unreachable, slow or has none. */
export async function fetchRoute(from: Coords, to: Coords, signal?: AbortSignal): Promise<Route> {
  const timeout = AbortSignal.timeout(TIMEOUT_MS)
  const res = await fetch(routeUrl(from, to), {
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
    credentials: 'omit',
    referrerPolicy: 'no-referrer',
  })
  if (!res.ok) throw new Error(`routing ${res.status}`)
  const route = parseRoute(await res.json())
  if (!route) throw new Error('no route')
  return route
}

/** "12 min", "1 h 5 min": the drive time, rounded up to the minute. */
export function formatDuration(seconds: number): string {
  const min = Math.max(1, Math.ceil(seconds / 60))
  if (min < 60) return `${min} min`
  const h = Math.floor(min / 60)
  const m = min % 60
  return m === 0 ? `${h} h` : `${h} h ${m} min`
}
