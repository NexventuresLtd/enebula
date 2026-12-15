import { useTranslation } from './i18n'
import { ButtonLink } from '../../components/Button'
import { connectorTitle } from './connectorTitle'
import { formatKw, formatPricePerKwh, isStartable } from './stationFormat'
import { StatusBadge } from './StatusBadge'
import type { ConnectorDto } from './stationTypes'

/**
 * The connectors of a station as a choice: each one that can start now has a
 * "Charge on …" button (`href` builds its charge path); the others show their
 * status and no button. Availability is a hint: the API decides when you start.
 */
export function ConnectorChoice({ connectors, hrefFor }: { connectors: readonly ConnectorDto[]; hrefFor: (c: ConnectorDto) => string }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  return (
    <ul className="divide-y divide-slate-200/70">
      {connectors.map((c) => {
        const title = connectorTitle(t, c)
        return (
          <li key={c.id} data-connector-id={c.id} className="py-3">
            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0">
                <p className="font-semibold text-slate-900">{title}</p>
                <p className="tabular text-sm text-slate-600">
                  {t(`connectorType.${c.type}`, { defaultValue: c.type })} · {formatKw(c.max_power_kw, lng)} ·{' '}
                  {c.price_per_kwh === null ? t('station.priceUnknown') : formatPricePerKwh(c.price_per_kwh, lng)}
                </p>
              </div>
              <StatusBadge status={c.status} />
            </div>
            {isStartable(c.status) && (
              <div className="mt-3">
                <ButtonLink to={hrefFor(c)} block>
                  {t('qr.chargeOn', { name: title })}
                </ButtonLink>
              </div>
            )}
          </li>
        )
      })}
    </ul>
  )
}
