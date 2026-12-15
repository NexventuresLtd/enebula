import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { ALL_PERMS, makeCharger } from '../../test/admin'
import { kigaliIso, periodStates } from './period'

const station = { id: 'st-1', organization_id: 'org-1', name: 'Dove Station', address: '', lat: 0, lng: 0, enabled: true }
const org = { id: 'org-1', name: 'Dove Hotel', kind: 'partner', city: 'Kigali', enabled: true }

/** Lists the pickers use, and a recorder for one write. */
function lists(chargers = [makeCharger()]) {
  server.use(
    http.get('*/api/v1/admin/stations', () => apiOk([station], { total: 1 })),
    http.get('*/api/v1/admin/organizations', () => apiOk([org], { total: 1 })),
    http.get('*/api/v1/admin/fleet', () => apiOk(chargers, { total: chargers.length })),
    http.get('*/api/v1/admin/fleet/ch-1', () => apiOk(chargers[0])),
    http.get('*/api/v1/admin/sessions', () => apiOk([], { total: 0 })),
  )
}
function record(method: 'post' | 'patch', path: string, reply: unknown) {
  const bodies: unknown[] = []
  server.use(
    http[method](`*/api/v1${path}`, async ({ request }) => {
      const text = await request.text()
      bodies.push(text ? JSON.parse(text) : undefined)
      return apiOk(reply, undefined, method === 'post' ? 201 : 200)
    }),
  )
  return bodies
}

describe('Add charger', () => {
  it('sends the charger with its connectors, shows the password once with a copy button, and forgets it when dismissed', async () => {
    lists([])
    const bodies = record('post', '/admin/chargers', { charger: { identity: 'DOVE-02' }, ocpp_password: 'one-time-pw' })
    signInAs('operations_manager', ALL_PERMS)
    const user = userEvent.setup()
    renderApp('/admin/chargers')
    await user.click(await screen.findByRole('button', { name: 'Add charger' }))
    const d = within(await screen.findByRole('alertdialog'))
    const confirm = d.getByRole('button', { name: 'Add charger' })
    expect(confirm).toBeDisabled()
    await d.findByRole('option', { name: 'Dove Station' })
    await user.selectOptions(d.getByLabelText('Station'), 'st-1')
    await user.type(d.getByLabelText('Charger ID'), 'DOVE-02')
    await user.type(d.getByLabelText('Name'), 'Parking')
    await user.type(d.getByLabelText('Rated power (kW)'), '7.4')
    await user.click(d.getByRole('button', { name: 'Add connector' }))
    await user.click(confirm)
    expect(await screen.findByText('one-time-pw')).toBeInTheDocument()
    expect(screen.getByText(/it cannot be shown again/)).toBeInTheDocument()
    expect(bodies).toEqual([
      {
        station_id: 'st-1',
        identity: 'DOVE-02',
        name: 'Parking',
        protocol: 'ocpp1.6',
        is_simulated: false,
        rated_kw: 7.4,
        connectors: [
          { connector_no: 1, type: 'GBT_AC', max_power_kw: null },
          { connector_no: 2, type: 'GBT_AC', max_power_kw: null },
        ],
      },
    ])
    await user.click(screen.getByRole('button', { name: 'Copy password' }))
    expect(await screen.findByRole('button', { name: 'Copied' })).toBeInTheDocument()
    expect(await navigator.clipboard.readText()).toBe('one-time-pw')
    await user.click(screen.getByRole('button', { name: 'I have saved it' }))
    expect(screen.queryByText('one-time-pw')).toBeNull()
  })

  it('is not offered without stations:write', async () => {
    lists()
    signInAs('station_manager', ['chargers:read', 'chargers:control'])
    renderApp('/admin/chargers')
    await screen.findByRole('link', { name: 'DOVE-01' })
    expect(screen.queryByRole('button', { name: 'Add charger' })).toBeNull()
  })
})

describe('Charger setup', () => {
  it('edits only what changed', async () => {
    lists()
    const bodies = record('patch', '/admin/chargers/ch-1', {})
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/chargers/ch-1')
    await userEvent.click(await screen.findByRole('button', { name: 'New connection password' })) // opens, then cancel: nothing is sent
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
    await userEvent.click(screen.getAllByRole('button', { name: 'Edit' })[0]!)
    const d = within(await screen.findByRole('alertdialog'))
    expect(d.getByRole('button', { name: 'Save' })).toBeDisabled()
    await userEvent.click(d.getByLabelText('In use'))
    await userEvent.click(d.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(bodies).toEqual([{ enabled: false }]))
  })

  it('adds and edits a connector; a used number is refused', async () => {
    lists()
    const added = record('post', '/admin/connectors', {})
    const edited = record('patch', '/admin/connectors/cn-1', {})
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/chargers/ch-1')
    await userEvent.click(await screen.findByRole('button', { name: 'Add connector' }))
    let d = within(await screen.findByRole('alertdialog'))
    const no = d.getByLabelText('Number')
    expect(no).toHaveValue('2')
    await userEvent.clear(no)
    await userEvent.type(no, '1')
    expect(d.getByRole('button', { name: 'Save' })).toBeDisabled()
    await userEvent.clear(no)
    await userEvent.type(no, '3')
    await userEvent.selectOptions(d.getByLabelText('Plug type'), 'CCS2')
    await userEvent.click(d.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(added).toEqual([{ charger_id: 'ch-1', connector_no: 3, type: 'CCS2', max_power_kw: null }]))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    await userEvent.click(screen.getByRole('button', { name: 'Edit connector 1' }))
    d = within(await screen.findByRole('alertdialog'))
    await userEvent.click(d.getByLabelText('In use'))
    await userEvent.click(d.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(edited).toEqual([{ type: 'GBT_AC', enabled: false, max_power_kw: 7 }]))
  })

  it('a connector the charger reports as Unavailable can be put back in service', async () => {
    const c = makeCharger()
    lists([{ ...c, connectors: [{ ...c.connectors[0]!, ocpp_status: 'Unavailable', effective_status: 'unavailable' }] }])
    const bodies = record('post', '/admin/chargers/ch-1/change-availability', { status: 'accepted' })
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/chargers/ch-1')
    await userEvent.click(await screen.findByRole('button', { name: 'Put back in service' }))
    const d = within(await screen.findByRole('alertdialog'))
    await userEvent.type(d.getByLabelText('Reason'), 'Repaired')
    await userEvent.click(d.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(bodies).toEqual([{ reason: 'Repaired', connector_no: 1, available: true }]))
  })
})

