import { lazy, Suspense } from 'react'
import { Link, Navigate } from 'react-router'
import { useQuery } from '@tanstack/react-query'
import { ArrowRight, Banknote, CalendarRange, CircleX, PlugZap, RefreshCw, ShieldCheck, TrendingUp, Users, Zap } from 'lucide-react'
import { useAuth } from '../../app/auth.store'
import { Button } from '../../components/Button'
import { Card, SectionHeader } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { Gauge } from '../../components/Gauge'
import { LiveDot } from '../../components/LiveDot'
import { PageHeader } from '../../components/PageHeader'
import { LoadingBlock } from '../../components/Skeleton'
import { StatTile } from '../../components/StatTile'
import { api } from '../../lib/api'
import { formatDateTime, formatKwh, formatKwhParts, formatRwf } from '../../lib/format'
import { adminError, useTranslation } from './i18n'
import { Money } from './Money'
import { Severity } from './Severity'
import { Simulated } from './Simulated'
import type { Dashboard as DashboardDto, FinanceSummary } from './types'
import { withQuery } from './usePaged'

const DashboardTrend = lazy(() => import('./DashboardTrend'))

/** /admin: today's picture. Revenue (what sessions charged) and payment volume (what customers paid in) are separate figures. */
export default function Dashboard() {
  // The dashboard is network-wide and the API refuses it to station managers: they start at their chargers.
  const stationManager = useAuth((s) => s.user?.role === 'station_manager')
  return stationManager ? <Navigate to="/admin/chargers" replace /> : <NetworkDashboard />
}

