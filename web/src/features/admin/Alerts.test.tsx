import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiOk, server } from '../../test/server'

const alert = { id: 'a-1', code: 'reconciliation_pending', severity: 'warning', message: 'Session went silent', subject_id: 'session:s-9', created_at: '2026-12-14T10:00:00Z', resolved_at: null, resolved_by: null }

describe('Alerts', () => {
  it('links to the session, and acknowledging with a reason removes it and the count', async () => {
    let open = true
    let body: unknown
    server.use(
      http.get('*/api/v1/admin/alerts', () => apiOk(open ? [alert] : [], { total: open ? 1 : 0 })),
      http.post('*/api/v1/admin/alerts/a-1/acknowledge', async ({ request }) => {
        body = await request.json()
        open = false
        return apiOk({ ...alert, resolved_at: '2026-12-14T11:00:00Z' })
      }),
    )
    signInAs('operations_manager', ['chargers:read', 'chargers:control'])
    renderApp('/admin/alerts')
    expect(await screen.findByText('Session needs reconciliation')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Open the item' })).toHaveAttribute('href', '/admin/sessions?id=s-9')
    await userEvent.click(screen.getByRole('button', { name: 'Acknowledge' }))
    const dialog = await screen.findByRole('alertdialog')
    const confirm = within(dialog).getByRole('button', { name: 'Acknowledge' })
    expect(confirm).toBeDisabled()
    await userEvent.type(within(dialog).getByLabelText('Reason'), 'Checked on site')
    await userEvent.click(confirm)
    expect(await screen.findByText('No open alerts.')).toBeInTheDocument()
    expect(body).toEqual({ reason: 'Checked on site' })
    expect(await screen.findByRole('link', { name: 'Alerts' })).toBeInTheDocument()
  })

  it('a role without chargers:control can read alerts but not acknowledge them', async () => {
    server.use(http.get('*/api/v1/admin/alerts', () => apiOk([alert], { total: 1 })))
    signInAs('support_agent', ['chargers:read'])
    renderApp('/admin/alerts')
    await screen.findByText('Session went silent')
    expect(screen.queryByRole('button', { name: 'Acknowledge' })).toBeNull()
  })
})
