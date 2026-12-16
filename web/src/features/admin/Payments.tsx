import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Banknote, CircleMinus, CirclePlus, Download, Hourglass, ReceiptText, ShieldCheck, TriangleAlert, Undo2, Wallet } from 'lucide-react'
import { Button } from '../../components/Button'
import { Cable } from '../../components/Cable'
import { Card, SectionHeader } from '../../components/Card'
import { CountUp } from '../../components/CountUp'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { Field, TextInput } from '../../components/Field'
import { Kpi } from '../../components/Kpi'
import { PageHeader } from '../../components/PageHeader'
import { Reveal } from '../../components/Reveal'
import { api } from '../../lib/api'
import { cn } from '../../lib/cn'
import { formatDateTime, formatKwh, formatRwf, formatRwfParts, formatSignedRwf } from '../../lib/format'
import { adminError, useTranslation } from './i18n'
import { Money } from './Money'
import { MinimumTopup } from './MinimumTopup'
import { Simulated } from './Simulated'
import type { FinanceSummary, ReconciliationRow } from './types'
import { withQuery } from './usePaged'
import { useCsv } from './useCsv'
import { DataTable, Filters, Notice, Row, TableSkeleton } from './ui'

/** /admin/payments: finance summary (revenue and payment volume as separate figures) and the reconciliation report. */
export default function Payments() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const summaryCsv = useCsv()
  const reconCsv = useCsv()
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const range = { from: from || undefined, to: to || undefined }
  const summary = useQuery({ queryKey: ['admin', 'finance', range], queryFn: ({ signal }) => api.get<FinanceSummary>(withQuery('/admin/finance/summary', range), { signal }) })
  const recon = useQuery({
    queryKey: ['admin', 'reconciliation'],
    queryFn: async ({ signal }) => {
      const page = await api.getPage<ReconciliationRow[]>('/admin/finance/reconciliation', { signal })
      return { rows: Array.isArray(page.data) ? page.data : [], checkedAt: typeof page.meta?.checked_at === 'string' ? page.meta.checked_at : null, truncated: page.meta?.truncated === true, limit: typeof page.meta?.limit_per_reason === 'number' ? page.meta.limit_per_reason : 1000 }
    },
  })

  const s = summary.data
  const flows = s
    ? (
        [
          ['volume', s.payment_volume_rwf],
          ['refunds', -s.refunds_rwf],
          ['revenue', -s.recognized_revenue_rwf],
          ['unfinishedChange', s.opening_billed_unfinished_rwf - s.billed_unfinished_rwf],
          ['credits', s.adjustment_credits_rwf],
          ['debits', -s.adjustment_debits_rwf],
          ['other', s.other_movements_rwf],
          ['simNet', s.simulated.net_wallet_rwf],
        ] as const
      ).filter(([, amount]) => amount !== 0)
    : []
  const largest = Math.max(...flows.map(([, amount]) => Math.abs(amount)), 1)
  return (
    <>
      <PageHeader
        title={t('nav.payments')}
        actions={
          <Button variant="outline" onClick={() => void summaryCsv.download('/admin/finance/summary', 'finance-summary.csv', range)}>
            <Download aria-hidden="true" />
            {t('admin.downloadCsv')}
          </Button>
        }
      />
      <MinimumTopup />
      <Filters className="xl:grid-cols-2">
        <Field label={t('admin.from')} hint={t('admin.dateHint')}>
          {(c) => <TextInput {...c} type="date" value={from} onChange={(e) => setFrom(e.target.value)} />}
        </Field>
        <Field label={t('admin.to')}>{(c) => <TextInput {...c} type="date" value={to} onChange={(e) => setTo(e.target.value)} />}</Field>
      </Filters>

      {summary.isPending ? (
        <TableSkeleton />
      ) : summary.isError ? (
        <ErrorState title={t('admin.loadFailed')} message={adminError(t, summary.error)} onRetry={() => void summary.refetch()} />
      ) : (
        s && (
          <>
            <h2 className="sr-only">{t('admin.fin.revenueSection')}</h2>
            <div className="grid gap-4 xl:grid-cols-12 xl:gap-5">
              <section className="brand-panel relative animate-rise overflow-hidden rounded-tile p-6 text-white md:p-8 xl:col-span-6">
                <Cable className="pointer-events-none absolute -right-10 -bottom-3 w-96 max-w-full opacity-70" />
                <div className="relative pb-20">
                  <Kpi inverse big label={t('admin.fin.revenue')} value={<CountUp value={s.recognized_revenue_rwf} format={(n) => formatRwfParts(n, lng).value} />} unit="RWF" />
                  <p className="mt-3 text-sm text-slate-200">{t('admin.fin.revenueHint', { count: s.completed_sessions, energy: formatKwh(s.energy_wh, lng) })}</p>
                </div>
              </section>
              <div className="stagger grid gap-4 sm:grid-cols-2 xl:col-span-6 xl:gap-5">
                <Money lng={lng} icon={Banknote} tint="mint" label={t('admin.fin.volume')} rwf={s.payment_volume_rwf} hint={t('admin.fin.volumeHint', { count: s.successful_payments })} />
                <Money lng={lng} icon={Wallet} tint="butter" label={t('admin.fin.liabilities')} rwf={s.wallet_liabilities_rwf} hint={t('admin.fin.liabilitiesHint', { count: s.wallets })} />
              </div>
            </div>

            <div className="mt-4 grid items-start gap-4 xl:mt-5 xl:grid-cols-12 xl:gap-5">
              <div className="space-y-4 xl:col-span-7 xl:space-y-5">
                <Reveal as="section">
                  <Card>
                    <h2 className="mb-4 text-xl font-semibold tracking-tight text-navy-900">{t('admin.fin.walletSection')}</h2>
                    {/* Every movement of the period, so the lines add up to the closing figure. */}
                    <dl>
                      <Row label={t('admin.fin.opening')}>{formatRwf(s.opening_liability_rwf, lng)}</Row>
                      {flows.map(([k, amount]) => (
                        <div key={k}>
                          <Row label={t(`admin.fin.${k}`)}>{formatSignedRwf(amount, lng)}</Row>
                          <div aria-hidden="true" className="mb-2 h-2 overflow-hidden rounded-full bg-canvas">
                            <div className={cn('h-full origin-left animate-grow rounded-full', amount > 0 ? 'bg-brand-600' : 'bg-azure-600')} style={{ width: `${Math.max(1, (Math.abs(amount) / largest) * 100)}%` }} />
                          </div>
                        </div>
                      ))}
                      <div className="mt-3 border-t border-slate-200 pt-2 font-display text-base">
                        <Row label={t('admin.fin.closing')}>{formatRwf(s.closing_liability_rwf, lng)}</Row>
                      </div>
                    </dl>
                  </Card>
                </Reveal>
                <Simulated
                  narrow
                  note={t('admin.sim.finNote')}
                  rows={[
                    { label: t('admin.fin.revenue'), value: formatRwf(s.simulated.recognized_revenue_rwf, lng), show: s.simulated.recognized_revenue_rwf > 0 },
                    { label: t('admin.sessionState.completed'), value: s.simulated.completed_sessions, show: s.simulated.completed_sessions > 0 },
                    { label: t('admin.col.energy'), value: formatKwh(s.simulated.energy_wh, lng), show: s.simulated.energy_wh > 0 },
                    { label: t('admin.fin.volume'), value: formatRwf(s.simulated.payment_volume_rwf, lng), show: s.simulated.payment_volume_rwf > 0 },
                    { label: t('admin.fin.refunds'), value: formatRwf(s.simulated.refunds_rwf, lng), show: s.simulated.refunds_rwf > 0 },
                    { label: t('admin.fin.notReversed'), value: formatRwf(s.simulated.refunds_not_reversed_rwf, lng), show: s.simulated.refunds_not_reversed_rwf > 0 },
                    { label: t('admin.fin.unbilled'), value: formatRwf(s.simulated.unbilled_rwf, lng), show: s.simulated.unbilled_rwf > 0 },
                    { label: t('admin.fin.unfinished'), value: formatRwf(s.simulated.billed_unfinished_rwf, lng), show: s.simulated.billed_unfinished_rwf > 0 },
                    { label: t('admin.sim.netWallet'), value: formatSignedRwf(s.simulated.net_wallet_rwf, lng), show: s.simulated.net_wallet_rwf !== 0 },
                  ]}
                />
              </div>
              <Reveal as="section" delay={120} className="xl:col-span-5">
                <Card>
                  <h2 className="text-xl font-semibold tracking-tight text-navy-900">{t('admin.fin.split')}</h2>
                  <ul className="mt-2 divide-y divide-slate-200/70">
                    {(
                      [
                        ['refunds', Undo2, s.refunds_rwf, t('admin.fin.refundsHint', { count: s.refunded_payments })],
                        ['notReversed', TriangleAlert, s.refunds_not_reversed_rwf, t('admin.fin.notReversedHint')],
                        ['unbilled', ReceiptText, s.unbilled_rwf, t('admin.fin.unbilledHint')],
                        ['unfinished', Hourglass, s.billed_unfinished_rwf, t('admin.fin.unfinishedHint')],
                        ['credits', CirclePlus, s.adjustment_credits_rwf, t('admin.fin.creditsHint')],
                        ['debits', CircleMinus, s.adjustment_debits_rwf, t('admin.fin.debitsHint')],
                      ] as const
                    ).map(([k, Icon, rwf, hint]) => (
                      <li key={k} className="flex items-start gap-3.5 py-3.5">
                        <span aria-hidden="true" className={cn('inline-flex size-10 shrink-0 items-center justify-center rounded-full text-navy-900', k === 'notReversed' && rwf > 0 ? 'bg-blush' : 'bg-canvas')}>
                          <Icon className="size-4.5" />
                        </span>
                        <div className="min-w-0 flex-1">
                          <p className="text-sm font-medium text-navy-900">{t(`admin.fin.${k}`)}</p>
                          <p className="text-xs leading-5 text-slate-600">{hint}</p>
                        </div>
                        <p className="tabular font-display font-semibold whitespace-nowrap text-navy-900">{formatRwf(rwf, lng)}</p>
                      </li>
                    ))}
                  </ul>
                </Card>
              </Reveal>
            </div>

          </>
        )
      )}

      <SectionHeader count={recon.data?.rows.length}>{t('admin.fin.reconciliation')}</SectionHeader>
      {recon.isPending ? (
        <TableSkeleton />
      ) : recon.isError ? (
        <ErrorState title={t('admin.loadFailed')} message={adminError(t, recon.error)} onRetry={() => void recon.refetch()} />
      ) : recon.data.rows.length === 0 ? (
        <EmptyState icon={ShieldCheck} title={t('admin.fin.reconciled')} description={recon.data.checkedAt ? t('admin.fin.checkedAt', { time: formatDateTime(recon.data.checkedAt, lng) }) : undefined} />
      ) : (
        <>
          <p role="alert" className="mb-3 rounded-xl bg-danger-50 px-3 py-2 text-sm font-semibold text-danger-700">
            {t('admin.fin.differences', { count: recon.data.rows.length })}
          </p>
          {recon.data.truncated && <Notice>{t('admin.truncated.recon', { limit: recon.data.limit })}</Notice>}
          {reconCsv.truncated && <Notice>{t('admin.truncated.file')}</Notice>}
          <DataTable
            label={t('admin.fin.reconciliation')}
            rows={recon.data.rows}
            rowKey={(r) => `${r.reason}:${r.payment_id ?? r.wallet_id ?? r.reference}`}
            columns={[
              { key: 'reason', header: t('admin.col.reason'), cell: (r) => <span className="font-semibold text-danger-700">{t(`admin.fin.reason.${r.reason}`, { defaultValue: r.reason })}</span> },
              { key: 'ref', header: t('admin.col.reference'), cell: (r) => r.reference ?? '—' },
              { key: 'exp', header: t('admin.col.expected'), className: 'text-right', cell: (r) => <span className="tabular">{formatRwfParts(r.expected_rwf, lng).value}</span> },
              { key: 'act', header: t('admin.col.actual'), className: 'text-right', cell: (r) => <span className="tabular">{formatRwfParts(r.actual_rwf, lng).value}</span> },
            ]}
          />
          <div className="mt-3">
            <Button variant="outline" size="sm" onClick={() => void reconCsv.download('/admin/finance/reconciliation', 'reconciliation.csv')}>
              <Download aria-hidden="true" />
              {t('admin.downloadCsv')}
            </Button>
          </div>
        </>
      )}
    </>
  )
}
