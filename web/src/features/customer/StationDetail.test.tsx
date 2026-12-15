import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { MemoryRouter } from 'react-router'
import { renderApp, signedOut } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { makeConnector, makeStation } from '../../test/stations'
import { mockGeolocation, mockPermission } from '../../test/geolocation'
import { setLanguage } from '../../i18n'
import { connectWs, type WsEvent, type WsOptions } from '../../lib/ws'
import { OpeningHours } from './OpeningHours'
import type { ConnectorStatusEvent, StationDto } from './stationTypes'

// The real socket needs a signed-in ticket; here the test drives the events.
vi.mock('../../lib/ws', () => ({ connectWs: vi.fn() }))

let socket: {
  topic: string
  /** A server event; `seq` counts up per connection unless the test sets it. */
  emit: (e: Partial<WsEvent<ConnectorStatusEvent>>) => void
  opts: WsOptions
  /** The connection (re)opens: the server's sequence starts over and the client is told. */
  open: () => void
}
const closeSocket = vi.fn()

beforeEach(() => {
  closeSocket.mockClear()
  vi.mocked(connectWs).mockImplementation(((topic: string, onEvent: (e: WsEvent<ConnectorStatusEvent>) => void, opts: WsOptions = {}) => {
    let seq = 0
    socket = {
      topic,
      opts,
      emit: (e) => onEvent({ topic, type: 'connector.status', seq: ++seq, data: { connector_id: '', status: '' }, ...e }),
      open: () => {
        seq = 0
        opts.onOpen?.()
      },
    }
    return { close: closeSocket }
  }) as unknown as typeof connectWs)
})

afterEach(() => {
  vi.useRealTimers()
})

function serve(station: StationDto) {
  let current = station
  const hits: string[] = []
  server.use(
    http.get('*/api/v1/stations/:id', ({ params }) => {
      hits.push(String(params.id))
      return apiOk(current)
    }),
  )
  return { hits, set: (s: StationDto) => (current = s) }
}

async function openDetail(station: StationDto) {
  signedOut()
  const api = serve(station)
  const view = renderApp(`/stations/${station.id}`)
  await screen.findByRole('heading', { level: 1, name: station.name })
  return { ...api, ...view }
}

/** The page content (the toast live regions outside it are also role=alert/status). */
const main = () => document.querySelector('main') as HTMLElement

const evt = (connector_id: string, status: string) => ({ type: 'connector.status', data: { connector_id, status } })

