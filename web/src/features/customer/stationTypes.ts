/**
 * What the public discovery API returns (backend/internal/stations: the
 * StationCard and ConnectorCard types). Statuses are the mapped customer
 * statuses, never raw OCPP strings.
 */

export const CONNECTOR_TYPES = ['GBT_AC', 'GBT_DC', 'CCS2', 'TYPE2', 'CHADEMO'] as const
export type ConnectorType = (typeof CONNECTOR_TYPES)[number]

export const CONNECTOR_STATUSES = [
  'available',
  'occupied',
  'reserved',
  'preparing',
  'charging',
  'finishing',
  'offline',
  'faulted',
  'unavailable',
] as const
export type ConnectorStatus = (typeof CONNECTOR_STATUSES)[number]

export const WEEKDAYS = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'] as const
export type Weekday = (typeof WEEKDAYS)[number]

/** `{"24h": true}` or a map of weekdays to "closed" / {open, close}; an unlisted day is closed. */
export type DayHours = 'closed' | { open: string; close: string }
export type OpeningHoursDto = { '24h'?: true } & Partial<Record<Weekday, DayHours>>

export interface ConnectorDto {
  id: string
  /** The name staff gave the charger ("Dove charger 1"), '' when it has none (R100): two chargers can both have a connector 1. */
  charger_label?: string | null
  number: number
  type: ConnectorType
  max_power_kw: number
  status: ConnectorStatus
  price_per_kwh: number | null
  simulated: boolean
}

export interface StationDto {
  id: string
  name: string
  address: string
  lat: number
  lng: number
  /** Only present when the search was made with a location. */
  distance_m?: number
  operator: string
  opening_hours: OpeningHoursDto | null
  /** null: the hours are unknown. */
  is_open_now: boolean | null
  amenities: string[]
  photos: string[]
  connectors: ConnectorDto[]
  available_connectors: number
  max_power_kw: number
  connector_types: ConnectorType[]
  reservation_available: boolean
  /** A charger of the station is connected and fresh; false: connector statuses are not live. */
  status_verified: boolean
}

export interface Coords {
  lat: number
  lng: number
}

/** `connector.status` event data on topic `station:<id>` (R85). */
export interface ConnectorStatusEvent {
  connector_id: string
  status: string
}
