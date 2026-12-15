import { Link, useLocation, useNavigate, useParams } from 'react-router'
import { useTranslation } from './i18n'
import { ButtonLink, focusRing } from '../../components/Button'
import { Card, SectionHeader } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { ScanIcon } from '../../components/icons'
import { PageHeader } from '../../components/PageHeader'
import { Split } from '../../components/Split'
import { Skeleton } from '../../components/Skeleton'
import { ApiError } from '../../lib/api'
import { cn } from '../../lib/cn'
import { errorMessage } from '../../lib/errors'
import { safeImageUrl } from '../../lib/safeUrl'
import { LEGAL_CONTACT_EMAIL } from '../../legal/meta'
import { AmenityChips } from './AmenityChips'
import { ConnectorRow } from './ConnectorRow'
import { stationChargePath } from './paths'
import { ArrowLeftIcon, DirectionsIcon } from './icons'
import { OpeningHours } from './OpeningHours'
import { StaleNote } from './StaleNote'
import { directionsUrl, formatDistance, geoUri, haversineMeters, isBusy } from './stationFormat'
import { StatusBadge } from './StatusBadge'
import { useGeolocation } from './useGeolocation'
import { useStation } from './useStation'
import type { StationDto } from './stationTypes'

function BackLink() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const location = useLocation()
  return (
    <Link
      to="/"
      onClick={(e) => {
        // Return to the map exactly as it was (filters in the URL) when we came from it.
        if (location.key !== 'default') {
          e.preventDefault()
          void navigate(-1)
        }
      }}
      className={cn('mb-3 inline-flex min-h-11 items-center gap-1.5 rounded-lg pr-3 text-sm font-semibold text-brand-800 hover:underline', focusRing)}
    >
      <ArrowLeftIcon className="size-5" />
      {t('station.backToMap')}
    </Link>
  )
}

function DetailSkeleton() {
  const { t } = useTranslation()
  return (
    <div role="status" aria-busy="true" className="space-y-4">
      <span className="sr-only">{t('common.loading')}</span>
      <Skeleton className="h-8 w-2/3" />
      <Skeleton className="h-4 w-1/3" />
      <Skeleton className="h-12 w-full" />
      <Skeleton className="h-32 w-full" />
      <Skeleton className="h-32 w-full" />
    </div>
  )
}

