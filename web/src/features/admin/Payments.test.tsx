import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiOk, server } from '../../test/server'
import { ALL_PERMS } from '../../test/admin'

const summary = {
  from: null, to: null, payment_volume_rwf: 5000, successful_payments: 1, recognized_revenue_rwf: 432, completed_sessions: 1, energy_wh: 1234,
  unbilled_rwf: 0, wallet_liabilities_rwf: 4568, wallets: 1, refunds_rwf: 0, refunded_payments: 0, refund_shortfall_rwf: 0,
}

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
    const volume = screen.getByText('Payment volume').closest('div')!.parentElement!
    expect(within(volume).getByText('5,000')).toBeInTheDocument()
    const revenue = screen.getByText('Recognised revenue').closest('div')!.parentElement!
    expect(within(revenue).getByText('432')).toBeInTheDocument()
  })

  it('says the books agree when there are no differences', async () => {
    server.use(http.get('*/api/v1/admin/finance/summary', () => apiOk(summary)), http.get('*/api/v1/admin/finance/reconciliation', () => apiOk([], { total: 0, checked_at: '2026-12-14T10:00:00Z' })))
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/payments')
    expect(await screen.findByText('The books agree.')).toBeInTheDocument()
  })
})
