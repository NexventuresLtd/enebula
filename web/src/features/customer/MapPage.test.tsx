import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import L from 'leaflet'
import { renderApp, signedOut } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { mockGeolocation, GEO } from '../../test/geolocation'
import { makeConnector, makeStation, makeStations } from '../../test/stations'
import { setLanguage } from '../../i18n'
import type { StationDto } from './stationTypes'

afterEach(() => {
  vi.useRealTimers()
})

/** Serves GET /stations from `stations` (paged by limit/offset) and records every request URL. */
function serve(stations: StationDto[], total = stations.length) {
  const urls: URL[] = []
  server.use(
    http.get('*/api/v1/stations', ({ request }) => {
      const url = new URL(request.url)
      urls.push(url)
      const offset = Number(url.searchParams.get('offset') ?? 0)
      const limit = Number(url.searchParams.get('limit') ?? 20)
      return apiOk(stations.slice(offset, offset + limit), { total, limit, offset })
    }),
  )
  return urls
}

async function openMap(path = '/') {
  signedOut()
  return renderApp(path)
}

const count = (n: number | string) => screen.findByText(new RegExp(`^${n} stations?\\b`))
const mapMain = () => document.querySelector('main') as HTMLElement
const lastUrl = (urls: URL[]) => urls[urls.length - 1]!

describe('MapPage: location', () => {
  it('sendsCoordsOnlyWhenGranted: waits for the answer, then sends rounded lat, lng and the radius', async () => {
    const geo = mockGeolocation()
    const urls = serve([makeStation()])
    await openMap()
    await waitFor(() => expect(geo.pending()).toBe(1))
    expect(urls).toHaveLength(0) // nothing is sent while the browser is still asking

    act(() => geo.grant(-1.95123, 30.06456))
    await count(1)
    expect(urls).toHaveLength(1)
    const q = lastUrl(urls).searchParams
    expect(q.get('lat')).toBe('-1.9512')
    expect(q.get('lng')).toBe('30.0646')
    expect(q.get('radius_km')).toBe('25')
    expect(await screen.findByText(/Nearest first/)).toBeInTheDocument()
  })

  it.each([
    ['denied', GEO.PERMISSION_DENIED],
    ['unavailable', GEO.POSITION_UNAVAILABLE],
    ['timed out', GEO.TIMEOUT],
  ] as const)('sendsCoordsOnlyWhenGranted: %s sends no lat, lng or radius', async (_name, code) => {
    const geo = mockGeolocation()
    const urls = serve([makeStation()])
    await openMap('/?radius_km=80')
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.fail(code))
    await count(1)
    for (const u of urls) {
      expect(u.searchParams.has('lat')).toBe(false)
      expect(u.searchParams.has('lng')).toBe(false)
      expect(u.searchParams.has('radius_km')).toBe(false)
    }
  })

  it('sendsCoordsOnlyWhenGranted: a browser without geolocation sends none', async () => {
    const urls = serve([makeStation()])
    await openMap()
    await count(1)
    expect(urls.every((u) => !u.searchParams.has('lat') && !u.searchParams.has('lng'))).toBe(true)
  })

  it('an unanswered permission prompt does not leave the list empty: after 2.5 s it loads without location, then re-sorts when granted', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const geo = mockGeolocation()
    const urls = serve([makeStation()])
    await openMap()
    await vi.advanceTimersByTimeAsync(2000)
    expect(urls).toHaveLength(0)
    await vi.advanceTimersByTimeAsync(600)
    await count(1)
    expect(urls).toHaveLength(1)
    expect(urls[0]!.searchParams.has('lat')).toBe(false)

    act(() => geo.grant(-1.95, 30.06))
    await waitFor(() => expect(urls.length).toBe(2))
    expect(lastUrl(urls).searchParams.get('lat')).toBe('-1.95')
  })

  it('never stores the coordinates: not in the URL, local or session storage, or a cookie', async () => {
    const setItem = vi.spyOn(Storage.prototype, 'setItem')
    const geo = mockGeolocation()
    serve([makeStation()])
    const { router } = await openMap()
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.grant(-1.95123, 30.06456))
    await count(1)
    expect(await screen.findByText(/Nearest first/)).toBeInTheDocument()
    expect(router.state.location.search).not.toMatch(/lat|lng|1\.95|30\.06/)
    expect(setItem).not.toHaveBeenCalled()
    const dump = JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }) + document.cookie
    expect(dump).not.toMatch(/1\.95|30\.06/)
  })
})

