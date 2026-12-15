import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button } from '../../components/Button'
import { Card, SectionHeader } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { Field, TextInput } from '../../components/Field'
import { Kpi } from '../../components/Kpi'
import { PageHeader } from '../../components/PageHeader'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { saveBlob } from '../../lib/download'
import { formatDateTime, formatKwh, formatRwfParts } from '../../lib/format'
import { adminError, useTranslation } from './i18n'
import type { FinanceSummary, ReconciliationRow } from './types'
import { withQuery } from './usePaged'
import { DataTable, TableSkeleton } from './ui'

function Money({ label, rwf, hint, lng }: { label: string; rwf: number; hint: string; lng: string }) {
  const p = formatRwfParts(rwf, lng)
  return (
    <Card>
      <Kpi label={label} value={p.value} unit={p.unit} />
      <p className="mt-2 text-xs text-slate-500">{hint}</p>
    </Card>
  )
}

/** /admin/payments: finance summary (revenue and payment volume as separate figures) and the reconciliation report. */
export default function Payments() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const toast = useToast()
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const range = { from: from || undefined, to: to || undefined }
  const summary = useQuery({ queryKey: ['admin', 'finance', range], queryFn: ({ signal }) => api.get<FinanceSummary>(withQuery('/admin/finance/summary', range), { signal }) })
  const recon = useQuery({
    queryKey: ['admin', 'reconciliation'],
    queryFn: async ({ signal }) => {
      const page = await api.getPage<ReconciliationRow[]>('/admin/finance/reconciliation', { signal })
      return { rows: Array.isArray(page.data) ? page.data : [], checkedAt: typeof page.meta?.checked_at === 'string' ? page.meta.checked_at : null }
    },
  })

  async function csv(path: string, name: string, params: Record<string, string | undefined>) {
    try {
      saveBlob(await api.blob(withQuery(path, { ...params, format: 'csv' })), name)
    } catch (e) {
      toast.show({ message: adminError(t, e), tone: 'error' })
    }
  }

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
            <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
              <Money lng={lng} label={t('admin.fin.revenue')} rwf={s.recognized_revenue_rwf} hint={t('admin.fin.revenueHint', { count: s.completed_sessions, energy: formatKwh(s.energy_wh, lng) })} />
              <Money lng={lng} label={t('admin.fin.volume')} rwf={s.payment_volume_rwf} hint={t('admin.fin.volumeHint', { count: s.successful_payments })} />
              <Money lng={lng} label={t('admin.fin.liabilities')} rwf={s.wallet_liabilities_rwf} hint={t('admin.fin.liabilitiesHint', { count: s.wallets })} />
              <Money lng={lng} label={t('admin.fin.refunds')} rwf={s.refunds_rwf} hint={t('admin.fin.refundsHint', { count: s.refunded_payments })} />
              <Money lng={lng} label={t('admin.fin.shortfall')} rwf={s.refund_shortfall_rwf} hint={t('admin.fin.shortfallHint')} />
              <Money lng={lng} label={t('admin.fin.unbilled')} rwf={s.unbilled_rwf} hint={t('admin.fin.unbilledHint')} />
            </div>
            <div className="mt-3">
              <Button variant="outline" size="sm" onClick={() => void csv('/admin/finance/summary', 'finance-summary.csv', range)}>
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
        <EmptyState title={t('admin.fin.reconciled')} description={recon.data.checkedAt ? t('admin.fin.checkedAt', { time: formatDateTime(recon.data.checkedAt, lng) }) : undefined} />
      ) : (
        <>
          <p role="alert" className="mb-3 rounded-lg bg-danger-50 px-3 py-2 text-sm font-semibold text-danger-700">
            {t('admin.fin.differences', { count: recon.data.rows.length })}
          </p>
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
            <Button variant="outline" size="sm" onClick={() => void csv('/admin/finance/reconciliation', 'reconciliation.csv', {})}>
              {t('admin.downloadCsv')}
            </Button>
          </div>
        </>
      )}
    </>
  )
}
