import type { Amounts, PartnerCharger, PartnerPeriod, PartnerSession, PartnerSummary } from '../features/partner/partnerApi'

/** Fixtures in the shape of docs/partner-api.md. They also carry fields no partner screen may show. */
const ZERO: Amounts = { utility_rwf: 0, host_fee_rwf: 0, revenue_share_rwf: 0, total_rwf: 0 }

export function makePeriod(over: Partial<PartnerPeriod> = {}): PartnerPeriod {
  return {
    from: '2026-12-13T22:00:00Z',
    sessions: 3,
    energy_wh: 20_000,
    utility_rwf: 3000,
    host_fee_rwf: 500,
    revenue_share_rwf: 1500,
    total_rwf: 5000,
    simulated: { ...ZERO, sessions: 0, energy_wh: 0 },
    ...over,
  }
}

export function makeSummary(over: Partial<PartnerSummary> = {}): PartnerSummary {
  return { as_of: '2026-12-14T10:00:00Z', timezone: 'Africa/Kigali', today: makePeriod(), week: makePeriod(), month: makePeriod(), year: makePeriod(), ...over }
}

export function makePartnerCharger(over: Partial<PartnerCharger> = {}): PartnerCharger {
  return {
    id: 'c1',
    identity: 'DOVE-01',
    name: 'Lobby',
    station_name: 'Dove Hotel',
    rated_kw: 7,
    simulated: false,
    online: true,
    last_seen_at: null,
    connectors: [{ id: 'k1', connector_no: 1, type: 'GBT_AC', status: 'available', active_session: null }],
    ...over,
  }
}

export function makePartnerSession(over: Partial<PartnerSession> = {}): PartnerSession {
  return {
    id: 's1',
    state: 'completed',
    station_name: 'Dove Hotel',
    charger_identity: 'DOVE-01',
    charger_name: 'Lobby',
    connector_no: 1,
    customer_phone: '+250 78* *** 123',
    energy_wh: 5000,
    billing: { utility_rwf: 400, host_fee_rwf: 100, revenue_share_rwf: 140, total_rwf: 640 },
    simulated: false,
    started_at: '2026-12-14T09:30:00Z',
    stopped_at: '2026-12-14T10:00:00Z',
    ...over,
  }
}
