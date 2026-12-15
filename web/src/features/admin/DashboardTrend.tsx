import { useState } from 'react'
import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { cn } from '../../lib/cn'
import { focusRing } from '../../components/Button'
import { still } from '../../lib/motion'
import { formatKwh, formatRwf, intlLocale } from '../../lib/format'
import { useTranslation } from './i18n'
import type { DailyTotals } from './types'

type Metric = 'energy' | 'sessions' | 'revenue'

/** Chart colours, checked together for colour-blind separation and contrast on white. Keep in step with theme.css. */
const REAL = '#00a735'
const SIMULATED = '#2a6fc9'

/** The last 14 days as stacked bars, one measure at a time; simulated activity is its own series and never in the total. */
export default function DashboardTrend({ daily }: { daily: DailyTotals[] }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const [chosen, setChosen] = useState<Metric>('energy')
  // Null revenue (no finance permission) is not offered, never drawn as 0.
  const canRevenue = daily.some((d) => d.revenue_rwf !== null)
  const metrics: Metric[] = canRevenue ? ['energy', 'sessions', 'revenue'] : ['energy', 'sessions']
  const metric = metrics.includes(chosen) ? chosen : 'energy'

  const pick = (d: Pick<DailyTotals, 'sessions' | 'energy_wh' | 'revenue_rwf'>) => (metric === 'energy' ? d.energy_wh : metric === 'sessions' ? d.sessions : (d.revenue_rwf ?? 0))
  const whole = new Intl.NumberFormat(intlLocale(lng))
  const show = (n: number) => (metric === 'energy' ? formatKwh(n, lng) : metric === 'revenue' ? formatRwf(n, lng) : whole.format(n))
  const compact = new Intl.NumberFormat(intlLocale(lng), { notation: 'compact', maximumFractionDigits: 1 })
  // Two figures are enough on the axis, and small test amounts do not all read as 0.
  const fine = new Intl.NumberFormat(intlLocale(lng), { maximumSignificantDigits: 2 })
  const tick = (n: number) => {
    const v = metric === 'energy' ? n / 1000 : n
    return v > 0 && v < 10 ? fine.format(v) : compact.format(v)
  }
  // The date is already a Rwanda calendar day: format it at noon UTC so no time zone moves it.
  const day = new Intl.DateTimeFormat(intlLocale(lng), { day: 'numeric', month: 'short', timeZone: 'UTC' })
  const rows = daily.map((d) => ({ day: day.format(new Date(`${d.date}T12:00:00Z`)), real: pick(d), simulated: pick(d.simulated) }))
  const total = rows.reduce((n, r) => n + r.real, 0)
  const hasSimulated = rows.some((r) => r.simulated > 0)
  const empty = total === 0 && !hasSimulated
  const animate = !still()

  return (
    <figure aria-label={t('admin.trend.title')} className="m-0">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-sm font-medium text-slate-600">{t('admin.trend.title')}</h2>
          <p className="tabular mt-1 font-display text-3xl font-semibold tracking-tight text-navy-900">{t('admin.trend.total', { value: show(total) })}</p>
          <p className="mt-0.5 text-xs text-slate-600">{t('admin.trend.totalNote')}</p>
        </div>
        <div role="group" aria-label={t('admin.trend.show')} className="inline-flex rounded-full bg-canvas p-1">
          {metrics.map((m) => (
            <button
              key={m}
              type="button"
              aria-pressed={m === metric}
              onClick={() => setChosen(m)}
              className={cn('min-h-10 rounded-full px-4 text-sm font-medium transition-colors duration-200 max-md:min-h-11', m === metric ? 'bg-navy-900 text-white' : 'text-slate-600 hover:text-navy-900', focusRing)}
            >
              {t(`admin.trend.${m}`)}
            </button>
          ))}
        </div>
      </div>

      {empty ? (
        <p className="flex h-64 items-center justify-center text-sm text-slate-600">{t('admin.trend.none')}</p>
      ) : (
        <div className="mt-5 h-72 w-full">
          <ResponsiveContainer width="100%" height="100%" minWidth={0}>
            <BarChart data={rows} margin={{ left: -8, right: 4, top: 4 }} barCategoryGap="28%">
              <CartesianGrid vertical={false} stroke="#e2e8f0" />
              <XAxis dataKey="day" tickLine={false} axisLine={{ stroke: '#cbd5e1' }} tick={{ fontSize: 12, fill: '#475569' }} minTickGap={16} />
              <YAxis tickFormatter={tick} allowDecimals={metric === 'energy'} tickLine={false} axisLine={false} width={48} tick={{ fontSize: 12, fill: '#475569' }} />
              <Tooltip
                cursor={{ fill: 'rgb(11 29 58 / 0.05)' }}
                formatter={(v) => show(Number(v))}
                contentStyle={{ borderRadius: 14, border: 'none', boxShadow: 'var(--shadow-lift)', fontSize: 13 }}
                labelStyle={{ fontWeight: 600, color: 'var(--color-navy-900)' }}
                itemStyle={{ color: '#334155' }}
              />
              <Bar dataKey="real" name={t('admin.trend.real')} stackId="a" fill={REAL} maxBarSize={26} radius={hasSimulated ? 0 : [8, 8, 0, 0]} isAnimationActive={animate} animationDuration={600} />
              {hasSimulated && <Bar dataKey="simulated" name={t('admin.trend.simulated')} stackId="a" fill={SIMULATED} stroke="#fff" strokeWidth={1} maxBarSize={26} radius={[8, 8, 0, 0]} isAnimationActive={animate} animationDuration={600} />}
            </BarChart>
          </ResponsiveContainer>
        </div>
      )}

      {hasSimulated && (
        <ul className="mt-2 flex flex-wrap gap-4 text-xs font-medium text-slate-700">
          {(
            [
              ['real', 'bg-brand-600'],
              ['simulated', 'bg-azure-600'],
            ] as const
          ).map(([k, swatch]) => (
            <li key={k} className="flex items-center gap-1.5">
              <span aria-hidden="true" className={cn('size-2.5 rounded-sm', swatch)} />
              {t(`admin.trend.${k}`)}
            </li>
          ))}
        </ul>
      )}
      <details className="mt-3 text-sm">
        <summary className={cn('inline-flex min-h-11 cursor-pointer items-center rounded-lg font-semibold text-brand-800 hover:underline', focusRing)}>{t('admin.trend.table')}</summary>
        <div className="overflow-x-auto">
          <table className="tabular w-full text-left">
            <thead className="text-xs text-slate-600">
              <tr>
                <th scope="col" className="py-2 pr-4 font-semibold">
                  {t('admin.trend.day')}
                </th>
                <th scope="col" className="py-2 pr-4 text-right font-semibold">
                  {t('admin.trend.real')}
                </th>
                {hasSimulated && (
                  <th scope="col" className="py-2 text-right font-semibold">
                    {t('admin.trend.simulated')}
                  </th>
                )}
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200/70">
              {rows.map((r, i) => (
                <tr key={daily[i]!.date}>
                  <th scope="row" className="py-1.5 pr-4 font-normal">
                    {r.day}
                  </th>
                  <td className="py-1.5 pr-4 text-right">{show(r.real)}</td>
                  {hasSimulated && <td className="py-1.5 text-right">{show(r.simulated)}</td>}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </details>
    </figure>
  )
}
