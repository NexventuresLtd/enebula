import { afterEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { makeConnector, makeStation } from '../../test/stations'
import { makeSession, makeWallet, serveWallet } from '../../test/customer'
import { useAuth } from '../../app/auth.store'
import { setLanguage } from '../../i18n'
import type { SessionDto } from './chargingTypes'
import type { ConnectorDto, StationDto } from './stationTypes'

afterEach(() => {
  vi.unstubAllGlobals()
})

interface Posted {
  body: Record<string, unknown>
  key: string | null
}

function serveStart(reply: (posted: Posted, n: number) => Response | Promise<Response>) {
  const posts: Posted[] = []
  server.use(
    http.post('*/api/v1/charging/sessions', async ({ request }) => {
      const posted = { body: (await request.json()) as Record<string, unknown>, key: request.headers.get('idempotency-key') }
      posts.push(posted)
      return reply(posted, posts.length)
    }),
  )
  return posts
}

/** A connector sticker for `connector` at `station`, and the page behind it. */
async function openCharge(opts: { connector?: ConnectorDto; station?: StationDto; wallet?: ReturnType<typeof makeWallet>; token?: string } = {}) {
  const connector = opts.connector ?? makeConnector({ number: 1, charger_label: 'DOVE-01' })
  const station = opts.station ?? makeStation({ name: 'Dove Hotel Kigali', connectors: [connector] })
  const token = opts.token ?? 'tok-1'
  server.use(http.get(`*/api/v1/qr/${token}`, () => apiOk({ kind: 'connector', connector, station })))
  serveWallet(opts.wallet ?? makeWallet())
  signInAs('customer')
  const view = renderApp(`/charge/${connector.id}?qr=${token}`)
  await screen.findByLabelText('Wallet PIN', { selector: 'input' })
  return { ...view, connector, station, token }
}

const pinInput = () => screen.getByLabelText('Wallet PIN', { selector: 'input' }) as HTMLInputElement
const startButton = () => screen.getByRole('button', { name: 'Start charging' })

async function enterPin(pin = '1234') {
  await userEvent.clear(pinInput())
  await userEvent.type(pinInput(), pin)
}

describe('Charge: the page', () => {
  it('shows where you are charging: station, charger and connector, plug, power, price (VAT included) and your balance', async () => {
    const { station } = await openCharge({ connector: makeConnector({ number: 2, charger_label: 'DOVE-01', type: 'CCS2', max_power_kw: 22, price_per_kwh: 350 }) })
    expect(screen.getByText('Dove Hotel Kigali')).toBeInTheDocument()
    expect(screen.getByText('DOVE-01 · connector 2')).toBeInTheDocument()
    expect(screen.getByText(/CCS2 · 22 kW · 350 RWF\/kWh/)).toBeInTheDocument()
    expect(screen.getByText('Price includes VAT.')).toBeInTheDocument()
    expect(await screen.findByText('12,500 RWF')).toBeInTheDocument() // wallet
    expect(screen.getByRole('link', { name: 'Details' })).toHaveAttribute('href', `/stations/${station.id}`)
  })

  it('asks for the PIN in the shared secret field: masked, numeric keyboard, no autocomplete, with Show PIN', async () => {
    await openCharge()
    const input = pinInput()
    expect(input).toHaveAttribute('type', 'password')
    expect(input).toHaveAttribute('inputmode', 'numeric')
    expect(input).toHaveAttribute('autocomplete', 'off')
    expect(input).toHaveAttribute('maxlength', '4')
    expect(screen.getByRole('button', { name: 'Show PIN' })).toBeInTheDocument()
    await userEvent.type(input, '12ab3456')
    expect(input.value).toBe('1234')
  })

  it('a PIN that is not 4 digits is refused on the field and nothing is sent', async () => {
    await openCharge()
    const posts = serveStart(() => apiOk(makeSession(), undefined, 201))
    await enterPin('12')
    await userEvent.click(startButton())
    expect(await screen.findByText('Your PIN must be exactly 4 digits.')).toBeInTheDocument()
    expect(pinInput()).toHaveAttribute('aria-invalid', 'true')
    expect(posts).toHaveLength(0)
  })

  it('starts: POST with connector, the sticker token and the PIN, one Idempotency-Key; then opens the live session', async () => {
    const { connector, token, router } = await openCharge()
    const session = makeSession({ connector: { id: connector.id, number: 1, type: 'CCS2' }, state: 'starting' })
    const posts = serveStart(() => apiOk(session, undefined, 201))
    server.use(http.get(`*/api/v1/charging/sessions/${session.id}`, () => apiOk(session)))
    await enterPin('4821')
    await userEvent.click(startButton())
    await waitFor(() => expect(router.state.location.pathname).toBe(`/session/${session.id}`))
    expect(posts).toHaveLength(1)
    expect(posts[0]!.body).toEqual({ connector_id: connector.id, qr_token: token, pin: '4821' })
    expect(posts[0]!.key).toMatch(/^[\w-]{16,128}$/)
    // the PIN is nowhere but in that request
    expect(router.state.location.search).not.toContain('4821')
    expect(JSON.stringify({ ...sessionStorage, ...localStorage })).not.toContain('4821')
  })

  it('a double click on Start sends ONE request with ONE Idempotency-Key', async () => {
    await openCharge()
    let release!: () => void
    const held = new Promise<void>((r) => (release = r))
    const session = makeSession({ state: 'starting' })
    server.use(http.get(`*/api/v1/charging/sessions/${session.id}`, () => apiOk(session)))
    const posts = serveStart(async () => {
      await held
      return apiOk(session, undefined, 201)
    })
    await enterPin()
    await userEvent.dblClick(startButton())
    release()
    await waitFor(() => expect(posts.length).toBeGreaterThanOrEqual(1))
    expect(posts).toHaveLength(1)
  })

  it('a retry after a network error reuses the Idempotency-Key; after an answer from the server the next try gets a new one', async () => {
    await openCharge()
    const posts = serveStart((_p, n) => (n === 1 ? HttpResponse.error() : apiError(409, 'connector_busy')))
    await enterPin()
    await userEvent.click(startButton())
    expect(await screen.findByText('Could not reach the server.')).toBeInTheDocument()
    await waitFor(() => expect(startButton()).toBeEnabled())
    await userEvent.click(startButton())
    await waitFor(() => expect(posts).toHaveLength(2))
    expect(posts[1]!.key).toBe(posts[0]!.key)
    await screen.findByText('This connector is in use. Please choose another one.')
    await enterPin() // a refusal clears the PIN
    await userEvent.click(startButton())
    await waitFor(() => expect(posts).toHaveLength(3))
    expect(posts[2]!.key).not.toBe(posts[0]!.key)
  })

  it('a retry after the session was in fact created (a lost answer) lands on that same session', async () => {
    const { router } = await openCharge()
    const session = makeSession({ state: 'starting' })
    server.use(http.get(`*/api/v1/charging/sessions/${session.id}`, () => apiOk(session)))
    const posts = serveStart((_p, n) => (n === 1 ? HttpResponse.error() : apiOk(session, undefined, 201)))
    await enterPin()
    await userEvent.click(startButton())
    await screen.findByText('Could not reach the server.')
    await userEvent.click(startButton())
    await waitFor(() => expect(router.state.location.pathname).toBe(`/session/${session.id}`))
    expect(posts[1]!.key).toBe(posts[0]!.key)
  })
})

describe('Charge: a changed PIN is a new intent', () => {
  it('a retry with the same PIN after no answer reuses the key; an edited PIN gets a new key', async () => {
    await openCharge()
    const posts = serveStart(() => HttpResponse.error())
    await enterPin('1234')
    await userEvent.click(startButton())
    await screen.findByText('Could not reach the server.')
    await waitFor(() => expect(startButton()).toBeEnabled())
    await userEvent.click(startButton())
    await waitFor(() => expect(posts).toHaveLength(2))
    expect(posts[1]!.key).toBe(posts[0]!.key)
    expect(pinInput().value).toBe('1234') // kept for the retry
    await userEvent.type(pinInput(), '{Backspace}9')
    await userEvent.click(startButton())
    await waitFor(() => expect(posts).toHaveLength(3))
    expect(posts[2]!.body.pin).toBe('1239')
    expect(posts[2]!.key).not.toBe(posts[0]!.key)
  })

  it.each([
    ['no_pin', 400],
    ['balance_too_low', 402],
    ['connector_busy', 409],
  ])('the PIN is cleared after a definitive refusal (%s)', async (code, status) => {
    await openCharge()
    serveStart(() => apiError(status, code))
    await enterPin('1234')
    await userEvent.click(startButton())
    await waitFor(() => expect(pinInput().value).toBe(''))
  })
})

describe('Charge: refusals, by error code', () => {
  it('wrong_pin: says how many attempts are left, keeps the form, clears the PIN and does not sign anyone out (R44)', async () => {
    await openCharge()
    let refreshCalls = 0
    server.use(
      http.post('*/api/v1/auth/refresh', () => {
        refreshCalls++
        return apiError(401, 'refresh_invalid')
      }),
    )
    serveStart(() => apiError(401, 'wrong_pin', 'That PIN is not correct.', { attempts_left: 2 }))
    await enterPin('0000')
    await userEvent.click(startButton())
    expect(await screen.findByText('That PIN is not correct. 2 attempts left.')).toBeInTheDocument()
    expect(refreshCalls).toBe(0)
    expect(useAuth.getState().status).toBe('authenticated')
    expect(pinInput().value).toBe('')
    expect(pinInput()).toHaveFocus()
    expect(startButton()).toBeEnabled()
  })

  it('wrong_pin with one attempt left says "1 attempt left"; with none the wallet is locked', async () => {
    await openCharge()
    serveStart((_p, n) => apiError(401, 'wrong_pin', 'x', { attempts_left: n === 1 ? 1 : 0 }))
    await enterPin('0000')
    await userEvent.click(startButton())
    expect(await screen.findByText('That PIN is not correct. 1 attempt left.')).toBeInTheDocument()
    await enterPin('1111')
    await userEvent.click(startButton())
    expect(await screen.findByText('That PIN is not correct. Your wallet is now locked. Try again later, or contact support at info@enebularw.com.')).toBeInTheDocument()
  })

  it('pinLockedMessage: 423 pin_locked says the wallet is locked and how to unlock it', async () => {
    await openCharge()
    serveStart(() => apiError(423, 'pin_locked'))
    await enterPin()
    await userEvent.click(startButton())
    const message = await screen.findByText('Your wallet is locked after 3 wrong PINs. Try again later, or contact support at info@enebularw.com.')
    expect(message.closest('[role="alert"]')).not.toBeNull()
    expect(screen.queryByRole('link', { name: 'Top up' })).toBeNull() // topping up does not unlock a PIN
    expect(pinInput().value).toBe('')
  })

  it('no_pin: asks to set a PIN first', async () => {
    await openCharge()
    serveStart(() => apiError(400, 'no_pin'))
    await enterPin()
    await userEvent.click(startButton())
    expect(await screen.findByText('You have not set a wallet PIN yet. Set one in your wallet first.')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Set your PIN' })).toHaveAttribute('href', '/wallet/pin')
  })

  it('balance_too_low: says so and offers Top up', async () => {
    await openCharge()
    serveStart(() => apiError(402, 'balance_too_low'))
    await enterPin()
    await userEvent.click(startButton())
    expect(await screen.findByText('Your balance is too low to charge. Please top up first.')).toBeInTheDocument()
    // every Top up link remembers this page, so the person comes back to charge after paying
    for (const link of screen.getAllByRole('link', { name: 'Top up' })) expect(link.getAttribute('href')).toMatch(/^\/wallet\/topup\?next=%2Fcharge%2F/)
  })

  it.each([
    ['connector_busy', 409, 'This connector is in use. Please choose another one.'],
    ['connector_unavailable', 409, 'This connector is not available right now.'],
    ['connector_reserved', 409, 'This connector is reserved for someone else.'],
    ['charger_offline', 409, 'This charger is offline right now. Please try again later.'],
    ['tariff_unavailable', 409, 'Charging is not priced at this connector yet. Please try another one.'],
    ['qr_mismatch', 409, 'This QR code belongs to another charger. Scan the code on the charger you want to use.'],
    ['qr_invalid', 404, 'This QR code is not valid. Scan the code on the charger.'],
    ['account_suspended', 403, 'This account is suspended. Contact info@enebularw.com.'],
    ['charging_unavailable', 503, 'Charging is not available right now. Please try again later.'],
    ['idempotency_conflict', 409, 'That request was already used for something else. Please try again.'],
    ['rate_limited', 429, 'Too many attempts. Please wait and try again.'],
  ] as const)('%s is shown as a translated message (never the API text)', async (code, status, message) => {
    await openCharge()
    serveStart(() => apiError(status, code, 'English text from the API that must not be shown'))
    await enterPin()
    await userEvent.click(startButton())
    expect(await screen.findByText(message)).toBeInTheDocument()
    expect(screen.queryByText(/English text from the API/)).toBeNull()
    expect(startButton()).toBeEnabled()
  })

  it('a refusal about the connector offers another connector', async () => {
    const { station } = await openCharge()
    serveStart(() => apiError(409, 'connector_busy'))
    await enterPin()
    await userEvent.click(startButton())
    await screen.findByText('This connector is in use. Please choose another one.')
    expect(screen.getByRole('link', { name: 'Choose another connector' })).toHaveAttribute('href', `/stations/${station.id}/charge`)
  })
})

describe('Charge: before starting', () => {
  it('a wallet without a PIN cannot start: it says why and links to the PIN page', async () => {
    await openCharge({ wallet: makeWallet({ has_pin: false }) })
    expect(await screen.findByText(/You need a 4-digit PIN to start charging/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Set your PIN' })).toHaveAttribute('href', '/wallet/pin')
    expect(startButton()).toBeDisabled()
  })

  it('a locked wallet cannot start: it says how to unlock it', async () => {
    await openCharge({ wallet: makeWallet({ pin_locked: true }) })
    const note = await screen.findByText('Your wallet is locked after 3 wrong PINs. Try again later, or contact support at info@enebularw.com.')
    expect(note.closest('[role="status"]')).not.toBeNull()
    expect(startButton()).toBeDisabled()
  })

  it('a connector that reports it is in use is not offered for start (the API still decides when it is)', async () => {
    const connector = makeConnector({ status: 'charging' })
    await openCharge({ connector, station: makeStation({ connectors: [connector], status_verified: true }) })
    expect(await screen.findByText('This connector is not free right now.')).toBeInTheDocument()
    expect(startButton()).toBeDisabled()
  })

  it('a station whose statuses are unverified lets you try: the API decides', async () => {
    const connector = makeConnector({ status: 'charging' })
    await openCharge({ connector, station: makeStation({ connectors: [connector], status_verified: false }) })
    expect(screen.queryByText('This connector is not free right now.')).toBeNull()
    expect(startButton()).toBeEnabled()
  })

  it('a QR code for another connector is told so, not used', async () => {
    const stickerConnector = makeConnector({ number: 1 })
    const station = makeStation({ connectors: [stickerConnector, makeConnector({ number: 2 })] })
    server.use(http.get('*/api/v1/qr/tok-x', () => apiOk({ kind: 'connector', connector: stickerConnector, station })))
    signInAs('customer')
    renderApp(`/charge/${station.connectors[1]!.id}?qr=tok-x`)
    expect(await screen.findByText('This QR code is for another connector')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Back to the QR code' })).toHaveAttribute('href', '/c/tok-x')
  })

  it('an inactive QR code says so', async () => {
    server.use(http.get('*/api/v1/qr/dead', () => apiError(404, 'not_found')))
    signInAs('customer')
    renderApp('/charge/c1?qr=dead')
    expect(await screen.findByText('This QR code is not active')).toBeInTheDocument()
  })

  it('without a context it asks to scan the charger', async () => {
    signInAs('customer')
    renderApp('/charge/c1')
    expect(await screen.findByText('Which charger?')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Find a charger on the map' })).toHaveAttribute('href', '/')
  })
})

describe('Charge: from the map (no sticker scanned)', () => {
  async function openFromMap() {
    const connector = makeConnector({ number: 1 })
    const station = makeStation({ name: 'Dove Hotel Kigali', connectors: [connector] })
    server.use(http.get(`*/api/v1/stations/${station.id}`, () => apiOk(station)))
    serveWallet()
    signInAs('customer')
    const view = renderApp(`/charge/${connector.id}?station=${station.id}`)
    await screen.findByLabelText('Wallet PIN', { selector: 'input' })
    return { ...view, connector, station }
  }

  it('shows the station and connector, with Start enabled and no warning about a QR code', async () => {
    await openFromMap()
    expect(await screen.findByText('Dove Hotel Kigali')).toBeInTheDocument()
    expect(screen.queryByText(/QR code/)).toBeNull()
    expect(screen.queryByRole('link', { name: 'Scan the QR code' })).toBeNull()
    expect(startButton()).toBeEnabled()
  })

  it('sends no qr_token at all when there is none', async () => {
    const { connector } = await openFromMap()
    const posts = serveStart(() => apiOk(makeSession(), undefined, 201))
    await enterPin()
    await userEvent.click(startButton())
    await waitFor(() => expect(posts).toHaveLength(1))
    expect(posts[0]!.body).toEqual({ connector_id: connector.id, pin: '1234' })
    expect('qr_token' in posts[0]!.body).toBe(false)
  })

  it('if the API still wants a QR code, its answer is shown translated by code', async () => {
    await openFromMap()
    serveStart(() => apiError(404, 'qr_invalid'))
    await enterPin()
    await userEvent.click(startButton())
    expect(await screen.findByText('This QR code is not valid. Scan the code on the charger.')).toBeInTheDocument()
  })

  it('a station that does not exist is not found', async () => {
    server.use(http.get('*/api/v1/stations/gone', () => apiError(404, 'not_found')))
    signInAs('customer')
    renderApp('/charge/c1?station=gone')
    expect(await screen.findByText('Station not found')).toBeInTheDocument()
  })
})

describe('Charge: signed out and languages', () => {
  it('a signed-out visitor is sent to sign in and brought back', async () => {
    renderApp('/charge/c1?qr=tok-1')
    await screen.findByRole('heading', { level: 1, name: 'Sign in' })
    expect(screen.getByText('Sign in to start charging.')).toBeInTheDocument()
  })

  it('is translated', async () => {
    await setLanguage('fr')
    const connector = makeConnector({ number: 1 })
    server.use(http.get('*/api/v1/qr/tok-1', () => apiOk({ kind: 'connector', connector, station: makeStation({ connectors: [connector] }) })))
    serveWallet()
    signInAs('customer')
    renderApp(`/charge/${connector.id}?qr=tok-1`)
    expect(await screen.findByRole('heading', { level: 1, name: 'Démarrer la recharge' })).toBeInTheDocument()
    expect(await screen.findByLabelText('Code PIN du portefeuille', { selector: 'input' })).toBeInTheDocument()
  })
})

export type { SessionDto }