function NetworkDashboard() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const canFinance = useAuth((s) => s.user?.permissions.includes('finance:read') ?? false)
  const dash = useQuery({ queryKey: ['admin', 'dashboard'], refetchInterval: 30_000, queryFn: ({ signal }) => api.get<DashboardDto>('/admin/dashboard', { signal }) })
  const monthStart = dash.data?.month_start
  const finance = useQuery({
    queryKey: ['admin', 'finance-month', monthStart],
    enabled: canFinance && !!monthStart,
    queryFn: ({ signal }) => api.get<FinanceSummary>(withQuery('/admin/finance/summary', { from: monthStart }), { signal }),
  })

  let body
  if (dash.isPending) body = <LoadingBlock lines={5} />
  else if (dash.isError) body = <ErrorState title={t('admin.loadFailed')} message={adminError(t, dash.error)} onRetry={() => void dash.refetch()} />
  else {
    const d = dash.data
    body = (
      <>
        {(d.revenue_today_rwf !== null || d.revenue_month_rwf !== null || (canFinance && finance.data)) && (
          <>
            <SectionHeader>{t('admin.dash.revenue')}</SectionHeader>
            <div className="stagger grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
              {d.revenue_today_rwf !== null && <Money lng={lng} icon={TrendingUp} label={t('admin.dash.revenueToday')} rwf={d.revenue_today_rwf} hint={t('admin.dash.revenueHint')} />}
              {d.revenue_month_rwf !== null && <Money lng={lng} icon={CalendarRange} label={t('admin.dash.revenueMonth')} rwf={d.revenue_month_rwf} hint={t('admin.dash.revenueHint')} />}
              {canFinance && finance.data && <Money lng={lng} icon={Banknote} tone="azure" label={t('admin.dash.volumeMonth')} rwf={finance.data.payment_volume_rwf} hint={t('admin.dash.volumeHint')} />}
            </div>
          </>
        )}

        <SectionHeader>{t('admin.dash.network')}</SectionHeader>
        <div className="stagger grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          <StatTile label={t('admin.dash.chargersOnline')} value={`${d.chargers.online} / ${d.chargers.total}`} aside={<Gauge value={d.chargers.online} total={d.chargers.total} />} />
          <StatTile label={t('admin.dash.connectorsAvailable')} value={`${d.connectors.available} / ${d.connectors.total}`} aside={<Gauge value={d.connectors.available} total={d.connectors.total} />} />
          <StatTile
            icon={PlugZap}
            label={t('admin.dash.activeSessions')}
            value={
              <span className="inline-flex items-center gap-3">
                {d.active_sessions}
                {d.active_sessions > 0 && <LiveDot />}
              </span>
            }
          />
          <StatTile icon={Zap} label={t('admin.dash.energyToday')} {...formatKwhParts(d.energy_today_wh, lng)} />
          <StatTile icon={Users} tone="navy" label={t('admin.dash.customers')} value={d.customers} />
          <StatTile icon={CircleX} tone={d.failed_payments_today > 0 ? 'danger' : 'neutral'} label={t('admin.dash.failedPayments')} value={d.failed_payments_today} />
        </div>

        <div className="mt-8 grid items-start gap-x-4 gap-y-8 xl:grid-cols-3">
          {d.daily && d.daily.length > 0 && (
            <section className="min-w-0 xl:col-span-2">
              <SectionHeader>{t('admin.trend.title')}</SectionHeader>
              <Card>
                <Suspense fallback={<LoadingBlock lines={4} />}>
                  <DashboardTrend daily={d.daily} />
                </Suspense>
              </Card>
            </section>
          )}
          <section className="min-w-0">
            <SectionHeader count={d.alerts.open}>{t('admin.dash.alerts')}</SectionHeader>
            {d.alerts.latest.length === 0 ? (
              <EmptyState icon={ShieldCheck} title={t('admin.dash.noAlerts')} />
            ) : (
              <ul className="stagger space-y-2">
                {d.alerts.latest.map((a) => (
                  <li key={a.id}>
                    <Card className="p-4">
                      <div className="flex items-center justify-between gap-3">
                        <Severity severity={a.severity} />
                        <span className="tabular text-xs text-slate-600">{formatDateTime(a.created_at, lng)}</span>
                      </div>
                      <p className="mt-2 text-sm text-slate-800">{a.message}</p>
                    </Card>
                  </li>
                ))}
              </ul>
            )}
            <p className="mt-2">
              <Link className="inline-flex min-h-11 items-center gap-1 text-sm font-semibold text-brand-800 hover:underline" to="/admin/alerts">
                {t('admin.viewAll')}
                <ArrowRight aria-hidden="true" className="size-4" />
              </Link>
            </p>
          </section>
        </div>

        <Simulated
          note={t('admin.sim.note')}
          rows={[
            { label: t('admin.dash.activeSessions'), value: d.simulated.active_sessions, show: d.simulated.active_sessions > 0 },
            { label: t('admin.dash.energyToday'), value: formatKwh(d.simulated.energy_today_wh, lng), show: d.simulated.energy_today_wh > 0 },
            { label: t('admin.dash.revenueToday'), value: formatRwf(d.simulated.revenue_today_rwf ?? 0, lng), show: !!d.simulated.revenue_today_rwf },
            { label: t('admin.dash.revenueMonth'), value: formatRwf(d.simulated.revenue_month_rwf ?? 0, lng), show: !!d.simulated.revenue_month_rwf },
            { label: t('admin.dash.failedPayments'), value: d.simulated.failed_payments_today, show: d.simulated.failed_payments_today > 0 },
          ]}
        />
      </>
    )
  }

  return (
    <>
      <PageHeader
        title={t('nav.dashboard')}
        subtitle={dash.data ? t('admin.updated', { time: formatDateTime(dash.data.as_of, lng) }) : undefined}
        actions={
          <Button variant="outline" size="sm" busy={dash.isFetching && !dash.isPending} onClick={() => void dash.refetch()}>
            {!(dash.isFetching && !dash.isPending) && <RefreshCw aria-hidden="true" />}
            {t('common.refresh')}
          </Button>
        }
      />
      {body}
    </>
  )
}