describe('StationDetail', () => {
  it('occupiedShowsDurationAndUnconfirmedLabel: "In use" plus the unconfirmed note, and no promise of an end time', async () => {
    const station = makeStation({
      connectors: [makeConnector({ number: 1, status: 'occupied' }), makeConnector({ number: 2, status: 'charging' })],
    })
    await openDetail(station)
    const rows = screen.getAllByText('In use')
    expect(rows).toHaveLength(2)
    expect(screen.getByText('Availability is not confirmed until the charger reports it.')).toBeInTheDocument()

    // Nothing that says when a connector will be free: no clock times, durations or estimates.
    const text = main().textContent!.replace('Availability is not confirmed until the charger reports it.', '')
    expect(text).not.toMatch(/\b(eta|estimated|until|ready (at|by)|free (at|in)|finish(es)? (at|in)|left|remaining|minutes?|mins?\b|hours? left)\b/i)
    expect(text).not.toMatch(/\bin \d+\s*(min|h)/i)
    expect(screen.queryByText('Available')).toBeNull()
  })

  it('does not show the unconfirmed note when nothing is in use', async () => {
    await openDetail(makeStation({ connectors: [makeConnector({ status: 'available' }), makeConnector({ status: 'offline' })] }))
    expect(screen.queryByText(/not confirmed until the charger reports/)).toBeNull()
  })

  it('offline, unavailable and faulted show their own labels, never "Available"', async () => {
    await openDetail(
      makeStation({
        connectors: [makeConnector({ number: 1, status: 'offline' }), makeConnector({ number: 2, status: 'unavailable' }), makeConnector({ number: 3, status: 'faulted' })],
      }),
    )
    expect(screen.getByText('Offline')).toBeInTheDocument()
    expect(screen.getByText('Unavailable')).toBeInTheDocument()
    expect(screen.getByText('Fault')).toBeInTheDocument()
    expect(screen.queryByText('Available')).toBeNull()
  })

  it('a status the app does not know is shown as Unavailable', async () => {
    const station = makeStation({ connectors: [makeConnector({ status: 'ready-soon' as never })] })
    await openDetail(station)
    expect(screen.getByText('Unavailable')).toBeInTheDocument()
    expect(screen.queryByText('Available')).toBeNull()
  })

  it('shows "Live status unverified" when status_verified is false', async () => {
    await openDetail(makeStation({ status_verified: false, connectors: [makeConnector({ status: 'offline' })] }))
    expect(screen.getAllByText('Live status unverified').length).toBeGreaterThan(0)
    expect(screen.getByText(/cannot confirm the status/)).toBeInTheDocument()
  })

  it('shows each connector with number, plug, power, price, and the simulated badge', async () => {
    await openDetail(
      makeStation({
        connectors: [
          makeConnector({ number: 1, type: 'GBT_AC', max_power_kw: 7, price_per_kwh: 350, simulated: true }),
          makeConnector({ number: 2, type: 'CHADEMO', max_power_kw: 50, price_per_kwh: null }),
        ],
      }),
    )
    const first = screen.getByText('Connector 1').closest('li')!
    expect(within(first).getByText(/GB\/T AC · 7 kW · 350 RWF\/kWh/)).toBeInTheDocument()
    expect(within(first).getByText('Simulated')).toBeInTheDocument()
    const second = screen.getByText('Connector 2').closest('li')!
    expect(within(second).getByText(/CHAdeMO · 50 kW · Price not available/)).toBeInTheDocument()
    expect(within(second).queryByText('Simulated')).toBeNull()
  })

  it('header: name, operator; and the actions: Charge here → charge flow, Directions in a new tab, support email', async () => {
    const station = makeStation({ name: 'Dove Hotel Kigali', operator: 'Dove Hotel', lat: -1.9441, lng: 30.0619 })
    await openDetail(station)
    expect(screen.getByRole('heading', { level: 1, name: 'Dove Hotel Kigali' })).toBeInTheDocument()
    expect(screen.getAllByText(/Dove Hotel/).length).toBeGreaterThan(1)
    expect(screen.getByRole('link', { name: /Charge here/ })).toHaveAttribute('href', `/stations/${station.id}/charge`)
    const directions = screen.getByRole('link', { name: /Directions to Dove Hotel Kigali/ })
    expect(directions).toHaveAttribute('href', 'https://www.google.com/maps/dir/?api=1&destination=-1.9441,30.0619')
    expect(directions).toHaveAttribute('rel', 'noopener noreferrer')
    expect(screen.getByRole('link', { name: 'info@enebularw.com' })).toHaveAttribute('href', 'mailto:info@enebularw.com')
  })

  it('photos: a gallery with alt text, empty state when there are none, and no non-web URLs', async () => {
    const { unmount } = await openDetail(makeStation({ photos: ['https://cdn.example.test/a.jpg', 'javascript:alert(1)', '//evil.example/x.jpg', 'http://insecure.example/y.jpg', 'data:image/png;base64,AAAA', '/media/b.jpg'] }))
    const imgs = screen.getAllByRole('img', { name: /Photo \d of Dove Hotel Kigali/ })
    expect(imgs.map((i) => i.getAttribute('src'))).toEqual(['https://cdn.example.test/a.jpg', '/media/b.jpg'])
    unmount()
    await openDetail(makeStation({ photos: [] }))
    expect(screen.getByText('No photos yet.')).toBeInTheDocument()
  })

  it('amenities: translated chips, or "none listed"', async () => {
    const { unmount } = await openDetail(makeStation({ amenities: ['toilets', 'parking'] }))
    expect(screen.getByText('Toilets')).toBeInTheDocument()
    expect(screen.getByText('Parking')).toBeInTheDocument()
    unmount()
    await openDetail(makeStation({ amenities: [] }))
    expect(screen.getByText('No amenities listed.')).toBeInTheDocument()
  })

  it('shows distance only when the person already allowed location, and never asks', async () => {
    mockPermission('prompt')
    const geo = mockGeolocation()
    const { unmount } = await openDetail(makeStation({ lat: -1.9441, lng: 30.0619 }))
    expect(geo.getCurrentPosition).not.toHaveBeenCalled() // no prompt on the detail page
    expect(screen.queryByText(/away/)).toBeNull()
    unmount()

    mockPermission('granted')
    const geo2 = mockGeolocation()
    await openDetail(makeStation({ lat: -1.9441, lng: 30.0619 }))
    await waitFor(() => expect(geo2.pending()).toBe(1))
    act(() => geo2.grant(-1.9441, 30.0719)) // about 1.1 km east
    expect(await screen.findByText(/1\.1 km away/)).toBeInTheDocument()
  })

  it('404: says the station does not exist and offers the map', async () => {
    signedOut()
    server.use(http.get('*/api/v1/stations/:id', () => apiError(404, 'not_found', 'We could not find that.')))
    renderApp('/stations/00000000-0000-7000-8000-000000000000')
    expect(await screen.findByText('Station not found')).toBeInTheDocument()
    expect(screen.getAllByRole('link', { name: 'Back to the map' }).length).toBeGreaterThan(0)
  })

  it('a failed load shows an error with Try again', async () => {
    signedOut()
    const station = makeStation()
    let fail = true
    server.use(http.get('*/api/v1/stations/:id', () => (fail ? apiError(400, 'invalid_filter', 'x') : apiOk(station))))
    renderApp(`/stations/${station.id}`)
    expect(await within(main()).findByRole('alert')).toHaveTextContent('Could not load this station.')
    fail = false
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByRole('heading', { level: 1, name: station.name })).toBeInTheDocument()
  })

  it('shows a skeleton while loading', async () => {
    signedOut()
    server.use(http.get('*/api/v1/stations/:id', async () => HttpResponse.json({ data: makeStation() }, { status: 200 })))
    renderApp('/stations/x')
    expect(await within(main()).findByRole('status')).toHaveAttribute('aria-busy', 'true')
  })
})

