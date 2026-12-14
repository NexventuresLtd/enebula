import { ApiError } from '../../lib/api'

/** The platform's default minimum top-up (the API's MIN_TOPUP_RWF default). */
export const DEFAULT_MIN_TOPUP_RWF = 5000

/**
 * The smallest top-up the app offers, in whole RWF. A build-time setting
 * (`VITE_MIN_TOPUP_RWF`, see .env.example) that should match the API's
 * MIN_TOPUP_RWF; the API enforces its own value whatever this says, and the
 * app shows the API's number when the two differ.
 */
export function minTopupRwf(configured: string | undefined = import.meta.env.VITE_MIN_TOPUP_RWF): number {
  const n = Number(configured?.trim())
  return Number.isSafeInteger(n) && n > 0 ? n : DEFAULT_MIN_TOPUP_RWF
}

/** The minimum an `amount_too_low` answer names ("The minimum top-up is 7500 RWF."), or null. */
export function minimumFromError(err: unknown): number | null {
  if (!(err instanceof ApiError) || err.code !== 'amount_too_low') return null
  const m = /(\d[\d,. ]*)\s*RWF/i.exec(err.message)
  const n = m ? Number(m[1]!.replace(/\D/g, '')) : NaN
  return Number.isSafeInteger(n) && n > 0 ? n : null
}
