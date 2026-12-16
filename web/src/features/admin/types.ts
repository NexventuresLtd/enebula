import type { Role } from '../../app/roles'

/** Field names are those of docs/admin-api.md (backend/internal/admin). Money is whole RWF, energy whole Wh. */

export interface Alert {
  id: string
  code: string
  severity: 'info' | 'warning' | 'critical'
  message: string
  subject_id: string
  created_at: string
  resolved_at: string | null
  resolved_by: string | null
}

/** One Rwanda calendar day; revenue is null without finance:read. */
interface DayFigures {
  sessions: number
  energy_wh: number
  revenue_rwf: number | null
}
export interface DailyTotals extends DayFigures {
  date: string
  simulated: DayFigures
}

export interface Dashboard {
  as_of: string
  timezone: string
  month_start: string
  stations: number
  chargers: { total: number; online: number; offline: number }
  connectors: { total: number; available: number }
  active_sessions: number
  energy_today_wh: number
  /** Null without finance:read: the card is hidden, never shown as 0. */
  revenue_today_rwf: number | null
  revenue_month_rwf: number | null
  customers: number
  failed_payments_today: number
  /** Simulated chargers and test payments: left out of every other figure. */
  simulated: { active_sessions: number; energy_today_wh: number; revenue_today_rwf: number | null; revenue_month_rwf: number | null; failed_payments_today: number }
  alerts: { open: number; latest: Alert[] }
  /** The last 14 days, oldest first, today last. Missing from an API older than this app. */
  daily?: DailyTotals[]
}

/** The money and energy flows of a period, for the real network or for the simulated one. */
export interface FinanceFlows {
  payment_volume_rwf: number
  successful_payments: number
  refunds_rwf: number
  refunded_payments: number
  /** Refunded by the provider but not taken back from the wallet; not part of refunds_rwf. */
  refunds_not_reversed_rwf: number
  recognized_revenue_rwf: number
  completed_sessions: number
  energy_wh: number
  unbilled_rwf: number
  billed_unfinished_rwf: number
  opening_billed_unfinished_rwf: number
}

export interface FinanceSummary extends FinanceFlows {
  from: string | null
  to: string | null
  adjustment_credits_rwf: number
  adjustment_debits_rwf: number
  /** Signed; normally 0. */
  other_movements_rwf: number
  opening_liability_rwf: number
  closing_liability_rwf: number
  wallet_liabilities_rwf: number
  wallets: number
  /** Left out of every flow above; net_wallet_rwf (signed) is inside the liability figures. */
  simulated: FinanceFlows & { net_wallet_rwf: number }
}

export interface ReconciliationRow {
  reason: string
  payment_id: string | null
  reference: string | null
  wallet_id: string | null
  expected_rwf: number
  actual_rwf: number
}

export interface Connector {
  id: string
  charger_id: string
  connector_no: number
  type: string
  max_power_kw: number | null
  enabled: boolean
  ocpp_status: string
  status_updated_at: string | null
  effective_status?: string
}

export interface FleetCharger {
  id: string
  station_id: string
  identity: string
  name: string
  protocol: string
  is_simulated: boolean
  rated_kw: number | null
  enabled: boolean
  vendor: string | null
  model: string | null
  firmware_version: string | null
  last_seen_at: string | null
  station_name: string
  organization_id: string
  online: boolean
  active_sessions: number
  connectors: Connector[]
}

export interface AdminSession {
  id: string
  state: string
  user_id: string
  customer_phone: string
  station_id: string
  station_name: string
  charger_id: string
  charger_identity: string
  connector_no: number
  energy_wh: number
  cost_rwf: number
  unbilled_rwf: number
  stop_reason: string | null
  receipt_number: string | null
  simulated: boolean
  started_at: string | null
  stopped_at: string | null
  created_at: string
}

export interface Station {
  id: string
  organization_id: string
  name: string
  address: string
  description?: string
  lat: number
  lng: number
  amenities?: string[]
  enabled: boolean
}

export interface Organization {
  id: string
  name: string
  kind: 'operator' | 'partner'
  city: string | null
  enabled: boolean
}

export interface Agreement {
  id: string
  station_id: string | null
  model: 'revenue_share' | 'host_fee' | 'hybrid'
  revenue_share_bps: number
  energy_buy_price_rwf_kwh: number
  host_fee_per_session_rwf: number
  vat_bps: number
  valid_from: string
  valid_to: string | null
}

export type TariffScope = 'organization' | 'station' | 'connector'

export interface TariffVersion {
  id: string
  sell_per_kwh: number
  vat_bps: number
  tax_inclusive: boolean
  max_session_minutes: number
  max_session_wh: number
  valid_from: string
  valid_to: string | null
}

export interface Tariff {
  id: string
  name: string
  scope: TariffScope
  target_id: string
  enabled: boolean
  versions?: TariffVersion[]
}

export interface Member {
  id: string
  email: string
  full_name: string
  role: string
  suspended: boolean
}

export type StaffRole = Exclude<Role, 'customer'>

/** Any staff account: Enebula's own team (no organization) or the staff of an organization. */
export interface StaffUser {
  id: string
  email: string | null
  full_name: string
  role: StaffRole
  organization_id: string | null
  organization_name: string | null
  suspended: boolean
  must_change_password: boolean
  /** Set by the server configuration: cannot be reset here. */
  password_managed: boolean
  last_login_at: string | null
  created_at: string
}

export interface StaffSummary {
  total: number
  suspended: number
  waiting_first_sign_in: number
  by_role: Partial<Record<StaffRole, number>>
}

export interface CustomerRow {
  id: string
  phone: string
  email: string | null
  full_name: string
  suspended: boolean
  balance_rwf: number
  created_at: string
}

export interface LedgerRow {
  id: number
  type: string
  amount_rwf: number
  balance_after_rwf: number
  note: string
  created_at: string
}

export interface PaymentRow {
  id: string
  reference: string
  provider: string
  channel: string
  amount_rwf: number
  credited_rwf: number | null
  status: string
  phone: string
  created_at: string
}

export interface CustomerDetail {
  customer: CustomerRow & { suspended_at: string | null; last_login_at: string | null; pin: { has_pin: boolean; locked: boolean }; phone_verified_at?: string | null; has_password?: boolean; must_change_password?: boolean; sign_in_locked_until?: string | null }
  wallet: { id: string; balance_rwf: number; held_rwf: number; available_rwf: number } | null
  ledger: LedgerRow[]
  sessions: AdminSession[]
  payments: PaymentRow[]
}

export interface AuditEntry {
  id: number
  actor_id: string | null
  actor_role: string | null
  action: string
  target: string
  detail: Record<string, unknown>
  created_at: string
}
