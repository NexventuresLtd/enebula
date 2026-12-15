import { useState } from 'react'
import { Link } from 'react-router'
import { useQuery } from '@tanstack/react-query'
import { useAuth } from '../../app/auth.store'
import { Cable } from '../../components/Cable'
import { Card } from '../../components/Card'
import { ErrorState } from '../../components/ErrorState'
import { Kpi } from '../../components/Kpi'
import { PageHeader } from '../../components/PageHeader'
import { api } from '../../lib/api'
import { formatDateTime, formatKwhParts, formatRwf } from '../../lib/format'
import { adminError, useTranslation } from './i18n'
import { SessionActions } from './SessionActions'
import { SessionState } from './SessionState'
import type { AdminSession } from './types'
import { BackLink, Row, SimulatedTag, TableSkeleton } from './ui'

const link = 'text-brand-800 underline underline-offset-2'

/** One session (`/admin/sessions?id=`): its figures and what staff can do with it. Polled, because commands finish later. */
export function SessionDetail({ id }: { id: string }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const canCustomers = useAuth((s) => s.user?.permissions.includes('customers:read') ?? false)
  const [note, setNote] = useState<string | null>(null)
  const q = useQuery({ queryKey: ['admin', 'session', id], refetchInterval: 5_000, queryFn: ({ signal }) => api.get<AdminSession>(`/admin/sessions/${encodeURIComponent(id)}`, { signal }) })
  const back = <BackLink to="/admin/sessions">{t('nav.sessions')}</BackLink>
  if (q.isPending) return <TableSkeleton />
  if (q.isError && !q.data)
    return (
      <>
        {back}
        <ErrorState title={t('admin.loadFailed')} message={adminError(t, q.error)} onRetry={() => void q.refetch()} />
      </>
    )
  const s = q.data
  return (
    <>
      {back}
      <PageHeader
        title={
          <>
            {t('admin.session.title')}
            {s.simulated && <SimulatedTag />}
          </>
        }
        subtitle={`${s.station_name} · ${s.charger_identity} #${s.connector_no}`}
        actions={<SessionActions session={s} onResolved={setNote} />}
      />
      {note && (
        <p role="status" className="mb-4 rounded-xl bg-brand-50 px-3 py-2 text-sm text-brand-800">
          {note}
        </p>
      )}
      <div className="grid items-start gap-4 xl:grid-cols-12 xl:gap-5">
        <section className="brand-panel relative animate-rise overflow-hidden rounded-tile p-6 text-white md:p-8 xl:col-span-5">
          <Cable flowing={s.state === 'charging'} className="pointer-events-none absolute -right-8 -bottom-2 w-80 max-w-full opacity-70" />
          <div className="relative pb-20">
            <Kpi inverse big label={t('admin.col.energy')} value={formatKwhParts(s.energy_wh, lng).value} unit="kWh" />
            <dl className="mt-6 grid grid-cols-2 gap-4 border-t border-white/15 pt-5">
              {(
                [
                  [t('admin.col.cost'), s.cost_rwf],
                  [t('admin.session.paid'), s.cost_rwf - s.unbilled_rwf],
                ] as const
              ).map(([k, v]) => (
                <div key={k}>
                  <dt className="text-sm text-slate-200">{k}</dt>
                  <dd className="tabular mt-0.5 font-display text-2xl font-semibold">{formatRwf(v, lng)}</dd>
                </div>
              ))}
            </dl>
          </div>
        </section>
        <Card className="animate-rise xl:col-span-7">
          <dl className="divide-y divide-slate-200/60">
            <Row label={t('admin.col.status')}>
              <SessionState state={s.state} />
            </Row>
            <Row label={t('admin.col.customer')}>{canCustomers ? <Link className={link} to={`/admin/customers?id=${encodeURIComponent(s.user_id)}`}>{s.customer_phone}</Link> : s.customer_phone}</Row>
            <Row label={t('admin.col.charger')}>
              <Link className={link} to={`/admin/chargers/${encodeURIComponent(s.charger_id)}`}>
                {s.charger_identity}
              </Link>
            </Row>
            {s.unbilled_rwf > 0 && <Row label={t('admin.session.unbilled')}>{formatRwf(s.unbilled_rwf, lng)}</Row>}
            <Row label={t('admin.col.started')}>{formatDateTime(s.started_at, lng) || '—'}</Row>
            <Row label={t('admin.session.stopped')}>{formatDateTime(s.stopped_at, lng) || '—'}</Row>
            <Row label={t('admin.session.stopReason')}>{s.stop_reason ?? '—'}</Row>
            <Row label={t('admin.session.receipt')}>{s.receipt_number ?? '—'}</Row>
          </dl>
        </Card>
      </div>
    </>
  )
}
