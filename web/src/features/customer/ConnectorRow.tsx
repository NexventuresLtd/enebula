import { useTranslation } from './i18n'
import { Badge } from '../../components/Badge'
import { connectorTitle } from './connectorTitle'
import { formatKw, formatPricePerKwh } from './stationFormat'
import { StatusBadge } from './StatusBadge'
import type { ConnectorDto } from './stationTypes'

/** One connector of a station: its number, plug type, power, price and live status. */
export function ConnectorRow({ connector }: { connector: ConnectorDto }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  return (
    <li data-connector-id={connector.id} className="flex items-start justify-between gap-3 py-3">
      <div className="min-w-0">
        <p className="font-semibold text-slate-900">{connectorTitle(t, connector)}</p>
        <p className="tabular text-sm text-slate-600">
          {t(`connectorType.${connector.type}`, { defaultValue: connector.type })} · {formatKw(connector.max_power_kw, lng)} ·{' '}
          {connector.price_per_kwh === null ? t('station.priceUnknown') : formatPricePerKwh(connector.price_per_kwh, lng)}
        </p>
        {connector.simulated && (
          <div className="mt-1">
            <Badge tone="info">{t('station.simulated')}</Badge>
          </div>
        )}
      </div>
      <StatusBadge status={connector.status} />
    </li>
  )
}
