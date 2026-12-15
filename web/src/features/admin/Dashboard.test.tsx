import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { ALL_PERMS, makeDashboard, makeFinance } from '../../test/admin'

describe('Dashboard', () => {
  it('revenueAndVolumeAreSeparateCards: revenue and payment volume are different, labelled figures', async () => {
    server.use(
      http.get('*/api/v1/admin/dashboard', () => apiOk(makeDashboard())),
      http.get('*/api/v1/admin/finance/summary', () => apiOk(makeFinance())),
    )
    signInAs('super_admin', ALL_PERMS)
    renderApp('/admin')
    const rev = (await screen.findByText('Revenue today')).closest('div')!.parentElement!
    expect(within(rev).getByText('432')).toBeInTheDocument()
    const vol = (await screen.findByText('Payment volume this month')).closest('div')!.parentElement!
    expect(within(vol).getByText('5,000')).toBeInTheDocument()
    expect(within(vol).getByText('Money customers paid in. It is not revenue.')).toBeInTheDocument()
    expect(within(vol).queryByText('432')).toBeNull()
    expect(screen.getByText('Revenue this month')).toBeInTheDocument()
  })

  it('a role without finance:read sees no payment volume and never asks for it', async () => {
    let asked = false
    server.use(
      http.get('*/api/v1/admin/dashboard', () => apiOk(makeDashboard())),
      http.get('*/api/v1/admin/finance/summary', () => {
        asked = true
        return apiError(403, 'forbidden')
      }),
    )
    signInAs('support_agent', ['chargers:read'])
    renderApp('/admin')
    await screen.findByText('Revenue today')
    expect(screen.queryByText('Payment volume this month')).toBeNull()
    expect(asked).toBe(false)
  })

  it('null revenue (no finance permission) hides the revenue cards instead of showing 0', async () => {
    server.use(http.get('*/api/v1/admin/dashboard', () => apiOk(makeDashboard({ revenue_today_rwf: null, revenue_month_rwf: null }))))
    signInAs('support_agent', ['chargers:read'])
    renderApp('/admin')
    await screen.findByText('Chargers online')
    expect(screen.queryByText('Revenue today')).toBeNull()
    expect(screen.queryByText('Revenue this month')).toBeNull()
  })

  it('shows an error with a retry, then the data', async () => {
    let n = 0
    server.use(http.get('*/api/v1/admin/dashboard', () => (++n === 1 ? apiError(400, 'bad_request') : apiOk(makeDashboard()))))
    signInAs('enebula_admin', ['chargers:read'])
    renderApp('/admin')
    const retry = await screen.findByRole('button', { name: 'Try again' })
    retry.click()
    expect(await screen.findByText('Revenue today')).toBeInTheDocument()
  })

  it('the 14-day totals count real activity only, one measure at a time, and offer no revenue without the permission', async () => {
    const day = (revenue: number | null) => ({ date: '2026-12-14', sessions: 2, energy_wh: 5000, revenue_rwf: revenue, simulated: { sessions: 9, energy_wh: 7000, revenue_rwf: revenue } })
    let daily = [day(1750)]
    server.use(http.get('*/api/v1/admin/dashboard', () => apiOk(makeDashboard({ daily }))))
    signInAs('support_agent', ['chargers:read'])
    const { unmount } = renderApp('/admin')
    expect(await screen.findByText('5.00 kWh in 14 days')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Revenue' }))
    expect(screen.getByText('1,750 RWF in 14 days')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Revenue' })).toHaveAttribute('aria-pressed', 'true')
    await userEvent.click(screen.getByRole('button', { name: 'Sessions' }))
    expect(screen.getByText('2 in 14 days')).toBeInTheDocument()
    unmount()
    daily = [day(null)]
    renderApp('/admin')
    await screen.findByText('5.00 kWh in 14 days')
    expect(screen.queryByRole('button', { name: 'Revenue' })).toBeNull()
  })

  it('shows simulated activity apart, tagged, and not at all when there is none', async () => {
    let simulated = { active_sessions: 2, energy_today_wh: 0, revenue_today_rwf: 999 as number | null, revenue_month_rwf: null, failed_payments_today: 0 }
    server.use(http.get('*/api/v1/admin/dashboard', () => apiOk(makeDashboard({ simulated }))))
    signInAs('support_agent', ['chargers:read'])
    const { unmount } = renderApp('/admin')
    const sim = within(await screen.findByRole('region', { name: 'Simulated test activity' }))
    expect(sim.getByText('SIMULATED')).toBeVisible()
    expect(sim.getByText('999 RWF')).toBeInTheDocument()
    expect(sim.queryByText('Revenue this month')).toBeNull()
    unmount()
    simulated = { active_sessions: 0, energy_today_wh: 0, revenue_today_rwf: null, revenue_month_rwf: null, failed_payments_today: 0 }
    renderApp('/admin')
    await screen.findByText('Chargers online')
    expect(screen.queryByText('SIMULATED')).toBeNull()
  })
})
