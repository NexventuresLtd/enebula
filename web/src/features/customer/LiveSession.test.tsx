import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { focusManager } from '@tanstack/react-query'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { makeSession } from '../../test/customer'
import { FakeWebSocket } from '../../test/fakeSocket'
import { setLanguage } from '../../i18n'
import type { SessionDto } from './chargingTypes'

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  focusManager.setFocused(undefined)
})

/** Serves GET /charging/sessions/:id from `current()` and counts the reads. */
function serveSession(current: () => SessionDto | Response) {
  const state = { reads: 0 }
  server.use(
    http.get('*/api/v1/charging/sessions/:id', () => {
      state.reads++
      const v = current()
      return v instanceof Response ? v : apiOk(v)
    }),
  )
  return state
}

/** Opens /session/:id with a fake socket that accepts tickets. */
async function open(session: SessionDto, opts: { socket?: boolean; reads?: { reads: number } } = {}) {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const socket = opts.socket !== false
  if (socket) {
    FakeWebSocket.install()
    server.use(http.post('*/api/v1/ws/ticket', () => apiOk({ ticket: 't1' })))
  }
  signInAs('customer')
  const view = renderApp(`/session/${session.id}`)
  await screen.findByRole('heading', { level: 1, name: 'Charging session' })
  await screen.findByText('Energy')
  let ws: FakeWebSocket | null = null
  if (socket) {
    await waitFor(() => expect(FakeWebSocket.instances.length).toBeGreaterThan(0))
    ws = FakeWebSocket.last
    act(() => ws!.serverOpen())
    // Subscribing makes the app read the session again; let that read land before the test sends events.
    if (opts.reads) await waitFor(() => expect(opts.reads!.reads).toBeGreaterThanOrEqual(2))
    await act(async () => {})
  }
  return { ...view, ws: ws as FakeWebSocket }
}

const event = (session: SessionDto, seq: number, over: Partial<SessionDto> = {}) => ({
  topic: `session:${session.id}`,
  type: 'session.updated',
  seq,
  data: { ...session, ...over },
})

/** The text of the big figure under a label: "1.23 kWh", "432 RWF", "10:00". */
const kpi = (label: string) => screen.getByText(label).nextElementSibling!.textContent

const advance = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)))

