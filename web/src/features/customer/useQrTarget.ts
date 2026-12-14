import { useQuery } from '@tanstack/react-query'
import { api } from '../../lib/api'
import type { QrTargetDto } from './chargingTypes'
import { normalizeStation } from './stationFormat'

export const qrKey = (token: string) => ['qr', token] as const

/** GET /qr/:token (public): what a sticker points at, with its station's live statuses made safe to show. */
export function useQrTarget(token: string, enabled = true) {
  return useQuery({
    queryKey: qrKey(token),
    enabled: enabled && token !== '',
    queryFn: async ({ signal }): Promise<QrTargetDto> => {
      const raw = await api.get<QrTargetDto>(`/qr/${encodeURIComponent(token)}`, { signal })
      const station = normalizeStation(raw.station)
      if (raw.kind === 'connector') {
        const connector = station.connectors.find((c) => c.id === raw.connector.id) ?? normalizeStation({ ...station, connectors: [raw.connector] }).connectors[0]!
        return { kind: 'connector', connector, station }
      }
      return { kind: 'station', station }
    },
  })
}
