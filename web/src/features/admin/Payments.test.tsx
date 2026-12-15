import { describe, expect, it, vi } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiOk, server } from '../../test/server'
import { ALL_PERMS, makeFinance } from '../../test/admin'
import * as download from '../../lib/download'

const summary = makeFinance()

describe('Payments', () => {
  it('reconciliationDifferencesHighlighted: differences raise an alert and name each reason; volume is never labelled revenue', async () => {
    server.use(
      http.get('*/api/v1/admin/finance/summary', () => apiOk(summary)),
      http.get('*/api/v1/admin/finance/reconciliation', () =>
        apiOk([{ reason: 'payment_without_credit', payment_id: 'p1', reference: 'EBC-AB12CD34EF', wallet_id: null, expected_rwf: 7000, actual_rwf: 0 }], { total: 1, checked_at: '2026-12-14T10:00:00Z' }),
      ),
    )
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/payments')
    expect(await screen.findByText(/1 differences found/)).toHaveAttribute('role', 'alert')
    expect(screen.getByText('Payment without credit')).toHaveClass('text-danger-700')
    expect(screen.getByText('EBC-AB12CD34EF')).toBeInTheDocument()
    const volume = (await screen.findAllByText('Payment volume'))[0]!.closest('div')!.parentElement!
    expect(within(volume).getByText('5,000')).toBeInTheDocument()
    const revenue = screen.getAllByText('Recognised revenue')[0]!.closest('div')!.parentElement!
    expect(within(revenue).getByText('432')).toBeInTheDocument()
  })

  it('says the books agree when there are no differences', async () => {
    server.use(http.get('*/api/v1/admin/finance/summary', () => apiOk(summary)), http.get('*/api/v1/admin/finance/reconciliation', () => apiOk([], { total: 0, checked_at: '2026-12-14T10:00:00Z' })))
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/payments')
    expect(await screen.findByText('The books agree.')).toBeInTheDocument()
  })

  it('shows simulated figures apart and tagged, and every movement between the opening and closing wallet totals', async () => {
    const base = makeFinance()
    server.use(
      http.get('*/api/v1/admin/finance/summary', () =>
        apiOk({ ...base, adjustment_debits_rwf: 68, closing_liability_rwf: 5500, simulated: { ...base.simulated, recognized_revenue_rwf: 777, payment_volume_rwf: 1777, completed_sessions: 2, net_wallet_rwf: 1000 } }),
      ),
      http.get('*/api/v1/admin/finance/reconciliation', () => apiOk([], { total: 0 })),
    )
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/payments')
    const sim = within(await screen.findByRole('region', { name: 'Simulated test activity' }))
    expect(sim.getByText('SIMULATED')).toBeVisible()
    expect(sim.getByText('777 RWF')).toBeInTheDocument()
    expect(sim.getByText('+1,000 RWF')).toBeInTheDocument()
    // 0 + 5,000 - 432 - 68 + 1,000 = 5,500
    const wallets = within(screen.getByText('In wallets at the end').closest('dl')!)
    for (const line of ['0 RWF', '+5,000 RWF', '\u2212432 RWF', '\u221268 RWF', '+1,000 RWF', '5,500 RWF']) expect(wallets.getByText(line)).toBeInTheDocument()
  })

  it('says when the differences or the downloaded file are cut short', async () => {
    vi.spyOn(download, 'saveBlob').mockImplementation(() => {})
    server.use(
      http.get('*/api/v1/admin/finance/summary', () => apiOk(summary)),
      http.get('*/api/v1/admin/finance/reconciliation', ({ request }) =>
        new URL(request.url).searchParams.get('format') === 'csv'
          ? new HttpResponse('a', { headers: { 'Content-Type': 'text/csv', 'X-Truncated': 'true' } })
          : apiOk([{ reason: 'refund_not_reversed', payment_id: 'p1', reference: 'R', wallet_id: null, expected_rwf: 1, actual_rwf: 0 }], { total: 1, truncated: true, limit_per_reason: 1000 }),
      ),
    )
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/payments')
    expect(await screen.findByText(/at most 1000 differences are shown/)).toBeInTheDocument()
    const buttons = screen.getAllByRole('button', { name: 'Download CSV' })
    await userEvent.click(buttons[buttons.length - 1]!)
    expect(await screen.findByText(/The downloaded file is not complete/)).toBeInTheDocument()
  })
})
