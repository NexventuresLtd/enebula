import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Banknote, CircleMinus, CirclePlus, Download, Hourglass, ReceiptText, ShieldCheck, TrendingUp, TriangleAlert, Undo2, Wallet } from 'lucide-react'
import { Button } from '../../components/Button'
import { Card, SectionHeader } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { Field, TextInput } from '../../components/Field'
import { PageHeader } from '../../components/PageHeader'
import { api } from '../../lib/api'
import { formatDateTime, formatKwh, formatRwf, formatRwfParts, formatSignedRwf } from '../../lib/format'
import { adminError, useTranslation } from './i18n'
import { Money } from './Money'
import { Simulated } from './Simulated'
import type { FinanceSummary, ReconciliationRow } from './types'
import { withQuery } from './usePaged'
import { useCsv } from './useCsv'
import { DataTable, Notice, Row, TableSkeleton } from './ui'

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
  return (
    <>
      <PageHeader title={t('nav.payments')} />
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label={t('admin.from')} hint={t('admin.dateHint')}>
          {(c) => <TextInput {...c} type="date" value={from} onChange={(e) => setFrom(e.target.value)} />}
        </Field>
        <Field label={t('admin.to')}>{(c) => <TextInput {...c} type="date" value={to} onChange={(e) => setTo(e.target.value)} />}</Field>
      </div>

      {summary.isPending ? (
        <TableSkeleton />
      ) : summary.isError ? (
        <ErrorState title={t('admin.loadFailed')} message={adminError(t, summary.error)} onRetry={() => void summary.refetch()} />
      ) : (
        s && (
          <>
            <SectionHeader>{t('admin.fin.revenueSection')}</SectionHeader>
            <div className="stagger grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
              <Money lng={lng} icon={TrendingUp} label={t('admin.fin.revenue')} rwf={s.recognized_revenue_rwf} hint={t('admin.fin.revenueHint', { count: s.completed_sessions, energy: formatKwh(s.energy_wh, lng) })} />
              <Money lng={lng} icon={Banknote} tone="azure" label={t('admin.fin.volume')} rwf={s.payment_volume_rwf} hint={t('admin.fin.volumeHint', { count: s.successful_payments })} />
              <Money lng={lng} icon={Wallet} tone="navy" label={t('admin.fin.liabilities')} rwf={s.wallet_liabilities_rwf} hint={t('admin.fin.liabilitiesHint', { count: s.wallets })} />
              <Money lng={lng} icon={Undo2} tone="neutral" label={t('admin.fin.refunds')} rwf={s.refunds_rwf} hint={t('admin.fin.refundsHint', { count: s.refunded_payments })} />
              <Money lng={lng} icon={TriangleAlert} tone={s.refunds_not_reversed_rwf > 0 ? 'warning' : 'neutral'} label={t('admin.fin.notReversed')} rwf={s.refunds_not_reversed_rwf} hint={t('admin.fin.notReversedHint')} />
              <Money lng={lng} icon={ReceiptText} tone="neutral" label={t('admin.fin.unbilled')} rwf={s.unbilled_rwf} hint={t('admin.fin.unbilledHint')} />
              <Money lng={lng} icon={Hourglass} tone="neutral" label={t('admin.fin.unfinished')} rwf={s.billed_unfinished_rwf} hint={t('admin.fin.unfinishedHint')} />
              <Money lng={lng} icon={CirclePlus} tone="neutral" label={t('admin.fin.credits')} rwf={s.adjustment_credits_rwf} hint={t('admin.fin.creditsHint')} />
              <Money lng={lng} icon={CircleMinus} tone="neutral" label={t('admin.fin.debits')} rwf={s.adjustment_debits_rwf} hint={t('admin.fin.debitsHint')} />
            </div>

            <SectionHeader>{t('admin.fin.walletSection')}</SectionHeader>
            <Card>
              {/* Every movement of the period, so the lines add up to the closing figure. */}
              <dl>
                <Row label={t('admin.fin.opening')}>{formatRwf(s.opening_liability_rwf, lng)}</Row>
                {(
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
                ).map(([k, amount]) => (amount === 0 ? null : <Row key={k} label={t(`admin.fin.${k}`)}>{formatSignedRwf(amount, lng)}</Row>))}
                <Row label={t('admin.fin.closing')}>{formatRwf(s.closing_liability_rwf, lng)}</Row>
              </dl>
            </Card>

            <Simulated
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
            <div className="mt-3">
              <Button variant="outline" size="sm" onClick={() => void summaryCsv.download('/admin/finance/summary', 'finance-summary.csv', range)}>
                <Download aria-hidden="true" />
                {t('admin.downloadCsv')}
              </Button>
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
