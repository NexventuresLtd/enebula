import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { ALL_PERMS } from '../../test/admin'

const row = { id: 'u-1', phone: '+25078*****01', email: null, full_name: 'Test Customer', suspended: false, balance_rwf: 4568, created_at: '2026-12-01T10:00:00Z' }
const detail = {
  customer: { ...row, suspended_at: null, last_login_at: null, pin: { has_pin: true, locked: false } },
  wallet: { id: 'w-1', balance_rwf: 4568, held_rwf: 0, available_rwf: 4568 },
  ledger: [],
  sessions: [],
  payments: [],
}

describe('Customers', () => {
  it('walletAdjustDialogRequiresReason: needs a reason and an amount, then sends one Idempotency-Key with the reason', async () => {
    const calls: { key: string | null; body: unknown }[] = []
    server.use(
      http.get('*/api/v1/admin/customers/u-1', () => apiOk(detail)),
      http.post('*/api/v1/admin/customers/u-1/wallet/adjust', async ({ request }) => {
        calls.push({ key: request.headers.get('Idempotency-Key'), body: await request.json() })
        return apiOk({ balance_rwf: 4068, replayed: false }, undefined, 201)
      }),
    )
    signInAs('enebula_admin', ALL_PERMS)
    renderApp('/admin/customers?id=u-1')
    const opener = await screen.findByRole('button', { name: 'Adjust wallet' })
    await userEvent.click(opener)
    const dialog = await screen.findByRole('alertdialog')
    const confirm = within(dialog).getByRole('button', { name: 'Confirm' })
    await userEvent.type(within(dialog).getByLabelText('Amount (RWF)'), '-500')
    expect(confirm).toBeDisabled() // no reason yet
    await userEvent.type(within(dialog).getByLabelText('Reason'), 'Duplicate credit')
    expect(confirm).toBeEnabled()
    await userEvent.click(confirm)
    await screen.findByText('Done.')
    expect(calls).toHaveLength(1)
    expect(calls[0]!.body).toEqual({ amount: -500, reason: 'Duplicate credit' })
    expect(calls[0]!.key).toBeTruthy()
    expect(opener).toHaveFocus()
  })

  it('resets a password with a reason and shows the temporary one until it is saved', async () => {
    const bodies: unknown[] = []
    server.use(
      http.get('*/api/v1/admin/customers/u-1', () => apiOk({ ...detail, customer: { ...detail.customer, has_password: true, must_change_password: true, phone_verified_at: '2026-12-02T10:00:00Z' } })),
      http.post('*/api/v1/admin/customers/u-1/password/reset', async ({ request }) => {
        bodies.push(await request.json())
        return apiOk({ id: 'u-1', temporary_password: 'temp-1234-abcd' })
      }),
    )
    signInAs('enebula_admin', ALL_PERMS)
    renderApp('/admin/customers?id=u-1')
    await userEvent.click(await screen.findByRole('button', { name: 'Reset password' }))
    expect(screen.getByText('Temporary, to be changed at sign-in')).toBeInTheDocument()
    expect(screen.getByText('Verified')).toBeInTheDocument()
    const dialog = within(await screen.findByRole('alertdialog'))
    expect(dialog.getByRole('button', { name: 'Confirm' })).toBeDisabled()
    await userEvent.type(dialog.getByLabelText('Reason'), 'Called from own number')
    await userEvent.click(dialog.getByRole('button', { name: 'Confirm' }))
    expect(await screen.findByText('temp-1234-abcd')).toBeInTheDocument()
    expect(bodies).toEqual([{ reason: 'Called from own number' }])
    await userEvent.click(screen.getByRole('button', { name: 'I have saved it' }))
    expect(screen.queryByText('temp-1234-abcd')).toBeNull()
  })

  it('a retry after a server error reuses the same Idempotency-Key', async () => {
    const keys: (string | null)[] = []
    server.use(
      http.get('*/api/v1/admin/customers/u-1', () => apiOk(detail)),
      http.post('*/api/v1/admin/customers/u-1/wallet/adjust', ({ request }) => {
        keys.push(request.headers.get('Idempotency-Key'))
        return keys.length === 1 ? apiError(503, 'internal_error') : apiOk({ balance_rwf: 1 }, undefined, 201)
      }),
    )
    signInAs('enebula_admin', ALL_PERMS)
    renderApp('/admin/customers?id=u-1')
    await userEvent.click(await screen.findByRole('button', { name: 'Adjust wallet' }))
    const dialog = await screen.findByRole('alertdialog')
    await userEvent.type(within(dialog).getByLabelText('Amount (RWF)'), '100')
    await userEvent.type(within(dialog).getByLabelText('Reason'), 'Goodwill')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Confirm' }))
    await within(dialog).findByRole('alert')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Confirm' }))
    await screen.findByText('Done.')
    expect(keys[0]).toBe(keys[1])
  })

  it('a support agent (no wallet:adjust) sees the customer but no action buttons; list search shows masked phones', async () => {
    server.use(http.get('*/api/v1/admin/customers', () => apiOk([row], { total: 1, limit: 100 })), http.get('*/api/v1/admin/customers/u-1', () => apiOk(detail)))
    signInAs('support_agent', ['chargers:read', 'customers:read'])
    renderApp('/admin/customers')
    expect(await screen.findByText('+25078*****01')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Test Customer' }))
    await screen.findByText('Wallet ledger')
    expect(screen.queryByRole('button', { name: 'Adjust wallet' })).toBeNull()
  })

  it('a debit above the available balance names both the available and the held amount', async () => {
    server.use(
      http.get('*/api/v1/admin/customers/u-1', () => apiOk(detail)),
      http.post('*/api/v1/admin/customers/u-1/wallet/adjust', () => apiError(409, 'insufficient_funds', 'no', { held_rwf: 3000, available_rwf: 2000 })),
    )
    signInAs('enebula_admin', ALL_PERMS)
    renderApp('/admin/customers?id=u-1')
    await userEvent.click(await screen.findByRole('button', { name: 'Adjust wallet' }))
    const dialog = within(await screen.findByRole('alertdialog'))
    await userEvent.type(dialog.getByLabelText('Amount (RWF)'), '-4000')
    await userEvent.type(dialog.getByLabelText('Reason'), 'Duplicate credit')
    await userEvent.click(dialog.getByRole('button', { name: 'Confirm' }))
    expect(await dialog.findByText(/available 2,000 RWF. Another 3,000 RWF is held/)).toBeInTheDocument()
  })
})
