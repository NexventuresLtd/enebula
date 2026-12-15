import { useTranslation } from 'react-i18next'
import i18n from '../../i18n'
import en from './locales/en.json'
import fr from './locales/fr.json'
import rw from './locales/rw.json'

/** The partner portal's texts (`partner.*`), merged on first load. Kinyarwanda and French are drafts. */
for (const [lng, bundle] of Object.entries({ en, rw, fr })) {
  i18n.addResourceBundle(lng, 'translation', bundle, true, true)
}

export { useTranslation }
