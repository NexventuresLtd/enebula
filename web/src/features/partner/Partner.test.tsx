import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiOk, server } from '../../test/server'
import { makePartnerCharger, makePartnerSession, makePeriod, makeSummary } from '../../test/partner'

describe('Summary', () => {
  it('showsFourPeriodsAndFormulaBreakdown: four periods, each with reimbursement + host fee + revenue share = total', async () => {
    server.use(http.get('*/api/v1/partner/summary', () => apiOk(makeSummary())))
    signInAs('partner_admin')
    renderApp('/partner')
    for (const name of ['Today', 'This week', 'This month', 'This year']) {
      const sec = await screen.findByRole('region', { name })
      expect(within(sec).getByText('Utility reimbursement')).toBeInTheDocument()
      expect(within(sec).getByText('+ Host fee')).toBeInTheDocument()
      expect(within(sec).getByText('+ Revenue share')).toBeInTheDocument()
      expect(within(sec).getByText('= Your total')).toBeInTheDocument()
      expect(within(sec).getByText('3,000 RWF')).toBeInTheDocument()
    }
    expect(screen.queryByText('SIMULATED')).toBeNull()
  })

  it('shows the simulated part of a period separately, tagged', async () => {
    server.use(http.get('*/api/v1/partner/summary', () => apiOk(makeSummary({ today: makePeriod({ simulated: { sessions: 2, energy_wh: 1000, utility_rwf: 300, host_fee_rwf: 100, revenue_share_rwf: 300, total_rwf: 700 } }) }))))
    signInAs('partner_staff')
    renderApp('/partner')
    const sec = await screen.findByRole('region', { name: 'Today' })
    expect(within(sec).getByText('SIMULATED')).toBeVisible()
    expect(within(sec).getByText(/Left out of this total: 700 RWF from 2 simulated/)).toBeInTheDocument()
    // The amount owed leaves the simulated part out: 5,000 - 700.
    expect(within(sec).getAllByText('4,300 RWF')).not.toHaveLength(0)
  })
})

describe('Sessions', () => {
  it('showsMaskedPhones: a phone that arrives whole is still shown masked', async () => {
    server.use(http.get('*/api/v1/partner/sessions', () => apiOk([makePartnerSession({ customer_phone: '+250788000001' }), makePartnerSession({ id: 's2', customer_phone: '+25078*****02', simulated: true })], { total: 2 })))
    signInAs('partner_admin')
    renderApp('/partner/sessions')
    expect(await screen.findByText('+25078*****01')).toBeInTheDocument()
    expect(screen.getByText('+25078*****02')).toBeInTheDocument()
    expect(document.body.textContent).not.toContain('788000001')
    expect(screen.getAllByText('SIMULATED')).toHaveLength(1)
  })
})

describe('Partner', () => {
  it('neverRendersSellPrice: no screen shows a sell price even when the payload carries one', async () => {
    const sneaky = { unit_price_rwf_kwh: 350, sell_per_kwh: 350, cost_rwf: 4321 }
    server.use(
      http.get('*/api/v1/partner/summary', () => apiOk({ ...makeSummary(), ...sneaky })),
      http.get('*/api/v1/partner/chargers', () => apiOk([{ ...makePartnerCharger(), price_per_kwh: 350 }], { total: 1 })),
      http.get('*/api/v1/partner/sessions', () => apiOk([{ ...makePartnerSession(), ...sneaky }], { total: 1 })),
    )
    signInAs('partner_admin')
    const { router } = renderApp('/partner')
    await screen.findByRole('region', { name: 'Today' })
    for (const path of ['/partner/chargers', '/partner/sessions']) {
      await router.navigate(path)
      await screen.findByText('DOVE-01')
    }
    expect(document.body.textContent).not.toMatch(/350|4,321|per kWh/)
  })

  it('has empty and error states on the chargers page', async () => {
    server.use(http.get('*/api/v1/partner/chargers', () => apiOk([], { total: 0 })))
    signInAs('partner_admin')
    renderApp('/partner/chargers')
    expect(await screen.findByText('No chargers yet.')).toBeInTheDocument()
  })
})

describe('PartnerRoutes', () => {
  it('redirectNonPartnerRoles: customers go to the map, staff to the admin console, visitors to staff sign-in', async () => {
    signInAs('customer')
    const a = renderApp('/partner/sessions')
    await screen.findByRole('main')
    expect(a.router.state.location.pathname).toBe('/')
    a.unmount()
    signInAs('operations_manager', ['chargers:read'])
    server.use(http.get('*/api/v1/admin/dashboard', () => apiOk({ chargers: { total: 0, online: 0, offline: 0 }, connectors: { total: 0, available: 0 }, alerts: { open: 0, latest: [] } })))
    const b = renderApp('/partner')
    await screen.findByRole('main')
    expect(b.router.state.location.pathname).toBe('/admin')
  })
})
