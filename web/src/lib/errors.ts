import type { TFunction } from 'i18next'
import i18n from '../i18n'
import { ApiError } from './api'

/** A user-facing message for any thrown value, translated by API error code when we know the code. */
export function errorMessage(t: TFunction, err: unknown): string {
  if (err instanceof ApiError) {
    const key = `errors.${err.code}`
    if (i18n.exists(key)) return t(key)
    if (err.message) return err.message
  }
  return t('errors.generic')
}
