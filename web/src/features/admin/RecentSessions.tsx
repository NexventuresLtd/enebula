import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { ArrowLink } from '../../components/ArrowLink'
import { Card } from '../../components/Card'
import { Reveal } from '../../components/Reveal'
import { focusRing } from '../../components/Button'
import { api } from '../../lib/api'
import { cn } from '../../lib/cn'
import { formatDateTime, formatKwh, formatRwf } from '../../lib/format'
import { useTranslation } from './i18n'
import { SessionState } from './SessionState'
import type { AdminSession } from './types'
import { SimulatedTag } from './ui'

/** One session as a line that opens it: charger, time, energy (its bar compared with `max`), state and cost. `place` names the station instead of the customer. */
export function SessionLink({ r, max, place }: { r: AdminSession; max: number; place?: boolean }) {
  const { i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  return (
    <Link to={`/admin/sessions?id=${encodeURIComponent(r.id)}`} className={cn('group -mx-3 grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-5 gap-y-2 rounded-2xl px-3 py-3.5 transition-colors hover:bg-canvas lg:grid-cols-[minmax(0,2.2fr)_minmax(5rem,1fr)_auto_5.5rem]', focusRing)}>
      <span className="min-w-0">
        <span className="block truncate font-semibold text-navy-900">
          {r.charger_identity} #{r.connector_no}
          {r.simulated && <SimulatedTag />}
        </span>
        <span className="tabular block truncate text-xs text-slate-600">
          {formatDateTime(r.started_at ?? r.created_at, lng)} · {place ? r.station_name : r.customer_phone}
        </span>
      </span>
      <span className="max-lg:order-last max-lg:col-span-2">
        <span className="tabular text-xs font-medium text-slate-700">{formatKwh(r.energy_wh, lng)}</span>
        <span aria-hidden="true" className="mt-1 block h-1.5 overflow-hidden rounded-full bg-navy-900/8">
          <span className="block h-full origin-left animate-grow rounded-full bg-brand-600" style={{ width: `${(r.energy_wh / max) * 100}%` }} />
        </span>
      </span>
      <span className="max-lg:hidden">
        <SessionState state={r.state} />
      </span>
      <span className="tabular text-right font-display font-semibold text-navy-900">{formatRwf(r.cost_rwf, lng)}</span>
    </Link>
  )
}

/** The newest sessions on the dashboard, each with a bar comparing its energy to the others shown. Left out when there are none or they cannot be read. */
export function RecentSessions() {
  const { t } = useTranslation()
  const q = useQuery({
    queryKey: ['admin', 'sessions-recent'],
    refetchInterval: 30_000,
    queryFn: async ({ signal }) => {
      const rows = await api.get<AdminSession[]>('/admin/sessions?limit=6', { signal })
      return Array.isArray(rows) ? rows : []
    },
  })
  const rows = q.data ?? []
  if (rows.length === 0) return null
  const max = Math.max(...rows.map((r) => r.energy_wh), 1)
  return (
    <Reveal as="section" aria-label={t('admin.dash.recent')} className="h-full">
      <Card className="h-full">
        <div className="flex items-center justify-between gap-3">
          <h2 className="text-xl font-semibold tracking-tight text-navy-900">{t('admin.dash.recent')}</h2>
          <ArrowLink to="/admin/sessions" label={t('admin.dash.open', { page: t('nav.sessions') })} plain />
        </div>
        <ul className="mt-3 divide-y divide-slate-200/70">
          {rows.map((r) => (
            <li key={r.id}>
              <SessionLink r={r} max={max} />
            </li>
          ))}
        </ul>
      </Card>
    </Reveal>
  )
}
