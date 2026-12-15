import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server, serveConfig } from '../../test/server'
import { makePayment, makeWallet, serveWallet } from '../../test/customer'
import { FakeWebSocket } from '../../test/fakeSocket'
import { setLanguage } from '../../i18n'
import { useAuth } from '../../app/auth.store'
import type { PaymentDto } from './chargingTypes'

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.unstubAllEnvs()
})

interface Posted {
  body: Record<string, unknown>
  key: string | null
}

/** Serves POST /payments/topups with `reply`, recording every request. */
function serveTopup(reply: (posted: Posted, n: number) => Response | Promise<Response>) {
  const posts: Posted[] = []
  server.use(
    http.post('*/api/v1/payments/topups', async ({ request }) => {
      const posted = { body: (await request.json()) as Record<string, unknown>, key: request.headers.get('idempotency-key') }
      posts.push(posted)
      return reply(posted, posts.length)
    }),
  )
  return posts
}

const amount = () => screen.getByLabelText('Amount (RWF)') as HTMLInputElement
const phone = () => screen.getByLabelText('Mobile money number') as HTMLInputElement
const payButton = () => screen.getByRole('button', { name: 'Pay' })

async function openForm(over: { wallet?: ReturnType<typeof makeWallet> } = {}) {
  serveWallet(over.wallet ?? makeWallet())
  signInAs('customer')
  const view = renderApp('/wallet/topup')
  await screen.findByRole('heading', { level: 1, name: 'Top up' })
  return view
}

async function fill(value: string, ph = '0780000001') {
  await userEvent.clear(amount())
  await userEvent.type(amount(), value)
  await userEvent.clear(phone())
  await userEvent.type(phone(), ph)
}