describe('Tariffs', () => {
  it('adds a price: percent becomes basis points, kWh becomes Wh, and times are Kigali times', async () => {
    lists()
    server.use(http.get('*/api/v1/admin/tariffs/t-1', () => apiOk({ id: 't-1', name: 'Hotel rate', scope: 'organization', target_id: 'org-1', enabled: true })))
    const bodies = record('post', '/admin/tariffs/t-1/versions', {})
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/tariffs?id=t-1')
    expect(await screen.findByText(/No price yet/)).toBeInTheDocument()
    expect(await screen.findByText('Dove Hotel')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Add price' }))
    const d = within(await screen.findByRole('alertdialog'))
    await userEvent.type(d.getByLabelText('Price per kWh (RWF)'), '350')
    await userEvent.clear(d.getByLabelText('VAT (%)'))
    await userEvent.type(d.getByLabelText('VAT (%)'), '18.5')
    await userEvent.type(d.getByLabelText(/Starts/), '2027-01-01T00:00')
    await userEvent.click(d.getByRole('button', { name: 'Add price' }))
    await waitFor(() => expect(bodies).toEqual([{ sell_per_kwh: 350, vat_bps: 1850, tax_inclusive: true, max_session_minutes: 240, max_session_wh: 60000, valid_from: '2027-01-01T00:00:00+02:00' }]))
  })

  it('says what to do when the target already has a tariff', async () => {
    lists()
    server.use(http.get('*/api/v1/admin/tariffs', () => apiOk([], { total: 0 })), http.post('*/api/v1/admin/tariffs', () => apiError(409, 'conflict')))
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/tariffs')
    await screen.findByText('No tariffs yet.')
    await userEvent.click(screen.getByRole('button', { name: 'Add tariff' }))
    const d = within(await screen.findByRole('alertdialog'))
    await userEvent.type(d.getByLabelText('Name'), 'Hotel rate')
    await d.findByRole('option', { name: 'Dove Hotel' })
    await userEvent.selectOptions(d.getByLabelText('Which one'), 'org-1')
    await userEvent.click(d.getByRole('button', { name: 'Add tariff' }))
    expect(await d.findByText(/already has a tariff/)).toBeInTheDocument()
  })
})

describe('Agreements', () => {
  it('adds a revenue share: 30% is 3000 basis points and the unused host fee is 0', async () => {
    lists()
    server.use(http.get('*/api/v1/admin/organizations/org-1/agreements', () => apiOk([])))
    const bodies = record('post', '/admin/organizations/org-1/agreements', {})
    signInAs('operations_manager', ALL_PERMS.filter((p) => p !== 'orgs:write'))
    renderApp('/admin/organizations')
    await userEvent.click(await screen.findByRole('button', { name: 'Agreements' }))
    expect(await screen.findByText(/No agreement yet/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Add agreement' }))
    const d = within(await screen.findByRole('alertdialog'))
    await userEvent.type(d.getByLabelText("Partner's share of revenue (%)"), '30')
    await userEvent.type(d.getByLabelText('Electricity cost repaid per kWh (RWF)'), '150')
    await userEvent.click(d.getByRole('button', { name: 'Add agreement' }))
    await waitFor(() => expect(bodies).toEqual([{ model: 'revenue_share', revenue_share_bps: 3000, energy_buy_price_rwf_kwh: 150, host_fee_per_session_rwf: 0, vat_bps: 1800 }]))
  })
})

describe('periods', () => {
  it('the latest started and not ended period is current', () => {
    const now = Date.parse('2026-12-15T00:00:00Z')
    const p = (id: string, valid_from: string, valid_to: string | null = null) => ({ id, valid_from, valid_to })
    const s = periodStates([p('next', '2027-01-01T00:00:00Z'), p('new', '2026-12-01T00:00:00Z'), p('old', '2026-01-01T00:00:00Z'), p('done', '2026-12-02T00:00:00Z', '2026-12-03T00:00:00Z')], now)
    expect(Object.fromEntries(s)).toEqual({ next: 'scheduled', new: 'current', old: 'replaced', done: 'ended' })
    expect(kigaliIso('')).toBeUndefined()
  })
})
