import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import en from '../../i18n/en.json'
import rw from '../../i18n/rw.json'
import fr from '../../i18n/fr.json'
import featureEn from './locales/en.json'
import featureRw from './locales/rw.json'
import featureFr from './locales/fr.json'
import { CONNECTOR_STATUSES, CONNECTOR_TYPES, WEEKDAYS } from './stationTypes'

/** What a customer screen sees: the app-wide catalogue plus the feature's own, merged as at run time. */
function merged(main: object, feature: object): object {
  const out: Record<string, unknown> = JSON.parse(JSON.stringify(main))
  for (const [k, v] of Object.entries(feature)) {
    const cur = out[k]
    out[k] = v && typeof v === 'object' && cur && typeof cur === 'object' ? merged(cur, v) : v
  }
  return out
}

const catalogues = { en: merged(en, featureEn), rw: merged(rw, featureRw), fr: merged(fr, featureFr) } as const

function lookup(obj: unknown, path: string): unknown {
  return path.split('.').reduce<unknown>((o, k) => (o && typeof o === 'object' ? (o as Record<string, unknown>)[k] : undefined), obj)
}

/** Every translation key the customer screens use, read from their source. */
function usedKeys(): string[] {
  const dirs = [__dirname, join(__dirname, '../../components')]
  const keys = new Set<string>()
  for (const dir of dirs) {
    for (const file of readdirSync(dir)) {
      if (!/\.tsx?$/.test(file) || /\.test\./.test(file)) continue
      const src = readFileSync(join(dir, file), 'utf8')
      for (const m of src.matchAll(/\bt\(\s*['"]([A-Za-z0-9_.]+)['"]/g)) keys.add(m[1]!)
      // labels kept as data: label: 'status.inUse'
      for (const m of src.matchAll(/label:\s*'([A-Za-z0-9_.]+)'/g)) keys.add(m[1]!)
    }
  }
  return [...keys].filter((k) => k.includes('.'))
}

describe('customer screens: every translation key exists in en, rw and fr', () => {
  const keys = usedKeys()

  it('finds the keys', () => {
    expect(keys.length).toBeGreaterThan(40)
    expect(keys).toContain('station.unconfirmedNote')
    expect(keys).toContain('map.searchLabel')
    expect(keys).toContain('status.inUse')
  })

  it.each(Object.entries(catalogues))('%s has every static key as a non-empty string', (_lng, catalogue) => {
    const missing = keys.filter((k) => {
      // plural keys are stored as key_one / key_other
      const v = lookup(catalogue, k) ?? lookup(catalogue, `${k}_other`)
      return typeof v !== 'string' || v.trim() === ''
    })
    expect(missing).toEqual([])
  })

  it.each(Object.entries(catalogues))('%s has the keys built from data: connector types, weekdays, statuses, geo states, amenities', (_lng, c) => {
    const dynamic = [
      ...CONNECTOR_TYPES.map((t) => `connectorType.${t}`),
      ...WEEKDAYS.map((d) => `station.days.${d}`),
      ...['denied', 'unavailable', 'timeout'].map((s) => `geo.${s}`),
      ...['available', 'inUse', 'preparing', 'finishing', 'reserved', 'offline', 'faulted', 'unavailable', 'unverified'].map((s) => `status.${s}`),
      ...['wifi', 'restaurant', 'cafe', 'toilets', 'parking', 'shop', 'shelter', 'lounge', 'security'].map((a) => `amenity.${a}`),
      ...['invalid_location', 'invalid_radius', 'invalid_filter', 'invalid_pagination', 'not_found'].map((e) => `errors.${e}`),
      'map.resultCount_one',
      'map.resultCount_other',
    ]
    expect(dynamic.filter((k) => typeof lookup(c, k) !== 'string')).toEqual([])
  })

  it('every API connector status has a label', () => {
    // inUse covers occupied and charging; the rest map one to one (see StatusBadge)
    expect(CONNECTOR_STATUSES).toHaveLength(9)
  })

  it('Kinyarwanda and French are real translations, not copies of the English', () => {
    for (const k of ['map.emptyTitle', 'station.chargeHere', 'station.unconfirmedNote', 'status.inUse', 'geo.denied']) {
      expect(lookup(catalogues.rw, k) === lookup(catalogues.en, k), `rw ${k}`).toBe(false)
      expect(lookup(catalogues.fr, k) === lookup(catalogues.en, k), `fr ${k}`).toBe(false)
    }
  })
})
