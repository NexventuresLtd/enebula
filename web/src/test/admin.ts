import type { AdminSession, Dashboard, FinanceSummary, FleetCharger } from '../features/admin/types'

/** Test fixtures: no real phone numbers, masked as the API masks them. */
export const ALL_PERMS = ['chargers:read', 'chargers:control', 'stations:write', 'tariffs:write', 'finance:read', 'audit:read', 'customers:read', 'wallet:adjust', 'orgs:write']

export function makeDashboard(over: Partial<Dashboard> = {}): Dashboard {
  return {
    as_of: '2026-12-14T10:00:00Z',
    timezone: 'Africa/Kigali',
    month_start: '2026-11-30T22:00:00Z',
    stations: 2,
    chargers: { total: 2, online: 1, offline: 1 },
    connectors: { total: 4, available: 1 },
    active_sessions: 1,
    energy_today_wh: 1234,
    revenue_today_rwf: 432,
    revenue_month_rwf: 1482,
    customers: 2,
    failed_payments_today: 1,
    simulated: { active_sessions: 0, energy_today_wh: 0, revenue_today_rwf: 0, revenue_month_rwf: 0, failed_payments_today: 0 },
    alerts: { open: 0, latest: [] },
    daily: Array.from({ length: 14 }, (_, i) => ({ date: `2026-12-${String(i + 1).padStart(2, '0')}`, sessions: 1, energy_wh: 1000, revenue_rwf: 100, simulated: { sessions: 0, energy_wh: 0, revenue_rwf: 0 } })),
    ...over,
  }
}

const NO_FLOWS = {
  payment_volume_rwf: 0,
  successful_payments: 0,
  refunds_rwf: 0,
  refunded_payments: 0,
  refunds_not_reversed_rwf: 0,
  recognized_revenue_rwf: 0,
  completed_sessions: 0,
  energy_wh: 0,
  unbilled_rwf: 0,
  billed_unfinished_rwf: 0,
  opening_billed_unfinished_rwf: 0,
}

/** A period whose figures add up: 5,000 in, 432 charged, so 4,568 left in wallets. */
export function makeFinance(over: Partial<FinanceSummary> = {}): FinanceSummary {
  return {
    ...NO_FLOWS,
    from: null,
    to: null,
    payment_volume_rwf: 5000,
    successful_payments: 1,
    recognized_revenue_rwf: 432,
    completed_sessions: 1,
    energy_wh: 1234,
    adjustment_credits_rwf: 0,
    adjustment_debits_rwf: 0,
    other_movements_rwf: 0,
    opening_liability_rwf: 0,
    closing_liability_rwf: 4568,
    wallet_liabilities_rwf: 4568,
    wallets: 1,
    simulated: { ...NO_FLOWS, net_wallet_rwf: 0 },
    ...over,
  }
}

export function makeCharger(over: Partial<FleetCharger> = {}): FleetCharger {
  return {
    id: 'ch-1',
    station_id: 'st-1',
    identity: 'DOVE-01',
    name: 'Lobby',
    protocol: 'ocpp1.6',
    is_simulated: false,
    rated_kw: 7,
    enabled: true,
    vendor: null,
    model: null,
    firmware_version: null,
    last_seen_at: '2026-12-14T09:59:00Z',
    station_name: 'Dove Station',
    organization_id: 'org-1',
    online: true,
    active_sessions: 0,
    connectors: [{ id: 'cn-1', charger_id: 'ch-1', connector_no: 1, type: 'GBT_AC', max_power_kw: 7, enabled: true, ocpp_status: 'Available', status_updated_at: null, effective_status: 'available' }],
    ...over,
  }
}

export function makeAdminSession(over: Partial<AdminSession> = {}): AdminSession {
  return {
    id: 's-1',
    state: 'charging',
    user_id: 'u-1',
    customer_phone: '+25078*****01',
    station_id: 'st-1',
    station_name: 'Dove Station',
    charger_id: 'ch-1',
    charger_identity: 'DOVE-01',
    connector_no: 1,
    energy_wh: 1234,
    cost_rwf: 432,
    unbilled_rwf: 0,
    stop_reason: null,
    receipt_number: null,
    simulated: false,
    started_at: '2026-12-14T09:30:00Z',
    stopped_at: null,
    created_at: '2026-12-14T09:29:00Z',
    ...over,
  }
}
