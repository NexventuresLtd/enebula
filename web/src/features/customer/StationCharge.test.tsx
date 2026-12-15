import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, screen, waitFor, within } from '@testing-library/react'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { makeConnector, makeStation } from '../../test/stations'
import { serveWallet } from '../../test/customer'
import { setLanguage } from '../../i18n'
import type { StationDto } from './stationTypes'

afterEach(() => {
  vi.useRealTimers()
})

function serveStation(station: StationDto) {
  server.use(http.get(`*/api/v1/stations/${station.id}`, () => apiOk(station)))
}

describe('StationCharge: a station chosen on the map', () => {
  it('lists the connectors; those that can start have a Charge button to their charge page, the others only their status', async () => {
    const free = makeConnector({ number: 1, status: 'available', charger_label: 'DOVE-01' })
    const plugged = makeConnector({ number: 2, status: 'preparing', charger_label: 'DOVE-01' })
    const busy = makeConnector({ number: 1, status: 'charging', charger_label: 'DOVE-02' })
    const station = makeStation({ name: 'Dove Hotel Kigali', connectors: [free, plugged, busy] })
    serveStation(station)
    signInAs('customer')
    renderApp(`/stations/${station.id}/charge`)
    expect(await screen.findByRole('heading', { level: 1, name: 'Dove Hotel Kigali' })).toBeInTheDocument()
    const links = screen.getAllByRole('link', { name: /^Charge on/ })
    expect(links.map((l) => l.getAttribute('href'))).toEqual([`/charge/${free.id}?station=${station.id}`, `/charge/${plugged.id}?station=${station.id}`])
    const busyRow = document.querySelector(`[data-connector-id="${busy.id}"]`) as HTMLElement
    expect(within(busyRow).queryByRole('link')).toBeNull()
    expect(within(busyRow).getByText('In use')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Details' })).toHaveAttribute('href', `/stations/${station.id}`)
  })

  it('exactly one connector can start: goes straight on to its charge page', async () => {
    const free = makeConnector({ number: 1, status: 'available' })
    const station = makeStation({ connectors: [free, makeConnector({ number: 2, status: 'charging' })] })
    serveStation(station)
    serveWallet()
    signInAs('customer')
    const { router } = renderApp(`/stations/${station.id}/charge`)
    await waitFor(() => expect(router.state.location.pathname).toBe(`/charge/${free.id}`))
    expect(router.state.location.search).toBe(`?station=${station.id}`)
  })

  it('does not jump while you are choosing: a connector becoming busy later does not move the page', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const a = makeConnector({ number: 1, status: 'available' })
    const b = makeConnector({ number: 2, status: 'available' })
    let current = makeStation({ connectors: [a, b] })
    server.use(http.get('*/api/v1/stations/*', () => apiOk(current)))
    signInAs('customer')
    const { router } = renderApp(`/stations/${current.id}/charge`)
    await screen.findAllByRole('link', { name: /^Charge on/ })
    expect(screen.getAllByRole('link', { name: /^Charge on/ })).toHaveLength(2)

    current = { ...current, connectors: [a, { ...b, status: 'charging' }] } // now only one can start
    await act(async () => {
      await vi.advanceTimersByTimeAsync(31_000)
    })
    await waitFor(() => expect(screen.getAllByRole('link', { name: /^Charge on/ })).toHaveLength(1))
    expect(router.state.location.pathname).toBe(`/stations/${current.id}/charge`) // still here, choosing
  })

  it('nothing can start: says so, with the connectors and their status', async () => {
    const station = makeStation({ connectors: [makeConnector({ status: 'charging' }), makeConnector({ number: 2, status: 'faulted' })] })
    serveStation(station)
    signInAs('customer')
    renderApp(`/stations/${station.id}/charge`)
    expect(await screen.findByText('No connector is free right now.')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: /^Charge on/ })).toBeNull()
    expect(screen.getByText('Fault')).toBeInTheDocument()
  })

  it('carries a station sticker token to each charge page', async () => {
    const a = makeConnector({ number: 1, status: 'available' })
    const b = makeConnector({ number: 2, status: 'available' })
    const station = makeStation({ connectors: [a, b] })
    serveStation(station)
    signInAs('customer')
    renderApp(`/stations/${station.id}/charge?qr=st-token`)
    const links = await screen.findAllByRole('link', { name: /^Charge on/ })
    expect(links.map((l) => l.getAttribute('href'))).toEqual([`/charge/${a.id}?qr=st-token`, `/charge/${b.id}?qr=st-token`])
  })

  it('a station that does not exist is not found', async () => {
    server.use(http.get('*/api/v1/stations/gone', () => apiError(404, 'not_found')))
    signInAs('customer')
    renderApp('/stations/gone/charge')
    expect(await screen.findByText('Station not found')).toBeInTheDocument()
  })

  it('a signed-out visitor is sent to sign in first', async () => {
    renderApp('/stations/abc/charge')
    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
    expect(screen.getByText('Sign in to start charging.')).toBeInTheDocument()
  })

  it('is translated', async () => {
    await setLanguage('fr')
    const a = makeConnector({ status: 'available' })
    const b = makeConnector({ number: 2, status: 'available' })
    const station = makeStation({ connectors: [a, b] })
    serveStation(station)
    signInAs('customer')
    renderApp(`/stations/${station.id}/charge`)
    expect(await screen.findAllByRole('link', { name: /^Recharger sur/ })).toHaveLength(2)
  })
})
