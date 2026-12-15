import { PageHeader } from '../../components/PageHeader'
import { formatDateTime, formatKwh, formatRwf } from '../../lib/format'
import { SessionState } from '../admin/SessionState'
import { DataTable, PagedView, SimulatedTag } from '../admin/ui'
import { usePaged } from '../admin/usePaged'
import { useTranslation } from './i18n'
import { safePhone, type PartnerSession } from './partnerApi'

/** /partner/sessions: sessions on the hotel's chargers with what the hotel is owed for each. Phones are masked; no sell price is shown. */
export default function Sessions() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const paged = usePaged<PartnerSession>('partner-sessions', '/partner/sessions', {}, 20_000)
  return (
    <>
      <PageHeader title={t('nav.sessions')} />
      <PagedView paged={paged} empty={t('partner.noSessions')}>
        {(rows) => (
          <DataTable
            label={t('nav.sessions')}
            rows={rows}
            rowKey={(r) => r.id}
            columns={[
              { key: 'when', header: t('partner.col.started'), cell: (r) => <span className="tabular text-xs">{formatDateTime(r.started_at, lng) || '—'}</span> },
              {
                key: 'where',
                header: t('partner.col.charger'),
                cell: (r) => (
                  <>
                    {r.station_name} · {r.charger_identity} #{r.connector_no}
                    {r.simulated && <SimulatedTag />}
                  </>
                ),
              },
              { key: 'who', header: t('partner.col.customer'), cell: (r) => <span className="tabular">{safePhone(r.customer_phone)}</span> },
              { key: 'state', header: t('partner.col.status'), cell: (r) => <SessionState state={r.state} /> },
              { key: 'energy', header: t('partner.col.energy'), className: 'text-right', cell: (r) => <span className="tabular">{formatKwh(r.energy_wh, lng)}</span> },
              { key: 'share', header: t('partner.col.share'), className: 'text-right', cell: (r) => <span className="tabular">{r.billing && !r.simulated ? formatRwf(r.billing.total_rwf, lng) : '—'}</span> },
            ]}
          />
        )}
      </PagedView>
    </>
  )
}
