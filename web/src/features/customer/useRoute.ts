import { useQuery } from '@tanstack/react-query'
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

/**
 * The route from the person's position to `target`. Waits for the position
 * (`geoState`), asks the routing service once for the pair, and keeps the answer
 * for five minutes. With no target nothing is asked.
 */
export function useRoute(target: RouteTarget | null, from: Coords | undefined, geoState: GeoState, retryLocation: () => void): RouteResult {
  const q = useQuery({
    // A position rounded to ~10 m: a re-fix of the same spot does not ask again.
    queryKey: ['route', target?.id, from ? [from.lat.toFixed(4), from.lng.toFixed(4)] : null],
    enabled: !!target && !!from,
    queryFn: ({ signal }) => fetchRoute(from!, target!, signal),
    staleTime: 5 * 60_000,
    retry: false,
    refetchOnWindowFocus: false,
  })
  if (!from) {
    return { status: geoState === 'idle' || geoState === 'prompt' ? 'locating' : 'no-location', retry: retryLocation }
  }
  if (q.isError) return { status: 'error', retry: () => void q.refetch() }
  if (q.data) return { status: 'ready', route: q.data, retry: () => void q.refetch() }
  return { status: 'loading', retry: () => void q.refetch() }
}
