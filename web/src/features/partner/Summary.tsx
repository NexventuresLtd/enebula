import { CalendarDays, CalendarRange, ChartNoAxesCombined, Sun, type LucideIcon } from 'lucide-react'
import { Badge } from '../../components/Badge'
import { Cable } from '../../components/Cable'
import { CountUp } from '../../components/CountUp'
import { Donut } from '../../components/Donut'
import { ErrorState } from '../../components/ErrorState'
import { Kpi } from '../../components/Kpi'
import { PageHeader } from '../../components/PageHeader'
import { Reveal } from '../../components/Reveal'
import { LoadingBlock } from '../../components/Skeleton'
import { cn } from '../../lib/cn'
import { formatKwh, formatRwf, formatRwfParts } from '../../lib/format'
import { adminError } from '../admin/i18n'
import { useTranslation } from './i18n'
import { PERIOD_KEYS, usePartnerSummary, type Amounts, type PartnerPeriod, type PeriodKey } from './partnerApi'

const ICON: Record<PeriodKey, LucideIcon> = { today: Sun, week: CalendarDays, month: CalendarRange, year: ChartNoAxesCombined }

/** This month leads; the API's own order is today, week, month, year. */
const SHOWN: PeriodKey[] = ['month', ...PERIOD_KEYS.filter((k) => k !== 'month')]
const TINTS = { mint: 'bg-mint text-navy-900', butter: 'bg-butter text-navy-900', lilac: 'bg-lilac text-navy-900' }
const TINT: Record<Exclude<PeriodKey, 'month'>, keyof typeof TINTS> = { today: 'mint', week: 'butter', year: 'lilac' }
const PARTS = [
  ['utility_rwf', 'partner.reimbursement', 'bg-azure-600', '#8fc0ff'],
  ['host_fee_rwf', 'partner.hostFee', 'bg-butter', '#fde7a6'],
  ['revenue_share_rwf', 'partner.revenueShare', 'bg-brand-600', '#4ade80'],
] as const

/** One period's earnings: this month is the dark panel, the others are tiles. The bar shows what the total is made of. */
function Period({ k, p, lng }: { k: PeriodKey; p: PartnerPeriod; lng: string }) {
  const { t } = useTranslation()
  // The real amount owed leaves out simulated (test) sessions; those are shown apart.
  const real = (f: keyof Amounts) => p[f] - p.simulated[f]
  const main = k === 'month'
  const label = t(`partner.period.${k}`)
  const Icon = ICON[k]
  const whole = Math.max(1, PARTS.reduce((n, [f]) => n + Math.max(0, real(f)), 0))
  const soft = main ? 'text-slate-200' : 'text-slate-700'
  return (
    <Reveal as="section" aria-label={label} className={main ? 'xl:col-span-5 xl:row-span-2' : k === 'year' ? 'xl:col-span-8' : 'xl:col-span-4'}>
      <div className={cn('relative flex h-full flex-col overflow-hidden rounded-tile p-6 transition-[transform,box-shadow] duration-300 ease-out-soft hover:-translate-y-1 hover:shadow-lift', main ? 'brand-panel text-white md:p-8' : TINTS[TINT[k]])}>
        <h2 className="sr-only">{label}</h2>
        {main && <Cable className="pointer-events-none absolute -right-14 -bottom-4 w-96 opacity-40" />}
        <div className="relative flex items-start justify-between gap-3">
          <Kpi big={main} inverse={main} tinted label={label} value={<CountUp value={real('total_rwf')} format={(n) => formatRwfParts(n, lng).value} />} unit="RWF" />
          {!main && (
            <span aria-hidden="true" className="inline-flex size-11 shrink-0 items-center justify-center rounded-full bg-white/70 text-navy-900">
              <Icon className="size-5" />
            </span>
          )}
        </div>
        <p className={cn('relative mt-1.5 text-sm', soft)}>{t('partner.sessionsEnergy', { count: p.sessions - p.simulated.sessions, energy: formatKwh(p.energy_wh - p.simulated.energy_wh, lng) })}</p>
        {main && (
          <Donut parts={PARTS.map(([f, , , light]) => ({ value: real(f), color: light }))} className="mx-auto my-6 w-full max-w-60">
            <Icon aria-hidden="true" className="size-9 text-white" />
          </Donut>
        )}
        <div className="relative mt-auto pt-6">
          {!main && <div aria-hidden="true" className={"flex h-2.5 gap-0.5 overflow-hidden rounded-full bg-white/70"}>
            {PARTS.map(([f, , color]) => (real(f) > 0 ? <span key={f} className={cn('h-full origin-left animate-grow', color)} style={{ width: `${(real(f) / whole) * 100}%` }} /> : null))}
          </div>}
          <dl className="mt-3 text-sm">
            {PARTS.map(([f, key, color, light], i) => (
              <div key={f} className="flex items-baseline justify-between gap-4 py-1.5">
                <dt className={cn('flex items-center gap-2', soft)}>
                  <span aria-hidden="true" className={cn('size-2.5 shrink-0 rounded-full ring-1 ring-navy-900/15', color)} style={main ? { backgroundColor: light } : undefined} />
                  {i > 0 && '+ '}
                  {t(key)}
                </dt>
                <dd className="tabular text-right font-semibold whitespace-nowrap">{formatRwf(real(f), lng)}</dd>
              </div>
            ))}
            <div className={cn('mt-1 flex items-baseline justify-between gap-4 border-t pt-2.5 font-semibold', main ? 'border-white/15' : 'border-navy-900/10')}>
              <dt>= {t('partner.total')}</dt>
              <dd className="tabular text-right whitespace-nowrap">{formatRwf(real('total_rwf'), lng)}</dd>
            </div>
          </dl>
          {p.simulated.sessions > 0 && (
            <p className="mt-3 flex flex-wrap items-center gap-2 rounded-2xl bg-warning-50 px-3 py-2 text-xs text-warning-800">
              <Badge tone="warning">{t('partner.simulated')}</Badge>
              {t('partner.simulatedPart', { amount: formatRwf(p.simulated.total_rwf, lng), count: p.simulated.sessions })}
            </p>
          )}
        </div>
      </div>
    </Reveal>
  )
}

/** /partner: earnings for today, this week, this month and this year, each with how the total is made up. */
export default function Summary() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const q = usePartnerSummary()
  let body
  if (q.isPending) body = <LoadingBlock lines={5} />
  else if (q.isError) body = <ErrorState title={t('partner.loadFailed')} message={adminError(t, q.error)} onRetry={() => void q.refetch()} />
  else
    body = (
      <>
        <div className="grid gap-4 xl:grid-cols-[repeat(13,minmax(0,1fr))] xl:gap-5">
          {SHOWN.map((k) => (
            <Period key={k} k={k} p={q.data[k]} lng={lng} />
          ))}
        </div>
      </>
    )
  return (
    <>
      <PageHeader title={t('nav.summary')} subtitle={t('partner.formula')} />
      {body}
    </>
  )
}