describe('live status', () => {
  it('subscribes to station:<id> and closes the socket when the page closes', async () => {
    const station = makeStation()
    const { unmount } = await openDetail(station)
    expect(connectWs).toHaveBeenCalledWith(`station:${station.id}`, expect.any(Function), expect.any(Object))
    expect(closeSocket).not.toHaveBeenCalled()
    unmount()
    expect(closeSocket).toHaveBeenCalledTimes(1)
  })

  it('a connector.status event updates that connector\'s badge, and only that one', async () => {
    const a = makeConnector({ number: 1, status: 'available' })
    const b = makeConnector({ number: 2, status: 'available' })
    await openDetail(makeStation({ connectors: [a, b] }))
    const rowA = () => screen.getByText('Connector 1').closest('li')!
    const rowB = () => screen.getByText('Connector 2').closest('li')!
    expect(within(rowA()).getByText('Available')).toBeInTheDocument()

    act(() => socket.emit(evt(a.id, 'charging')))
    expect(await within(rowA()).findByText('In use')).toBeInTheDocument()
    expect(within(rowB()).getByText('Available')).toBeInTheDocument()
    // the unconfirmed note appears with the first busy connector
    expect(screen.getByText(/not confirmed until the charger reports/)).toBeInTheDocument()

    act(() => socket.emit(evt(a.id, 'offline')))
    expect(await within(rowA()).findByText('Offline')).toBeInTheDocument()
    expect(screen.queryByText(/not confirmed until the charger reports/)).toBeNull()
  })

  it('ignores events of other types, for unknown connectors, or malformed; an unknown status becomes Unavailable', async () => {
    const a = makeConnector({ number: 1, status: 'available' })
    await openDetail(makeStation({ connectors: [a] }))
    const row = () => screen.getByText('Connector 1').closest('li')!
    act(() => socket.emit({ type: 'session.updated', data: { connector_id: a.id, status: 'offline' } }))
    act(() => socket.emit(evt('not-a-connector', 'offline')))
    act(() => socket.emit({ type: 'connector.status', data: null as never }))
    // a real update after the junk proves the junk was processed (and ignored), not just late
    act(() => socket.emit(evt(a.id, 'Plugged-in?')))
    expect(await within(row()).findByText('Unavailable')).toBeInTheDocument()
    expect(within(row()).queryByText('Offline')).toBeNull()
    expect(within(row()).queryByText('Available')).toBeNull()
  })

  it('refetches when the socket opens and on every reconnect, so a missed event is reconciled', async () => {
    const a = makeConnector({ number: 1, status: 'available' })
    const station = makeStation({ connectors: [a] })
    const { hits, set } = await openDetail(station)
    const before = hits.length
    set({ ...station, connectors: [{ ...a, status: 'faulted' }] })
    await act(async () => socket.open())
    await waitFor(() => expect(hits.length).toBeGreaterThan(before))
    expect(await screen.findByText('Fault')).toBeInTheDocument()

    // a reconnect: the client is told through onOpen and then onReconnect; that is one request, not two
    const beforeReconnect = hits.length
    set({ ...station, connectors: [{ ...a, status: 'occupied' }] })
    await act(async () => {
      socket.open()
      socket.opts.onReconnect?.()
    })
    expect(await screen.findByText('In use')).toBeInTheDocument()
    expect(hits.length).toBe(beforeReconnect + 1)
  })

  it('polls every 30 s when no socket event arrives (the fallback, and the only path for visitors who are not signed in)', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const a = makeConnector({ number: 1, status: 'available' })
    const station = makeStation({ connectors: [a] })
    const { hits, set } = await openDetail(station)
    expect(hits).toHaveLength(1)

    set({ ...station, connectors: [{ ...a, status: 'occupied' }] })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(29_000)
    })
    expect(hits).toHaveLength(1) // not yet
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2_000)
    })
    await waitFor(() => expect(hits).toHaveLength(2))
    expect(await screen.findByText('In use')).toBeInTheDocument()
  })
})

