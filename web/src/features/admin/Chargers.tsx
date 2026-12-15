import { useState } from 'react'
import { Link } from 'react-router'
import { useAuth } from '../../app/auth.store'
import { Plus } from 'lucide-react'
import { Button } from '../../components/Button'
import { Badge } from '../../components/Badge'
import { PageHeader } from '../../components/PageHeader'
import { Field, inputClass } from '../../components/Field'
import { formatDateTime } from '../../lib/format'
import { NewChargerDialog } from './ChargerForms'
import { OnlinePill } from './ChargerStatus'
import { useTranslation } from './i18n'
import { SecretCard } from './SecretCard'
import type { FleetCharger, Station } from './types'
import { usePaged } from './usePaged'
import { DataTable, PagedView, SimulatedTag } from './ui'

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
      <Field label={t('admin.filterStation')} className="max-w-sm">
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
      <PagedView paged={paged} empty={t('admin.chargersEmpty')}>
        {(rows) => (
          <DataTable
            label={t('nav.chargers')}
            rows={rows}
            rowKey={(r) => r.id}
            columns={[
              {
                key: 'name',
                header: t('admin.col.charger'),
                cell: (r) => (
                  <>
                    <Link className="font-semibold text-brand-800 underline underline-offset-2" to={`/admin/chargers/${r.id}`}>
                      {r.identity}
                    </Link>
                    {r.is_simulated && <SimulatedTag />}
                    {!r.enabled && <Badge className="ml-1.5">{t('admin.charger.disabledBadge')}</Badge>}
                    <div className="text-xs text-slate-600">{r.name}</div>
                  </>
                ),
              },
              { key: 'station', header: t('admin.col.station'), cell: (r) => r.station_name },
              { key: 'online', header: t('admin.col.status'), cell: (r) => <OnlinePill online={r.online} /> },
              { key: 'sessions', header: t('admin.col.activeSessions'), cell: (r) => <span className="tabular">{r.active_sessions}</span> },
              { key: 'seen', header: t('admin.col.lastSeen'), cell: (r) => <span className="tabular text-xs">{formatDateTime(r.last_seen_at, lng) || '—'}</span> },
            ]}
          />
        )}
      </PagedView>
    </>
  )
}
