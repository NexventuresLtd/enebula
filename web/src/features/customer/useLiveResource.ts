import { useEffect, useRef, useState } from 'react'
import { useQuery, useQueryClient, type QueryKey } from '@tanstack/react-query'
import { connectWs } from '../../lib/ws'
import { acceptSeq } from './liveStatus'

/** Polling while the socket is not open: every 5 s, only while the page is visible (R85). */
export const FALLBACK_POLL_MS = 5_000
/** A safety net while the socket IS open, in case the server goes quiet without closing. */
export const OPEN_POLL_MS = 30_000

export type LiveState = 'connecting' | 'open' | 'reconnecting' | 'closed'

export interface LiveResourceOptions<T> {
  queryKey: QueryKey
  /** GET of the REST resource: the authority, asked again after every (re)connect. */
  fetcher: (signal: AbortSignal) => Promise<T>
  /** The WebSocket topic: `session:<id>`, `user:<id>`, `station:<id>`. */
  topic: string
  /** The event type that concerns this resource: `session.updated`, `payment.updated`. */
  eventType: string
  /** Is this event about this resource? (A `user:<id>` topic carries every payment of the user.) */
  accept: (data: unknown) => boolean
  /**
   * The event's data IS the resource (a session): take it. Absent, an event only
   * makes the REST resource be fetched again, so the screen never shows a result
   * it did not read from the API (a payment).
   */
  fromEvent?: (data: unknown) => T | null
  /** The resource will not change any more: stop listening and polling. */
  settled?: (data: T | undefined) => boolean
  /** Overrides the poll interval while the socket is not open: ms, or false to stop polling for now. */
  pollMs?: (data: T | undefined) => number | false | undefined
  enabled?: boolean
}

/**
 * A REST resource kept live: a WebSocket subscription pushes changes, and when
 * the socket is not open the resource is polled every 5 s while the page is
 * visible (React Query pauses interval refetches in a hidden tab).
 *
 * - An event whose `seq` is not above the last one on this connection is dropped;
 *   the sequence starts over on every (re)connect (`liveStatus.acceptSeq`).
 * - On every (re)connect the REST resource is fetched again (after the
 *   subscription, replacing a fetch already on its way), so anything missed
 *   while offline is reconciled.
 * - A response never overwrites an event received after its request started
 *   (the same ordered-live pattern as the station screen).
 */
export function useLiveResource<T>(opts: LiveResourceOptions<T>) {
  const { queryKey, topic, eventType, enabled = true } = opts
  const qc = useQueryClient()
  const [live, setLive] = useState<LiveState>('connecting')
  const order = useRef(0)
  const latestEvent = useRef<{ order: number; data: T } | null>(null)
  // Callbacks change every render; the socket effect must not restart for that.
  const cb = useRef(opts)
  useEffect(() => {
    cb.current = opts
  })

  const query = useQuery({
    queryKey,
    enabled,
    // The API is the authority: whatever was cached (the answer to the POST that
    // created it) is shown first, and read again as soon as the screen opens.
    staleTime: 0,
    queryFn: async ({ signal }) => {
      const startedAt = ++order.current
      const fresh = await cb.current.fetcher(signal)
      const event = latestEvent.current
      return event && event.order > startedAt ? event.data : fresh
    },
    refetchInterval: (q) => {
      if (cb.current.settled?.(q.state.data)) return false
      if (live === 'open') return OPEN_POLL_MS
      const custom = cb.current.pollMs?.(q.state.data)
      return custom === undefined ? FALLBACK_POLL_MS : custom
    },
    refetchIntervalInBackground: false,
  })

  const done = opts.settled?.(query.data) === true
  const keyJson = JSON.stringify(queryKey)

  useEffect(() => {
    if (!enabled || done) return
    latestEvent.current = null
    let lastSeq: number | null = null
    const key = JSON.parse(keyJson) as QueryKey
    const conn = connectWs<unknown>(
      topic,
      (event) => {
        if (!acceptSeq(event.seq, lastSeq)) return
        lastSeq = event.seq
        if (event.type !== eventType || !cb.current.accept(event.data)) return
        const next = cb.current.fromEvent?.(event.data)
        if (next) {
          latestEvent.current = { order: ++order.current, data: next }
          qc.setQueryData<T>(key, next)
        } else if (!cb.current.fromEvent) {
          void qc.invalidateQueries({ queryKey: key, exact: true })
        }
      },
      {
        onStatus: setLive,
        // Every open (first or re-connect): the sequence starts over and the resource is read again, after the subscription.
        onOpen: () => {
          lastSeq = null
          void qc.cancelQueries({ queryKey: key, exact: true }).then(() => qc.refetchQueries({ queryKey: key, exact: true }))
        },
      },
    )
    return () => conn.close()
  }, [enabled, done, topic, eventType, keyJson, qc])

  /** Marks the start of a request of our own (a stop); pass the mark to `applyResponse` with its answer. */
  const begin = () => ++order.current
  /** Stores an answer unless an event arrived after the request began (the event is newer). */
  const applyResponse = (startedAt: number, data: T) => {
    const event = latestEvent.current
    if (event && event.order > startedAt) return
    qc.setQueryData<T>(queryKey, data)
  }

  return { query, live, begin, applyResponse }
}
