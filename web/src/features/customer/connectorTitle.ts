import type { TFunction } from 'i18next'
import { chargerLabel } from './stationFormat'
import type { ConnectorDto } from './stationTypes'

/** "Dove charger 1 · connector 1" when the API names the charger (R100), else "Connector 1". */
export function connectorTitle(t: TFunction, c: Pick<ConnectorDto, 'charger_label' | 'number'>): string {
  const label = chargerLabel(c)
  return label ? t('station.connectorLabeled', { label, number: c.number }) : t('station.connectorNo', { number: c.number })
}