describe('useGeolocation.denied_fallsBackAndShowsBanner', () => {
  it('shows a clear, non-blocking banner, centres on the default area, sorts by name and keeps search working', async () => {
    const geo = mockGeolocation()
    const urls = serve([makeStation({ name: 'Dove Hotel Kigali' })])
    await openMap()
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.fail(GEO.PERMISSION_DENIED))

    const banner = await screen.findByText(/Location is off, so the map shows the default area and no distances/)
    expect(banner.closest('[role="status"]')).not.toBeNull()
    expect(screen.getByRole('button', { name: 'Try my location again' })).toBeInTheDocument()
    // fallback: the default centre (Kigali unless VITE_DEFAULT_MAP_CENTER says otherwise), no distance
    await count(1)
    expect(document.querySelector('[data-center]')).toHaveAttribute('data-center', '-1.9441,30.0619')
    expect(screen.getByText(/In name order/)).toBeInTheDocument()
    expect(screen.queryByText(/away/)).toBeNull()
    // not blocking: the list is there and search still works
    expect(screen.getByRole('heading', { name: 'Dove Hotel Kigali' })).toBeInTheDocument()
    const user = userEvent.setup()
    await user.type(screen.getByRole('searchbox', { name: 'Search by name or address' }), 'dove')
    await waitFor(() => expect(lastUrl(urls).searchParams.get('q')).toBe('dove'))
  })

  it('"Try my location again" asks again and, once granted, drops the banner and recentres', async () => {
    const geo = mockGeolocation()
    serve([makeStation()])
    await openMap()
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.fail(GEO.PERMISSION_DENIED))
    const retry = await screen.findByRole('button', { name: 'Try my location again' })
    await userEvent.click(retry)
    await waitFor(() => expect(geo.getCurrentPosition).toHaveBeenCalledTimes(2))
    act(() => geo.grant(-2.5, 29.7))
    await waitFor(() => expect(screen.queryByText(/Location is off/)).toBeNull())
    expect(document.querySelector('[data-center]')).toHaveAttribute('data-center', '-2.5,29.7')
  })

  it('the "My location" button refreshes the position', async () => {
    const geo = mockGeolocation()
    serve([makeStation()])
    await openMap()
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.grant(-1.95, 30.06))
    await count(1)
    await userEvent.click(screen.getByRole('button', { name: 'My location' }))
    await waitFor(() => expect(geo.getCurrentPosition).toHaveBeenCalledTimes(2))
    act(() => geo.grant(-1.96, 30.07))
    await waitFor(() => expect(document.querySelector('[data-center]')).toHaveAttribute('data-center', '-1.96,30.07'))
  })
})