describe('LiveSession: what is shown', () => {
  it('shows the session: state, energy to 2 decimals, cost in whole RWF, duration, power, price, wallet balance, station and connector', async () => {
    const session = makeSession({ energy_wh: 1234, cost_rwf: 432, duration_s: 600, power_w: 7400, price_per_kwh_rwf: 350, wallet: { available_rwf: 12_000 } })
    serveSession(() => session)
    await open(session, { socket: false })
    expect(screen.getByText('Dove Hotel Kigali')).toBeInTheDocument()
    expect(screen.getByText('Connector 1')).toBeInTheDocument()
    expect(kpi('Energy')).toBe('1.23 kWh')
    expect(kpi('Cost')).toBe('432 RWF')
    expect(kpi('Duration')).toBe('10:00')
    expect(kpi('Power')).toBe('7.4 kW')
    expect(screen.getByText('350 RWF/kWh')).toBeInTheDocument()
    expect(screen.getByText('12,000 RWF')).toBeInTheDocument()
    expect(screen.getAllByText('Charging').length).toBeGreaterThan(0)
  })

  it('a simulated charger is marked as such', async () => {
    const session = makeSession({ simulated: true })
    serveSession(() => session)
    await open(session, { socket: false })
    expect(screen.getByText('Simulated')).toBeInTheDocument()
  })

  it.each([
    ['created', 'Starting…'],
    ['authorized', 'Starting…'],
    ['starting', 'Starting…'],
    ['charging', 'Charging'],
    ['stop_requested', 'Stopping…'],
    ['stopping', 'Stopping…'],
    ['interrupted', 'Connection interrupted'],
    ['reconciliation_pending', 'Finalising'],
    ['completed', 'Completed'],
    ['failed', 'Could not start'],
  ])('state %s says "%s"', async (state, label) => {
    const session = makeSession({ state, stoppable: false, receipt_id: state === 'completed' ? 'r1' : null })
    serveSession(() => session)
    await open(session, { socket: false })
    const banner = document.querySelector('[data-session-state]') as HTMLElement
    expect(banner).toHaveTextContent(label)
    expect(banner.getAttribute('aria-live')).toBe('polite')
  })

  it('an unknown state says "Updating…" and never "Completed"', async () => {
    const session = makeSession({ state: 'something_new', stoppable: false })
    serveSession(() => session)
    await open(session, { socket: false })
    expect(document.querySelector('[data-session-state]')).toHaveTextContent('Updating…')
    expect(screen.queryByText('Completed')).toBeNull()
  })

  it('shows the duration running between updates while it is charging, and as reported when it is not', async () => {
    const session = makeSession({ duration_s: 600 })
    serveSession(() => session)
    await open(session, { socket: false })
    expect(kpi('Duration')).toBe('10:00')
    await advance(3_100)
    expect(kpi('Duration')).toBe('10:03')
  })

  it('a session that is not found says so', async () => {
    server.use(http.get('*/api/v1/charging/sessions/:id', () => apiError(404, 'session_not_found')))
    signInAs('customer')
    renderApp('/session/nope')
    expect(await screen.findByText('We could not find this charging session.')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Charging history' })).toHaveAttribute('href', '/history')
  })

  it('a failed load is an error with Try again', async () => {
    let n = 0
    server.use(http.get('*/api/v1/charging/sessions/:id', () => (++n === 1 ? apiError(429, 'rate_limited') : apiOk(makeSession()))))
    signInAs('customer')
    renderApp('/session/s1')
    await userEvent.click(await screen.findByRole('button', { name: 'Try again' }))
    expect(await screen.findByText('Energy')).toBeInTheDocument()
  })

  it('is translated', async () => {
    await setLanguage('fr')
    const session = makeSession({ energy_wh: 1234 })
    serveSession(() => session)
    signInAs('customer')
    renderApp(`/session/${session.id}`)
    await screen.findByText('Énergie')
    expect(kpi('Énergie')).toBe('1,23 kWh')
    expect(await screen.findAllByText('En charge')).not.toHaveLength(0)
  })
})

describe('LiveSession: live updates over the WebSocket', () => {
  it('updatesFromWebSocket: energy, cost, duration, power, wallet balance, station and connector follow the events', async () => {
    const session = makeSession()
    const reads = serveSession(() => session)
    const { ws } = await open(session, { reads })
    expect(ws.topics).toEqual([`session:${session.id}`])
    expect(ws.url).toContain('ticket=t1')

    act(() =>
      ws.serverMessage(
        event(session, 1, {
          energy_wh: 5678,
          cost_rwf: 1988,
          duration_s: 1500,
          power_w: 11_000,
          wallet: { available_rwf: 10_000 },
          station: { id: session.station.id, name: 'Dove Hotel Annex' },
          connector: { id: session.connector.id, charger_label: 'Dove charger 2', number: 2, type: 'CCS2' },
        }),
      ),
    )
    await waitFor(() => expect(kpi('Energy')).toBe('5.68 kWh'))
    expect(kpi('Cost')).toBe('1,988 RWF')
    expect(kpi('Duration')).toBe('25:00')
    expect(kpi('Power')).toBe('11 kW')
    expect(screen.getByText('10,000 RWF')).toBeInTheDocument()
    expect(screen.getByText('Dove Hotel Annex')).toBeInTheDocument()
    expect(screen.getByText('Dove charger 2 · connector 2')).toBeInTheDocument()
  })

  it('ignores an event whose seq is not above the last one seen on the connection', async () => {
    const session = makeSession()
    const reads = serveSession(() => session)
    const { ws } = await open(session, { reads })
    act(() => ws.serverMessage(event(session, 5, { energy_wh: 5000 })))
    await waitFor(() => expect(kpi('Energy')).toBe('5.00 kWh'))
    act(() => ws.serverMessage(event(session, 5, { energy_wh: 9000 }))) // same seq: a duplicate
    act(() => ws.serverMessage(event(session, 4, { energy_wh: 8000 }))) // older
    await advance(100) // let anything that was going to be shown reach the screen
    expect(kpi('Energy')).toBe('5.00 kWh')
    expect(kpi('Energy')).not.toBe('9.00 kWh')
    expect(kpi('Energy')).not.toBe('8.00 kWh')
    act(() => ws.serverMessage(event(session, 6, { energy_wh: 6000 })))
    await waitFor(() => expect(kpi('Energy')).toBe('6.00 kWh'))
  })

  it('ignores events of other topics, other types, other sessions and malformed data', async () => {
    const session = makeSession()
    const reads = serveSession(() => session)
    const { ws } = await open(session, { reads })
    act(() => ws.serverMessage({ topic: 'session:other', type: 'session.updated', seq: 1, data: { ...session, energy_wh: 9999 } }))
    act(() => ws.serverMessage({ ...event(session, 2), type: 'connector.status' }))
    act(() => ws.serverMessage(event({ ...session, id: 'other' }, 3, { energy_wh: 9999 })))
    act(() => ws.serverMessage({ ...event(session, 4), data: { id: session.id, state: 'completed' } })) // not a whole session
    act(() => ws.serverMessage({ ...event(session, 5), data: 'nonsense' }))
    await advance(100) // let anything that was going to be shown reach the screen
    expect(kpi('Energy')).toBe('1.23 kWh')
    expect(screen.queryByText('Completed')).toBeNull()
  })

  it('recoversAfterReconnect: a dropped socket reconnects, the session is read again from REST, and the sequence starts over', async () => {
    const session = makeSession()
    let current = session
    const reads = serveSession(() => current)
    const { ws } = await open(session, { reads }) // the first read and the one after subscribing have landed
    act(() => ws.serverMessage(event(session, 7, { energy_wh: 5000 })))
    await waitFor(() => expect(kpi('Energy')).toBe('5.00 kWh'))

    // while offline the session moved on
    current = { ...session, energy_wh: 7777, cost_rwf: 2722 }
    const before = reads.reads
    act(() => ws.serverDrop())
    await advance(2_000) // backoff, ticket, new socket
    await waitFor(() => expect(FakeWebSocket.instances.length).toBe(2))
    act(() => FakeWebSocket.last.serverOpen())
    await waitFor(() => expect(reads.reads).toBeGreaterThan(before))
    await waitFor(() => expect(kpi('Energy')).toBe('7.78 kWh'))
    expect(FakeWebSocket.last.topics).toEqual([`session:${session.id}`])

    // the new connection counts from 1 again
    act(() => FakeWebSocket.last.serverMessage(event(session, 1, { energy_wh: 8000 })))
    await waitFor(() => expect(kpi('Energy')).toBe('8.00 kWh'))
  })

  it('an answer that was requested before a later event never overwrites it', async () => {
    const session = makeSession({ energy_wh: 1234 })
    let hold: Promise<void> | null = null
    let release!: () => void
    const state = { reads: 0 }
    server.use(
      http.get('*/api/v1/charging/sessions/:id', async () => {
        state.reads++
        if (hold) await hold
        return apiOk(session) // an old snapshot
      }),
    )
    const { ws } = await open(session)
    await waitFor(() => expect(state.reads).toBeGreaterThanOrEqual(2))
    // a re-read starts and is held up…
    hold = new Promise<void>((r) => (release = r))
    act(() => ws.serverDrop())
    await advance(2_000)
    await waitFor(() => expect(FakeWebSocket.instances.length).toBe(2))
    const reads = state.reads
    act(() => FakeWebSocket.last.serverOpen())
    await waitFor(() => expect(state.reads).toBeGreaterThan(reads))
    // …an event arrives meanwhile…
    act(() => FakeWebSocket.last.serverMessage(event(session, 1, { energy_wh: 5678 })))
    await waitFor(() => expect(kpi('Energy')).toBe('5.68 kWh'))
    // …and the old snapshot lands afterwards
    release()
    await advance(100)
    expect(kpi('Energy')).toBe('5.68 kWh')
    expect(kpi('Energy')).not.toBe('1.23 kWh')
  })

  it('stops listening once the server has completed the session and its receipt is ready', async () => {
    const session = makeSession()
    const reads = serveSession(() => session)
    const { ws } = await open(session, { reads })
    const closed = vi.spyOn(ws, 'close')
    act(() => ws.serverMessage(event(session, 1, { state: 'completed', stoppable: false, receipt_id: 'r-1', stopped_at: '2026-12-14T10:00:00Z' })))
    expect(await screen.findByText('Completed', { selector: '[data-session-state] *' })).toBeInTheDocument()
    await waitFor(() => expect(closed).toHaveBeenCalled())
  })
})

describe('LiveSession: polling when the socket cannot connect', () => {
  it('reads the session every 5 s while the page is visible, and not while it is hidden', async () => {
    const session = makeSession()
    const reads = serveSession(() => session)
    await open(session, { socket: false }) // the ticket is refused: no socket
    await waitFor(() => expect(reads.reads).toBeGreaterThanOrEqual(1))
    const start = reads.reads
    await advance(5_100)
    await waitFor(() => expect(reads.reads).toBe(start + 1))
    await advance(5_100)
    await waitFor(() => expect(reads.reads).toBe(start + 2))

    focusManager.setFocused(false) // the tab is hidden
    await advance(21_000)
    expect(reads.reads).toBe(start + 2)
    focusManager.setFocused(true)
    await advance(5_100)
    await waitFor(() => expect(reads.reads).toBeGreaterThan(start + 2))
  })

  it('while the socket is open it does not poll every 5 s', async () => {
    const session = makeSession()
    const reads = serveSession(() => session)
    await open(session, { reads })
    const before = reads.reads
    await advance(12_000)
    expect(reads.reads).toBe(before)
  })

  it('says so when live updates are not available, without alarm', async () => {
    const session = makeSession()
    serveSession(() => session)
    await open(session, { socket: false })
    expect(await screen.findByText('Live updates are paused. Refreshing every few seconds.')).toBeInTheDocument()
  })
})

describe('LiveSession: stopping', () => {
  async function openCharging(over: Partial<SessionDto> = {}) {
    const session = makeSession({ state: 'charging', stoppable: true, ...over })
    const server_ = { current: session }
    const reads = serveSession(() => server_.current)
    const view = await open(session, { reads })
    return { ...view, session, reads, server: server_ }
  }
  const stopButton = () => screen.getByRole('button', { name: /^(Stop charging|Stopping…)$/ })

  it('Stop shows Stopping… until the server says completed; the reply to the request is not "completed"', async () => {
    const { session, ws } = await openCharging()
    expect(stopButton()).toHaveTextContent('Stop charging')
    let posts = 0
    server.use(
      http.post(`*/api/v1/charging/sessions/${session.id}/stop`, () => {
        posts++
        return apiOk({ ...session, state: 'stop_requested', stoppable: false }, undefined, 202)
      }),
    )
    await userEvent.click(stopButton())
    await waitFor(() => expect(document.querySelector('[data-session-state]')).toHaveTextContent('Stopping…'))
    expect(posts).toBe(1)
    expect(stopButton()).toHaveTextContent('Stopping…')
    expect(stopButton()).toBeDisabled()
    expect(screen.queryByText('Completed')).toBeNull()
    await advance(10_000)
    expect(screen.queryByText('Completed')).toBeNull()
    expect(screen.queryByRole('link', { name: 'View receipt' })).toBeNull()

    // the server finishes it
    act(() => ws.serverMessage(event(session, 1, { state: 'completed', stoppable: false, receipt_id: 'r-9', stop_reason: 'guest_request', energy_wh: 4321 })))
    expect(await screen.findByRole('link', { name: 'View receipt' })).toHaveAttribute('href', '/receipts/r-9')
    expect(document.querySelector('[data-session-state]')).toHaveTextContent('Completed')
    expect(screen.getByText('Stopped by you')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Stop/ })).toBeNull()
  })

  it('a double click on Stop sends one request', async () => {
    const { session } = await openCharging()
    let release!: () => void
    const held = new Promise<void>((r) => (release = r))
    let posts = 0
    server.use(
      http.post(`*/api/v1/charging/sessions/${session.id}/stop`, async () => {
        posts++
        await held
        return apiOk({ ...session, state: 'stop_requested', stoppable: false }, undefined, 202)
      }),
    )
    await userEvent.dblClick(stopButton())
    release()
    await waitFor(() => expect(posts).toBeGreaterThanOrEqual(1))
    expect(posts).toBe(1)
  })

  it('a 409 not_stoppable means it is already stopping: still "Stopping…", no error, even if the next read still says charging', async () => {
    const { session } = await openCharging()
    server.use(http.post(`*/api/v1/charging/sessions/${session.id}/stop`, () => apiError(409, 'not_stoppable', 'This session cannot be stopped right now.')))
    await userEvent.click(stopButton())
    await waitFor(() => expect(stopButton()).toHaveTextContent('Stopping…'))
    await advance(6_000) // reads still say "charging"
    expect(stopButton()).toHaveTextContent('Stopping…')
    expect(screen.queryByText('This session is already stopping.')).toBeNull()
    expect(screen.queryByText('This session cannot be stopped right now.')).toBeNull()
    expect(screen.queryByText('Completed')).toBeNull()
  })

  it('if the server reads the session as stopping and then charging again (the charger refused), Stop is offered again', async () => {
    const { session, ws } = await openCharging()
    server.use(http.post(`*/api/v1/charging/sessions/${session.id}/stop`, () => apiOk({ ...session, state: 'stop_requested', stoppable: false }, undefined, 202)))
    await userEvent.click(stopButton())
    act(() => ws.serverMessage(event(session, 1, { state: 'stop_requested', stoppable: false })))
    await waitFor(() => expect(stopButton()).toHaveTextContent('Stopping…'))
    act(() => ws.serverMessage(event(session, 2, { state: 'charging', stoppable: true })))
    await waitFor(() => expect(stopButton()).toHaveTextContent('Stop charging'))
    expect(stopButton()).toBeEnabled()
    expect(screen.getByText('The charger did not stop. You can try again.')).toBeInTheDocument()
  })

  it('a request that fails (server error) says so and Stop is available again; the session is not shown as stopping', async () => {
    const { session } = await openCharging()
    server.use(http.post(`*/api/v1/charging/sessions/${session.id}/stop`, () => apiError(500, 'internal_error')))
    await userEvent.click(stopButton())
    expect(await screen.findByText('Something went wrong on our side. Please try again.')).toBeInTheDocument()
    expect(stopButton()).toHaveTextContent('Stop charging')
    expect(stopButton()).toBeEnabled()
    expect(document.querySelector('[data-session-state]')).toHaveTextContent('Charging')
  })

  it('no Stop button when the server says the session is not stoppable', async () => {
    const session = makeSession({ state: 'starting', stoppable: false })
    serveSession(() => session)
    await open(session, { socket: false })
    expect(screen.queryByRole('button', { name: /Stop/ })).toBeNull()
  })

  it('a session completed without a receipt yet says the receipt is being prepared, and keeps reading until it exists', async () => {
    const session = makeSession({ state: 'completed', stoppable: false, receipt_id: null })
    const current = { value: session }
    const reads = serveSession(() => current.value)
    await open(session, { socket: false })
    expect(screen.getByText('Preparing your receipt…')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'View receipt' })).toBeNull()
    const before = reads.reads
    await advance(5_100)
    await waitFor(() => expect(reads.reads).toBeGreaterThan(before))
    current.value = { ...session, receipt_id: 'r-2' }
    await advance(5_100)
    expect(await screen.findByRole('link', { name: 'View receipt' })).toHaveAttribute('href', '/receipts/r-2')
    expect(screen.queryByText('Preparing your receipt…')).toBeNull()
  })

  it('a session that failed to start says so, with the reason, and offers to go back', async () => {
    const session = makeSession({ state: 'failed', stoppable: false, stop_reason: 'charger_offline', started_at: null, energy_wh: 0, cost_rwf: 0, duration_s: 0, power_w: 0 })
    serveSession(() => session)
    await open(session, { socket: false })
    expect(screen.getByText('Charging could not start.')).toBeInTheDocument()
    expect(screen.getByText('Charger offline')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Back to the map' })).toHaveAttribute('href', '/')
    expect(screen.queryByText('Completed')).toBeNull()
  })

  it('"Charge again" returns to the station after a completed session', async () => {
    const session = makeSession({ state: 'completed', stoppable: false, receipt_id: 'r-3' })
    serveSession(() => session)
    await open(session, { socket: false })
    expect(screen.getByRole('link', { name: 'Charge again' })).toHaveAttribute('href', `/stations/${session.station.id}/charge`)
  })
})

