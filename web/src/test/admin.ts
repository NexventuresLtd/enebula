import type { AdminSession, Dashboard, FleetCharger } from '../features/admin/types'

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
    alerts: { open: 0, latest: [] },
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
