import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { ALL_PERMS } from '../test/admin'
import { renderApp, signInAs } from '../test/render'
import { apiOk, server } from '../test/server'

describe('QuickFind', () => {
  beforeEach(() => server.use(http.get('*/api/v1/admin/*', () => apiOk([], { total: 0, limit: 20, offset: 0 }))))

  it('opens with Ctrl+K and goes to the page that was typed', async () => {
    signInAs('enebula_admin', ALL_PERMS)
    const user = userEvent.setup()
    const { router } = renderApp('/admin/stations')
    await screen.findByRole('heading', { level: 1, name: 'Stations' })
    await user.keyboard('{Control>}k{/Control}')
    expect(screen.getByRole('combobox', { name: 'Find a page' })).toHaveFocus()
    await user.keyboard('charg{Enter}')
    await waitFor(() => expect(router.state.location.pathname).toBe('/admin/chargers'))
  })

  it('searches customers without putting the words in the address', async () => {
    signInAs('enebula_admin', ALL_PERMS)
    const user = userEvent.setup()
    const { router } = renderApp('/admin/stations')
    await user.type(await screen.findByRole('combobox', { name: 'Find a page' }), '0788123456{Enter}')
    await waitFor(() => expect(router.state.location.pathname).toBe('/admin/customers'))
    expect(router.state.location.search).toBe('')
    expect(await screen.findByLabelText('Search customers')).toHaveValue('0788123456')
  })
})