/** A station endpoint whose next response can be held back, like a slow poll. Each response is the server's state when the request ARRIVED. */
function serveHeldable(station: StationDto) {
  let current = station
  let hold: Promise<void> | null = null
  const arrived: number[] = []
  let completed = 0
  server.use(
    http.get('*/api/v1/stations/:id', async () => {
      const snapshot = current
      arrived.push(arrived.length + 1)
      if (hold) {
        const h = hold
        hold = null
        await h
      }
      completed++
      return apiOk(snapshot)
    }),
  )
  return {
    arrived: () => arrived.length,
    completed: () => completed,
    set: (s: StationDto) => (current = s),
    /** The next request is held until the returned function is called. */
    holdNext: () => {
      let release!: () => void
      hold = new Promise<void>((r) => (release = r))
      return release
    },
  }
}

/** Lets React Query deliver its pending notifications. */
const settle = () =>
  act(async () => {
    await new Promise((r) => setTimeout(r, 40))
  })

describe('live status ordering: a newer event is never overwritten by an older response', () => {
  async function open(a: ReturnType<typeof makeConnector>) {
    signedOut()
    const station = makeStation({ connectors: [a, makeConnector({ number: 2, status: 'available' })] })
    const api = serveHeldable(station)
    renderApp(`/stations/${station.id}`)
    await screen.findByRole('heading', { level: 1, name: station.name })
    return { station, ...api, row: () => screen.getByText('Connector 1').closest('li')! }
  }

  it('a poll that started before the event does not bring the old status back', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const a = makeConnector({ number: 1, status: 'available' })
    const { arrived, completed, holdNext, row, set, station } = await open(a)

    const release = holdNext()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_500) // the poll fires and is held at the server
    })
    await waitFor(() => expect(arrived()).toBe(2))

    act(() => socket.emit(evt(a.id, 'charging')))
    expect(await within(row()).findByText('In use')).toBeInTheDocument()

    release() // the old poll answers now, with the state from before the event
    await waitFor(() => expect(completed()).toBe(2))
    await settle()
    expect(within(row()).getByText('In use')).toBeInTheDocument()
    expect(within(row()).queryByText('Available')).toBeNull()

    // The next poll starts after the event, so the server's word wins again.
    set({ ...station, connectors: [{ ...a, status: 'offline' }, station.connectors[1]!] })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_500)
    })
    expect(await within(row()).findByText('Offline')).toBeInTheDocument()
  })

  it('the snapshot requested right after subscribing may answer with older state; an event that came in meanwhile still wins', async () => {
    const a = makeConnector({ number: 1, status: 'available' })
    const { arrived, completed, holdNext, row } = await open(a)

    const release = holdNext()
    await act(async () => socket.open())
    await waitFor(() => expect(arrived()).toBe(2))

    act(() => socket.emit(evt(a.id, 'charging')))
    expect(await within(row()).findByText('In use')).toBeInTheDocument()
    release()
    await waitFor(() => expect(completed()).toBe(2))
    await settle()
    expect(within(row()).getByText('In use')).toBeInTheDocument()
  })

  it('an event the snapshot already includes is not applied twice over newer data', async () => {
    const a = makeConnector({ number: 1, status: 'available' })
    const { station, set, row, completed } = await open(a)
    // event first, then a snapshot requested AFTER it (the server has moved on to "offline")
    act(() => socket.emit(evt(a.id, 'charging')))
    expect(await within(row()).findByText('In use')).toBeInTheDocument()
    set({ ...station, connectors: [{ ...a, status: 'offline' }, station.connectors[1]!] })
    await act(async () => socket.open())
    await waitFor(() => expect(completed()).toBeGreaterThanOrEqual(2))
    expect(await within(row()).findByText('Offline')).toBeInTheDocument()
  })

  it('ignores events that arrive out of order or twice (seq not above the last one)', async () => {
    const a = makeConnector({ number: 1, status: 'available' })
    const { row } = await open(a)
    act(() => socket.emit({ ...evt(a.id, 'charging'), seq: 5 }))
    expect(await within(row()).findByText('In use')).toBeInTheDocument()

    act(() => socket.emit({ ...evt(a.id, 'offline'), seq: 4 })) // older: ignored
    act(() => socket.emit({ ...evt(a.id, 'faulted'), seq: 5 })) // duplicate: ignored
    await settle()
    expect(within(row()).getByText('In use')).toBeInTheDocument()

    act(() => socket.emit({ ...evt(a.id, 'offline'), seq: 6 }))
    expect(await within(row()).findByText('Offline')).toBeInTheDocument()
  })

  it('ignores an event without a usable seq', async () => {
    const a = makeConnector({ number: 1, status: 'available' })
    const { row } = await open(a)
    act(() => socket.emit({ ...evt(a.id, 'charging'), seq: undefined as never }))
    act(() => socket.emit({ ...evt(a.id, 'charging'), seq: 'x' as never }))
    act(() => socket.emit({ ...evt(a.id, 'charging'), seq: Number.NaN }))
    await settle()
    expect(within(row()).getByText('Available')).toBeInTheDocument()
  })

  it('a new connection starts the sequence over: seq 1 is accepted again after (re)opening', async () => {
    const a = makeConnector({ number: 1, status: 'available' })
    const { row } = await open(a)
    act(() => socket.emit({ ...evt(a.id, 'charging'), seq: 40 }))
    expect(await within(row()).findByText('In use')).toBeInTheDocument()
    await act(async () => socket.open()) // server restarted its counter
    act(() => socket.emit({ ...evt(a.id, 'faulted'), seq: 1 }))
    expect(await within(row()).findByText('Fault')).toBeInTheDocument()
  })

  it('an event for an unknown connector changes nothing and is not kept', async () => {
    const a = makeConnector({ number: 1, status: 'available' })
    const { row } = await open(a)
    act(() => socket.emit(evt('ghost', 'offline')))
    await settle()
    expect(within(row()).getByText('Available')).toBeInTheDocument()
    expect(screen.queryByText('Offline')).toBeNull()
  })
})

