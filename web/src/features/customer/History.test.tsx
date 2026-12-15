import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { makeSession } from '../../test/customer'
import { setLanguage } from '../../i18n'
import type { SessionDto } from './chargingTypes'

function serveSessions(sessions: SessionDto[], total = sessions.length) {
  const urls: URL[] = []
  server.use(
    http.get('*/api/v1/charging/sessions', ({ request }) => {
      const url = new URL(request.url)
      urls.push(url)
      const offset = Number(url.searchParams.get('offset') ?? 0)
      const limit = Number(url.searchParams.get('limit') ?? 20)
      return apiOk(sessions.slice(offset, offset + limit), { total, limit, offset })
    }),
  )
  return urls
}

describe('History', () => {
  it('lists the sessions as the API returns them (newest first): station, connector, date, energy, cost and state', async () => {
    const done = makeSession({ state: 'completed', stoppable: false, receipt_id: 'r-1', started_at: '2026-12-14T09:30:00Z', stopped_at: '2026-12-14T10:15:00Z', energy_wh: 12_345, cost_rwf: 4320, station: { id: 's1', name: 'Dove Hotel Kigali' }, connector: { id: 'c1', charger_label: 'Dove charger 1', number: 2, type: 'CCS2' } })
    const older = makeSession({ state: 'completed', stoppable: false, receipt_id: 'r-0', started_at: '2026-12-10T08:00:00Z', energy_wh: 500, cost_rwf: 175, station: { id: 's2', name: 'Kimironko Mall' } })
    serveSessions([done, older])
    signInAs('customer')
    renderApp('/history')
    const list = await screen.findByRole('list', { name: 'Charging sessions' })
    const [first, second] = within(list).getAllByRole('listitem')
    expect(within(first!).getByText('Dove Hotel Kigali')).toBeInTheDocument()
    expect(within(first!).getByText('Dove charger 1 · connector 2')).toBeInTheDocument()
    expect(within(first!).getByText(/11:30/)).toBeInTheDocument() // Kigali time
    expect(within(first!).getByText('12.35 kWh')).toBeInTheDocument()
    expect(within(first!).getByText('4,320 RWF')).toBeInTheDocument()
    expect(within(first!).getByText('Completed')).toBeInTheDocument()
    expect(within(second!).getByText('Kimironko Mall')).toBeInTheDocument()
  })

  it('each session links to its page, and a completed one to its receipt', async () => {
    const done = makeSession({ state: 'completed', stoppable: false, receipt_id: 'r-1' })
    const noReceipt = makeSession({ state: 'failed', stoppable: false, receipt_id: null, started_at: null })
    serveSessions([done, noReceipt])
    signInAs('customer')
    renderApp('/history')
    const list = await screen.findByRole('list', { name: 'Charging sessions' })
    const [first, second] = within(list).getAllByRole('listitem')
    expect(within(first!).getByRole('link', { name: 'Session details' })).toHaveAttribute('href', `/session/${done.id}`)
    expect(within(first!).getByRole('link', { name: 'Receipt' })).toHaveAttribute('href', '/receipts/r-1')
    expect(within(second!).getByRole('link', { name: 'Session details' })).toHaveAttribute('href', `/session/${noReceipt.id}`)
    expect(within(second!).queryByRole('link', { name: 'Receipt' })).toBeNull()
    expect(within(second!).getByText('Could not start')).toBeInTheDocument()
  })

  it('a session that is still running is marked, and links to its live page', async () => {
    const live = makeSession({ state: 'charging' })
    serveSessions([live])
    signInAs('customer')
    renderApp('/history')
    const list = await screen.findByRole('list', { name: 'Charging sessions' })
    expect(within(list).getByText('Charging')).toBeInTheDocument()
    expect(within(list).getByRole('link', { name: 'Session details' })).toHaveAttribute('href', `/session/${live.id}`)
  })

  it('"Load more" fetches the next page by offset', async () => {
    const sessions = Array.from({ length: 25 }, (_, i) => makeSession({ state: 'completed', stoppable: false, receipt_id: `r-${i}` }))
    const urls = serveSessions(sessions)
    signInAs('customer')
    renderApp('/history')
    expect(await screen.findByText('Showing 20 of 25')).toBeInTheDocument()
    expect(urls[0]!.searchParams.get('limit')).toBe('20')
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await waitFor(() => expect(within(screen.getByRole('list', { name: 'Charging sessions' })).getAllByRole('listitem')).toHaveLength(25))
    expect(urls[1]!.searchParams.get('offset')).toBe('20')
    expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull()
  })

  it('no sessions yet: says so and points to the map', async () => {
    serveSessions([])
    signInAs('customer')
    renderApp('/history')
    expect(await screen.findByText('No charging sessions yet.')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Find a charger on the map' })).toHaveAttribute('href', '/')
  })

  it('a failed load is an error with Try again', async () => {
    let n = 0
    server.use(http.get('*/api/v1/charging/sessions', () => (++n === 1 ? apiError(429, 'rate_limited') : apiOk([], { total: 0, limit: 20, offset: 0 }))))
    signInAs('customer')
    renderApp('/history')
    await userEvent.click(await screen.findByRole('button', { name: 'Try again' }))
    expect(await screen.findByText('No charging sessions yet.')).toBeInTheDocument()
  })

  it('is translated', async () => {
    await setLanguage('fr')
    serveSessions([])
    signInAs('customer')
    renderApp('/history')
    expect(await screen.findByText('Aucune recharge pour le moment.')).toBeInTheDocument()
    expect(screen.getByRole('heading', { level: 1, name: 'Historique' })).toBeInTheDocument()
  })
})
