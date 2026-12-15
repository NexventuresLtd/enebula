import type { TFunction } from 'i18next'
import { ApiError } from '../../lib/api'
import { errorMessage } from '../../lib/errors'

/**
 * A translated message for a failed wallet or charging call, chosen by the API's
 * `error.code` and never by status text. A wrong PIN says how many tries are left
 * (`attempts_left`); with none left the wallet is locked and the message says so.
 */
export function chargingErrorMessage(t: TFunction, err: unknown): string {
  if (err instanceof ApiError && err.code === 'wrong_pin') {
    const left = err.details.attempts_left
    if (typeof left === 'number' && Number.isInteger(left) && left > 0) return t('errors.wrong_pin', { count: left })
    if (left === 0) return t('errors.wrong_pin_locked')
    return t('errors.wrong_pin_unknown')
  }
  return errorMessage(t, err)
}
