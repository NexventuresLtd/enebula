import { useTranslation } from 'react-i18next'
import i18n from '../../i18n'
import en from './locales/en.json'
import fr from './locales/fr.json'
import rw from './locales/rw.json'

/**
 * The map and station screens' texts live beside the feature, not in the
 * app-wide catalogues, so the sign-in and legal pages do not carry them. They
 * are merged into the same `translation` namespace the first time a customer
 * screen is loaded (keys such as `station.*`, `map.*`, `filters.*`, plus a few
 * `errors.*`), so `t('station.details')` works as everywhere else.
 *
 * Components of this feature import `useTranslation` from here (it is the
 * react-i18next hook) so the merge has always happened before they render.
 * Kinyarwanda and French are drafts for native review, like the app-wide ones.
 */
const BUNDLES = { en, rw, fr } as const

for (const [lng, bundle] of Object.entries(BUNDLES)) {
  i18n.addResourceBundle(lng, 'translation', bundle, true, true)
}

export { useTranslation }
