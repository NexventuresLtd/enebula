import { useTranslation } from './i18n'
import { Button, ButtonLink } from '../../components/Button'
import { Spinner } from '../../components/Spinner'
import { LocateIcon, CloseRouteIcon, BoltIcon, DirectionsIcon } from './icons'
import { stationChargePath } from './paths'
import { formatDistance, directionsUrl } from './stationFormat'
import { formatDuration } from './routing'
import { alongRoute } from './followRoute'
import type { Coords } from './stationTypes'
import type { RouteResult, RouteTarget } from './useRoute'

/**
 * The card over the map while a route is shown: where to, how far and how long,
 * and the next steps (charge there, or hand over to the device's maps app).
 * It says what is happening while the position or the route is still coming.
 */
export function RoutePanel({
  target,
  result,
  position,
  onFollow,
  onClose,
}: {
  target: RouteTarget
  result: RouteResult
  /** Where the person is now: distance and time count down from here. */
  position?: Coords
  /** Offered while the map is not following the drive. */
  onFollow?: () => void
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const external = directionsUrl(target.lat, target.lng)
  const { status, route } = result
  const left = route && position ? alongRoute(position, route.points).remaining : 1

  return (
    <section aria-label={t('directions.routeTo', { name: target.name })} className="glass-card pointer-events-auto rounded-2xl p-3 shadow-lift md:max-w-md">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 className="truncate text-base font-semibold text-navy-900">{t('directions.routeTo', { name: target.name })}</h2>
          <p role="status" className="tabular text-sm text-slate-700">
            {status === 'locating' && (
              <span className="inline-flex items-center gap-2">
                <Spinner className="size-4" />
                {t('directions.locating')}
              </span>
            )}
            {status === 'loading' && (
              <span className="inline-flex items-center gap-2">
                <Spinner className="size-4" />
                {t('directions.loading')}
              </span>
            )}
            {status === 'ready' && route && t('directions.summary', { distance: formatDistance(route.distanceM * left, lng), duration: formatDuration(route.durationS * left) })}
            {status === 'no-location' && t('directions.noLocation')}
            {status === 'error' && <span className="text-danger-700">{t('directions.error')}</span>}
          </p>
        </div>
        <button
          type="button"
          onClick={onClose}
          aria-label={t('directions.close')}
          title={t('directions.close')}
          className="inline-flex size-11 shrink-0 items-center justify-center rounded-full text-slate-600 transition-colors hover:bg-slate-100 focus-visible:ring-2 focus-visible:ring-brand-700 focus-visible:outline-none"
        >
          <CloseRouteIcon aria-hidden="true" className="size-5" />
        </button>
      </div>
      <div className="mt-2 flex flex-wrap gap-2">
        {status === 'no-location' && (
          <Button size="sm" onClick={result.retry}>
            <LocateIcon aria-hidden="true" />
            {t('directions.allowLocation')}
          </Button>
        )}
        {status === 'error' && (
          <Button size="sm" variant="outline" onClick={result.retry}>
            {t('common.tryAgain')}
          </Button>
        )}
        {onFollow && status === 'ready' && (
          <Button size="sm" variant="secondary" onClick={onFollow}>
            <LocateIcon aria-hidden="true" />
            {t('directions.follow')}
          </Button>
        )}
        <ButtonLink to={stationChargePath(target.id)} size="sm">
          <BoltIcon aria-hidden="true" />
          {t('directions.chargeNow')}
        </ButtonLink>
        {external && (
          <ButtonLink href={external} size="sm" variant="outline">
            <DirectionsIcon aria-hidden="true" />
            {t('directions.openApp')}
          </ButtonLink>
        )}
      </div>
    </section>
  )
}
