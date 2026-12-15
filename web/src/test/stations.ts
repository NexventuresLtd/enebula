import type { ConnectorDto, StationDto } from '../features/customer/stationTypes'

let n = 0
const uuid = (prefix: string) => `0193f5f2-${prefix}-7000-8000-${String(++n).padStart(12, '0')}`

export function makeConnector(over: Partial<ConnectorDto> = {}): ConnectorDto {
  return { id: uuid('c000'), number: 1, type: 'CCS2', max_power_kw: 22, status: 'available', price_per_kwh: 350, simulated: false, ...over }
}

/** A station as GET /stations returns it. `connectors` defaults to one available CCS2 plug. */
export function makeStation(over: Partial<StationDto> = {}): StationDto {
  const connectors = over.connectors ?? [makeConnector()]
  return {
    id: uuid('5000'),
    name: 'Dove Hotel Kigali',
    address: 'KG 7 Ave, Kigali',
    lat: -1.9441,
    lng: 30.0619,
    operator: 'Dove Hotel',
    opening_hours: { '24h': true },
    is_open_now: true,
    amenities: ['wifi', 'restaurant'],
    photos: [],
    available_connectors: connectors.filter((c) => c.status === 'available').length,
    max_power_kw: Math.max(0, ...connectors.map((c) => c.max_power_kw)),
    connector_types: [...new Set(connectors.map((c) => c.type))],
    reservation_available: false,
    status_verified: true,
    ...over,
    connectors,
  }
}

/** `count` stations spread over a few km around Kigali, for clustering. */
export function makeStations(count: number): StationDto[] {
  return Array.from({ length: count }, (_, i) =>
    makeStation({ name: `Station ${i + 1}`, lat: -1.95 + (i % 10) * 0.002, lng: 30.05 + Math.floor(i / 10) * 0.002 }),
  )
}
