import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { ALL_PERMS, makeAdminSession } from '../../test/admin'
import { formatScaled, parseScaled } from './numbers'
import type { AdminSession } from './types'

/** Serves one session and records what is posted to resolve it. */
function serve(start: Partial<AdminSession>, resolve?: (body: Record<string, unknown>) => Response) {
  let s = makeAdminSession(start)
  const bodies: Record<string, unknown>[] = []
  server.use(
    http.get('*/api/v1/admin/sessions/s-1', () => apiOk(s)),
    http.post('*/api/v1/admin/sessions/s-1/resolve', async ({ request }) => {
      const body = (await request.json()) as Record<string, unknown>
      bodies.push(body)
      const refused = resolve?.(body)
      if (refused && !refused.ok) return refused
      s = { ...s, state: 'completed', energy_wh: 2500, cost_rwf: 875, stop_reason: 'admin_settled' }
      return apiOk(s)
    }),
  )
  return bodies
}

const PENDING = { state: 'reconciliation_pending', energy_wh: 1234 }

async function openResolve() {
  await userEvent.click(await screen.findByRole('button', { name: 'Settle or release' }))
  const dialog = await screen.findByRole('alertdialog')
  await userEvent.type(within(dialog).getByLabelText('Reason'), 'Meter read on site')
  return { dialog, kwh: within(dialog).queryByLabelText(/Final energy/)!, confirm: within(dialog).getByRole('button', { name: 'Confirm' }) }
}

describe('numbers', () => {
  it('reads decimals without floating point and refuses anything else', () => {
    expect(parseScaled('1.234', 3)).toBe(1234)
    expect(parseScaled('2,5', 3)).toBe(2500)
    expect(parseScaled('18.5', 2)).toBe(1850)
    for (const bad of ['', '-1', '1.2345', '1e3', 'abc', '1.']) expect(parseScaled(bad, 3)).toBeNull()
    expect(formatScaled(2500, 3)).toBe('2.5')
    expect(formatScaled(7, 3)).toBe('0.007')
    expect(formatScaled(3000, 2)).toBe('30')
  })
})

describe('Settle or release', () => {
  it('settles with the typed kWh sent as Wh, and refuses less than what is recorded', async () => {
    const bodies = serve(PENDING)
    signInAs('enebula_admin', ALL_PERMS)
    renderApp('/admin/sessions?id=s-1')
    const { kwh, confirm } = await openResolve()
    await userEvent.type(kwh, '1.2')
    expect(confirm).toBeDisabled()
    await userEvent.clear(kwh)
    await userEvent.type(kwh, '2.5')
    await userEvent.click(confirm)
    expect((await screen.findAllByText('Settled at 2.50 kWh. Charged to the customer in total: 875 RWF.')).length).toBeGreaterThan(0)
    expect(bodies).toEqual([{ reason: 'Meter read on site', action: 'settle', final_energy_wh: 2500 }])
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Settle or release' })).toBeNull())
  })

  it("offers the charger's own reading when the typed one differs, then settles with it", async () => {
    const bodies = serve(PENDING, (b) => (b.final_energy_wh === 2501 ? apiOk({}) : apiError(409, 'final_energy_mismatch', 'mismatch', { charger_energy_wh: 2501 })))
    signInAs('enebula_admin', ALL_PERMS)
    renderApp('/admin/sessions?id=s-1')
    const { dialog, kwh, confirm } = await openResolve()
    await userEvent.type(kwh, '3')
    await userEvent.click(confirm)
    expect(await within(dialog).findByText(/its own final reading: 2.501 kWh/)).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('button', { name: "Use the charger's reading" }))
    expect(kwh).toHaveValue('2.501')
    await userEvent.click(confirm)
    await waitFor(() => expect(bodies).toHaveLength(2))
    expect(bodies[1]).toMatchObject({ action: 'settle', final_energy_wh: 2501 })
  })

  it("an empty reading settles with the charger's own, and says so", async () => {
    const bodies = serve(PENDING)
    signInAs('enebula_admin', ALL_PERMS)
    renderApp('/admin/sessions?id=s-1')
    const { confirm } = await openResolve()
    await userEvent.click(confirm)
    expect((await screen.findAllByText(/Settled with the charger's own reading, 2.50 kWh/)).length).toBeGreaterThan(0)
    expect(bodies[0]).toEqual({ reason: 'Meter read on site', action: 'settle' })
  })

  it('releases without sending an energy figure', async () => {
    const bodies = serve(PENDING)
    signInAs('enebula_admin', ALL_PERMS)
    renderApp('/admin/sessions?id=s-1')
    const { dialog, kwh, confirm } = await openResolve()
    await userEvent.type(kwh, '3')
    await userEvent.selectOptions(within(dialog).getByLabelText('What to do'), 'release')
    await userEvent.click(confirm)
    await waitFor(() => expect(bodies).toEqual([{ reason: 'Meter read on site', action: 'release' }]))
  })

  it('needs wallet:adjust', async () => {
    serve(PENDING)
    signInAs('operations_manager', ALL_PERMS.filter((p) => p !== 'wallet:adjust'))
    renderApp('/admin/sessions?id=s-1')
    await screen.findByText('Needs reconciliation')
    expect(screen.queryByRole('button', { name: 'Settle or release' })).toBeNull()
  })
})

describe('Remote start', () => {
  it('is offered only for a session the customer authorized', async () => {
    const bodies: unknown[] = []
    serve({ state: 'authorized' })
    server.use(
      http.post('*/api/v1/admin/chargers/ch-1/remote-start', async ({ request }) => {
        bodies.push(await request.json())
        return apiOk({ state: 'start_requested' }, undefined, 202)
      }),
    )
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/sessions?id=s-1')
    await userEvent.click(await screen.findByRole('button', { name: 'Start authorized session' }))
    const dialog = await screen.findByRole('alertdialog')
    expect(within(dialog).getByText(/already authorized this session/)).toBeInTheDocument()
    await userEvent.type(within(dialog).getByLabelText('Reason'), 'App crashed')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Confirm' }))
    await screen.findByText('Command sent to the charger.')
    expect(bodies).toEqual([{ reason: 'App crashed', session_id: 's-1' }])
  })

  it('is not offered while charging', async () => {
    serve({ state: 'charging' })
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/sessions?id=s-1')
    await screen.findByRole('button', { name: 'Stop session' })
    expect(screen.queryByRole('button', { name: 'Start authorized session' })).toBeNull()
  })
})
