import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'

async function fill() {
  await userEvent.type(await screen.findByLabelText('Current password'), 'old-password-1')
  await userEvent.type(screen.getByLabelText('Choose a password'), 'a-better-phrase')
  await userEvent.type(screen.getByLabelText('Repeat the new password'), 'a-better-phrase')
  await userEvent.click(screen.getByRole('button', { name: 'Save password' }))
}

describe('Staff password', () => {
  it('is reached from the account menu of the partner portal', async () => {
    server.use(http.get('*/api/v1/partner/chargers', () => apiOk([], { total: 0 })))
    signInAs('partner_admin')
    const { router } = renderApp('/partner/chargers')
    await userEvent.click(await screen.findByRole('button', { name: 'Account menu' }))
    await userEvent.click(screen.getByRole('link', { name: 'Change password' }))
    expect(await screen.findByLabelText('Current password')).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/partner/password')
  })

  it('explains that the operations account has its password in the server configuration', async () => {
    server.use(
      http.get('*/api/v1/admin/alerts', () => apiOk([], { total: 0 })),
      http.post('*/api/v1/auth/password', () => apiError(409, 'password_managed')),
    )
    signInAs('super_admin', ['chargers:read'])
    renderApp('/admin/password')
    await fill()
    expect(await screen.findByText(/set in the server configuration/)).toBeInTheDocument()
  })
})
