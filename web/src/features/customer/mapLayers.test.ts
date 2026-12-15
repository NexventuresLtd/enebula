import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  DEFAULT_SATELLITE_TILE_URL,
  MAP_LAYER_KEY,
  OSM_TILE_URL,
  TILE_ERROR_LIMIT,
  nextTileErrors,
  configuredSatelliteAttribution,
  isMapLayer,
  readLayer,
  saveLayer,
  satelliteTileUrl,
} from './mapLayers'

afterEach(() => vi.unstubAllEnvs())

describe('mapLayers', () => {
  it('uses OpenStreetMap for the map and Esri World Imagery for the satellite by default', () => {
    expect(OSM_TILE_URL).toBe('https://tile.openstreetmap.org/{z}/{x}/{y}.png')
    expect(DEFAULT_SATELLITE_TILE_URL).toBe('https://server.arcgisonline.com/ArcGIS/rest/services/World_Imagery/MapServer/tile/{z}/{y}/{x}')
    expect(satelliteTileUrl(undefined)).toBe(DEFAULT_SATELLITE_TILE_URL)
  })

  it('namespaces the remembered choice', () => {
    expect(MAP_LAYER_KEY).toBe('ebc.map.layer')
  })

  it.each([
    ['https://tiles.example.test/{z}/{y}/{x}.jpg', 'https://tiles.example.test/{z}/{y}/{x}.jpg'],
    ['  https://tiles.example.test/{z}/{x}/{y}  ', 'https://tiles.example.test/{z}/{x}/{y}'],
    ['HTTPS://TILES.EXAMPLE.TEST/{z}/{x}/{y}', 'HTTPS://TILES.EXAMPLE.TEST/{z}/{x}/{y}'],
    ['https://{s}.tiles.example.test/{z}/{x}/{y}.png', 'https://{s}.tiles.example.test/{z}/{x}/{y}.png'],
    ['https://tiles.example.test/{z}/{x}/{y}.png?key=a@b', 'https://tiles.example.test/{z}/{x}/{y}.png?key=a@b'],
  ])('accepts a configured https template: %s', (input, out) => {
    expect(satelliteTileUrl(input)).toBe(out)
  })

  it.each([
    ['empty', ''],
    ['blank', '   '],
    ['plain http', 'http://tiles.example.test/{z}/{x}/{y}.png'],
    ['protocol-relative', '//tiles.example.test/{z}/{x}/{y}.png'],
    ['javascript:', 'javascript:alert(1)'],
    ['relative path', '/tiles/{z}/{x}/{y}.png'],
    ['no host', 'https:///{z}/{x}/{y}'],
    ['missing {z}', 'https://tiles.example.test/{x}/{y}.png'],
    ['missing {x}', 'https://tiles.example.test/{z}/{y}.png'],
    ['missing {y}', 'https://tiles.example.test/{z}/{x}.png'],
    ['no placeholders', 'https://tiles.example.test/tile.png'],
    ['a user name and password in it', 'https://user:pw@tiles.example.test/{z}/{x}/{y}.png'],
    ['a user name only', 'https://user@tiles.example.test/{z}/{x}/{y}.png'],
    ['a host-looking user name', 'https://tiles.example.test@evil.example.test/{z}/{x}/{y}.png'],
    ['a user name in front of a {s} host', 'https://user:pw@{s}.tiles.example.test/{z}/{x}/{y}.png'],
  ])('falls back to the default for %s', (_name, input) => {
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    expect(satelliteTileUrl(input)).toBe(DEFAULT_SATELLITE_TILE_URL)
  })

  it('reports a bad setting once, not on every call', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const bad = 'http://warn-once.example.test/{z}/{x}/{y}.png'
    for (let i = 0; i < 5; i++) expect(satelliteTileUrl(bad)).toBe(DEFAULT_SATELLITE_TILE_URL)
    expect(warn).toHaveBeenCalledTimes(1)
    satelliteTileUrl('http://another-bad.example.test/{z}/{x}/{y}.png') // a different bad value is a new report
    expect(warn).toHaveBeenCalledTimes(2)
  })

  it('reads the Vite variable when no argument is given', () => {
    vi.stubEnv('VITE_SATELLITE_TILE_URL', 'https://tiles.example.test/{z}/{y}/{x}.jpg')
    expect(satelliteTileUrl()).toBe('https://tiles.example.test/{z}/{y}/{x}.jpg')
    vi.stubEnv('VITE_SATELLITE_TILE_URL', '')
    expect(satelliteTileUrl()).toBe(DEFAULT_SATELLITE_TILE_URL)
  })

  it('a configured credit is trimmed; none means the built-in one', () => {
    expect(configuredSatelliteAttribution('  Imagery by Example Co  ')).toBe('Imagery by Example Co')
    expect(configuredSatelliteAttribution('')).toBeNull()
    expect(configuredSatelliteAttribution('   ')).toBeNull()
    expect(configuredSatelliteAttribution(undefined)).toBeNull()
  })

  it('knows its two layers', () => {
    expect(isMapLayer('map')).toBe(true)
    expect(isMapLayer('satellite')).toBe(true)
    for (const bad of ['Map', 'hybrid', '', null, undefined, 1, {}]) expect(isMapLayer(bad)).toBe(false)
  })

  describe('remembering the choice', () => {
    it('defaults to the map', () => {
      expect(readLayer()).toBe('map')
    })

    it('round-trips through localStorage under the namespaced key', () => {
      saveLayer('satellite')
      expect(localStorage.getItem('ebc.map.layer')).toBe('satellite')
      expect(readLayer()).toBe('satellite')
      saveLayer('map')
      expect(readLayer()).toBe('map')
    })

    it('ignores a stored value it does not know', () => {
      localStorage.setItem(MAP_LAYER_KEY, 'hybrid')
      expect(readLayer()).toBe('map')
    })

    it('survives storage that throws', () => {
      vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
        throw new Error('denied')
      })
      vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
        throw new Error('denied')
      })
      expect(readLayer()).toBe('map')
      expect(() => saveLayer('satellite')).not.toThrow()
    })
  })
})

describe('nextTileErrors', () => {
  it('counts failures, stops at the limit and is cleared by a load', () => {
    let n = 0
    for (let i = 0; i < 50; i++) n = nextTileErrors(n, 'error')
    expect(n).toBe(TILE_ERROR_LIMIT)
    expect(nextTileErrors(n, 'load')).toBe(0)
    expect(nextTileErrors(0, 'load')).toBe(0)
  })
})