describe('StationDetail: a failed refresh is not silent', () => {
  it('keeps the last known status with a polite note saying when it was updated, and clears it when a refresh works', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.setSystemTime(new Date('2026-12-14T10:00:00Z')) // 12:00 in Kigali
    signedOut()
    const station = makeStation({ connectors: [makeConnector({ number: 1, status: 'occupied' })] })
    let fail = false
    server.use(http.get('*/api/v1/stations/:id', () => (fail ? apiError(400, 'invalid_filter', 'x') : apiOk(station))))
    renderApp(`/stations/${station.id}`)
    await screen.findByRole('heading', { level: 1, name: station.name })
    expect(screen.queryByText(/Couldn't refresh/)).toBeNull()

    fail = true
    await vi.advanceTimersByTimeAsync(30_500)
    const note = await screen.findByText("Couldn't refresh — showing the last known status (updated 12:00).")
    expect(note.closest('[aria-live="polite"]')).not.toBeNull()
    expect(screen.getByText('In use')).toBeInTheDocument() // the last known status stays on screen
    expect(within(main()).queryByRole('alert')).toBeNull() // and nothing blocks the page

    fail = false
    await vi.advanceTimersByTimeAsync(30_500)
    await waitFor(() => expect(screen.queryByText(/Couldn't refresh/)).toBeNull())
  })
})

describe('OpeningHours', () => {
  const week = {
    mon: { open: '08:00', close: '22:00' },
    tue: { open: '08:00', close: '22:00' },
    sat: 'closed',
  } as const

  function renderHours(now: Date, lng?: 'en' | 'fr' | 'rw') {
    return (async () => {
      if (lng) await setLanguage(lng)
      return render(
        <MemoryRouter>
          <OpeningHours hours={week} now={now} />
        </MemoryRouter>,
      )
    })()
  }

  it('lists the seven weekdays, treats unlisted days as closed and highlights today (Kigali time)', async () => {
    await renderHours(new Date('2026-12-14T10:00:00Z')) // Monday
    const rows = screen.getAllByRole('row')
    expect(rows).toHaveLength(7)
    expect(within(rows[0]!).getByText('Monday')).toBeInTheDocument()
    expect(within(rows[0]!).getByText('08:00–22:00')).toBeInTheDocument()
    expect(within(rows[2]!).getByText('Closed')).toBeInTheDocument() // wednesday not listed
    expect(within(rows[5]!).getByText('Closed')).toBeInTheDocument() // saturday "closed"
    const today = rows.filter((r) => r.getAttribute('aria-current') === 'date')
    expect(today).toHaveLength(1)
    expect(within(today[0]!).getByText('Monday')).toBeInTheDocument()
    expect(within(today[0]!).getByText('Today')).toBeInTheDocument()
  })

  it('highlights the next day just after midnight in Kigali, which is still the old day in UTC', async () => {
    await renderHours(new Date('2026-12-14T22:30:00Z')) // 00:30 Tuesday in Kigali
    const today = screen.getAllByRole('row').filter((r) => r.getAttribute('aria-current') === 'date')
    expect(within(today[0]!).getByText('Tuesday')).toBeInTheDocument()
  })

  it.each([
    ['fr', 'Lundi', 'Fermée'],
    ['rw', 'Kuwa mbere', 'Ifunze'],
  ] as const)('translates the weekday names (%s)', async (lng, monday, closed) => {
    await renderHours(new Date('2026-12-14T10:00:00Z'), lng)
    expect(screen.getByText(monday)).toBeInTheDocument()
    expect(screen.getAllByText(closed).length).toBeGreaterThan(0)
  })

  it('says "Open 24 hours" for 24h stations and "not provided" without hours', async () => {
    const { unmount } = render(<OpeningHours hours={{ '24h': true }} />)
    expect(screen.getByText('Open 24 hours')).toBeInTheDocument()
    unmount()
    render(<OpeningHours hours={null} />)
    expect(screen.getByText('Opening hours not provided')).toBeInTheDocument()
  })
})
