import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import i18n from '../../i18n'
import { formatRwf } from '../../lib/format'
import { errorMessage } from '../../lib/errors'
import { ApiError } from '../../lib/api'
import en from './locales/en.json'
import fr from './locales/fr.json'
import rw from './locales/rw.json'

/**
 * The admin console's texts live beside the feature and are merged into the
 * `translation` namespace the first time an admin screen is loaded (keys
 * `admin.*`). Kinyarwanda and French are drafts for native review.
 */
const BUNDLES = { en, rw, fr } as const

for (const [lng, bundle] of Object.entries(BUNDLES)) {
  i18n.addResourceBundle(lng, 'translation', bundle, true, true)
}

export { useTranslation }

/** A message for any failure: the admin catalogue by error code first, then the app-wide one. */
export function adminError(t: TFunction, err: unknown): string {
  if (err instanceof ApiError) {
    const key = `admin.errors.${err.code}`
    if (err.code === 'insufficient_funds' && typeof err.details.held_rwf === 'number' && typeof err.details.available_rwf === 'number') {
      return t('admin.errors.insufficient_funds_detail', { held: formatRwf(err.details.held_rwf, i18n.language), available: formatRwf(err.details.available_rwf, i18n.language) })
    }
    // Which value is wrong is only in the server's own (English) sentence.
    if (err.code === 'validation_error' && err.message && err.message !== err.code) return `${t(key)} ${err.message}`
    if (i18n.exists(key)) return t(key)
  }
  return errorMessage(t, err)
}
