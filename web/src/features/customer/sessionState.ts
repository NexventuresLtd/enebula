import type { SessionDto } from './chargingTypes'

/**
 * The twelve states of a charging session as the server reports them. What the
 * screen says about a session comes from here, never from a button the person
 * pressed: "completed" is shown only when the server's state is `completed`.
 */
export type SessionPhase = 'starting' | 'charging' | 'stopping' | 'interrupted' | 'finalising' | 'completed' | 'failed' | 'unknown'

const PHASE: Record<string, SessionPhase> = {
  created: 'starting',
  payment_pending: 'starting',
  authorized: 'starting',
  start_requested: 'starting',
  starting: 'starting',
  charging: 'charging',
  stop_requested: 'stopping',
  stopping: 'stopping',
  interrupted: 'interrupted',
  reconciliation_pending: 'finalising',
  completed: 'completed',
  failed: 'failed',
}

export function phaseOf(state: string): SessionPhase {
  return PHASE[state] ?? 'unknown'
}

/** The session has ended for good: nothing more will change but (briefly) its receipt. */
export const isEnded = (s: Pick<SessionDto, 'state'>) => s.state === 'completed' || s.state === 'failed'

/** Nothing left to watch: failed, or completed with its receipt ready. */
export const isSettledSession = (s: SessionDto | undefined) => s !== undefined && (s.state === 'failed' || (s.state === 'completed' && s.receipt_id !== null))

const STOP_REASONS = new Set([
  'guest_request',
  'low_balance',
  'max_duration',
  'max_energy',
  'charger_fault',
  'admin',
  'lost_contact',
  'ev_disconnected',
  'remote_start_rejected',
  'remote_start_failed',
  'charger_offline',
  'start_timeout',
])

/** The translation key suffix for a stop reason; anything the app does not know is "other". */
export function stopReasonKey(reason: string | null): string | null {
  if (!reason) return null
  return STOP_REASONS.has(reason) ? reason : 'other'
}

/** A value from the socket that has the shape of a session resource (id, state, numbers), or null. */
export function toSession(data: unknown): SessionDto | null {
  const s = data as Partial<SessionDto> | null
  if (!s || typeof s !== 'object') return null
  if (typeof s.id !== 'string' || typeof s.state !== 'string') return null
  if (!s.connector || !s.station || !s.wallet) return null
  for (const k of ['duration_s', 'energy_wh', 'cost_rwf', 'power_w', 'price_per_kwh_rwf'] as const) {
    if (typeof s[k] !== 'number' || !Number.isFinite(s[k])) return null
  }
  return s as SessionDto
}