describe('MapPage: map', () => {
  it('osmAttributionVisible', async () => {
    serve([makeStation()])
    await openMap()
    await waitFor(() => expect(document.querySelector('.leaflet-control-attribution')).not.toBeNull())
    const attribution = document.querySelector('.leaflet-control-attribution') as HTMLElement
    expect(attribution).toHaveTextContent('© OpenStreetMap contributors')
    expect(within(attribution).getByRole('link', { name: 'OpenStreetMap' })).toHaveAttribute('href', 'https://www.openstreetmap.org/copyright')
    // OpenStreetMap's own tiles
    await waitFor(() => expect(document.querySelector('.leaflet-tile-pane img')).not.toBeNull())
    expect(document.querySelector<HTMLImageElement>('.leaflet-tile-pane img')!.src).toMatch(/^https:\/\/tile\.openstreetmap\.org\/\d+\/\d+\/\d+\.png$/)
  })

  it('has a text alternative: a labelled region, and the list is the accessible equivalent', async () => {
    serve([makeStation({ name: 'Dove Hotel Kigali' })])
    await openMap()
    expect(await screen.findByRole('region', { name: /Map of charging stations\. The list shows the same stations\./ })).toBeInTheDocument()
    await count(1)
    expect(screen.getAllByRole('heading', { name: 'Dove Hotel Kigali' }).length).toBeGreaterThan(0)
  })

  it('clusterWhenManyStations: many nearby stations become one numbered cluster, not 40 pins', async () => {
    serve(makeStations(40))
    await openMap()
    await count(40)
    await waitFor(() => expect(document.querySelector('.ebc-cluster')).not.toBeNull())
    expect(document.querySelector('.ebc-cluster')).toHaveTextContent('40')
    expect(document.querySelectorAll('.ebc-marker').length).toBe(0)
    expect(document.querySelectorAll('.leaflet-marker-icon').length).toBeLessThan(5)
  })

  it('a few stations are single pins coloured by status: green only for available, each with a glyph', async () => {
    serve([
      makeStation({ name: 'A', lat: -1.8, lng: 29.9, connectors: [makeConnector({ status: 'available' })] }),
      makeStation({ name: 'B', lat: -1.9, lng: 30.0, connectors: [makeConnector({ status: 'offline' })] }),
      makeStation({ name: 'C', lat: -2.0, lng: 30.1, connectors: [makeConnector({ status: 'charging' })] }),
      makeStation({ name: 'D', lat: -2.1, lng: 30.2, connectors: [makeConnector({ status: 'faulted' })] }),
    ])
    await openMap()
    await waitFor(() => expect(document.querySelectorAll('.ebc-marker').length).toBe(4))
    const pins = Array.from(document.querySelectorAll<HTMLElement>('.ebc-marker'))
    const green = pins.filter((p) => p.innerHTML.includes('fill-brand'))
    expect(green).toHaveLength(1)
    expect(green[0]!.title).toBe('A')
    for (const p of pins) expect(p.querySelector('svg path:nth-of-type(1)')).not.toBeNull() // pin shape
    for (const p of pins) expect(p.querySelectorAll('svg path').length).toBeGreaterThanOrEqual(2) // plus a glyph
  })

  it('R107: tapping a pin goes straight to the charge flow for that station, not to the details page', async () => {
    const station = makeStation({ name: 'Dove Hotel Kigali' })
    serve([station])
    server.use(http.get(`*/api/v1/stations/${station.id}`, () => apiOk(station)))
    const { router } = await openMap()
    await waitFor(() => expect(document.querySelectorAll('.ebc-marker').length).toBe(1))
    fireEvent.click(document.querySelector('.ebc-marker')!)
    await waitFor(() => expect(router.state.location.pathname).not.toBe('/'))
    expect(router.state.location.pathname).toMatch(new RegExp(`^/(stations/${station.id}/charge|signin)$`))
  })

  it('R107: the card has a primary Charge here and an explicit Details; the name is not a link to the details', async () => {
    const station = makeStation({ name: 'Dove Hotel Kigali' })
    serve([station])
    await openMap()
    await screen.findAllByText('Dove Hotel Kigali')
    const card = document.querySelector(`[data-station-id="${station.id}"]`) as HTMLElement
    expect(within(card).getByRole('link', { name: 'Charge here' })).toHaveAttribute('href', `/stations/${station.id}/charge`)
    expect(within(card).getByRole('link', { name: 'Details' })).toHaveAttribute('href', `/stations/${station.id}`)
    expect(within(card).queryByRole('link', { name: 'Dove Hotel Kigali' })).toBeNull()
  })

  it('"Show on map" switches a phone from the list to the map with that station selected', async () => {
    const station = makeStation({ name: 'Dove Hotel Kigali' })
    serve([station])
    await openMap()
    await count(1)
    const user = userEvent.setup()
    const toggle = screen.getByRole('group', { name: 'View' })
    await user.click(within(toggle).getByRole('button', { name: 'List' }))
    expect(within(toggle).getByRole('button', { name: 'List' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(toggle).getByRole('button', { name: 'Map' })).toHaveAttribute('aria-pressed', 'false')
    await user.click(screen.getByRole('button', { name: 'Show on map' }))
    expect(within(toggle).getByRole('button', { name: 'Map' })).toHaveAttribute('aria-pressed', 'true')
    expect(await screen.findByRole('group', { name: 'Selected station' })).toBeInTheDocument()
  })
})

describe('MapPage: layout', () => {
  it('uses the whole screen between the bars; other customer pages scroll at the shared page width', async () => {
    serve([makeStation()])
    server.use(http.get('*/api/v1/stations/:id', () => apiError(404, 'not_found')))
    const { router } = await openMap()
    await count(1)
    expect(mapMain().className).toContain('min-h-0')
    await act(async () => {
      await router.navigate('/stations/xyz')
    })
    await waitFor(() => expect(mapMain().className).not.toContain('min-h-0'))
    expect(mapMain().className).toContain('page-width')
  })
})

describe('MapPage: markers are not rebuilt by unrelated re-renders', () => {
  it('typing, selecting and polling neither move nor re-create the pins (a spiderfied cluster must stay open)', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const setLatLng = vi.spyOn(L.Marker.prototype, 'setLatLng')
    const created = vi.spyOn(L.Marker.prototype as unknown as { initialize: () => void }, 'initialize')
    const stations = [
      makeStation({ name: 'A', lat: -1.8, lng: 29.9, connectors: [makeConnector({ status: 'available' })] }),
      makeStation({ name: 'B', lat: -1.9, lng: 30.0, connectors: [makeConnector({ status: 'offline' })] }),
      makeStation({ name: 'C', lat: -2.0, lng: 30.1, connectors: [makeConnector({ status: 'charging' })] }),
    ]
    const urls = serve(stations)
    await openMap()
    await waitFor(() => expect(document.querySelectorAll('.ebc-marker').length).toBe(3))
    setLatLng.mockClear()
    created.mockClear()

    // typing re-renders the page; the search then goes out and answers with new objects for the same stations
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime })
    await user.type(screen.getByRole('searchbox', { name: 'Search by name or address' }), 'a')
    await vi.advanceTimersByTimeAsync(400)
    await waitFor(() => expect(urls.length).toBe(2))
    await count(3)
    // selecting a station re-renders every pin's props
    await user.click(screen.getAllByRole('button', { name: 'Show on map' })[0]!)
    await screen.findByRole('group', { name: 'Selected station' })
    // a poll answers with equal data
    const polls = urls.length
    await vi.advanceTimersByTimeAsync(30_500)
    await waitFor(() => expect(urls.length).toBeGreaterThan(polls))

    expect(setLatLng).not.toHaveBeenCalled()
    expect(created).not.toHaveBeenCalled()
    // (selecting zooms to the station, so only the pins in view are drawn; none were rebuilt)
    expect(document.querySelectorAll('.ebc-marker').length).toBeGreaterThan(0)
  })

  it('a station that really moves is moved, and only that one', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const setLatLng = vi.spyOn(L.Marker.prototype, 'setLatLng')
    const a = makeStation({ name: 'A', lat: -1.8, lng: 29.9 })
    const b = makeStation({ name: 'B', lat: -2.0, lng: 30.1 })
    let current = [a, b]
    server.use(http.get('*/api/v1/stations', () => apiOk(current, { total: 2, limit: 50, offset: 0 })))
    await openMap()
    await waitFor(() => expect(document.querySelectorAll('.ebc-marker').length).toBe(2))
    setLatLng.mockClear()
    current = [a, { ...b, lat: -2.05 }]
    await vi.advanceTimersByTimeAsync(30_500)
    await waitFor(() => expect(setLatLng).toHaveBeenCalledTimes(1))
  })
})

