import { useState } from 'react'
import { Link } from 'react-router'
import { PageHeader } from '../../components/PageHeader'
import { Field, inputClass } from '../../components/Field'
import { formatDateTime } from '../../lib/format'
import { OnlinePill } from './ChargerStatus'
import { useTranslation } from './i18n'
import type { FleetCharger, Station } from './types'
import { usePaged } from './usePaged'
import { DataTable, PagedView, SimulatedTag } from './ui'

/** /admin/chargers: the fleet with health; filter by station. */
export default function Chargers() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const [stationId, setStationId] = useState('')
  const stations = usePaged<Station>('stations-pick', '/admin/stations')
  const paged = usePaged<FleetCharger>('fleet', '/admin/fleet', { station_id: stationId || undefined }, 15_000)

  return (
    <>
      <PageHeader title={t('nav.chargers')} />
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
                    <Link className="font-semibold text-brand-700 underline underline-offset-2" to={`/admin/chargers/${r.id}`}>
                      {r.identity}
                    </Link>
                    {r.is_simulated && <SimulatedTag />}
                    <div className="text-xs text-slate-500">{r.name}</div>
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
