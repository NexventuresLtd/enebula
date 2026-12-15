import { useState } from 'react'
import { Link } from 'react-router'
import { useAuth } from '../../app/auth.store'
import { PlugZap, Plus, Unplug } from 'lucide-react'
import { ArrowLink } from '../../components/ArrowLink'
import { Button, focusRing } from '../../components/Button'
import { Badge } from '../../components/Badge'
import { Card } from '../../components/Card'
import { PageHeader } from '../../components/PageHeader'
import { Field, inputClass } from '../../components/Field'
import { Reveal } from '../../components/Reveal'
import { cn } from '../../lib/cn'
import { formatDateTime } from '../../lib/format'
import { NewChargerDialog } from './ChargerForms'
import { OnlinePill } from './ChargerStatus'
import { useTranslation } from './i18n'
import { SecretCard } from './SecretCard'
import type { FleetCharger, Station } from './types'
import { usePaged } from './usePaged'
import { Filters, PagedView, SimulatedTag } from './ui'

/** /admin/chargers: the fleet with health; filter by station, add a charger. */
export default function Chargers() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const canWrite = useAuth((s) => s.user?.permissions.includes('stations:write') ?? false)
  const [stationId, setStationId] = useState('')
  const [adding, setAdding] = useState(false)
  const [created, setCreated] = useState<{ identity: string; password: string } | null>(null)
  const stations = usePaged<Station>('stations-pick', '/admin/stations')
  const paged = usePaged<FleetCharger>('fleet', '/admin/fleet', { station_id: stationId || undefined }, 15_000)

  return (
    <>
      <PageHeader title={t('nav.chargers')} actions={canWrite ? <Button onClick={() => setAdding(true)}><Plus aria-hidden="true" />{t('admin.charger.add')}</Button> : undefined} />
      {created && <SecretCard label={t('admin.charger.passwordOnce', { identity: created.identity })} secret={created.password} onDone={() => setCreated(null)} />}
      {adding && (
        <NewChargerDialog
          onClose={() => setAdding(false)}
          onCreated={(identity, password) => {
            setCreated({ identity, password })
            setAdding(false)
          }}
        />
      )}
      <Filters>
        <Field label={t('admin.filterStation')}>
          {(c) => (
            <select {...c} className={inputClass} value={stationId} onChange={(e) => setStationId(e.target.value)}>
              <option value="">{t('admin.allStations')}</option>
              {stations.rows.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </select>
          )}
        </Field>
      </Filters>
      <PagedView paged={paged} empty={t('admin.chargersEmpty')}>
        {(rows) => (
          <ul aria-label={t('nav.chargers')} className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3 xl:gap-5">
            {rows.map((r, i) => {
              const free = r.connectors.filter((k) => k.effective_status === 'available').length
              return (
                <Reveal as="li" key={r.id} delay={(i % 3) * 70}>
                  <Card lift tint={r.online ? 'white' : 'blush'} className="flex h-full flex-col">
                    <div className="flex items-start justify-between gap-3">
                      <span aria-hidden="true" className={cn('inline-flex size-14 items-center justify-center rounded-full text-navy-900', r.online ? 'bg-mint' : 'bg-white/70')}>
                        {r.online ? <PlugZap className="size-6" /> : <Unplug className="size-6" />}
                      </span>
                      <ArrowLink to={`/admin/chargers/${r.id}`} label={t('admin.dash.open', { page: r.name })} plain />
                    </div>
                    <p className="mt-4 text-xl">
                      <Link className={cn('rounded-md font-display font-semibold tracking-tight text-navy-900 hover:underline', focusRing)} to={`/admin/chargers/${r.id}`}>
                        {r.identity}
                      </Link>
                      {r.is_simulated && <SimulatedTag />}
                      {!r.enabled && <Badge className="ml-1.5">{t('admin.charger.disabledBadge')}</Badge>}
                    </p>
                    <p className="mt-0.5 text-sm text-slate-700">
                      {r.name} · {r.station_name}
                    </p>
                    <dl className="mt-5 grid grid-cols-2 gap-3 rounded-3xl bg-canvas/80 p-4 text-sm">
                      <div>
                        <dt className="text-xs text-slate-700">{t('admin.dash.connectorsAvailable')}</dt>
                        <dd className="tabular font-display text-2xl font-semibold text-navy-900">
                          {free} / {r.connectors.length}
                        </dd>
                      </div>
                      <div>
                        <dt className="text-xs text-slate-700">{t('admin.col.activeSessions')}</dt>
                        <dd className="tabular font-display text-2xl font-semibold text-navy-900">{r.active_sessions}</dd>
                      </div>
                    </dl>
                    <div className="mt-auto flex flex-wrap items-center justify-between gap-2 pt-5">
                      <OnlinePill online={r.online} />
                      <span className="tabular text-xs text-slate-700">
                        {t('admin.col.lastSeen')}: {formatDateTime(r.last_seen_at, lng) || '—'}
                      </span>
                    </div>
                  </Card>
                </Reveal>
              )
            })}
          </ul>
        )}
      </PagedView>
    </>
  )
}