function Content({ station, staleSince }: { station: StationDto; staleSince: number | null }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  // Distance only if the person already allowed location; this page never prompts.
  const geo = useGeolocation({ ask: false })
  const distance = geo.coords ? formatDistance(haversineMeters(geo.coords, station), lng) : ''
  const directions = directionsUrl(station.lat, station.lng)
  const geoLink = geoUri(station.lat, station.lng, station.name)
  const anyBusy = station.connectors.some((c) => isBusy(c.status))
  const photos = station.photos.map(safeImageUrl).filter((u): u is string => u !== null)
  const subtitle = [station.operator, distance && t('station.away', { distance })].filter(Boolean).join(' · ')

  return (
    <>
      <PageHeader title={station.name} subtitle={subtitle} />
      <div className={staleSince === null ? undefined : 'mb-4'}>
        <StaleNote updatedAt={staleSince} />
      </div>

      {!station.status_verified && (
        <div className="mb-4 flex items-start gap-2 rounded-xl bg-slate-100 p-3 ring-1 ring-slate-300 ring-inset">
          <StatusBadge status="unverified" />
          <p className="text-sm text-slate-700">{t('station.unverifiedNote')}</p>
        </div>
      )}

      <Split
        aside={
          <>
            <Card tint="mint">
      <div className="space-y-2">
        <ButtonLink to={stationChargePath(station.id)} block>
          <ScanIcon className="size-5" />
          {t('station.chargeHere')}
        </ButtonLink>
        <p className="text-center text-sm text-slate-700">{t('station.chargeHint')}</p>
        {directions && (
          <ButtonLink href={directions} variant="outline" block aria-label={t('station.directionsTo', { name: station.name })}>
            <DirectionsIcon className="size-5" />
            {t('station.directions')}
          </ButtonLink>
        )}
        {geoLink && (
          <p className="text-center md:hidden">
            <a href={geoLink} className={cn('inline-flex min-h-11 items-center rounded text-sm font-medium text-brand-800 underline underline-offset-4', focusRing)}>
              {t('station.openMapsApp')}
            </a>
          </p>
        )}
      </div>

            </Card>
            <div className="h-10" />
      <SectionHeader>{t('station.hours')}</SectionHeader>
      <Card className="p-3">
        <OpeningHours hours={station.opening_hours} />
      </Card>

      <SectionHeader>{t('station.about')}</SectionHeader>
      <Card>
        <dl className="divide-y divide-slate-200/70">
          {(
            [
              [t('station.operator'), station.operator],
              [t('station.address'), station.address],
              ...(station.reservation_available ? [] : [[t('station.reservations'), t('station.reservationUnavailable')] as [string, string]]),
            ] as [string, string][]
          ).map(([k, v]) => (
            <div key={k} className="flex items-baseline justify-between gap-4 py-2">
              <dt className="text-sm text-slate-600">{k}</dt>
              <dd className="text-right text-sm font-semibold text-slate-900">{v}</dd>
            </div>
          ))}
        </dl>
      </Card>

      <SectionHeader>{t('station.support')}</SectionHeader>
      <Card>
        <p className="text-sm text-slate-700">{t('station.supportBody')}</p>
        <a href={`mailto:${LEGAL_CONTACT_EMAIL}`} className={cn('inline-flex min-h-11 items-center rounded text-sm font-semibold text-brand-800 underline underline-offset-4', focusRing)}>
          {LEGAL_CONTACT_EMAIL}
        </a>
      </Card>
          </>
        }
      >
      <SectionHeader count={station.connectors.length}>{t('station.connectors')}</SectionHeader>
      <Card className="py-2">
        {station.connectors.length === 0 ? (
          <p className="py-3 text-sm text-slate-600">{t('station.noConnectors')}</p>
        ) : (
          <ul className="divide-y divide-slate-200/70">
            {station.connectors.map((c) => (
              <ConnectorRow key={c.id} connector={c} />
            ))}
          </ul>
        )}
        {anyBusy && (
          <p role="note" className="mt-1 border-t border-slate-200/70 pt-3 pb-1 text-sm text-slate-700">
            {t('station.unconfirmedNote')}
          </p>
        )}
        {station.connectors.some((c) => c.simulated) && <p className="pt-2 pb-1 text-xs text-slate-600">{t('station.simulatedNote')}</p>}
      </Card>

      <SectionHeader>{t('station.amenities')}</SectionHeader>
      <Card>{station.amenities.length > 0 ? <AmenityChips amenities={station.amenities} /> : <p className="text-sm text-slate-600">{t('station.noAmenities')}</p>}</Card>

      <SectionHeader>{t('station.photos')}</SectionHeader>
      {photos.length > 0 ? (
        <ul className="grid grid-cols-2 gap-2">
          {photos.map((src, i) => (
            <li key={src}>
              <img
                src={src}
                alt={t('station.photoAlt', { number: i + 1, name: station.name })}
                loading="lazy"
                decoding="async"
                className="aspect-[4/3] w-full rounded-2xl bg-slate-100 object-cover"
              />
            </li>
          ))}
        </ul>
      ) : (
        <EmptyState title={t('station.noPhotos')} />
      )}

      </Split>
    </>
  )
}

/** /stations/:id: live connector status, hours, amenities, photos and the way to start charging. */
export default function StationDetail() {
  const { t } = useTranslation()
  const { id = '' } = useParams()
  const q = useStation(id)

  let body
  if (q.isPending) body = <DetailSkeleton />
  else if (q.isError && q.error instanceof ApiError && q.error.status === 404) {
    body = (
      <EmptyState
        title={t('station.notFoundTitle')}
        description={t('station.notFoundBody')}
        action={
          <ButtonLink to="/" variant="outline">
            {t('station.backToMap')}
          </ButtonLink>
        }
      />
    )
  } else if (q.isError && !q.data) {
    body = <ErrorState title={t('station.loadFailed')} message={errorMessage(t, q.error)} onRetry={() => void q.refetch()} />
  } else if (q.data) body = <Content station={q.data} staleSince={q.isRefetchError ? q.dataUpdatedAt : null} />

  return (
    <>
      <BackLink />
      {body}
    </>
  )
}

