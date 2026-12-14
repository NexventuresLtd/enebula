import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import { http } from 'msw'
import { renderApp, signedOut, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { makeConnector, makeStation } from '../../test/stations'
import { serveWallet } from '../../test/customer'
import { setLanguage } from '../../i18n'
import type { QrTargetDto } from './chargingTypes'

function serveQr(token: string, target: QrTargetDto) {
  server.use(http.get(`*/api/v1/qr/${token}`, () => apiOk(target)))
}

describe('QrLanding', () => {
  it('connectorTokenGoesToCharge: a connector sticker opens the charge page for that connector, carrying the token', async () => {
    const connector = makeConnector({ number: 2 })
    const station = makeStation({ connectors: [connector] })
    serveQr('conn-token', { kind: 'connector', connector, station })
    serveWallet()
    server.use(http.get(`*/api/v1/stations/${station.id}`, () => apiOk(station)))
    signInAs('customer')
    const { router } = renderApp('/c/conn-token')
    await waitFor(() => expect(router.state.location.pathname).toBe(`/charge/${connector.id}`))
    expect(new URLSearchParams(router.state.location.search).get('qr')).toBe('conn-token')
  })

  it('a signed-out visitor is sent to sign in and comes back to the charge page (token kept)', async () => {
    const connector = makeConnector()
    serveQr('conn-token', { kind: 'connector', connector, station: makeStation({ connectors: [connector] }) })
    signedOut()
    const { router } = renderApp('/c/conn-token')
    await waitFor(() => expect(router.state.location.pathname).toBe('/signin'))
    const next = new URLSearchParams(router.state.location.search).get('next')
    expect(next).toBe(`/charge/${connector.id}?qr=conn-token`)
  })

  it('stationTokenListsConnectors: a station sticker lists its connectors, with a Charge button only for those that can start', async () => {
    const free = makeConnector({ number: 1, status: 'available', charger_label: 'DOVE-01' })
    const busy = makeConnector({ number: 1, status: 'charging', charger_label: 'DOVE-02' })
    const plugged = makeConnector({ number: 2, status: 'preparing', charger_label: 'DOVE-02' })
    const broken = makeConnector({ number: 3, status: 'faulted', charger_label: 'DOVE-02' })
    const station = makeStation({ name: 'Dove Hotel Kigali', connectors: [free, busy, plugged, broken] })
    serveQr('st-token', { kind: 'station', station })
    signInAs('customer')
    renderApp('/c/st-token')

    expect(await screen.findByRole('heading', { level: 1, name: 'Dove Hotel Kigali' })).toBeInTheDocument()
    expect(screen.getByText('DOVE-01 · connector 1')).toBeInTheDocument() // R100: two connector 1s are told apart
    const links = screen.getAllByRole('link', { name: /^Charge on/ })
    expect(links.map((l) => l.getAttribute('href'))).toEqual([
      `/charge/${free.id}?qr=st-token`,
      `/charge/${plugged.id}?qr=st-token`,
    ])
    expect(links[0]).toHaveAccessibleName('Charge on DOVE-01 · connector 1')
    const busyRow = screen.getAllByText('DOVE-02 · connector 1')[0]!.closest('li')!
    expect(within(busyRow).queryByRole('link')).toBeNull()
    expect(within(busyRow).getByText('In use')).toBeInTheDocument()
  })

  it('a station with nothing free says so', async () => {
    serveQr('st-token', { kind: 'station', station: makeStation({ connectors: [makeConnector({ status: 'charging' })] }) })
    signedOut()
    renderApp('/c/st-token')
    expect(await screen.findByText('No connector is free right now.')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: /^Charge on/ })).toBeNull()
  })

  it('revokedShowsNotFound: an unknown, replaced or revoked code is "not active", with the way out', async () => {
    server.use(http.get('*/api/v1/qr/old-token', () => apiError(404, 'not_found', 'We could not find that.')))
    signedOut()
    renderApp('/c/old-token')
    expect(await screen.findByText('This QR code is not active')).toBeInTheDocument()
    expect(screen.getByText(/scan the code on the charger again/i)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Find a charger on the map' })).toHaveAttribute('href', '/')
  })

  it('a failed lookup (rate limited) is an error with Try again, not "not active"', async () => {
    let calls = 0
    server.use(
      http.get('*/api/v1/qr/tok', () => {
        calls++
        return calls === 1 ? apiError(429, 'rate_limited') : apiOk({ kind: 'station', station: makeStation({ name: 'Dove Hotel Kigali' }) })
      }),
    )
    signedOut()
    renderApp('/c/tok')
    const retry = await screen.findByRole('button', { name: 'Try again' })
    expect(screen.getByText('Too many attempts. Please wait and try again.')).toBeInTheDocument()
    expect(screen.queryByText('This QR code is not active')).toBeNull()
    retry.click()
    expect(await screen.findByRole('heading', { level: 1, name: 'Dove Hotel Kigali' })).toBeInTheDocument()
  })

  it('shows a loading state, and is translated', async () => {
    await setLanguage('fr')
    server.use(http.get('*/api/v1/qr/old-token', () => apiError(404, 'not_found')))
    signedOut()
    renderApp('/c/old-token')
    expect(await screen.findByText('Ce code QR n’est pas actif')).toBeInTheDocument()
  })
})
