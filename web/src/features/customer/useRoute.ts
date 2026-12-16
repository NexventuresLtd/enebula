import { useEffect, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { OFF_ROUTE_M, alongRoute, distanceM } from './followRoute'
import { fetchRoute, type Route } from './routing'
import type { GeoState } from './useGeolocation'
import type { Coords } from './stationTypes'

/** The station a route is asked for, as the Directions button hands it over. */
export interface RouteTarget {
  id: string
  name: string
  lat: number
  lng: number
}

/** The target in a navigation state, or null when the state is not one (a hand-made state cannot draw anything). */
export function parseRouteTarget(state: unknown): RouteTarget | null {
  const r = (state as { routeTo?: Partial<RouteTarget> } | null | undefined)?.routeTo
  if (!r || typeof r.id !== 'string' || typeof r.name !== 'string' || typeof r.lat !== 'number' || typeof r.lng !== 'number') return null
  if (!Number.isFinite(r.lat) || !Number.isFinite(r.lng) || Math.abs(r.lat) > 90 || Math.abs(r.lng) > 180) return null
  return { id: r.id, name: r.name, lat: r.lat, lng: r.lng }
}

/** What the map page is told to draw: carried in the navigation state, never in the URL. */
export const routeState = (s: Pick<RouteTarget, 'id' | 'name' | 'lat' | 'lng'>): { routeTo: RouteTarget } => ({
  routeTo: { id: s.id, name: s.name, lat: s.lat, lng: s.lng },
})

export type RouteStatus = 'locating' | 'no-location' | 'loading' | 'error' | 'ready'

export interface RouteResult {
  status: RouteStatus
  route?: Route
  retry: () => void
}

/** At least this long between two redraws: the public routing service is shared and limited. */
export const MIN_REROUTE_MS = 10_000
/** The driver must also have moved this far since the route was last asked for. */
const MIN_MOVE_M = 30

/**
 * The route from the person's position to `target`. Waits for the position
 * (`geoState`) and asks the routing service from there. `from` may move: the
 * route is asked again only when the person has left the line, and the line
 * already drawn stays until the new one arrives. With no target nothing is asked.
 */
export function useRoute(target: RouteTarget | null, from: Coords | undefined, geoState: GeoState, retryLocation: () => void): RouteResult {
  const id = target?.id
  // Where the route was last asked from, and the last route that answered.
  const [asked, setAsked] = useState<{ id: string; at: Coords } | null>(null)
  const [held, setHeld] = useState<{ id: string; route: Route } | null>(null)
  if (!id && (asked || held)) {
    setAsked(null)
    setHeld(null)
  }
  if (id && from && asked?.id !== id) setAsked({ id, at: from })
  const at = asked && asked.id === id ? asked.at : from

  const q = useQuery({
    // A position rounded to ~10 m: a re-fix of the same spot does not ask again.
    queryKey: ['route', id, at ? [at.lat.toFixed(4), at.lng.toFixed(4)] : null],
    enabled: !!target && !!at,
    queryFn: ({ signal }) => fetchRoute(at!, target!, signal),
    staleTime: 5 * 60_000,
    retry: false,
    refetchOnWindowFocus: false,
  })
  if (id && q.data && (held?.id !== id || held.route !== q.data)) setHeld({ id, route: q.data })
  const route = held && held.id === id ? held.route : undefined

  const lastRedraw = useRef(0)
  useEffect(() => {
    if (!id || !from || !at || !route) return
    if (alongRoute(from, route.points).offM <= OFF_ROUTE_M || distanceM(from, at) <= MIN_MOVE_M) return
    const timer = setTimeout(
      () => {
        lastRedraw.current = Date.now()
        setAsked({ id, at: from })
      },
      Math.max(0, lastRedraw.current + MIN_REROUTE_MS - Date.now()),
    )
    return () => clearTimeout(timer)
  }, [id, from, at, route])

  if (route) return { status: 'ready', route, retry: () => void q.refetch() }
  if (!from) {
    return { status: geoState === 'idle' || geoState === 'prompt' ? 'locating' : 'no-location', retry: retryLocation }
  }
  if (q.isError) return { status: 'error', retry: () => void q.refetch() }
  return { status: 'loading', retry: () => void q.refetch() }
}
