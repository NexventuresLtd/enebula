import { describe, expect, it } from 'vitest'
import {
  applyConnectorStatus,
  countAvailable,
  directionsUrl,
  formatClock,
  formatDistance,
  formatKw,
  formatPricePerKwh,
  geoUri,
  haversineMeters,
  isBusy,
  normalizeStation,
  normalizeStatus,
  openingSummary,
  priceSummary,
  stationState,
  todayKey,
} from './stationFormat'
import { CONNECTOR_STATUSES, type ConnectorDto, type ConnectorStatus, type StationDto } from './stationTypes'

const nbsp = (s: string) => s.replace(/[\u00a0\u202f]/g, ' ')

function connector(over: Partial<ConnectorDto> = {}): ConnectorDto {
  return { id: 'c1', number: 1, type: 'CCS2', max_power_kw: 22, status: 'available', price_per_kwh: 350, simulated: false, ...over }
}

function station(connectors: ConnectorDto[], over: Partial<StationDto> = {}): StationDto {
  return {
    id: 's1',
    name: 'Test',
    address: 'Kigali',
    lat: -1.9441,
    lng: 30.0619,
    operator: 'Op',
    opening_hours: null,
    is_open_now: null,
    amenities: [],
    photos: [],
    connectors,
    available_connectors: connectors.filter((c) => c.status === 'available').length,
    max_power_kw: 22,
    connector_types: ['CCS2'],
    reservation_available: false,
    status_verified: true,
    ...over,
  }
}

describe('status honesty', () => {
  it('normalizeStatus accepts exactly the nine API statuses and maps anything else to unavailable', () => {
    for (const s of CONNECTOR_STATUSES) expect(normalizeStatus(s)).toBe(s)
    for (const bad of ['Available', 'AVAILABLE', ' available', 'ready', '', undefined, null, 5, {}]) {
      expect(normalizeStatus(bad)).toBe('unavailable')
    }
  })

  it('isBusy is the in-use group only', () => {
    const busy = CONNECTOR_STATUSES.filter(isBusy)
    expect(busy).toEqual(['occupied', 'preparing', 'charging', 'finishing'])
  })

  it('countAvailable counts only status === "available"', () => {
    const cs = CONNECTOR_STATUSES.map((s, i) => connector({ id: `c${i}`, status: s }))
    expect(countAvailable(cs)).toBe(1)
  })

  it('stationState is "available" only with an available connector on a verified station', () => {
    expect(stationState(station([connector({ status: 'available' }), connector({ status: 'offline' })]))).toBe('available')
    expect(stationState(station([connector({ status: 'available' })], { status_verified: false }))).toBe('unverified')
  })

  it.each<[ConnectorStatus[], string]>([
    [['occupied'], 'busy'],
    [['charging', 'offline'], 'busy'],
    [['preparing'], 'busy'],
    [['finishing'], 'busy'],
    [['reserved', 'offline'], 'reserved'],
    [['faulted', 'offline'], 'faulted'],
    [['offline', 'offline'], 'offline'],
    [['unavailable', 'offline'], 'unavailable'],
    [[], 'unavailable'],
  ])('stationState of %j is %s (never "available")', (statuses, expected) => {
    const s = station(statuses.map((st, i) => connector({ id: `c${i}`, status: st })))
    expect(stationState(s)).toBe(expected)
  })

  it('stationState ignores a lying available_connectors count', () => {
    const s = station([connector({ status: 'offline' })], { available_connectors: 3 })
    expect(stationState(s)).toBe('offline')
  })
})

describe('applyConnectorStatus (WebSocket connector.status)', () => {
  it('changes one connector, recomputes the available count and leaves the input untouched', () => {
    const s = station([connector({ id: 'a', status: 'available' }), connector({ id: 'b', status: 'available' })])
    const next = applyConnectorStatus(s, 'a', 'charging')
    expect(next.connectors.map((c) => c.status)).toEqual(['charging', 'available'])
    expect(next.available_connectors).toBe(1)
    expect(s.connectors[0]!.status).toBe('available')
  })

  it('maps an unknown status to unavailable, and ignores an unknown connector id', () => {
    const s = station([connector({ id: 'a' })])
    expect(applyConnectorStatus(s, 'a', 'Ready!').connectors[0]!.status).toBe('unavailable')
    expect(applyConnectorStatus(s, 'zzz', 'offline')).toBe(s)
  })
})

describe('normalizeStation (the API boundary)', () => {
  it('only exact statuses survive, the verified flag is strict, and the available count is recomputed', () => {
    const raw = station([connector({ status: 'Available' as never }), connector({ status: 'available' }), connector({ status: 'offline' })], {
      available_connectors: 3,
      status_verified: undefined as never,
    })
    const s = normalizeStation(raw)
    expect(s.connectors.map((c) => c.status)).toEqual(['unavailable', 'available', 'offline'])
    expect(s.available_connectors).toBe(1)
    expect(s.status_verified).toBe(false)
    expect(stationState(s)).toBe('unverified')
  })

  it('fills in missing arrays and flags instead of crashing the screen', () => {
    const s = normalizeStation({ ...station([]), connectors: undefined, amenities: undefined, photos: undefined, connector_types: undefined, opening_hours: undefined, is_open_now: undefined } as never)
    expect([s.connectors, s.amenities, s.photos, s.connector_types]).toEqual([[], [], [], []])
    expect([s.opening_hours, s.is_open_now, s.reservation_available]).toEqual([null, null, false])
  })
})

