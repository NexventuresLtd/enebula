import type { TFunction } from 'i18next'
import i18n from '../i18n'
import { ApiError } from './api'

/** A user-facing message for any thrown value, translated by API error code when we know the code. */
export function errorMessage(t: TFunction, err: unknown): string {
  if (err instanceof ApiError) {
    // A limit that says how long to wait: tell the person the wait.
    if (err.code === 'rate_limited' && err.retryAfter !== null) return t('errors.rate_limited_wait', { count: err.retryAfter })
    const key = `errors.${err.code}`
    if (i18n.exists(key)) return t(key)
    // Not an API envelope (proxy page, gateway error): never show it raw.
    if (err.code.startsWith('http_') || err.status >= 500) return t('errors.generic')
    if (err.message) return err.message
  }
  return t('errors.generic')
}
