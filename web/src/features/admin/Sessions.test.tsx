import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiOk, server } from '../../test/server'
import { makeAdminSession } from '../../test/admin'

describe('Sessions', () => {
  it('lists sessions with masked phones and a SIMULATED tag only on simulated ones', async () => {
    server.use(http.get('*/api/v1/admin/sessions', () => apiOk([makeAdminSession({ id: 'a', simulated: true, charger_identity: 'SIM-01' }), makeAdminSession({ id: 'b' })], { total: 2 })))
    signInAs('operations_manager', ['chargers:read'])
    renderApp('/admin/sessions')
    const sim = (await screen.findByText(/SIM-01/)).closest('tr')!
    expect(within(sim).getByText('SIMULATED')).toBeVisible()
    expect(within(sim).getByText('+25078*****01')).toBeInTheDocument()
    expect(screen.getAllByText('SIMULATED')).toHaveLength(1)
    expect(screen.getAllByRole('region', { name: 'Sessions' })[0]).toHaveAttribute('tabindex', '0')
  })
})