describe('formatting in the three locales', () => {
  it.each([
    [850, 'en', '850 m'],
    [503, 'en', '503 m'],
    [999.6, 'en', '1 km'],
    [1000, 'en', '1 km'],
    [1234, 'en', '1.2 km'],
    [1234, 'fr', '1,2 km'],
    [1234, 'rw', '1,2 km'],
    [12_400, 'en', '12 km'],
    [0, 'en', '0 m'],
  ])('formatDistance(%d, %s) = %s', (m, lng, out) => {
    expect(nbsp(formatDistance(m, lng))).toBe(out)
  })

  it('formatDistance is empty for a missing or invalid distance', () => {
    expect(formatDistance(undefined, 'en')).toBe('')
    expect(formatDistance(Number.NaN, 'en')).toBe('')
    expect(formatDistance(-5, 'en')).toBe('')
  })

  it.each([
    [7, 'en', '7 kW'],
    [7.4, 'en', '7.4 kW'],
    [7.4, 'fr', '7,4 kW'],
    [22, 'rw', '22 kW'],
    [60, 'fr', '60 kW'],
  ])('formatKw(%d, %s) = %s', (kw, lng, out) => {
    expect(nbsp(formatKw(kw, lng))).toBe(out)
  })

  it.each([
    [350, 'en', '350 RWF/kWh'],
    [1500, 'en', '1,500 RWF/kWh'],
    [1500, 'fr', '1 500 RWF/kWh'],
    [1500, 'rw', '1.500 RWF/kWh'],
  ])('formatPricePerKwh(%d, %s) = %s (whole RWF, never decimals)', (p, lng, out) => {
    expect(nbsp(formatPricePerKwh(p, lng))).toBe(out)
  })

  it('priceSummary: one price, a range, or nothing when no connector has a tariff', () => {
    expect(priceSummary([connector({ price_per_kwh: 350 }), connector({ price_per_kwh: 350 })], 'en')).toBe('350 RWF/kWh')
    expect(priceSummary([connector({ price_per_kwh: 350 }), connector({ price_per_kwh: 400 })], 'en')).toBe('350–400 RWF/kWh')
    expect(priceSummary([connector({ price_per_kwh: null }), connector({ price_per_kwh: 400 })], 'en')).toBe('400 RWF/kWh')
    expect(priceSummary([connector({ price_per_kwh: null })], 'en')).toBeNull()
    expect(priceSummary([], 'en')).toBeNull()
  })
})

describe('formatClock (the "updated at" time)', () => {
  it.each(['en', 'fr', 'rw'])('reads Kigali time on a 24-hour clock (%s)', (lng) => {
    expect(formatClock(Date.parse('2026-12-14T10:00:00Z'), lng)).toBe('12:00')
    expect(formatClock(Date.parse('2026-12-14T21:59:00Z'), lng)).toBe('23:59')
    expect(formatClock(Date.parse('2026-12-14T22:05:00Z'), lng)).toBe('00:05') // after midnight in Kigali
    expect(formatClock(Date.parse('2026-12-14T07:07:00Z'), lng)).toBe('09:07')
  })

  it('is empty for a time that is not a number', () => {
    expect(formatClock(Number.NaN, 'en')).toBe('')
  })
})

describe('opening hours', () => {
  it('todayKey reads the weekday in Africa/Kigali, not UTC', () => {
    expect(todayKey(new Date('2026-12-14T10:00:00Z'))).toBe('mon')
    expect(todayKey(new Date('2026-12-14T21:59:00Z'))).toBe('mon') // 23:59 in Kigali
    expect(todayKey(new Date('2026-12-14T22:00:00Z'))).toBe('tue') // 00:00 Tuesday in Kigali
    expect(todayKey(new Date('2026-12-20T12:00:00Z'))).toBe('sun')
  })

  it('openingSummary covers the documented shapes', () => {
    const monday = new Date('2026-12-14T10:00:00Z')
    expect(openingSummary(null, monday)).toEqual({ kind: 'unknown' })
    expect(openingSummary({ '24h': true }, monday)).toEqual({ kind: 'always' })
    expect(openingSummary({ mon: { open: '08:00', close: '22:00' } }, monday)).toEqual({ kind: 'today', open: '08:00', close: '22:00' })
    expect(openingSummary({ mon: 'closed' }, monday)).toEqual({ kind: 'closedToday' })
    // a day that is not listed is closed
    expect(openingSummary({ tue: { open: '08:00', close: '22:00' } }, monday)).toEqual({ kind: 'closedToday' })
  })
})

describe('navigation links', () => {
  it('directionsUrl points Google Maps at the station coordinates', () => {
    expect(directionsUrl(-1.9441, 30.0619)).toBe('https://www.google.com/maps/dir/?api=1&destination=-1.9441,30.0619')
  })

  it('directionsUrl and geoUri refuse coordinates that are not numbers', () => {
    expect(directionsUrl(Number.NaN, 30)).toBeNull()
    expect(directionsUrl(-1, Number.POSITIVE_INFINITY)).toBeNull()
    expect(geoUri(Number.NaN, 30, 'x')).toBeNull()
  })

  it('geoUri carries the coordinates and the encoded name', () => {
    expect(geoUri(-1.9441, 30.0619, 'Dove Hotel (Kigali)')).toBe('geo:-1.9441,30.0619?q=-1.9441,30.0619(Dove%20Hotel%20%28Kigali%29)')
  })

  it('haversineMeters measures great-circle distance', () => {
    const a = { lat: -1.9441, lng: 30.0619 }
    expect(haversineMeters(a, a)).toBe(0)
    expect(haversineMeters(a, { lat: -1.9441, lng: 30.0719 })).toBeGreaterThan(1105)
    expect(haversineMeters(a, { lat: -1.9441, lng: 30.0719 })).toBeLessThan(1120)
  })
})
