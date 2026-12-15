import { useEffect, useState } from 'react'
import { useTranslation } from './i18n'
import { focusRing } from '../components/Button'
import { Cable } from '../components/Cable'
import { cn } from '../lib/cn'
import { formatDate } from '../lib/format'
import { LEGAL_LAST_UPDATED } from './meta'

function list(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((v): v is string => typeof v === 'string') : []
}

/** The section at the top of the screen, followed while scrolling. */
function useReading(sections: readonly string[]): string | undefined {
  const [at, setAt] = useState(sections[0])
  useEffect(() => {
    const read = () => setAt(sections.findLast((s) => (document.getElementById(`legal-${s}`)?.getBoundingClientRect().top ?? Infinity) < 180) ?? sections[0])
    window.addEventListener('scroll', read, { passive: true })
    return () => window.removeEventListener('scroll', read)
  }, [sections])
  return at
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

  const reading = useReading(sections)

  return (
    <>
      <div className="brand-panel relative animate-rise overflow-hidden rounded-tile px-6 py-10 text-white md:px-12 md:py-16">
        <Cable className="pointer-events-none absolute -right-10 bottom-0 w-[32rem] max-w-full opacity-40" />
        <h1 className="relative text-4xl font-semibold tracking-tight text-balance md:text-6xl">{t(`${docKey}.title`)}</h1>
        <p className="relative mt-3 text-sm text-slate-200">
          <time dateTime={LEGAL_LAST_UPDATED}>{t('legal.lastUpdated', { date: formatDate(LEGAL_LAST_UPDATED, lng) })}</time>
        </p>
      </div>
      <div className="mt-5 grid items-start gap-5 xl:grid-cols-12">
        <nav aria-label={t('legal.contents')} className="glass-card hidden max-h-[calc(100dvh-7.5rem)] overflow-y-auto rounded-tile p-4 xl:sticky xl:top-24 xl:col-span-4 xl:block">
          <ol>
            {sections.map((s) => (
              <li key={s}>
                <a href={`#legal-${s}`} aria-current={s === reading ? 'location' : undefined} className={cn('flex min-h-11 items-center rounded-2xl px-4 py-2 text-sm font-medium transition-colors duration-200', s === reading ? 'bg-navy-900 text-white' : 'text-slate-700 hover:bg-canvas', focusRing)}>
                  {t(`${docKey}.sections.${s}.title`)}
                </a>
              </li>
            ))}
          </ol>
        </nav>
        <article className="glass-card rounded-tile p-6 md:p-12 xl:col-span-8">
      {/* LEGAL-REVIEW: draft text pending counsel review. */}
      <p role="note" className="rounded-2xl bg-warning-50 px-4 py-3 text-sm font-medium text-warning-800 ring-1 ring-warning-600/30 ring-inset">
        {t('legal.draftNotice')}
      </p>
      <p className="mt-6 text-base leading-7 max-w-prose text-slate-700">{t(`${docKey}.intro`)}</p>

      {sections.map((s) => {
        const body = part(s, 'body')
        const items = part(s, 'items')
        const footer = part(s, 'footer')
        return (
          <section key={s} aria-labelledby={`legal-${s}`} className="mt-11">
            <h2 id={`legal-${s}`} className="scroll-mt-28 text-2xl font-semibold tracking-tight text-navy-900">
              {t(`${docKey}.sections.${s}.title`)}
            </h2>
            {body.map((p, i) => (
              <p key={`b${i}`} className="mt-3 text-base leading-7 max-w-prose text-slate-700">
                {p}
              </p>
            ))}
            {items.length > 0 && (
              <ul className="mt-3 list-disc space-y-2 pl-6 text-base leading-7 max-w-prose text-slate-700">
                {items.map((it, i) => (
                  <li key={i}>{it}</li>
                ))}
              </ul>
            )}
            {footer.map((p, i) => (
              <p key={`f${i}`} className="mt-3 text-base leading-7 max-w-prose text-slate-700">
                {p}
              </p>
            ))}
          </section>
        )
      })}
        </article>
      </div>
    </>
  )
}