describe('TopUp: the form', () => {
  it('asks for amount, provider and mobile money number; MTN is chosen, the number starts from the account', async () => {
    await openForm()
    expect(amount()).toHaveAttribute('inputmode', 'numeric')
    expect(screen.getByRole('radio', { name: 'MTN Mobile Money' })).toBeChecked()
    expect(screen.getByRole('radio', { name: 'Airtel Money' })).not.toBeChecked()
    expect(phone()).toHaveValue('+250788123456')
    expect(phone()).toHaveAttribute('type', 'tel')
    expect(screen.getByText('Minimum 5,000 RWF')).toBeInTheDocument()
  })

  it('minimumEnforced: an amount below the minimum is refused on the field, and no request is sent', async () => {
    await openForm()
    const posts = serveTopup(() => apiOk(makePayment(), undefined, 201))
    await fill('1000')
    await userEvent.click(payButton())
    expect(await screen.findByText('The minimum top-up is 5,000 RWF.')).toBeInTheDocument()
    expect(amount()).toHaveAttribute('aria-invalid', 'true')
    expect(posts).toHaveLength(0)
  })

  it('minimumEnforced: exactly the minimum goes through', async () => {
    await openForm()
    const posts = serveTopup(() => apiOk(makePayment({ amount: 5000 }), undefined, 201))
    await fill('5000')
    await userEvent.click(payButton())
    await waitFor(() => expect(posts).toHaveLength(1))
    expect(posts[0]!.body.amount).toBe(5000)
  })

  it('minimumEnforced: the minimum comes from GET /config, not from a constant in the logic', async () => {
    serveConfig({ min_topup_rwf: 10_000 })
    await openForm()
    expect(await screen.findByText('Minimum 10,000 RWF')).toBeInTheDocument()
    const posts = serveTopup(() => apiOk(makePayment(), undefined, 201))
    expect(screen.getByText('Minimum 10,000 RWF')).toBeInTheDocument()
    await fill('9999')
    await userEvent.click(payButton())
    expect(await screen.findByText('The minimum top-up is 10,000 RWF.')).toBeInTheDocument()
    expect(posts).toHaveLength(0)
  })

  it('configMinimumWins: when /config answers, VITE_MIN_TOPUP_RWF is ignored', async () => {
    vi.stubEnv('VITE_MIN_TOPUP_RWF', '2000')
    serveConfig({ min_topup_rwf: 7500 })
    await openForm()
    expect(await screen.findByText('Minimum 7,500 RWF')).toBeInTheDocument()
    const posts = serveTopup(() => apiOk(makePayment(), undefined, 201))
    await fill('7000')
    await userEvent.click(payButton())
    expect(await screen.findByText('The minimum top-up is 7,500 RWF.')).toBeInTheDocument()
    expect(posts).toHaveLength(0)
  })

  it('minimumFallback: VITE_MIN_TOPUP_RWF applies only when /config cannot be read', async () => {
    vi.stubEnv('VITE_MIN_TOPUP_RWF', '10000')
    server.use(http.get('*/api/v1/config', () => HttpResponse.error()))
    await openForm()
    expect(await screen.findByText('Minimum 10,000 RWF')).toBeInTheDocument()
    const posts = serveTopup(() => apiOk(makePayment(), undefined, 201))
    await fill('9999')
    await userEvent.click(payButton())
    expect(await screen.findByText('The minimum top-up is 10,000 RWF.')).toBeInTheDocument()
    expect(posts).toHaveLength(0)
  })

  it('a server that wants more than the app thought (amount_too_low) is shown on the amount, with the server number', async () => {
    await openForm()
    serveTopup(() => apiError(422, 'amount_too_low', 'The minimum top-up is 7500 RWF.'))
    await fill('5000')
    await userEvent.click(payButton())
    expect(await screen.findByText('The minimum top-up is 7,500 RWF.')).toBeInTheDocument()
    expect(amount()).toHaveAttribute('aria-invalid', 'true')
  })

  it('needs an amount and a number', async () => {
    await openForm()
    await userEvent.clear(amount())
    await userEvent.clear(phone())
    await userEvent.click(payButton())
    expect(await screen.findByText('Enter an amount.')).toBeInTheDocument()
    expect(screen.getByText('Enter your mobile money number.')).toBeInTheDocument()
  })

  it('only digits are kept in the amount, and the request carries whole RWF, the +250 number, the channel and an Idempotency-Key', async () => {
    await openForm()
    const posts = serveTopup(() => apiOk(makePayment(), undefined, 201))
    await userEvent.clear(amount())
    await userEvent.type(amount(), '12 500.50 RWF')
    expect(amount().value).toBe('1250050') // digits only: no decimals exist in RWF
    await userEvent.clear(amount())
    await userEvent.type(amount(), '12,500')
    await userEvent.clear(phone())
    await userEvent.type(phone(), '0780000001')
    await userEvent.click(payButton())
    await waitFor(() => expect(posts).toHaveLength(1))
    expect(posts[0]!.body).toEqual({ amount: 12_500, channel: 'mtn_momo', phone: '+250780000001' })
    expect(Number.isInteger(posts[0]!.body.amount)).toBe(true)
    expect(posts[0]!.key).toMatch(/^[\w-]{16,128}$/)
  })

  it('a double click sends one request with one Idempotency-Key', async () => {
    await openForm()
    let release!: () => void
    const held = new Promise<void>((r) => (release = r))
    const posts = serveTopup(async () => {
      await held
      return apiOk(makePayment(), undefined, 201)
    })
    await fill('5000')
    const button = payButton()
    await userEvent.dblClick(button)
    release()
    await waitFor(() => expect(posts.length).toBeGreaterThanOrEqual(1))
    expect(posts).toHaveLength(1)
  })

  it('a retry after a network error reuses the Idempotency-Key; changing the details gets a new one', async () => {
    await openForm()
    const posts = serveTopup((_p, n) => (n === 1 ? HttpResponse.error() : apiError(422, 'amount_too_low', 'The minimum top-up is 5000 RWF.')))
    await fill('5000')
    await userEvent.click(payButton())
    expect(await screen.findByText('Could not reach the server.')).toBeInTheDocument()
    await userEvent.click(payButton())
    await waitFor(() => expect(posts).toHaveLength(2))
    expect(posts[1]!.key).toBe(posts[0]!.key) // same intent, same key

    // an answer from the server ends the intent; the next try is a new one
    await waitFor(() => expect(payButton()).toBeEnabled())
    await userEvent.click(payButton())
    await waitFor(() => expect(posts).toHaveLength(3))
    expect(posts[2]!.key).not.toBe(posts[0]!.key)
  })

  it('airtelShowsUnavailableMessage: Airtel can be chosen; when the API says the channel is unavailable the message says so and the form stays', async () => {
    await openForm()
    serveTopup((posted) => (posted.body.channel === 'airtel_money' ? apiError(422, 'channel_unavailable', 'This payment channel is currently unavailable.') : apiOk(makePayment(), undefined, 201)))
    await userEvent.click(screen.getByRole('radio', { name: 'Airtel Money' }))
    await fill('5000', '0720000001')
    await userEvent.click(payButton())
    expect(await screen.findByText('Airtel Money is not available yet. Use MTN Mobile Money.')).toBeInTheDocument()
    expect(amount()).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Airtel Money' })).toBeChecked()
  })

  it('a number that does not fit the provider is shown on the number, per provider', async () => {
    await openForm()
    serveTopup((posted) => apiError(422, 'invalid_phone', `Use a number for ${String(posted.body.channel)}.`))
    await fill('5000', '0720000001')
    await userEvent.click(payButton())
    expect(await screen.findByText('Use an MTN Rwanda number (078 or 079) for MTN Mobile Money.')).toBeInTheDocument()
    expect(phone()).toHaveAttribute('aria-invalid', 'true')
    await userEvent.click(screen.getByRole('radio', { name: 'Airtel Money' }))
    await userEvent.click(payButton())
    expect(await screen.findByText('Use an Airtel Rwanda number (072 or 073) for Airtel Money.')).toBeInTheDocument()
  })

  it('is translated', async () => {
    await setLanguage('fr')
    serveWallet()
    signInAs('customer')
    renderApp('/wallet/topup')
    expect(await screen.findByRole('heading', { level: 1, name: 'Recharger le portefeuille' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'MTN Mobile Money' })).toBeInTheDocument()
  })
})

