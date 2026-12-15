import { afterEach, describe, expect, it, vi } from 'vitest'
import { fetchRoute, formatDuration, parseRoute, routeUrl } from './routing'

const FROM = { lat: -1.95, lng: 30.06 }
const TO = { lat: -1.9441, lng: 30.0619 }
const OK = { code: 'Ok', routes: [{ distance: 1234.5, duration: 301, geometry: { coordinates: [[30.06, -1.95], [30.061, -1.947], [30.0619, -1.9441]] } }] }

afterEach(() => vi.unstubAllGlobals())

describe('routing', () => {
  it('asks OSRM with longitude first and the line as GeoJSON', () => {
    const u = routeUrl(FROM, TO)
    expect(u).toMatch(/^https:\/\/router\.project-osrm\.org\/route\/v1\/driving\/30\.060000,-1\.950000;30\.061900,-1\.944100\?/)
    expect(u).toContain('geometries=geojson')
  })

  it('reads the route into [lat, lng] pairs', () => {
    expect(parseRoute(OK)).toEqual({ points: [[-1.95, 30.06], [-1.947, 30.061], [-1.9441, 30.0619]], distanceM: 1234.5, durationS: 301 })
  })

  it.each([
    ['not an object', null],
    ['no route found', { code: 'NoRoute', routes: [] }],
    ['a single point', { code: 'Ok', routes: [{ distance: 1, duration: 1, geometry: { coordinates: [[30, -1]] } }] }],
    ['a coordinate that is not a number', { code: 'Ok', routes: [{ distance: 1, duration: 1, geometry: { coordinates: [[30, -1], ['x', 2]] } }] }],
    ['a latitude off the globe', { code: 'Ok', routes: [{ distance: 1, duration: 1, geometry: { coordinates: [[30, -1], [30, 99]] } }] }],
    ['no distance', { code: 'Ok', routes: [{ duration: 1, geometry: { coordinates: [[30, -1], [30, 1]] } }] }],
  ])('refuses %s', (_n, body) => {
    expect(parseRoute(body)).toBeNull()
  })

  it('fetchRoute sends no cookies or referrer, and returns the parsed route', async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify(OK), { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)
    const route = await fetchRoute(FROM, TO)
    expect(route.distanceM).toBe(1234.5)
    expect(fetchMock).toHaveBeenCalledWith(expect.stringContaining('router.project-osrm.org'), expect.objectContaining({ credentials: 'omit', referrerPolicy: 'no-referrer' }))
  })

  it('fetchRoute rejects on a server error and on an answer with no route', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('x', { status: 502 })))
    await expect(fetchRoute(FROM, TO)).rejects.toThrow()
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ code: 'NoRoute', routes: [] }), { status: 200 })))
    await expect(fetchRoute(FROM, TO)).rejects.toThrow('no route')
  })

  it('formats the drive time to the minute, up', () => {
    expect(formatDuration(30)).toBe('1 min')
    expect(formatDuration(301)).toBe('6 min')
    expect(formatDuration(3600)).toBe('1 h')
    expect(formatDuration(3900)).toBe('1 h 5 min')
  })
})
