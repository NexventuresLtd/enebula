import { useId } from 'react'
import { useTranslation } from './i18n'
import { Badge } from '../../components/Badge'
import { Button, ButtonLink, focusRing } from '../../components/Button'
import { cn } from '../../lib/cn'
import { AmenityChips } from './AmenityChips'
import { BoltIcon, DirectionsIcon, PlugIcon } from './icons'
import { stationChargePath, stationPath } from './paths'
import { StatusBadge } from './StatusBadge'
import {
  countAvailable,
  directionsUrl,
  formatDistance,
  formatKw,
  geoUri,
  openingSummary,
  priceSummary,
  stationState,
} from './stationFormat'
import type { StationDto } from './stationTypes'

export interface StationCardProps {
  station: StationDto
  /** compact: the selected-station panel on a phone (no hours, amenities or operator). */
  variant?: 'full' | 'compact'
  selected?: boolean
  /** Shows a "Show on map" button that selects the station on the map. */
  onShowOnMap?: (id: string) => void
  /** Heading level of the station name (the list sits under an h2). */
  headingLevel?: 2 | 3
  /** "Now" for the hours line (tests inject it). */
  now?: Date
}

/**
 * One station in the list: where it is, how far, how many connectors are free
 * (n of m), plug types, power, price, hours with open/closed now, amenities,
 * operator, and its status as a pill with icon and text.
 */
export function StationCard({ station, variant = 'full', selected, onShowOnMap, headingLevel = 3, now }: StationCardProps) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const nameId = useId()
  const Heading = headingLevel === 2 ? 'h2' : 'h3'
  const state = stationState(station)
  const total = station.connectors.length
  const distance = formatDistance(station.distance_m, lng)
  const price = priceSummary(station.connectors, lng)
  const hours = openingSummary(station.opening_hours, now ?? new Date())
  const simulated = station.connectors.some((c) => c.simulated)
  const directions = directionsUrl(station.lat, station.lng)
  const geo = geoUri(station.lat, station.lng, station.name)
  const full = variant === 'full'

  return (
    <article
      aria-labelledby={nameId}
      aria-current={selected ? 'true' : undefined}
      data-station-id={station.id}
      className={cn('glass-card rounded-tile p-5 transition-shadow duration-300 hover:shadow-lift', selected && 'ring-2 ring-brand-600')}
    >
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <Heading id={nameId} className="text-lg font-semibold tracking-tight text-navy-900">
            {station.name}
          </Heading>
          <p className="text-sm text-slate-600">{station.address}</p>
          {distance && <p className="tabular text-sm font-medium text-slate-800">{t('station.away', { distance })}</p>}
        </div>
        <StatusBadge status={state} />
      </div>

      <ul className="mt-3 space-y-1 text-sm text-slate-700">
        <li className="flex items-center gap-2 font-semibold text-slate-900">
          <PlugIcon aria-hidden="true" className="size-4 text-brand-800" />
          {total > 0 ? t('station.availableOf', { available: countAvailable(station.connectors), total }) : t('station.noConnectors')}
        </li>
        {station.connector_types.length > 0 && <li>{station.connector_types.map((type) => t(`connectorType.${type}`, { defaultValue: type })).join(' · ')}</li>}
        <li className="tabular flex items-center gap-2">
          <BoltIcon aria-hidden="true" className="size-4 shrink-0 text-azure-700" />
          <span>
          {t('station.maxPower', { power: formatKw(station.max_power_kw, lng) })} · {price ?? t('station.priceUnknown')}
          </span>
        </li>
        {full && (
          <li>
            {station.is_open_now !== null && (
              <span className="mr-2 inline-block align-middle">
                <Badge tone={station.is_open_now ? 'info' : 'neutral'}>{station.is_open_now ? t('station.openNow') : t('station.closedNow')}</Badge>
              </span>
            )}
            <span className="tabular">
              {hours.kind === 'unknown' && t('station.hoursUnknown')}
              {hours.kind === 'always' && t('station.open24')}
              {hours.kind === 'closedToday' && t('station.closedToday')}
              {hours.kind === 'today' && t('station.todayHours', { open: hours.open, close: hours.close })}
            </span>
          </li>
        )}
        {full && <li className="text-slate-600">{t('station.operatedBy', { name: station.operator })}</li>}
      </ul>

      {full && station.amenities.length > 0 && <AmenityChips amenities={station.amenities} className="mt-3" />}

      {(simulated || (full && !station.reservation_available)) && (
        <div className="mt-3 flex flex-wrap items-center gap-2">
          {simulated && (
            <Badge tone="info" title={t('station.simulatedNote')}>
              {t('station.simulated')}
            </Badge>
          )}
          {full && !station.reservation_available && <span className="text-xs text-slate-600">{t('station.reservationUnavailable')}</span>}
        </div>
      )}

      <div className="mt-4 flex flex-wrap gap-2">
        {/* R107: the card leads to charging; the details page opens only from the explicit Details button. */}
        <ButtonLink to={stationChargePath(station.id)} size="sm">
          <BoltIcon aria-hidden="true" />
          {t('station.chargeHere')}
        </ButtonLink>
        <ButtonLink to={stationPath(station.id)} variant="outline" size="sm">
          {t('station.details')}
        </ButtonLink>
        {directions && (
          <ButtonLink href={directions} variant="secondary" size="sm" aria-label={t('station.directionsTo', { name: station.name })}>
            <DirectionsIcon aria-hidden="true" />
            {t('station.directions')}
          </ButtonLink>
        )}
        {onShowOnMap && (
          <Button variant="outline" size="sm" onClick={() => onShowOnMap(station.id)}>
            {t('map.showOnMap')}
          </Button>
        )}
      </div>
      {geo && (
        <a href={geo} className={cn('mt-1 inline-flex min-h-11 items-center rounded text-sm font-medium text-brand-800 underline underline-offset-4 md:hidden', focusRing)}>
          {t('station.openMapsApp')}
        </a>
      )}
    </article>
  )
}
