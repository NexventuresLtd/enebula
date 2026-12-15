import { PlugZap } from 'lucide-react'
import { IconTile } from '../../components/IconTile'
import { Card } from '../../components/Card'
import { PageHeader } from '../../components/PageHeader'
import { OnlinePill, StatusPill } from '../admin/ChargerStatus'
import { SimulatedTag } from '../admin/ui'
import { useTranslation } from './i18n'
import { safePhone, type PartnerCharger } from './partnerApi'
import { usePaged } from '../admin/usePaged'
import { PagedView } from '../admin/ui'

/** /partner/chargers: the hotel's chargers and the live status of each connector. */
export default function Chargers() {
  const { t } = useTranslation()
  const paged = usePaged<PartnerCharger>('partner-chargers', '/partner/chargers', {}, 15_000)
  const body = (
    <PagedView paged={paged} empty={t('partner.noChargers')}>
      {(rows) => (
        <ul className="stagger grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {rows.map((c) => (
            <li key={c.id}>
              <Card className="h-full">
                <div className="flex flex-wrap items-center gap-2">
                  <IconTile icon={PlugZap} tone={c.online ? 'brand' : 'neutral'} size="sm" />
                  <h2 className="font-semibold text-navy-900">{c.identity}</h2>
                  {c.simulated && <SimulatedTag />}
                  <span className="ml-auto">
                    <OnlinePill online={c.online} />
                  </span>
                </div>
                <p className="text-sm text-slate-600">
                  {c.name} · {c.station_name}
                </p>
                <ul className="mt-3 space-y-2">
                  {c.connectors.map((k) => (
                    <li key={k.id} className="flex items-center justify-between gap-2 text-sm">
                      <span>
                        {t('partner.connectorNo', { number: k.connector_no })} · {k.type}
                        {k.active_session && <span className="ml-2 tabular text-xs text-slate-600">{safePhone(k.active_session.customer_phone)}</span>}
                      </span>
                      <StatusPill status={k.status} />
                    </li>
                  ))}
                </ul>
              </Card>
            </li>
          ))}
        </ul>
      )}
    </PagedView>
  )
  return (
    <>
      <PageHeader title={t('nav.chargers')} />
      {body}
    </>
  )
}
