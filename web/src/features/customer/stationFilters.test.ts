import { describe, expect, it } from 'vitest'
import {
  DEFAULT_FILTERS,
  DEFAULT_RADIUS_KM,
  activeFilterCount,
  filtersToSearchParams,
  parseFilters,
  stationsQuery,
} from './stationFilters'
import { parseCenter, KIGALI_CENTER } from './defaultCenter'

describe('filters in the URL', () => {
  it('an empty query string is the defaults', () => {
    expect(parseFilters(new URLSearchParams(''))).toEqual(DEFAULT_FILTERS)
    expect(DEFAULT_FILTERS).toEqual({ q: '', connectorType: null, minKw: null, maxPrice: null, availableNow: false, radiusKm: DEFAULT_RADIUS_KM })
    expect(DEFAULT_RADIUS_KM).toBe(25)
  })

  it('reads every filter by its API parameter name', () => {
    const f = parseFilters(new URLSearchParams('connector_type=ccs2&min_kw=22&max_price=400&available_now=true&radius_km=50&q=%20Dove%20'))
    expect(f).toEqual({ q: 'Dove', connectorType: 'CCS2', minKw: 22, maxPrice: 400, availableNow: true, radiusKm: 50 })
  })

  it('accepts available_now=1 and ignores nonsense values instead of sending them to the API', () => {
    expect(parseFilters(new URLSearchParams('available_now=1')).availableNow).toBe(true)
    expect(parseFilters(new URLSearchParams('available_now=maybe')).availableNow).toBe(false)
    const bad = parseFilters(new URLSearchParams('connector_type=TESLA&min_kw=-3&max_price=1.5&radius_km=abc'))
    expect(bad).toEqual(DEFAULT_FILTERS)
    expect(parseFilters(new URLSearchParams('min_kw=abc&max_price=NaN')).minKw).toBeNull()
    expect(parseFilters(new URLSearchParams('min_kw=1e9')).minKw).toBeNull()
  })

  it('radius: above 200 is clamped to 200, zero or negative falls back to 25', () => {
    expect(parseFilters(new URLSearchParams('radius_km=500')).radiusKm).toBe(200)
    expect(parseFilters(new URLSearchParams('radius_km=0')).radiusKm).toBe(25)
    expect(parseFilters(new URLSearchParams('radius_km=-4')).radiusKm).toBe(25)
  })

  it('q is trimmed and cut to 100 characters', () => {
    expect(parseFilters(new URLSearchParams(`q=${'a'.repeat(150)}`)).q).toHaveLength(100)
  })

  it('writes only what differs from the defaults, and never a location', () => {
    expect(filtersToSearchParams(DEFAULT_FILTERS).toString()).toBe('')
    const out = filtersToSearchParams({ q: 'dove', connectorType: 'GBT_AC', minKw: 7, maxPrice: 400, availableNow: true, radiusKm: 50 })
    expect(Object.fromEntries(out)).toEqual({ q: 'dove', connector_type: 'GBT_AC', min_kw: '7', max_price: '400', available_now: 'true', radius_km: '50' })
    expect([...out.keys()]).not.toContain('lat')
    expect([...out.keys()]).not.toContain('lng')
  })

  it('round-trips', () => {
    const f = { q: 'hotel', connectorType: 'CHADEMO', minKw: 50.5, maxPrice: 0, availableNow: true, radiusKm: 10 } as const
    expect(parseFilters(filtersToSearchParams(f))).toEqual(f)
  })

  it('counts the filters in the sheet (the search box is not one of them)', () => {
    expect(activeFilterCount(DEFAULT_FILTERS)).toBe(0)
    expect(activeFilterCount({ ...DEFAULT_FILTERS, q: 'x' })).toBe(0)
    expect(activeFilterCount({ q: '', connectorType: 'CCS2', minKw: 7, maxPrice: 400, availableNow: true, radiusKm: 50 })).toBe(5)
  })
})

describe('the API query', () => {
  const page = { limit: 50, offset: 0 }
  const parse = (qs: string) => Object.fromEntries(new URLSearchParams(qs))

  it('without a location sends no lat, lng or radius', () => {
    expect(parse(stationsQuery({ ...DEFAULT_FILTERS, radiusKm: 80 }, undefined, page))).toEqual({ limit: '50', offset: '0' })
  })

  it('with a location sends lat, lng (4 decimals) and radius_km', () => {
    const q = parse(stationsQuery(DEFAULT_FILTERS, { lat: -1.94412345, lng: 30.06191234 }, page))
    expect(q).toEqual({ lat: '-1.9441', lng: '30.0619', radius_km: '25', limit: '50', offset: '0' })
  })

  it('sends every active filter and the trimmed q, and no empty q', () => {
    const q = parse(
      stationsQuery({ q: ' dove ', connectorType: 'CCS2', minKw: 22, maxPrice: 400, availableNow: true, radiusKm: 25 }, undefined, { limit: 50, offset: 100 }),
    )
    expect(q).toEqual({ q: 'dove', connector_type: 'CCS2', min_kw: '22', max_price: '400', available_now: 'true', limit: '50', offset: '100' })
    expect(parse(stationsQuery({ ...DEFAULT_FILTERS, q: '   ' }, undefined, page))).not.toHaveProperty('q')
  })

  it('never sends a coordinate outside the valid range', () => {
    expect(parse(stationsQuery(DEFAULT_FILTERS, { lat: 91, lng: 30 }, page))).not.toHaveProperty('lat')
    expect(parse(stationsQuery(DEFAULT_FILTERS, { lat: 10, lng: 181 }, page))).not.toHaveProperty('lng')
    expect(parse(stationsQuery(DEFAULT_FILTERS, { lat: Number.NaN, lng: 30 }, page))).not.toHaveProperty('lat')
  })
})

describe('default map centre', () => {
  it('parses "lat,lng"', () => {
    expect(parseCenter('-1.5,29.5')).toEqual({ lat: -1.5, lng: 29.5 })
    expect(parseCenter(' -2.1 , 30.1 ')).toEqual({ lat: -2.1, lng: 30.1 })
  })

  it('falls back to Kigali when the value is missing or invalid', () => {
    expect(KIGALI_CENTER).toEqual({ lat: -1.9441, lng: 30.0619 })
    for (const bad of [undefined, '', 'Kigali', '1,2,3', '95,30', '10,200', 'a,b', '1;2']) {
      expect(parseCenter(bad)).toEqual(KIGALI_CENTER)
    }
  })
})
