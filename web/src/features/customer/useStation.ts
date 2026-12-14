import { useEffect, useRef } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '../../lib/api'
import { connectWs } from '../../lib/ws'
import { applyConnectorStatus, normalizeStation } from './stationFormat'
import { POLL_MS } from './useStations'
import type { ConnectorStatusEvent, StationDto } from './stationTypes'

export const stationKey = (id: string) => ['station', id] as const

/**
 * One station, kept live two ways: React Query polls every 30 s (the
 * fallback, and the only way for a visitor who is not signed in), and a
 * WebSocket subscription to `station:<id>` patches a connector's status the
 * moment the server announces it (`connector.status`). Every (re)connect
 * re-fetches, so an event missed while offline is reconciled. The socket
 * closes when the page does.
 */
export function useStation(id: string) {
  const qc = useQueryClient()
  const query = useQuery({
    queryKey: stationKey(id),
    queryFn: async ({ signal }) => normalizeStation(await api.get<StationDto>(`/stations/${encodeURIComponent(id)}`, { signal })),
    refetchInterval: POLL_MS,
  })

  const refetch = useRef(query.refetch)
  useEffect(() => {
    refetch.current = query.refetch
  })

  useEffect(() => {
    const reconcile = () => void refetch.current({ cancelRefetch: false })
    const conn = connectWs<ConnectorStatusEvent>(
      `station:${id}`,
      (event) => {
        if (event.type !== 'connector.status' || !event.data || typeof event.data.connector_id !== 'string') return
        const { connector_id, status } = event.data
        qc.setQueryData<StationDto>(stationKey(id), (prev) => (prev ? applyConnectorStatus(prev, connector_id, status) : prev))
      },
      { onOpen: reconcile, onReconnect: reconcile },
    )
    return () => conn.close()
  }, [id, qc])

  return query
}
