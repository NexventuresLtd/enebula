import { useTranslation } from 'react-i18next'
import i18n from '../i18n'
import en from './locales/en.json'
import fr from './locales/fr.json'
import rw from './locales/rw.json'

/**
 * The full Terms and Privacy texts (`legal.terms.*`, `legal.privacy.*`) are
 * long, so they live here and not in the app-wide catalogues: the sign-in screen
 * and the rest of the app do not download them. They are merged into the same
 * `translation` namespace when the legal pages load (LegalDocument imports
 * `useTranslation` from this file, which is the react-i18next hook), so
 * `t('legal.privacy.title')` works as everywhere else. The short strings the
 * legal frame needs (`legal.backToApp`, `legal.draftNotice`, `legal.lastUpdated`)
 * stay in the app-wide catalogues. rw and fr are drafts pending native and legal review.
 */
const BUNDLES = { en, rw, fr } as const

for (const [lng, bundle] of Object.entries(BUNDLES)) {
  i18n.addResourceBundle(lng, 'translation', bundle, true, true)
}

export { useTranslation }
