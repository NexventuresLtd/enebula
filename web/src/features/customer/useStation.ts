import { useEffect, useRef } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '../../lib/api'
import { connectWs } from '../../lib/ws'
import { acceptSeq, reapplyLive, rememberLive, type LiveMap } from './liveStatus'
import { applyConnectorStatus, normalizeStation } from './stationFormat'
import { POLL_MS } from './useStations'
import type { ConnectorStatusEvent, StationDto } from './stationTypes'

export const stationKey = (id: string) => ['station', id] as const

/**
 * One station, kept live two ways: React Query polls every 30 s (the
 * fallback, and the only way for a visitor who is not signed in), and a
 * WebSocket subscription to `station:<id>` patches a connector's status the
 * moment the server announces it (`connector.status`).
 *
 * Order matters: a response can be older than an event that arrived while it
 * was in flight (a slow poll, or the snapshot asked for right after
 * subscribing). So the last event per connector is remembered with its
 * receive order, and every response has the events received after its request
 * started laid back over it. Within one connection an event whose `seq` is not
 * above the last one is dropped; the sequence starts over when the socket
 * (re)opens, and then the station is fetched again, so an event missed while
 * offline is reconciled by a snapshot requested after the subscription.
 * The socket closes when the page does. `enabled=false` fetches and subscribes
 * to nothing (a page that only sometimes needs the station).
 */
export function useStation(id: string, enabled = true) {
  const qc = useQueryClient()
  /** One counter for fetch starts and accepted events (see liveStatus.ts). */
  const order = useRef(0)
  const live = useRef<LiveMap>(new Map())

  const query = useQuery({
    queryKey: stationKey(id),
    enabled,
    queryFn: async ({ signal }) => {
      const startedAt = ++order.current
      const fresh = normalizeStation(await api.get<StationDto>(`/stations/${encodeURIComponent(id)}`, { signal }))
      return reapplyLive(fresh, live.current, startedAt)
    },
    refetchInterval: POLL_MS,
  })

  const refetch = useRef(query.refetch)
  useEffect(() => {
    refetch.current = query.refetch
  })

  useEffect(() => {
    if (!enabled) return
    const liveMap = live.current
    liveMap.clear()
    let lastSeq: number | null = null
    const key = stationKey(id)

    const conn = connectWs<ConnectorStatusEvent>(
      `station:${id}`,
      (event) => {
        if (!acceptSeq(event.seq, lastSeq)) return
        lastSeq = event.seq
        if (event.type !== 'connector.status' || !event.data || typeof event.data.connector_id !== 'string') return
        const { connector_id, status } = event.data
        rememberLive(liveMap, qc.getQueryData<StationDto>(key), connector_id, status, ++order.current)
        qc.setQueryData<StationDto>(key, (prev) => (prev ? applyConnectorStatus(prev, connector_id, status) : prev))
      },
      {
        // onOpen runs on the first open and on every reconnect: a new connection has a new
        // sequence, and the snapshot is asked for AFTER the subscription, replacing any fetch
        // that was already on its way (its answer may predate the subscription).
        onOpen: () => {
          lastSeq = null
          void qc.cancelQueries({ queryKey: key, exact: true }).then(() => refetch.current())
        },
      },
    )
    return () => {
      conn.close()
      liveMap.clear()
    }
  }, [id, qc, enabled])

  return query
}
