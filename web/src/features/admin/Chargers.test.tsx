import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { ALL_PERMS, makeAdminSession, makeCharger } from '../../test/admin'

function serve(chargers = [makeCharger()]) {
  server.use(
    http.get('*/api/v1/admin/stations', () => apiOk([{ id: 'st-1', name: 'Dove Station' }], { total: 1 })),
    http.get('*/api/v1/admin/fleet', () => apiOk(chargers, { total: chargers.length, limit: 20, offset: 0 })),
  )
}

describe('Chargers', () => {
  it('simulatedBadgeShown: a simulated charger carries a SIMULATED tag, a real one does not', async () => {
    serve([makeCharger({ id: 'a', identity: 'SIM-01', is_simulated: true }), makeCharger({ id: 'b', identity: 'DOVE-01' })])
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/chargers')
    const sim = (await screen.findByRole('link', { name: 'SIM-01' })).closest('li')!
    const real = screen.getByRole('link', { name: 'DOVE-01' }).closest('li')!
    expect(within(sim).getByText('SIMULATED')).toBeVisible()
    expect(within(real).queryByText('SIMULATED')).toBeNull()
  })

  it('has an empty state and an error state with retry', async () => {
    serve([])
    signInAs('operations_manager', ALL_PERMS)
    const { unmount } = renderApp('/admin/chargers')
    expect(await screen.findByText('No chargers yet.')).toBeInTheDocument()
    unmount()
    server.use(http.get('*/api/v1/admin/fleet', () => apiError(400, 'bad_request')))
    renderApp('/admin/chargers')
    expect(await screen.findByRole('button', { name: 'Try again' })).toBeInTheDocument()
  })
})

describe('ChargerDetail', () => {
  function serveDetail(posts: { url: string; body: unknown }[]) {
    server.use(
      http.get('*/api/v1/admin/fleet/ch-1', () => apiOk(makeCharger({ active_sessions: 1 }))),
      http.get('*/api/v1/admin/sessions', () => apiOk([makeAdminSession({ simulated: true })], { total: 1, limit: 20, offset: 0 })),
      http.post('*/api/v1/admin/chargers/ch-1/remote-stop', async ({ request }) => {
        posts.push({ url: request.url, body: await request.json() })
        return apiOk({ charger_id: 'ch-1', session_id: 's-1', state: 'stop_requested' }, undefined, 202)
      }),
    )
  }

  it('remoteStopNeedsConfirmAndReason: nothing is sent until a reason is given and confirmed; focus returns to the opener', async () => {
    const posts: { url: string; body: unknown }[] = []
    serveDetail(posts)
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/chargers/ch-1')
    const stop = await screen.findByRole('button', { name: 'Stop session' })
    expect(screen.getByText('SIMULATED')).toBeVisible()
    await userEvent.click(stop)
    const dialog = await screen.findByRole('alertdialog')
    const confirm = within(dialog).getByRole('button', { name: 'Confirm' })
    expect(confirm).toBeDisabled()
    expect(posts).toHaveLength(0)
    await userEvent.type(within(dialog).getByLabelText('Reason'), 'ab')
    expect(confirm).toBeDisabled()
    await userEvent.type(within(dialog).getByLabelText('Reason'), 'c Customer called')
    expect(confirm).toBeEnabled()
    await userEvent.click(confirm)
    await screen.findByText('Command sent to the charger.')
    expect(posts).toHaveLength(1)
    expect(posts[0]!.body).toEqual({ reason: 'abc Customer called', session_id: 's-1' })
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(stop).toHaveFocus()
  })

  it('cancelling the dialog sends nothing and returns focus; Tab stays inside the dialog', async () => {
    const posts: { url: string; body: unknown }[] = []
    serveDetail(posts)
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/chargers/ch-1')
    const stop = await screen.findByRole('button', { name: 'Stop session' })
    await userEvent.click(stop)
    const dialog = await screen.findByRole('alertdialog')
    for (let i = 0; i < 6; i++) await userEvent.tab()
    expect(dialog.contains(document.activeElement)).toBe(true)
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(stop).toHaveFocus()
    expect(posts).toHaveLength(0)
  })

  it('a role without chargers:control sees no command buttons', async () => {
    serveDetail([])
    signInAs('support_agent', ['chargers:read'])
    renderApp('/admin/chargers/ch-1')
    await screen.findByText('DOVE-01')
    expect(screen.queryByRole('button', { name: 'Stop session' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Reset' })).toBeNull()
  })
})