describe('MapPage: map controls are translated and easy to hit', () => {
  it.each([
    ['en', 'Zoom in', 'Zoom out', 'A JavaScript library for interactive maps'],
    ['fr', 'Zoom avant', 'Zoom arrière', 'Une bibliothèque JavaScript pour les cartes interactives'],
    ['rw', 'Kwegereza ikarita', 'Gusubiza ikarita inyuma', 'Isomero rya JavaScript ry’amakarita aguhuza'],
  ] as const)('%s: the zoom buttons and the Leaflet credit are in the person\'s language', async (lng, zoomIn, zoomOut, credit) => {
    await setLanguage(lng)
    serve([makeStation()])
    await openMap()
    await waitFor(() => expect(document.querySelector('.leaflet-control-zoom-in')).not.toBeNull())
    const plus = document.querySelector('.leaflet-control-zoom-in') as HTMLElement
    const minus = document.querySelector('.leaflet-control-zoom-out') as HTMLElement
    expect([plus.title, plus.getAttribute('aria-label')]).toEqual([zoomIn, zoomIn])
    expect([minus.title, minus.getAttribute('aria-label')]).toEqual([zoomOut, zoomOut])
    const leaflet = document.querySelector<HTMLAnchorElement>('.leaflet-control-attribution a[href="https://leafletjs.com"]')
    expect(leaflet).not.toBeNull()
    expect(leaflet!.title).toBe(credit)
    expect(leaflet!.textContent).toBe('Leaflet')
    // the OpenStreetMap attribution itself is unchanged and still links to its copyright page
    expect(document.querySelector('.leaflet-control-attribution')).toHaveTextContent('© OpenStreetMap contributors')
  })

  it('the controls follow a language change while the map is open', async () => {
    serve([makeStation()])
    await openMap()
    await waitFor(() => expect(document.querySelector('.leaflet-control-zoom-in')).not.toBeNull())
    expect((document.querySelector('.leaflet-control-zoom-in') as HTMLElement).title).toBe('Zoom in')
    await act(async () => {
      await setLanguage('fr')
    })
    await waitFor(() => expect((document.querySelector('.leaflet-control-zoom-in') as HTMLElement).title).toBe('Zoom avant'))
    expect(document.querySelectorAll('.leaflet-control-zoom')).toHaveLength(1) // not doubled
  })

  it('every attribution link opens in a new tab without giving the page to the target', async () => {
    serve([makeStation()])
    await openMap()
    await waitFor(() => expect(document.querySelector('.leaflet-control-attribution')).not.toBeNull())
    const links = Array.from(document.querySelectorAll<HTMLAnchorElement>('.leaflet-control-attribution a'))
    expect(links.length).toBeGreaterThanOrEqual(2) // Leaflet and OpenStreetMap
    for (const a of links) {
      expect(a.getAttribute('target'), a.href).toBe('_blank')
      expect(a.getAttribute('rel'), a.href).toBe('noopener noreferrer')
    }
    expect(links.map((a) => a.getAttribute('href'))).toContain('https://www.openstreetmap.org/copyright')
  })
})

