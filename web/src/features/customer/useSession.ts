import { ApiError, api } from '../../lib/api'
import type { SessionDto } from './chargingTypes'
import { isSettledSession, toSession } from './sessionState'
import { useLiveResource } from './useLiveResource'

export const sessionKey = (id: string) => ['session', id] as const

/**
 * One charging session: GET /charging/sessions/:id is the authority; the
 * `session.updated` events on `session:<id>` carry the whole resource and are
 * taken as they arrive (ordered, see useLiveResource), and when the socket is
 * not open the session is read every 5 s.
 */
export function useSession(id: string) {
  const { query, live, begin, applyResponse } = useLiveResource<SessionDto>({
    queryKey: sessionKey(id),
    fetcher: (signal) => api.get<SessionDto>(`/charging/sessions/${encodeURIComponent(id)}`, { signal }),
    topic: `session:${id}`,
    eventType: 'session.updated',
    accept: (data) => (data as { id?: unknown } | null)?.id === id,
    fromEvent: toSession,
    settled: isSettledSession,
  })
  const notFound = query.error instanceof ApiError && query.error.status === 404
  return { query, live, notFound, begin, applyResponse }
}
