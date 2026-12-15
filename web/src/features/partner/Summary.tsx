import { CalendarDays, CalendarRange, ChartNoAxesCombined, Sun, type LucideIcon } from 'lucide-react'
import { Badge } from '../../components/Badge'
import { Card } from '../../components/Card'
import { ErrorState } from '../../components/ErrorState'
import { IconTile } from '../../components/IconTile'
import { Kpi } from '../../components/Kpi'
import { PageHeader } from '../../components/PageHeader'
import { LoadingBlock } from '../../components/Skeleton'
import { formatKwh, formatRwf, formatRwfParts } from '../../lib/format'
import { adminError } from '../admin/i18n'
import { Row } from '../admin/ui'
import { useTranslation } from './i18n'
import { PERIOD_KEYS, usePartnerSummary, type Amounts, type PartnerPeriod, type PeriodKey } from './partnerApi'

const ICON: Record<PeriodKey, LucideIcon> = { today: Sun, week: CalendarDays, month: CalendarRange, year: ChartNoAxesCombined }

function Period({ k, p, lng }: { k: PeriodKey; p: PartnerPeriod; lng: string }) {
  const { t } = useTranslation()
  // The real amount owed leaves out simulated (test) sessions; those are shown apart.
  const real = (f: keyof Amounts) => p[f] - p.simulated[f]
  const total = formatRwfParts(real('total_rwf'), lng)
  const label = t(`partner.period.${k}`)
  return (
    <section aria-label={label}>
      <Card lift className="h-full">
        <h2 className="sr-only">{label}</h2>
        <div className="flex items-start justify-between gap-3">
          <Kpi label={label} value={total.value} unit={total.unit} />
          <IconTile icon={ICON[k]} tone={k === 'today' ? 'brand' : 'azure'} />
        </div>
        <p className="mt-1 text-xs text-slate-600">{t('partner.sessionsEnergy', { count: p.sessions - p.simulated.sessions, energy: formatKwh(p.energy_wh - p.simulated.energy_wh, lng) })}</p>
        <dl className="mt-3 border-t border-slate-200/70 pt-2">
          <Row label={t('partner.reimbursement')}>{formatRwf(real('utility_rwf'), lng)}</Row>
          <Row label={`+ ${t('partner.hostFee')}`}>{formatRwf(real('host_fee_rwf'), lng)}</Row>
          <Row label={`+ ${t('partner.revenueShare')}`}>{formatRwf(real('revenue_share_rwf'), lng)}</Row>
          <Row label={`= ${t('partner.total')}`}>{formatRwf(real('total_rwf'), lng)}</Row>
        </dl>
        {p.simulated.sessions > 0 && (
          <p className="mt-3 flex flex-wrap items-center gap-2 rounded-xl bg-warning-50 px-3 py-2 text-xs text-warning-800">
            <Badge tone="warning">{t('partner.simulated')}</Badge>
            {t('partner.simulatedPart', { amount: formatRwf(p.simulated.total_rwf, lng), count: p.simulated.sessions })}
          </p>
        )}
      </Card>
    </section>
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
        <p className="mb-4 text-sm text-slate-600">{t('partner.formula')}</p>
        <div className="stagger grid gap-4 sm:grid-cols-2 2xl:grid-cols-4">
          {PERIOD_KEYS.map((k) => (
            <Period key={k} k={k} p={q.data[k]} lng={lng} />
          ))}
        </div>
      </>
    )
  return (
    <>
      <PageHeader title={t('nav.summary')} />
      {body}
    </>
  )
}
