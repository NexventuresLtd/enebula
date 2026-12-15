import { useTranslation } from './i18n'
import { formatDate } from '../lib/format'
import { LEGAL_LAST_UPDATED } from './meta'

function list(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((v): v is string => typeof v === 'string') : []
}

/**
 * Renders a legal text from the translation catalogue: title, draft notice,
 * last-updated date, intro, then each section's paragraphs (body), list
 * (items) and closing paragraphs (footer).
 */
export function LegalDocument({ docKey, sections }: { docKey: 'legal.terms' | 'legal.privacy'; sections: readonly string[] }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? 'en'
  const part = (section: string, name: string) => list(t(`${docKey}.sections.${section}.${name}`, { returnObjects: true, defaultValue: [] }))

  return (
    <article className="glass-card mx-auto max-w-3xl animate-rise rounded-3xl p-5 md:p-10">
      <h1 className="text-3xl font-bold tracking-tight text-navy-900">{t(`${docKey}.title`)}</h1>
      <p className="mt-2 text-sm text-slate-600">
        <time dateTime={LEGAL_LAST_UPDATED}>{t('legal.lastUpdated', { date: formatDate(LEGAL_LAST_UPDATED, lng) })}</time>
      </p>
      {/* LEGAL-REVIEW: draft text pending counsel review. */}
      <p role="note" className="mt-4 rounded-xl border border-warning-600/40 bg-warning-50 px-3 py-2 text-sm font-medium text-warning-800">
        {t('legal.draftNotice')}
      </p>
      <p className="mt-6 text-base leading-7 text-slate-700">{t(`${docKey}.intro`)}</p>

      {sections.map((s) => {
        const body = part(s, 'body')
        const items = part(s, 'items')
        const footer = part(s, 'footer')
        return (
          <section key={s} aria-labelledby={`legal-${s}`} className="mt-8">
            <h2 id={`legal-${s}`} className="text-lg font-semibold text-navy-900">
              {t(`${docKey}.sections.${s}.title`)}
            </h2>
            {body.map((p, i) => (
              <p key={`b${i}`} className="mt-3 text-base leading-7 text-slate-700">
                {p}
              </p>
            ))}
            {items.length > 0 && (
              <ul className="mt-3 list-disc space-y-2 pl-6 text-base leading-7 text-slate-700">
                {items.map((it, i) => (
                  <li key={i}>{it}</li>
                ))}
              </ul>
            )}
            {footer.map((p, i) => (
              <p key={`f${i}`} className="mt-3 text-base leading-7 text-slate-700">
                {p}
              </p>
            ))}
          </section>
        )
      })}
    </article>
  )
}
