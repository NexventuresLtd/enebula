import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { ALL_PERMS } from '../../test/admin'

describe('Staff accounts', () => {
  it('resets a password once, and explains a refusal', async () => {
    const member = { id: 'm-1', email: 'manager@hotel.example', full_name: 'Hotel Manager', role: 'partner_admin', suspended: false }
    let n = 0
    server.use(
      http.get('*/api/v1/admin/organizations/org-1/members', () => apiOk([member], { total: 1 })),
      http.post('*/api/v1/admin/users/m-1/password/reset', () => (++n === 1 ? apiError(409, 'password_managed') : apiOk({ id: 'm-1', temporary_password: 'temp-5678-efgh' }))),
    )
    signInAs('enebula_admin', ALL_PERMS)
    renderApp('/admin/organizations?org=org-1')
    await userEvent.click(await screen.findByRole('button', { name: 'Reset password' }))
    const d = within(await screen.findByRole('alertdialog'))
    await userEvent.type(d.getByLabelText('Reason'), 'Forgot it')
    await userEvent.click(d.getByRole('button', { name: 'Reset password' }))
    expect(await d.findByText(/set in the server configuration/)).toBeInTheDocument()
    await userEvent.click(d.getByRole('button', { name: 'Reset password' }))
    expect(await screen.findByText('temp-5678-efgh')).toBeInTheDocument()
    expect(screen.getByText(/Temporary password for Hotel Manager/)).toBeInTheDocument()
  })

  it('suspends and unsuspends an account, each with a reason', async () => {
    const member = { id: 'm-1', email: 'manager@hotel.example', full_name: 'Hotel Manager', role: 'partner_admin', suspended: false }
    const calls: unknown[] = []
    server.use(
      http.get('*/api/v1/admin/organizations/org-1/members', () => apiOk([member], { total: 1 })),
      http.post('*/api/v1/admin/users/m-1/:action', async ({ params, request }) => {
        calls.push([params.action, await request.json()])
        member.suspended = params.action === 'suspend'
        return apiOk({ id: 'm-1', suspended: member.suspended })
      }),
    )
    signInAs('enebula_admin', ALL_PERMS)
    renderApp('/admin/organizations?org=org-1')
    for (const [name, reason] of [
      ['Suspend', 'Left the company'],
      ['Unsuspend', 'Came back'],
    ] as const) {
      await userEvent.click(await screen.findByRole('button', { name }))
      const d = within(await screen.findByRole('alertdialog'))
      expect(d.getByRole('button', { name })).toBeDisabled()
      await userEvent.type(d.getByLabelText('Reason'), reason)
      await userEvent.click(d.getByRole('button', { name }))
    }
    expect(await screen.findByRole('button', { name: 'Suspend' })).toBeInTheDocument()
    expect(calls).toEqual([
      ['suspend', { reason: 'Left the company' }],
      ['unsuspend', { reason: 'Came back' }],
    ])
  })
})
