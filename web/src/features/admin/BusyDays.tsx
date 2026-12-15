import { Card } from '../../components/Card'
import { Reveal } from '../../components/Reveal'
import { cn } from '../../lib/cn'
import { intlLocale } from '../../lib/format'
import { useTranslation } from './i18n'
import type { DailyTotals } from './types'

const SHADES = ['bg-canvas text-slate-700', 'bg-mint text-navy-900', 'bg-brand-300 text-navy-900', 'bg-brand-700 text-white', 'bg-navy-900 text-white']

/** The last 14 days as a small calendar, Monday first: the more real sessions, the darker the day. */
export function BusyDays({ daily }: { daily: DailyTotals[] }) {
  const { t, i18n } = useTranslation()
  const locale = intlLocale(i18n.resolvedLanguage ?? i18n.language)
  // The dates are Rwanda calendar days already: noon UTC keeps each one on its day.
  const days = daily.map((d) => ({ at: new Date(`${d.date}T12:00:00Z`), sessions: d.sessions }))
  const max = Math.max(...days.map((d) => d.sessions), 1)
  const top = days.reduce((a, d) => (d.sessions > a.sessions ? d : a))
  const lead = (days[0]!.at.getUTCDay() + 6) % 7
  const letter = new Intl.DateTimeFormat(locale, { weekday: 'narrow', timeZone: 'UTC' })
  const full = new Intl.DateTimeFormat(locale, { weekday: 'long', day: 'numeric', month: 'long', timeZone: 'UTC' })
  return (
    <Reveal as="section" delay={120} className="h-full" aria-label={t('admin.dash.rhythm')}>
      <Card className="flex h-full flex-col">
        <h2 className="text-xl font-semibold tracking-tight text-navy-900">{t('admin.dash.rhythm')}</h2>
        <p className="mt-1 text-xs text-slate-600">{t('admin.dash.rhythmHint')}</p>
        <div aria-hidden="true" className="mt-5 grid grid-cols-7 gap-1.5 text-center text-xs font-medium text-slate-600">
          {Array.from({ length: 7 }, (_, i) => (
            // 5 January 2026 was a Monday.
            <span key={i}>{letter.format(new Date(Date.UTC(2026, 0, 5 + i, 12)))}</span>
          ))}
        </div>
        <ul className="mt-2 grid grid-cols-7 gap-1.5">
          {days.map((d, i) => {
            const label = t('admin.dash.daySessions', { day: full.format(d.at), count: d.sessions })
            return (
              <li
                key={i}
                title={label}
                style={i === 0 ? { gridColumnStart: lead + 1 } : undefined}
                className={cn('tabular mx-auto flex aspect-square w-full max-w-12 items-center justify-center rounded-full font-display text-sm font-medium transition-transform duration-200 hover:scale-110', SHADES[d.sessions === 0 ? 0 : Math.ceil((d.sessions / max) * 4)], i === days.length - 1 && 'ring-2 ring-navy-900/60 ring-offset-2')}
              >
                <span aria-hidden="true">{d.at.getUTCDate()}</span>
                <span className="sr-only">{label}</span>
              </li>
            )
          })}
        </ul>
        {top.sessions > 0 && (
          <div className="mt-auto pt-6">
            <div className="flex items-center gap-4 rounded-3xl bg-butter p-4">
              <span aria-hidden="true" className="tabular inline-flex size-14 shrink-0 items-center justify-center rounded-full bg-white/70 font-display text-2xl font-semibold text-navy-900">
                {top.at.getUTCDate()}
              </span>
              <div className="min-w-0">
                <p className="text-xs font-medium text-slate-700">{t('admin.dash.busiest')}</p>
                <p className="font-display text-base leading-snug font-semibold text-navy-900">{t('admin.dash.daySessions', { day: full.format(top.at), count: top.sessions })}</p>
              </div>
            </div>
          </div>
        )}
      </Card>
    </Reveal>
  )
}
