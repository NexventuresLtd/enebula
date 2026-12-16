import { useTranslation } from 'react-i18next'

/** The code itself, only when the API runs in development mode. */
export function DevCode({ code }: { code: string | null }) {
  const { t } = useTranslation()
  if (!code) return null
  return (
    <div role="note" className="mb-4 rounded-xl border border-dashed border-warning-600 bg-warning-50 px-3 py-2.5 text-sm text-warning-800">
      <p className="font-semibold">
        {t('auth.devCodeLabel')}: <span className="tabular font-mono text-base tracking-widest">{code}</span>
      </p>
      <p className="mt-0.5 text-xs">{t('auth.devCodeHint')}</p>
    </div>
  )
}