describe('MapPage: a failed refresh is not silent', () => {
  it('keeps the last list, says when it was updated (polite live region), and clears the note when a refresh works again', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.setSystemTime(new Date('2026-12-14T10:00:00Z')) // 12:00 in Kigali
    let fail = false
    server.use(http.get('*/api/v1/stations', () => (fail ? apiError(400, 'invalid_filter', 'x') : apiOk([makeStation({ name: 'Dove Hotel Kigali' })], { total: 1, limit: 50, offset: 0 }))))
    await openMap()
    await count(1)
    expect(screen.queryByText(/Couldn't refresh/)).toBeNull()

    fail = true
    await vi.advanceTimersByTimeAsync(30_500)
    const note = await screen.findByText("Couldn't refresh — showing the last known status (updated 12:00).")
    expect(note.closest('[aria-live="polite"]')).not.toBeNull()
    expect(screen.getAllByRole('heading', { name: 'Dove Hotel Kigali' }).length).toBeGreaterThan(0) // the list is still usable
    expect(screen.queryByText('Could not load the stations.')).toBeNull() // not the blocking error

    fail = false
    await vi.advanceTimersByTimeAsync(30_500)
    await waitFor(() => expect(screen.queryByText(/Couldn't refresh/)).toBeNull())
  })

  it('speaks the language of the person', async () => {
    await setLanguage('fr')
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.setSystemTime(new Date('2026-12-14T10:00:00Z'))
    let fail = false
    server.use(http.get('*/api/v1/stations', () => (fail ? apiError(400, 'invalid_filter', 'x') : apiOk([makeStation()], { total: 1, limit: 50, offset: 0 }))))
    await openMap()
    await count(1)
    fail = true
    await vi.advanceTimersByTimeAsync(30_500)
    expect(await screen.findByText(/Actualisation impossible — dernier état connu affiché \(mis à jour à 12:00\)\./)).toBeInTheDocument()
  })
})

describe('MapPage: navigationLink', () => {
  it('each station has a Directions button that asks which maps to use (the device\'s opens safely in a new tab), plus a geo: link for phones', async () => {
    serve([makeStation({ name: 'Dove Hotel Kigali', lat: -1.9441, lng: 30.0619 })])
    await openMap()
    await count(1)
    const list = screen.getByRole('region', { name: 'Stations' })
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    await userEvent.click(within(list).getByRole('button', { name: /Directions to Dove Hotel Kigali/ }))
    await userEvent.click(screen.getByRole('button', { name: /Open in my maps app/ }))
    expect(open).toHaveBeenCalledWith('https://www.google.com/maps/dir/?api=1&destination=-1.9441,30.0619', '_blank', 'noopener,noreferrer')
    expect(within(list).getByRole('link', { name: 'Open in maps app' }).getAttribute('href')).toMatch(/^geo:-1\.9441,30\.0619\?q=-1\.9441,30\.0619\(Dove%20Hotel%20Kigali\)$/)
  })
})

describe('MapPage: in-app directions', () => {
  const osrm = { code: 'Ok', routes: [{ distance: 2500, duration: 420, geometry: { coordinates: [[30.06, -1.95], [30.0619, -1.9441]] } }] }

  async function chooseOurMap() {
    await userEvent.click(await screen.findByRole('button', { name: /Directions to Dove Hotel Kigali/ }))
    await userEvent.click(screen.getByRole('button', { name: /Show the route on this map/ }))
  }

  it('choosing our map draws the route from where the person is, with distance and time, and Close removes it', async () => {
    const geo = mockGeolocation()
    serve([makeStation({ name: 'Dove Hotel Kigali', lat: -1.9441, lng: 30.0619 })])
    const asked: string[] = []
    server.use(http.get('https://router.project-osrm.org/*', ({ request }) => { asked.push(request.url); return HttpResponse.json(osrm) }))
    await openMap()
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.grant(-1.95, 30.06))
    await count(1)

    await chooseOurMap()
    const panel = await screen.findByRole('region', { name: 'Route to Dove Hotel Kigali' })
    expect(await within(panel).findByText('2.5 km · 7 min by car')).toBeInTheDocument()
    expect(asked[0]).toContain('/30.060000,-1.950000;30.061900,-1.944100')
    expect(document.querySelectorAll('.leaflet-overlay-pane path').length).toBeGreaterThanOrEqual(2) // the casing and the line
    expect(within(panel).getByRole('link', { name: 'Charge here' })).toHaveAttribute('href', expect.stringMatching(/^\/stations\/.+\/charge$/))

    await userEvent.click(within(panel).getByRole('button', { name: 'Close route' }))
    expect(screen.queryByRole('region', { name: 'Route to Dove Hotel Kigali' })).toBeNull()
    expect(document.querySelectorAll('.leaflet-overlay-pane path')).toHaveLength(0)
  })

  it('follows the drive: the distance counts down, leaving the line asks for a new route, closing stops watching', async () => {
    const geo = mockGeolocation()
    serve([makeStation({ name: 'Dove Hotel Kigali', lat: -1.9441, lng: 30.0619 })])
    const asked: string[] = []
    server.use(http.get('https://router.project-osrm.org/*', ({ request }) => { asked.push(request.url); return HttpResponse.json(osrm) }))
    await openMap()
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.grant(-1.95, 30.06))
    await count(1)
    expect(geo.watching()).toBe(0) // nothing is watched without a route

    await chooseOurMap()
    const panel = await screen.findByRole('region', { name: 'Route to Dove Hotel Kigali' })
    await within(panel).findByText('2.5 km · 7 min by car')
    expect(geo.watching()).toBe(1)

    // Half way along the line: the same route, less of it left.
    act(() => geo.move(-1.94705, 30.06095))
    expect(await within(panel).findByText('1.3 km · 4 min by car')).toBeInTheDocument()
    expect(asked).toHaveLength(1)

    // Well off the line: asked again, from the new place.
    act(() => geo.move(-1.95, 30.07))
    await waitFor(() => expect(asked).toHaveLength(2))
    expect(asked[1]).toContain('/30.070000,-1.950000;')

    await userEvent.click(within(panel).getByRole('button', { name: 'Close route' }))
    expect(geo.watching()).toBe(0)
  })

  it('with the location refused it says so and offers to ask again; nothing is sent to the routing service', async () => {
    const geo = mockGeolocation()
    serve([makeStation({ name: 'Dove Hotel Kigali' })])
    const asked: string[] = []
    server.use(http.get('https://router.project-osrm.org/*', ({ request }) => { asked.push(request.url); return HttpResponse.json(osrm) }))
    await openMap()
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.fail(GEO.PERMISSION_DENIED))
    await count(1)
    await chooseOurMap()
    const panel = await screen.findByRole('region', { name: 'Route to Dove Hotel Kigali' })
    expect(within(panel).getByText(/Allow your location/)).toBeInTheDocument()
    expect(within(panel).getByRole('button', { name: 'Use my location' })).toBeInTheDocument()
    expect(asked).toHaveLength(0)
  })

  it('a routing service that fails shows an error with Try again, and the device\'s maps app stays one tap away', async () => {
    const geo = mockGeolocation()
    serve([makeStation({ name: 'Dove Hotel Kigali' })])
    server.use(http.get('https://router.project-osrm.org/*', () => new HttpResponse(null, { status: 503 })))
    await openMap()
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.grant(-1.95, 30.06))
    await count(1)
    await chooseOurMap()
    const panel = await screen.findByRole('region', { name: 'Route to Dove Hotel Kigali' })
    expect(await within(panel).findByText(/Could not draw the route/)).toBeInTheDocument()
    expect(within(panel).getByRole('button', { name: 'Try again' })).toBeInTheDocument()
    expect(within(panel).getByRole('link', { name: 'Open in my maps app' })).toHaveAttribute('href', expect.stringContaining('google.com/maps/dir'))
  })
})

