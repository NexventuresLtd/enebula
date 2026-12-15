import { useQuery } from '@tanstack/react-query'
import { api } from '../../lib/api'
import { maskPhone } from '../../lib/format'

/**
 * The partner API client: the ONE place that knows the shape of
 * GET /api/v1/partner/{summary,chargers,sessions} (docs/partner-api.md in the
 * t19-partner worktree). Money is whole RWF, energy whole Wh. The API has no
 * field for the customer's price, so none exists here either.
 */

export interface Amounts {
  utility_rwf: number
  host_fee_rwf: number
  revenue_share_rwf: number
  total_rwf: number
}

export interface PartnerPeriod extends Amounts {
  from: string
  sessions: number
  energy_wh: number
  /** The part of this period's figures that came from simulated chargers (test data; zeros when none). */
  simulated: Amounts & { sessions: number; energy_wh: number }
}

export const PERIOD_KEYS = ['today', 'week', 'month', 'year'] as const
export type PeriodKey = (typeof PERIOD_KEYS)[number]

export interface PartnerSummary extends Record<PeriodKey, PartnerPeriod> {
  as_of: string
  timezone: string
}

export interface PartnerConnector {
  id: string
  connector_no: number
  type: string
  status: string
  active_session: { id: string; state: string; customer_phone: string; energy_wh: number; started_at: string | null } | null
}

export interface PartnerCharger {
  id: string
  identity: string
  name: string
  station_name: string
  rated_kw: number | null
  simulated: boolean
  online: boolean
  last_seen_at: string | null
  connectors: PartnerConnector[]
}

export interface PartnerSession {
  id: string
  state: string
  station_name: string
  charger_identity: string
  charger_name: string
  connector_no: number
  /** Masked by the API (and masked again here if it ever arrives whole); "" when the customer has none. */
  customer_phone: string
  energy_wh: number
  /** Null unless the session is completed: nothing is owed before that. */
  billing: Amounts | null
  simulated: boolean
  started_at: string | null
  stopped_at: string | null
}

/** A phone is shown masked, always. */
export function safePhone(phone: string): string {
  if (phone === '') return '—'
  return phone.includes('*') ? phone : maskPhone(phone)
}

export const partnerSummaryKey = ['partner', 'summary'] as const

export function usePartnerSummary() {
  return useQuery({ queryKey: partnerSummaryKey, refetchInterval: 60_000, queryFn: ({ signal }) => api.get<PartnerSummary>('/partner/summary', { signal }) })
}
