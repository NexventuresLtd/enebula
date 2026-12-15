import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { makeLedgerEntry, makeWallet, serveWallet } from '../../test/customer'
import { setLanguage } from '../../i18n'
import type { LedgerEntryDto } from './chargingTypes'

function serveLedger(entries: LedgerEntryDto[], total = entries.length) {
  const urls: URL[] = []
  server.use(
    http.get('*/api/v1/wallet/ledger', ({ request }) => {
      const url = new URL(request.url)
      urls.push(url)
      const offset = Number(url.searchParams.get('offset') ?? 0)
      const limit = Number(url.searchParams.get('limit') ?? 20)
      return apiOk(entries.slice(offset, offset + limit), { total, limit, offset })
    }),
  )
  return urls
}

describe('Wallet', () => {
  it('shows the available balance in whole RWF, with held and total, and a Top up button', async () => {
    serveWallet(makeWallet({ balance: { total: 12_500, held: 2_000, available: 10_500 } }))
    serveLedger([])
    signInAs('customer')
    renderApp('/wallet')
    expect(await screen.findByRole('heading', { level: 1, name: 'Wallet' })).toBeInTheDocument()
    const figure = await screen.findByText('10,500')
    expect(figure.parentElement).toHaveTextContent('10,500 RWF') // the big figure, with its unit after it
    expect(screen.getByText('Available to charge')).toBeInTheDocument()
    const held = screen.getByText('On hold for charging').closest('div')!
    expect(within(held).getByText('2,000 RWF')).toBeInTheDocument()
    const total = screen.getByText('Total balance').closest('div')!
    expect(within(total).getByText('12,500 RWF')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Top up' })).toHaveAttribute('href', '/wallet/topup')
  })

  it('has no PIN yet: asks to set one before charging', async () => {
    serveWallet(makeWallet({ has_pin: false }))
    serveLedger([])
    signInAs('customer')
    renderApp('/wallet')
    const link = await screen.findByRole('link', { name: 'Set your PIN' })
    expect(link).toHaveAttribute('href', '/wallet/pin')
    expect(screen.getByText(/You need a 4-digit PIN to start charging/)).toBeInTheDocument()
  })

  it('has a PIN: offers to change it', async () => {
    serveWallet(makeWallet({ has_pin: true }))
    serveLedger([])
    signInAs('customer')
    renderApp('/wallet')
    expect(await screen.findByRole('link', { name: 'Change PIN' })).toHaveAttribute('href', '/wallet/pin')
  })

  it('a locked wallet says how to unlock it, politely announced', async () => {
    serveWallet(makeWallet({ pin_locked: true }))
    serveLedger([])
    signInAs('customer')
    renderApp('/wallet')
    const note = await screen.findByText('Your wallet is locked after 3 wrong PINs. Try again later, or contact support at info@enebularw.com.')
    expect(note.closest('[role="status"]')).not.toBeNull()
  })

  it('lists the activity: type, note, date in Kigali time, signed amount and the balance after', async () => {
    serveWallet()
    serveLedger([
      makeLedgerEntry({ type: 'deposit', amount: 5000, balance_after: 17_500, created_at: '2026-12-14T21:30:00Z', note: 'Top-up EBC-TOPUP-0001' }),
      makeLedgerEntry({ type: 'charge', amount: -4320, balance_after: 12_500, created_at: '2026-12-14T10:15:00Z', note: '' }),
    ])
    signInAs('customer')
    renderApp('/wallet')
    const list = await screen.findByRole('list', { name: 'Wallet activity' })
    const [topup, charge] = within(list).getAllByRole('listitem')
    expect(within(topup!).getByText('Top-up')).toBeInTheDocument()
    expect(within(topup!).getByText('+5,000 RWF')).toBeInTheDocument()
    expect(within(topup!).getByText('Balance 17,500 RWF')).toBeInTheDocument()
    expect(within(topup!).getByText('Top-up EBC-TOPUP-0001')).toBeInTheDocument()
    expect(within(topup!).getByText(/23:30/)).toBeInTheDocument() // 21:30 UTC is 23:30 in Kigali
    expect(within(charge!).getByText('Charging')).toBeInTheDocument()
    expect(within(charge!).getByText('−4,320 RWF')).toBeInTheDocument()
  })

  it('an unknown entry type still shows, with its amount', async () => {
    serveWallet()
    serveLedger([makeLedgerEntry({ type: 'something_new', amount: 100 })])
    signInAs('customer')
    renderApp('/wallet')
    const list = await screen.findByRole('list', { name: 'Wallet activity' })
    expect(within(list).getByText('Other')).toBeInTheDocument()
    expect(within(list).getByText('+100 RWF')).toBeInTheDocument()
  })

  it('"Load more" fetches the next page by offset and says how many are shown', async () => {
    serveWallet()
    const entries = Array.from({ length: 25 }, (_, i) => makeLedgerEntry({ amount: 1000 + i }))
    const urls = serveLedger(entries)
    signInAs('customer')
    renderApp('/wallet')
    expect(await screen.findByText('Showing 20 of 25')).toBeInTheDocument()
    expect(urls[0]!.searchParams.get('limit')).toBe('20')
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await waitFor(() => expect(screen.getAllByRole('listitem').filter((li) => li.closest('ul[aria-label="Wallet activity"]')).length).toBe(25))
    expect(urls[1]!.searchParams.get('offset')).toBe('20')
    expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull()
  })

  it('an empty ledger says so', async () => {
    serveWallet()
    serveLedger([])
    signInAs('customer')
    renderApp('/wallet')
    expect(await screen.findByText('No wallet activity yet.')).toBeInTheDocument()
  })

  it('a failed balance load is an error with Try again, and the rest of the page still works', async () => {
    let calls = 0
    server.use(
      http.get('*/api/v1/wallet', () => {
        calls++
        return calls === 1 ? apiError(429, 'rate_limited') : apiOk(makeWallet())
      }),
    )
    serveLedger([])
    signInAs('customer')
    renderApp('/wallet')
    expect(await screen.findByText('Could not load your wallet.')).toBeInTheDocument()
    await userEvent.click(screen.getAllByRole('button', { name: 'Try again' })[0]!)
    expect(await screen.findByText('Available to charge')).toBeInTheDocument()
    expect(screen.queryByText('Could not load your wallet.')).toBeNull()
  })

  it('a failed ledger load is its own error with Try again, the balance stays', async () => {
    serveWallet()
    server.use(http.get('*/api/v1/wallet/ledger', () => apiError(429, 'rate_limited')))
    signInAs('customer')
    renderApp('/wallet')
    expect(await screen.findByText('Could not load your wallet activity.')).toBeInTheDocument()
    expect(await screen.findByText('Available to charge')).toBeInTheDocument()
  })

  it('is translated', async () => {
    await setLanguage('fr')
    serveWallet()
    serveLedger([])
    signInAs('customer')
    renderApp('/wallet')
    expect(await screen.findByRole('heading', { level: 1, name: 'Portefeuille' })).toBeInTheDocument()
    expect(await screen.findByText('Disponible pour recharger')).toBeInTheDocument()
  })
})