describe('MapPage: filtersAndSearch', () => {
  it('search is debounced, trimmed, capped at 100 characters, and reaches the API as q and the URL', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const urls = serve([makeStation()])
    const { router } = await openMap()
    await count(1)
    const before = urls.length
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime })
    const box = screen.getByRole('searchbox', { name: 'Search by name or address' })
    expect(box).toHaveAttribute('maxlength', '100')

    await user.type(box, ' dove')
    await vi.advanceTimersByTimeAsync(250)
    expect(urls.length).toBe(before) // still typing: nothing sent
    await user.type(box, ' kigali ')
    await vi.advanceTimersByTimeAsync(250)
    expect(urls.length).toBe(before) // the pause restarts with every key
    await vi.advanceTimersByTimeAsync(100)
    await waitFor(() => expect(urls.length).toBe(before + 1))
    expect(lastUrl(urls).searchParams.get('q')).toBe('dove kigali')
    expect(router.state.location.search).toBe('?q=dove+kigali')

    await user.clear(box)
    await vi.advanceTimersByTimeAsync(350)
    await waitFor(() => expect(router.state.location.search).toBe(''))
    await waitFor(() => expect(box).toHaveValue(''))
  })

  it('a long paste is cut to 100 characters', async () => {
    serve([makeStation()])
    await openMap()
    await count(1)
    const user = userEvent.setup()
    const box = screen.getByRole('searchbox', { name: 'Search by name or address' })
    await user.click(box)
    await user.paste('x'.repeat(130))
    expect((box as HTMLInputElement).value).toHaveLength(100)
  })

  it('filters from the URL are applied on load and invalid values are ignored instead of causing a 400', async () => {
    const urls = serve([makeStation()])
    await openMap('/?connector_type=ccs2&min_kw=22&max_price=400&available_now=true&q=dove&radius_km=abc')
    await count(1)
    const q = urls[0]!.searchParams
    expect([q.get('connector_type'), q.get('min_kw'), q.get('max_price'), q.get('available_now'), q.get('q')]).toEqual(['CCS2', '22', '400', 'true', 'dove'])
    expect(screen.getByRole('searchbox', { name: 'Search by name or address' })).toHaveValue('dove')
    expect(screen.getByRole('button', { name: 'Filters (4)' })).toBeInTheDocument()
  })

  it('ignores garbage in the URL', async () => {
    const urls = serve([makeStation()])
    await openMap('/?connector_type=TESLA&min_kw=-1&max_price=1.5&available_now=maybe&lat=999&lng=1')
    await count(1)
    expect(Array.from(urls[0]!.searchParams.keys()).sort()).toEqual(['limit', 'offset'])
  })

  it('the filter sheet applies every filter to the URL and the request, and Clear all removes them', async () => {
    const urls = serve([makeStation()])
    const { router } = await openMap()
    await count(1)
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Filters' }))
    const dialog = await screen.findByRole('dialog', { name: 'Filters' })
    await user.selectOptions(within(dialog).getByLabelText('Connector type'), 'CCS2')
    await user.type(within(dialog).getByLabelText('Minimum power (kW)'), '22')
    await user.type(within(dialog).getByLabelText('Maximum price (RWF per kWh)'), '400')
    await user.click(within(dialog).getByLabelText('Available now'))
    await user.click(within(dialog).getByRole('button', { name: 'Show stations' }))

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const q = lastUrl(urls).searchParams
    expect([q.get('connector_type'), q.get('min_kw'), q.get('max_price'), q.get('available_now')]).toEqual(['CCS2', '22', '400', 'true'])
    expect(new URLSearchParams(router.state.location.search).get('connector_type')).toBe('CCS2')
    expect(router.state.location.search).not.toMatch(/lat|lng/)
    expect(screen.getByRole('button', { name: 'Filters (4)' })).toBeInTheDocument()

    // reopening starts from what is applied
    await user.click(screen.getByRole('button', { name: 'Filters (4)' }))
    expect(await screen.findByLabelText('Minimum power (kW)')).toHaveValue('22')
    await user.click(screen.getByRole('button', { name: 'Clear all' }))
    await waitFor(() => expect(router.state.location.search).toBe(''))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getByRole('button', { name: 'Filters' })).toBeInTheDocument()
  })

  it('Clear all also empties the search box', async () => {
    serve([])
    const { router } = await openMap('/?q=zzz&min_kw=7')
    const user = userEvent.setup()
    await user.click((await screen.findAllByRole('button', { name: 'Clear all' }))[0]!) // the empty state's button
    await waitFor(() => expect(router.state.location.search).toBe(''))
    expect(screen.getByRole('searchbox', { name: 'Search by name or address' })).toHaveValue('')
  })

  it('refuses invalid numbers in the sheet and keeps it open with the message', async () => {
    const urls = serve([makeStation()])
    await openMap()
    await count(1)
    const before = urls.length
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Filters' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByLabelText('Minimum power (kW)'), 'fast')
    await user.type(within(dialog).getByLabelText('Maximum price (RWF per kWh)'), '12.5')
    await user.click(within(dialog).getByRole('button', { name: 'Show stations' }))
    expect(await within(dialog).findByText('Enter a number, 0 or more.')).toBeInTheDocument()
    expect(within(dialog).getByText('Enter a whole number of RWF, 0 or more.')).toBeInTheDocument()
    expect(within(dialog).getByLabelText('Minimum power (kW)')).toHaveAttribute('aria-invalid', 'true')
    expect(urls.length).toBe(before)
    expect(screen.getByRole('dialog')).toBeInTheDocument()
  })

  it('radius: disabled without a location, editable with one (default 25, at most 200)', async () => {
    const geo = mockGeolocation()
    const urls = serve([makeStation()])
    await openMap()
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.grant(-1.95, 30.06))
    await count(1)
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Filters' }))
    const radius = await screen.findByLabelText('Distance (km)')
    expect(radius).toBeEnabled()
    expect(radius).toHaveValue('25')
    await user.clear(radius)
    await user.type(radius, '300')
    await user.click(screen.getByRole('button', { name: 'Show stations' }))
    expect(await screen.findByText('Enter a distance from 1 to 200 km.')).toBeInTheDocument()
    await user.clear(radius)
    await user.type(radius, '80')
    await user.click(screen.getByRole('button', { name: 'Show stations' }))
    await waitFor(() => expect(lastUrl(urls).searchParams.get('radius_km')).toBe('80'))
  })

  it('radius is disabled when there is no location', async () => {
    serve([makeStation()])
    await openMap()
    await count(1)
    await userEvent.click(screen.getByRole('button', { name: 'Filters' }))
    expect(await screen.findByLabelText('Distance (km)')).toBeDisabled()
    expect(screen.getByText(/Distance needs your location/)).toBeInTheDocument()
  })
})

