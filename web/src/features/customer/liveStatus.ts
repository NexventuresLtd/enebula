import { applyConnectorStatus, normalizeStatus } from './stationFormat'
import type { ConnectorStatus, StationDto } from './stationTypes'

/**
 * Keeps a live (WebSocket) status from being overwritten by an older
 * response. Every fetch start and every accepted event takes the next number
 * from one counter, so "received after the fetch started" is a plain
 * comparison. When a fetch resolves, the events received after it started are
 * laid over its answer: its snapshot may not include them.
 */
export interface LiveEntry {
  status: ConnectorStatus
  /** Receive order: larger is later. */
  order: number
}

/** The last event per connector. */
export type LiveMap = Map<string, LiveEntry>

/** More than a station could ever have; a misbehaving server cannot grow the map past this. */
export const MAX_LIVE_ENTRIES = 500

/**
 * Events carry a `seq` that grows within one connection. An event is taken
 * only when its seq is a finite number above the last one seen on this
 * connection: older and repeated events (reordering, duplicates) are dropped.
 */
export function acceptSeq(seq: unknown, last: number | null): seq is number {
  return typeof seq === 'number' && Number.isFinite(seq) && (last === null || seq > last)
}

/** Remembers a connector's latest live status. An id the station does not have is not kept. */
export function rememberLive(live: LiveMap, station: StationDto | undefined, connectorId: string, status: unknown, order: number): void {
  if (station && !station.connectors.some((c) => c.id === connectorId)) return
  if (!live.has(connectorId) && live.size >= MAX_LIVE_ENTRIES) return
  live.set(connectorId, { status: normalizeStatus(status), order })
}

/** The station with the events received after `fetchStartedAt` laid over it. */
export function reapplyLive(station: StationDto, live: ReadonlyMap<string, LiveEntry>, fetchStartedAt: number): StationDto {
  let out = station
  for (const [connectorId, entry] of live) {
    if (entry.order > fetchStartedAt) out = applyConnectorStatus(out, connectorId, entry.status)
  }
  return out
}
