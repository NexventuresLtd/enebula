import { PlugZap } from 'lucide-react'
import { Card } from '../../components/Card'
import { PageHeader } from '../../components/PageHeader'
import { Reveal } from '../../components/Reveal'
import { cn } from '../../lib/cn'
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
        <ul className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {rows.map((c) => (
            <Reveal as="li" key={c.id}>
              <Card lift tint={c.online ? 'white' : 'blush'} className="h-full">
                <div className="mb-4 flex items-start justify-between gap-3">
                  <span aria-hidden="true" className={cn('inline-flex size-14 items-center justify-center rounded-full text-navy-900', c.online ? 'bg-mint' : 'bg-white/70')}>
                    <PlugZap className="size-6" />
                  </span>
                  <OnlinePill online={c.online} />
                </div>
                <h2 className="text-xl font-semibold tracking-tight text-navy-900">
                  {c.identity}
                  {c.simulated && <SimulatedTag />}
                </h2>
                <p className="text-sm text-slate-700">
                  {c.name} · {c.station_name}
                </p>
                <ul className="mt-5 space-y-3 rounded-3xl bg-canvas/80 p-4">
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
            </Reveal>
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
