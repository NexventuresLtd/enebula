import { lazy, Suspense } from 'react'
import { Navigate } from 'react-router'
import { useQuery } from '@tanstack/react-query'
import { Banknote, CalendarRange, RefreshCw, ShieldCheck, TrendingUp, Users, Zap } from 'lucide-react'
import { useAuth } from '../../app/auth.store'
import { ArrowLink } from '../../components/ArrowLink'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { CountUp } from '../../components/CountUp'
import { ErrorState } from '../../components/ErrorState'
import { LiveDot } from '../../components/LiveDot'
import { PageHeader } from '../../components/PageHeader'
import { Reveal } from '../../components/Reveal'
import { RingStack } from '../../components/RingStack'
import { LoadingBlock, Skeleton } from '../../components/Skeleton'
import { StatTile } from '../../components/StatTile'
import { api } from '../../lib/api'
import { cn } from '../../lib/cn'
import { formatDateTime, formatKwh, formatKwhParts, formatRwf, intlLocale } from '../../lib/format'
import { partOfDay } from '../../lib/greeting'
import { BusyDays } from './BusyDays'
import { adminError, useTranslation } from './i18n'
import { Money } from './Money'
import { RecentSessions } from './RecentSessions'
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
  const user = useAuth((s) => s.user)
  const permissions = user?.permissions ?? []
  const canFinance = permissions.includes('finance:read')
  const firstName = user?.full_name?.trim().split(/\s+/)[0] ?? ''
  const whole = new Intl.NumberFormat(intlLocale(lng))
  const dash = useQuery({ queryKey: ['admin', 'dashboard'], refetchInterval: 30_000, queryFn: ({ signal }) => api.get<DashboardDto>('/admin/dashboard', { signal }) })
  const monthStart = dash.data?.month_start
  const finance = useQuery({
    queryKey: ['admin', 'finance-month', monthStart],
    enabled: canFinance && !!monthStart,
    queryFn: ({ signal }) => api.get<FinanceSummary>(withQuery('/admin/finance/summary', { from: monthStart }), { signal }),
  })

  let body
  if (dash.isPending)
    body = (
      <div role="status" aria-busy="true" className="grid gap-4 xl:grid-cols-12 xl:gap-5">
        <span className="sr-only">{t('common.loading')}</span>
        <Skeleton className="h-96 rounded-tile xl:col-span-4" />
        <Skeleton className="h-96 rounded-tile xl:col-span-8" />
      </div>
    )
  else if (dash.isError) body = <ErrorState title={t('admin.loadFailed')} message={adminError(t, dash.error)} onRetry={() => void dash.refetch()} />
  else {
    const d = dash.data
    const daily = d.daily ?? []
    const before = daily.at(-2) // yesterday: today is the last one
    const open = (key: string) => t('admin.dash.open', { page: t(key) })
    const yesterday = (value: string) => t('admin.dash.yesterday', { value })
    const rings = [
      { key: 'chargersOnline', value: d.chargers.online, total: d.chargers.total, color: '#4ade80', dot: 'bg-brand-400' },
      { key: 'connectorsAvailable', value: d.connectors.available, total: d.connectors.total, color: '#8fc0ff', dot: 'bg-[#8fc0ff]' },
      { key: 'activeSessions', value: d.active_sessions, total: d.connectors.total, color: '#fde7a6', dot: 'bg-butter' },
    ] as const
    body = (
      <>
        <div className="grid gap-4 xl:grid-cols-12 xl:gap-5">
          {/* The network now: one ring per share, the figures beside them. */}
          <section aria-label={t('admin.dash.live')} className="brand-panel relative flex animate-rise flex-col overflow-hidden rounded-tile p-6 text-white sm:max-xl:grid sm:max-xl:grid-cols-[14rem_1fr] sm:max-xl:gap-x-10 xl:col-span-4 xl:p-7">
            <div className="sm:max-xl:col-start-2 sm:max-xl:row-start-1">
              <h2 className="flex items-center gap-2.5 text-xl font-semibold tracking-tight">
                <LiveDot className="bg-brand-400" />
                {t('admin.dash.live')}
              </h2>
              <p className="mt-1 text-xs text-slate-200">{t('admin.dash.liveHint')}</p>
            </div>
            <RingStack rings={[...rings]} size={220} stroke={17} gap={9} className="mx-auto my-5 w-full max-w-56 shrink-0 sm:max-xl:row-span-2 sm:max-xl:row-start-1 sm:max-xl:my-0" />
            <dl className="mt-auto space-y-3.5 sm:max-xl:col-start-2 sm:max-xl:pt-5">
              {rings.map((r) => (
                <div key={r.key} className="flex items-center gap-3">
                  <span aria-hidden="true" className={cn('size-3 shrink-0 rounded-full', r.dot)} />
                  <dt className="flex-1 text-sm text-slate-200">{t(`admin.dash.${r.key}`)}</dt>
                  <dd className="tabular font-display text-2xl font-semibold">{r.key === 'activeSessions' ? r.value : `${r.value} / ${r.total}`}</dd>
                </div>
              ))}
            </dl>
          </section>

          <div className="stagger grid sm:auto-rows-fr gap-4 sm:grid-cols-6 xl:col-span-8 xl:gap-5">
            {d.revenue_today_rwf !== null && (
              <Money lng={lng} tint="mint" className="sm:col-span-3" label={t('admin.dash.revenueToday')} rwf={d.revenue_today_rwf} hint={before && before.revenue_rwf !== null ? yesterday(formatRwf(before.revenue_rwf, lng)) : undefined} trend={daily.map((x) => x.revenue_rwf ?? 0)} to={canFinance ? '/admin/payments' : undefined} toLabel={open('nav.payments')} icon={TrendingUp} />
            )}
            {d.revenue_month_rwf !== null && <Money lng={lng} tint="butter" className="sm:col-span-3" label={t('admin.dash.revenueMonth')} rwf={d.revenue_month_rwf} hint={t('admin.dash.revenueHint')} icon={CalendarRange} />}
            {canFinance && finance.data && <Money lng={lng} className="sm:col-span-2" label={t('admin.dash.volumeMonth')} rwf={finance.data.payment_volume_rwf} hint={t('admin.dash.volumeHint')} icon={Banknote} />}
            <StatTile
              tint="sky"
              className={canFinance && finance.data ? 'sm:col-span-2' : 'sm:col-span-3'}
              label={t('admin.dash.energyToday')}
              value={<CountUp value={d.energy_today_wh} format={(n) => formatKwhParts(n, lng).value} />}
              unit="kWh"
              hint={before ? yesterday(formatKwh(before.energy_wh, lng)) : undefined}
              trend={daily.map((x) => x.energy_wh)}
              icon={Zap}
            />
            <StatTile
              tint="lilac"
              className={canFinance && finance.data ? 'sm:col-span-2' : 'sm:col-span-3'}
              label={t('admin.dash.customers')}
              value={<CountUp value={d.customers} format={(n) => whole.format(n)} />}
              icon={Users}
              to={permissions.includes('customers:read') ? '/admin/customers' : undefined}
              toLabel={open('nav.customers')}
            />
          </div>
        </div>

        <div className="mt-4 grid gap-4 xl:mt-5 xl:grid-cols-12 xl:gap-5">
          {daily.length > 0 && (
            <Reveal as="section" className="min-w-0 xl:col-span-8">
              <Card className="h-full">
                <Suspense fallback={<LoadingBlock lines={4} />}>
                  <DashboardTrend daily={daily} />
                </Suspense>
              </Card>
            </Reveal>
          )}
          <Reveal as="section" delay={120} className={cn('min-w-0', daily.length > 0 ? 'xl:col-span-4' : 'xl:col-span-12')}>
            <Card className="flex h-full flex-col">
              <div className="flex items-center justify-between gap-3">
                <h2 className="text-xl font-semibold tracking-tight text-navy-900">{t('admin.dash.attention')}</h2>
                <ArrowLink to="/admin/alerts" label={open('nav.alerts')} plain />
              </div>
              <dl className="mt-4 grid grid-cols-2 gap-3">
                {(
                  [
                    ['alerts', d.alerts.open],
                    ['failedPayments', d.failed_payments_today],
                  ] as const
                ).map(([k, n]) => (
                  <div key={k} className={cn('flex flex-col-reverse justify-end rounded-3xl p-4', n > 0 ? 'bg-blush' : 'bg-canvas')}>
                    <dt className="text-xs text-slate-700">{t(`admin.dash.${k}`)}</dt>
                    <dd className="tabular font-display text-3xl font-semibold text-navy-900">{n}</dd>
                  </div>
                ))}
              </dl>
              {d.alerts.latest.length === 0 ? (
                <p className="my-auto flex flex-col items-center gap-3 py-8 text-center text-sm font-medium text-slate-700">
                  <span aria-hidden="true" className="inline-flex size-14 items-center justify-center rounded-full bg-mint text-navy-900">
                    <ShieldCheck className="size-7" />
                  </span>
                  {t('admin.dash.noAlerts')}
                </p>
              ) : (
                // A timeline, newest first.
                <ul className="mt-5 space-y-4 border-l-2 border-slate-200 pl-5">
                  {d.alerts.latest.slice(0, 4).map((a) => (
                    <li key={a.id} className={cn('relative before:absolute before:top-1.5 before:-left-[1.625rem] before:size-2.5 before:rounded-full before:ring-4 before:ring-white', a.severity === 'critical' ? 'before:bg-danger-600' : a.severity === 'warning' ? 'before:bg-warning-600' : 'before:bg-azure-600')}>
                      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                        <Severity severity={a.severity} />
                        <span className="tabular text-xs text-slate-600">{formatDateTime(a.created_at, lng)}</span>
                      </div>
                      <p className="mt-1.5 text-sm text-slate-800">{a.message}</p>
                    </li>
                  ))}
                </ul>
              )}
            </Card>
          </Reveal>
        </div>

        <div className="mt-4 grid gap-4 xl:mt-5 xl:grid-cols-12 xl:gap-5">
          {permissions.includes('chargers:read') && (
            <div className="min-w-0 empty:hidden xl:col-span-8">
              <RecentSessions />
            </div>
          )}
          {daily.length > 0 && (
            <div className="min-w-0 xl:col-span-4">
              <BusyDays daily={daily} />
            </div>
          )}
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
        title={firstName ? `${t(`greet.${partOfDay()}`)}, ${firstName}` : t(`greet.${partOfDay()}`)}
        subtitle={dash.data ? t('admin.updated', { time: formatDateTime(dash.data.as_of, lng) }) : undefined}
        actions={
          <Button variant="outline" busy={dash.isFetching && !dash.isPending} onClick={() => void dash.refetch()}>
            {!(dash.isFetching && !dash.isPending) && <RefreshCw aria-hidden="true" />}
            {t('common.refresh')}
          </Button>
        }
      />
      {body}
    </>
  )
}
