import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiOk, server } from '../../test/server'
import { makeDashboard } from '../../test/admin'

function names() {
  const nav = screen.getAllByRole('navigation', { name: 'Admin' })[0]!
  return within(nav)
    .getAllByRole('link')
    .map((a) => a.textContent)
}

describe('AdminNav', () => {
  it('rolesSeeOnlyPermittedItems: a support agent sees customers but not payments, audit or organizations', async () => {
    server.use(http.get('*/api/v1/admin/dashboard', () => apiOk(makeDashboard())))
    signInAs('support_agent', ['chargers:read', 'customers:read'])
    renderApp('/admin')
    await screen.findByText('Revenue today')
    expect(names()).toEqual(['Dashboard', 'Stations', 'Chargers', 'Sessions', 'Alerts', 'Customers'])
  })

  it('a finance role sees payments and audit; a super admin sees everything', async () => {
    server.use(http.get('*/api/v1/admin/dashboard', () => apiOk(makeDashboard())))
    signInAs('operations_manager', ['chargers:read', 'finance:read', 'audit:read'])
    const { unmount } = renderApp('/admin')
    await screen.findByText('Revenue today')
    expect(names()).toEqual(['Dashboard', 'Stations', 'Chargers', 'Sessions', 'Alerts', 'Payments', 'Audit log'])
    unmount()
    signInAs('super_admin', ['chargers:read', 'finance:read', 'audit:read', 'customers:read', 'orgs:write', 'tariffs:write'])
    renderApp('/admin')
    await screen.findByText('Revenue today')
    expect(names()).toContain('Organizations')
    expect(names()).toContain('Tariffs')
    expect(names()).toContain('Customers')
  })

  it('a page the role may not use shows no access instead of data', async () => {
    signInAs('support_agent', ['chargers:read'])
    renderApp('/admin/payments')
    expect(await screen.findByText('You do not have access to this.')).toBeInTheDocument()
  })

  it('shows how many alerts are open beside the Alerts link', async () => {
    server.use(http.get('*/api/v1/admin/dashboard', () => apiOk(makeDashboard())), http.get('*/api/v1/admin/alerts', () => apiOk([], { total: 3 })))
    signInAs('support_agent', ['chargers:read'])
    renderApp('/admin')
    expect(await screen.findByRole('link', { name: 'Alerts 3 open' })).toBeInTheDocument()
  })

  it('a station manager starts at the chargers and is not offered the network dashboard', async () => {
    server.use(http.get('*/api/v1/admin/fleet', () => apiOk([], { total: 0 })), http.get('*/api/v1/admin/stations', () => apiOk([], { total: 0 })))
    signInAs('station_manager', ['chargers:read', 'chargers:control'])
    const { router } = renderApp('/admin')
    await screen.findByText('No chargers yet.')
    expect(router.state.location.pathname).toBe('/admin/chargers')
    expect(names()).toEqual(['Stations', 'Chargers', 'Sessions', 'Alerts'])
  })
})
