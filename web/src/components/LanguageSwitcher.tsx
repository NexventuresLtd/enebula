import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import { LANGUAGES, setLanguage, type Language } from '../i18n'
import { cn } from '../lib/cn'

/** Language choice (en / rw / fr), remembered on this device. */
export function LanguageSwitcher({ className, inverse }: { className?: string; inverse?: boolean }) {
  const { t, i18n } = useTranslation()
  const id = useId()
  return (
    <div className={cn('flex items-center gap-2', className)}>
      <label htmlFor={id} className="sr-only">
        {t('lang.label')}
      </label>
      <select
        id={id}
        value={i18n.resolvedLanguage ?? 'en'}
        onChange={(e) => void setLanguage(e.target.value as Language)}
        className={cn(
          'min-h-11 rounded-full border pl-3 pr-1 max-sm:w-24 py-1.5 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-700',
          inverse ? 'border-white/30 bg-navy-800 text-white' : 'border-slate-400 bg-white/80 text-slate-800 hover:bg-white',
        )}
      >
        {LANGUAGES.map((l) => (
          <option key={l.code} value={l.code} lang={l.code}>
            {l.native}
          </option>
        ))}
      </select>
    </div>
  )
}