describe('MapPage: filter sheet is keyboard operable and manages focus', () => {
  it('opens with Enter, moves focus in, traps Tab, closes with Escape and gives focus back', async () => {
    serve([makeStation()])
    await openMap()
    await count(1)
    const user = userEvent.setup()
    const opener = screen.getByRole('button', { name: 'Filters' })
    opener.focus()
    await user.keyboard('{Enter}')

    const dialog = await screen.findByRole('dialog', { name: 'Filters' })
    expect(dialog).toHaveAttribute('aria-modal', 'true')
    expect(document.activeElement).toBe(within(dialog).getByRole('heading', { name: 'Filters' }))

    // Tab visits every control inside the sheet, in order, and wraps from the last to the first.
    const order: string[] = []
    for (let i = 0; i < 12; i++) {
      await user.tab()
      expect(dialog.contains(document.activeElement)).toBe(true)
      order.push(document.activeElement!.getAttribute('aria-label') ?? document.activeElement!.textContent ?? document.activeElement!.id)
    }
    expect(order).toContain('Close')
    expect(order).toContain('Show stations')
    expect(order).toContain('Clear all')
    // Shift+Tab from the heading wraps to the last control
    within(dialog).getByRole('heading', { name: 'Filters' }).focus()
    await user.tab({ shift: true })
    expect(document.activeElement).toBe(within(dialog).getByRole('button', { name: 'Clear all' }))
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(document.activeElement).toBe(opener)
  })

  it('works without a mouse: pick a type, toggle with Space, submit with Enter', async () => {
    const urls = serve([makeStation()])
    await openMap()
    await count(1)
    const user = userEvent.setup()
    screen.getByRole('button', { name: 'Filters' }).focus()
    await user.keyboard('{Enter}')
    const dialog = await screen.findByRole('dialog')
    const select = within(dialog).getByLabelText('Connector type')
    select.focus()
    await user.selectOptions(select, 'CHADEMO')
    const power = within(dialog).getByLabelText('Minimum power (kW)')
    power.focus()
    await user.keyboard('50')
    const checkbox = within(dialog).getByLabelText('Available now')
    checkbox.focus()
    await user.keyboard(' ')
    expect(checkbox).toBeChecked()
    power.focus()
    await user.keyboard('{Enter}') // implicit submit from a text field
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const q = lastUrl(urls).searchParams
    expect([q.get('connector_type'), q.get('min_kw'), q.get('available_now')]).toEqual(['CHADEMO', '50', 'true'])
  })

  it('the close button and a click on the backdrop close it too', async () => {
    serve([makeStation()])
    await openMap()
    await count(1)
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Filters' }))
    await user.click(await screen.findByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await user.click(screen.getByRole('button', { name: 'Filters' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.mouseDown(dialog.parentElement!)
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('does not let the page behind scroll while open, and restores it', async () => {
    serve([makeStation()])
    await openMap()
    await count(1)
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Filters' }))
    await screen.findByRole('dialog')
    expect(document.body.style.overflow).toBe('hidden')
    await user.keyboard('{Escape}')
    await waitFor(() => expect(document.body.style.overflow).toBe(''))
  })
})

describe('MapPage: states', () => {
  it('shows skeletons while loading', async () => {
    let release!: () => void
    const gate = new Promise<void>((r) => (release = r))
    server.use(
      http.get('*/api/v1/stations', async () => {
        await gate
        return apiOk([makeStation()], { total: 1, limit: 50, offset: 0 })
      }),
    )
    await openMap()
    const loading = await within(screen.getByRole('region', { name: 'Stations' })).findByRole('status')
    expect(loading).toHaveAttribute('aria-busy', 'true')
    expect(loading).toHaveTextContent('Loading stations…')
    release()
    await count(1)
    expect(within(screen.getByRole('region', { name: 'Stations' })).queryByRole('status')).toBeNull()
  })

  it('empty: says no stations match and offers Clear all when filters are on', async () => {
    serve([])
    await openMap('/?min_kw=150')
    expect((await screen.findAllByText('No stations match')).length).toBeGreaterThan(0)
    expect(screen.getByText('Try another search, a larger distance or fewer filters.')).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Clear all' }).length).toBeGreaterThan(0)
  })

  it('empty without filters has no Clear all', async () => {
    serve([])
    await openMap()
    expect((await screen.findAllByText('No stations match')).length).toBeGreaterThan(0)
    expect(screen.queryByRole('button', { name: 'Clear all' })).toBeNull()
  })

  it('error: shows the message with Try again, and recovers', async () => {
    let fail = true
    server.use(http.get('*/api/v1/stations', () => (fail ? apiError(400, 'invalid_filter', 'bad') : apiOk([makeStation()], { total: 1, limit: 50, offset: 0 }))))
    await openMap()
    const alert = await within(screen.getByRole('region', { name: 'Stations' })).findByRole('alert')
    expect(alert).toHaveTextContent('Could not load the stations.')
    expect(alert).toHaveTextContent('One of the filters is not valid')
    fail = false
    await userEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    await count(1)
    expect(within(mapMain()).queryByText('Could not load the stations.', { selector: 'p' })).toBeNull()
  })

  it('a server error (after the automatic retries) shows a generic message, not the raw one', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    server.use(http.get('*/api/v1/stations', () => HttpResponse.json({ error: { code: 'internal_error', message: 'pq: connection refused', request_id: 'r' } }, { status: 500 })))
    await openMap()
    await vi.advanceTimersByTimeAsync(4000)
    const alert = await within(screen.getByRole('region', { name: 'Stations' })).findByRole('alert')
    expect(alert).not.toHaveTextContent('pq:')
    expect(alert).toHaveTextContent('Something went wrong on our side')
  })

  it('Load more fetches the next page with offset and shows how many are loaded', async () => {
    const all = makeStations(120)
    const urls = serve(all)
    await openMap()
    await screen.findByText('Showing 50 of 120')
    expect(screen.getAllByRole('article')).toHaveLength(50)
    expect(urls[0]!.searchParams.get('limit')).toBe('50')
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await screen.findByText('Showing 100 of 120')
    expect(lastUrl(urls).searchParams.get('offset')).toBe('50')
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(120))
    expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull()
    expect(await count(120)).toBeInTheDocument()
  })

  it('refreshes the list every 30 seconds', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const station = makeStation({ name: 'Dove Hotel Kigali', connectors: [makeConnector({ status: 'available' })] })
    let current = station
    const urls: URL[] = []
    server.use(
      http.get('*/api/v1/stations', ({ request }) => {
        urls.push(new URL(request.url))
        return apiOk([current], { total: 1, limit: 50, offset: 0 })
      }),
    )
    await openMap()
    await count(1)
    expect(within(screen.getByRole('region', { name: 'Stations' })).getByText('Available')).toBeInTheDocument()
    current = { ...station, connectors: [{ ...station.connectors[0]!, status: 'offline' }] }
    await vi.advanceTimersByTimeAsync(30_500)
    await waitFor(() => expect(urls.length).toBeGreaterThanOrEqual(2))
    expect(await within(screen.getByRole('region', { name: 'Stations' })).findByText('Offline')).toBeInTheDocument()
  })
})

describe('MapPage: languages', () => {
  it.each([
    ['rw', 'Muyunguruzi', 'Shakisha ukoresheje izina cyangwa aderesi', 'Kiraboneka'],
    ['fr', 'Filtres', 'Rechercher par nom ou adresse', 'Disponible'],
  ] as const)('speaks %s on the map screen', async (lng, filters, search, available) => {
    await setLanguage(lng)
    serve([makeStation()])
    await openMap()
    expect(await screen.findByRole('button', { name: filters })).toBeInTheDocument()
    expect(screen.getByRole('searchbox', { name: search })).toBeInTheDocument()
    // the station's badge, and the colour key on the map
    expect((await screen.findAllByText(available)).length).toBeGreaterThanOrEqual(1)
  })
})
