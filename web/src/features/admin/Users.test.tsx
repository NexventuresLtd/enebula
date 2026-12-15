import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { ALL_PERMS } from '../../test/admin'
import type { StaffUser } from './types'

const user = (over: Partial<StaffUser>): StaffUser => ({
  id: 'u-1', email: 'agent@enebula.example', full_name: 'Aline Agent', role: 'support_agent', organization_id: null, organization_name: null,
  suspended: false, must_change_password: false, password_managed: false, last_login_at: null, created_at: '2026-12-01T08:00:00Z', ...over,
})
const DESK = user({ id: 'u-2', email: 'desk@dove.example', full_name: 'Night Desk', role: 'station_manager', organization_id: 'org-1', organization_name: 'Dove Hotel' })
const BOSS = user({ id: 'u-3', email: 'boss@enebula.example', full_name: 'Big Boss', role: 'super_admin', password_managed: true })

function serve(rows: StaffUser[], seen: URLSearchParams[] = []) {
  server.use(
    http.get('*/api/v1/admin/users/summary', () => apiOk({ total: rows.length, suspended: 0, waiting_first_sign_in: 1, by_role: { support_agent: 1, station_manager: 1, super_admin: 1 } })),
    http.get('*/api/v1/admin/users', ({ request }) => {
      const q = new URL(request.url).searchParams
      seen.push(q)
      const list = rows.filter((r) => !q.get('role') || r.role === q.get('role'))
      return apiOk(list, { total: list.length })
    }),
    http.get('*/api/v1/admin/organizations', () => apiOk([{ id: 'org-1', name: 'Dove Hotel', kind: 'partner', city: 'Kigali', enabled: true }], { total: 1 })),
  )
}
const card = async (name: string) => within(await screen.findByRole('group', { name }))

describe('User management', () => {
  it('lists Enebula and hotel staff; a role card and a search narrow the list', async () => {
    const seen: URLSearchParams[] = []
    serve([user({}), DESK, BOSS], seen)
    signInAs('super_admin', ALL_PERMS)
    const { router } = renderApp('/admin/users')
    const list = within(await screen.findByRole('list', { name: 'User management' }))
    expect(list.getAllByRole('listitem')).toHaveLength(3)
    expect(list.getByText('Dove Hotel')).toBeInTheDocument()
    // A password set on the server cannot be reset here.
    expect((await card('Big Boss')).queryByRole('button', { name: 'Reset password' })).not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: /^Station manager/ }))
    await waitFor(() => expect(screen.queryByText('Aline Agent')).not.toBeInTheDocument())
    expect(screen.getByText('Night Desk')).toBeInTheDocument()
    await userEvent.type(screen.getByLabelText('Name, email or organization'), 'dove{Enter}')
    await waitFor(() => expect(seen.at(-1)!.get('q')).toBe('dove'))
    expect(router.state.location.search).not.toContain('dove')
  })

  it('adds a hotel account: the organization is required, and the password is shown once', async () => {
    serve([user({})])
    let body: unknown
    server.use(http.post('*/api/v1/admin/users', async ({ request }) => ((body = await request.json()), apiOk({ user: DESK, initial_password: 'temp-1234-abcd' }))))
    signInAs('enebula_admin', ALL_PERMS)
    renderApp('/admin/users')
    await userEvent.click(await screen.findByRole('button', { name: 'Add user' }))
    const d = within(await screen.findByRole('alertdialog'))
    expect(d.queryByRole('option', { name: 'Super admin' })).not.toBeInTheDocument()
    expect(d.queryByLabelText('Organization')).not.toBeInTheDocument()
    await userEvent.type(d.getByLabelText('Name'), 'Night Desk')
    await userEvent.type(d.getByLabelText('Email'), 'desk@dove.example')
    await userEvent.selectOptions(d.getByLabelText('Role'), 'station_manager')
    await userEvent.type(d.getByLabelText('Reason'), 'Night shift')
    expect(d.getByRole('button', { name: 'Create' })).toBeDisabled()
    await userEvent.selectOptions(await d.findByLabelText('Organization'), await d.findByRole('option', { name: 'Dove Hotel' }))
    await userEvent.click(d.getByRole('button', { name: 'Create' }))
    expect(await screen.findByText('temp-1234-abcd')).toBeInTheDocument()
    expect(body).toEqual({ full_name: 'Night Desk', email: 'desk@dove.example', role: 'station_manager', organization_id: 'org-1', reason: 'Night shift' })
  })

  it('changes a role within the same side, and explains a refusal', async () => {
    serve([user({})])
    let n = 0
    let body: unknown
    server.use(http.patch('*/api/v1/admin/users/u-1/role', async ({ request }) => ((body = await request.json()), ++n === 1 ? apiError(409, 'last_super_admin') : apiOk({ id: 'u-1', from: 'support_agent', role: 'operations_manager', changed: true }))))
    signInAs('super_admin', ALL_PERMS)
    renderApp('/admin/users')
    await userEvent.click((await card('Aline Agent')).getByRole('button', { name: 'Change role' }))
    const d = within(await screen.findByRole('alertdialog'))
    expect(d.queryByRole('option', { name: 'Station manager' })).not.toBeInTheDocument()
    await userEvent.type(d.getByLabelText('Reason'), 'Promoted')
    expect(d.getByRole('button', { name: 'Change role' })).toBeDisabled() // the same role
    await userEvent.selectOptions(d.getByLabelText('Role'), 'operations_manager')
    await userEvent.click(d.getByRole('button', { name: 'Change role' }))
    expect(await d.findByText(/last super admin/)).toBeInTheDocument()
    await userEvent.click(d.getByRole('button', { name: 'Change role' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
    expect(body).toEqual({ role: 'operations_manager', reason: 'Promoted' })
  })

  it('suspends and resets a password, each with a reason', async () => {
    serve([DESK])
    const calls: string[] = []
    server.use(
      http.post('*/api/v1/admin/users/u-2/suspend', () => (calls.push('suspend'), apiOk({ id: 'u-2', suspended: true }))),
      http.post('*/api/v1/admin/users/u-2/password/reset', () => (calls.push('reset'), apiOk({ id: 'u-2', temporary_password: 'temp-9999-zzzz' }))),
    )
    signInAs('enebula_admin', ALL_PERMS)
    renderApp('/admin/users')
    for (const name of ['Suspend', 'Reset password']) {
      await userEvent.click((await card('Night Desk')).getByRole('button', { name }))
      const d = within(await screen.findByRole('alertdialog'))
      await userEvent.type(d.getByLabelText('Reason'), 'Asked by the hotel')
      await userEvent.click(d.getByRole('button', { name }))
      await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
    }
    expect(calls).toEqual(['suspend', 'reset'])
    expect(await screen.findByText('temp-9999-zzzz')).toBeInTheDocument()
  })

  it('offers no action on a super admin to an Enebula admin', async () => {
    serve([BOSS])
    signInAs('enebula_admin', ALL_PERMS)
    renderApp('/admin/users')
    expect(await screen.findByText('Only a super admin can change this account.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Suspend' })).not.toBeInTheDocument()
  })

  it('is closed to a role without access to accounts', async () => {
    signInAs('operations_manager', ['chargers:read', 'tariffs:write'])
    renderApp('/admin/users')
    expect(await screen.findByText('You do not have access to this.')).toBeInTheDocument()
  })
})