describe('TopUp: after the request', () => {
  const CREATED = new Date().toISOString()
  const pending = () => makePayment({ created_at: CREATED, id: 'pay-1', amount: 5000, reference: 'EBC-TOPUP-0001', status: 'pending', phone_masked: '+25078*****01' })

  async function startPayment(payment: PaymentDto = pending()) {
    const view = await openForm()
    serveTopup(() => apiOk(payment, undefined, 201))
    await fill('5000')
    await userEvent.click(payButton())
    await screen.findByText('EBC-TOPUP-0001')
    return view
  }

  it('showsAmountPhoneProviderReferenceStatus: the payment is shown with what the API says, the number masked, and the address keeps the payment', async () => {
    server.use(http.get('*/api/v1/payments/pay-1', () => apiOk(pending())))
    const { router } = await startPayment()
    const rows = Object.fromEntries(Array.from(document.querySelectorAll('dl > div')).map((d) => [d.querySelector('dt')!.textContent, d.querySelector('dd')!.textContent]))
    expect(rows).toEqual({
      Amount: '5,000 RWF',
      'Mobile money number': '+25078*****01',
      Provider: 'MTN Mobile Money',
      Reference: 'EBC-TOPUP-0001',
      Status: 'Waiting for approval',
    })
    expect(router.state.location.search).toBe('?payment=pay-1')
    expect(JSON.stringify(document.body.innerHTML)).not.toContain('0780000001')
  })

  it('staysPendingUntilServerConfirms: never says it worked until GET /payments/:id says successful', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    let status: string = 'pending'
    let reads = 0
    server.use(
      http.get('*/api/v1/payments/pay-1', () => {
        reads++
        return apiOk({ ...pending(), status })
      }),
    )
    await startPayment()
    // the request itself is not proof of anything
    expect(screen.queryByText('Top-up successful')).toBeNull()
    expect(screen.getByText('Waiting for approval')).toBeInTheDocument()
    expect(screen.getByText(/Approve the payment on your phone/).closest('[role="status"]')).not.toBeNull()

    for (let i = 0; i < 3; i++) {
      const before = reads
      await act(async () => {
        await vi.advanceTimersByTimeAsync(5_100)
      })
      await waitFor(() => expect(reads).toBeGreaterThan(before))
      expect(screen.queryByText('Top-up successful')).toBeNull()
      expect(screen.getByText('Waiting for approval')).toBeInTheDocument()
    }

    status = 'successful'
    serveWallet(makeWallet({ balance: { total: 17_500, held: 0, available: 17_500 } }))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_100)
    })
    expect(await screen.findByText('Top-up successful')).toBeInTheDocument()
    expect(screen.queryByText('Waiting for approval')).toBeNull()
    expect(await screen.findByText('Your wallet now has 17,500 RWF.')).toBeInTheDocument() // the wallet was read again
    const settled = reads
    await act(async () => {
      await vi.advanceTimersByTimeAsync(20_000)
    })
    expect(reads).toBe(settled) // polling stops once the server has decided
  })

  it('after 3 minutes pending (counted from when this screen first saw it) it says it is still waiting, slows the reads, and "Check again" reads now; the server still decides', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    let status = 'pending'
    let reads = 0
    server.use(
      http.get('*/api/v1/payments/pay-1', () => {
        reads++
        return apiOk({ ...pending(), status })
      }),
    )
    await startPayment()
    expect(screen.queryByText(/Still waiting/)).toBeNull()
    await act(async () => void (await vi.advanceTimersByTimeAsync(186_000)))
    expect(await screen.findByText(/Still waiting\./)).toBeInTheDocument()
    expect(screen.queryByText('Top-up successful')).toBeNull()
    expect(screen.getAllByRole('link', { name: 'Back to the wallet' }).pop()!.getAttribute('href')).toBe('/wallet')
    const check = screen.getByRole('button', { name: 'Check again' })
    expect(check.className).toContain('min-h-11')
    // slowed: no reads every 5 s any more
    const before = reads
    await act(async () => void (await vi.advanceTimersByTimeAsync(10_000)))
    expect(reads).toBe(before)
    status = 'successful'
    serveWallet(makeWallet({ balance: { total: 9000, held: 0, available: 9000 } }))
    await userEvent.click(check)
    expect(await screen.findByText('Top-up successful')).toBeInTheDocument()
    expect(screen.queryByText(/Still waiting/)).toBeNull()
  })

  it('the balance is shown only after the wallet was read again, not from the cache', async () => {
    server.use(http.get('*/api/v1/payments/pay-1', () => apiOk({ ...pending(), status: 'successful' })))
    await openForm()
    let release!: () => void
    const held = new Promise<void>((r) => (release = r))
    server.use(
      http.get('*/api/v1/wallet', async () => {
        await held
        return apiOk(makeWallet({ balance: { total: 20_000, held: 0, available: 20_000 } }))
      }),
    )
    await fill('5000')
    server.use(http.post('*/api/v1/payments/topups', () => apiOk(pending(), undefined, 201)))
    await userEvent.click(payButton())
    expect(await screen.findByText('Top-up successful')).toBeInTheDocument()
    expect(screen.queryByText(/Your wallet now has/)).toBeNull()
    release()
    expect(await screen.findByText('Your wallet now has 20,000 RWF.')).toBeInTheDocument()
  })

  it.each([
    ['failed', 'The payment failed. No money was taken from your wallet.'],
    ['cancelled', 'The payment was cancelled. No money was taken from your wallet.'],
    ['expired', 'The payment was not approved in time. No money was taken from your wallet.'],
  ] as const)('%s: says so, and offers to try again', async (status, message) => {
    server.use(http.get('*/api/v1/payments/pay-1', () => apiOk({ ...pending(), status })))
    await startPayment()
    expect(await screen.findByText(message)).toBeInTheDocument()
    expect(screen.queryByText('Top-up successful')).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByLabelText('Amount (RWF)')).toBeInTheDocument()
  })

  it('opening the address again (reload) reads the payment from the API', async () => {
    server.use(http.get('*/api/v1/payments/pay-9', () => apiOk(makePayment({ id: 'pay-9', reference: 'EBC-TOPUP-0009', status: 'pending' }))))
    serveWallet()
    signInAs('customer')
    renderApp('/wallet/topup?payment=pay-9')
    expect(await screen.findByText('EBC-TOPUP-0009')).toBeInTheDocument()
    expect(screen.getByText('Waiting for approval')).toBeInTheDocument()
  })

  it('a payment that is not found says so', async () => {
    server.use(http.get('*/api/v1/payments/nope', () => apiError(404, 'not_found')))
    serveWallet()
    signInAs('customer')
    renderApp('/wallet/topup?payment=nope')
    expect(await screen.findByText('We could not find that payment.')).toBeInTheDocument()
  })

  it('a live "payment.updated" event only makes the app ask the API again; the screen never trusts the event itself', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    FakeWebSocket.install()
    let apiStatus = 'pending'
    let reads = 0
    server.use(
      http.post('*/api/v1/ws/ticket', () => apiOk({ ticket: 't1' })),
      http.get('*/api/v1/payments/pay-1', () => {
        reads++
        return apiOk({ ...pending(), status: apiStatus })
      }),
    )
    await startPayment()
    await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1))
    const ws = FakeWebSocket.last
    act(() => ws.serverOpen())
    const userId = useAuth.getState().user!.id
    expect(ws.topics).toEqual([`user:${userId}`])
    // subscribing makes the app read the payment again; let that read land first
    await act(async () => void (await vi.advanceTimersByTimeAsync(200)))
    await waitFor(() => expect(reads).toBeGreaterThanOrEqual(2))

    // the event claims success; the API still says pending: nothing is shown as paid
    const before = reads
    act(() => ws.serverMessage({ topic: `user:${userId}`, type: 'payment.updated', seq: 1, data: { ...pending(), status: 'successful' } }))
    await waitFor(() => expect(reads).toBeGreaterThan(before))
    await act(async () => void (await vi.advanceTimersByTimeAsync(100))) // anything that was going to be shown has reached the screen
    expect(screen.queryByText('Top-up successful')).toBeNull()
    expect(screen.getByText('Waiting for approval')).toBeInTheDocument()

    // an event about another payment is ignored
    const seen = reads
    act(() => ws.serverMessage({ topic: `user:${userId}`, type: 'payment.updated', seq: 2, data: { ...pending(), id: 'other', status: 'successful' } }))
    await act(async () => void (await vi.advanceTimersByTimeAsync(100)))
    expect(reads).toBe(seen)

    // once the API says successful, so does the screen
    apiStatus = 'successful'
    serveWallet(makeWallet({ balance: { total: 20_000, held: 0, available: 20_000 } }))
    act(() => ws.serverMessage({ topic: `user:${userId}`, type: 'payment.updated', seq: 3, data: { ...pending(), status: 'successful' } }))
    expect(await screen.findByText('Top-up successful')).toBeInTheDocument()
  })
})
