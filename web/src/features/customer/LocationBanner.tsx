import { useTranslation } from './i18n'
import { Button } from '../../components/Button'
import type { GeoState } from './useGeolocation'

/**
 * Tells the person why the map is not centred on them, without blocking
 * anything: search by name or address works the same. Shown while the browser
 * is asking, and when location was refused, unavailable or too slow.
 */
export function LocationBanner({ state, onRetry, retrying }: { state: GeoState; onRetry: () => void; retrying: boolean }) {
  const { t } = useTranslation()
  if (state === 'granted' || state === 'idle') return null
  const message = state === 'prompt' ? t('geo.prompt') : t(`geo.${state}`)
  return (
    <div role="status" className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 rounded-xl border border-warning-600/30 bg-warning-50 px-3 py-2 text-xs text-warning-800 sm:text-sm">
      <p className="min-w-0 flex-[1_1_14rem]">{message}</p>
      {state !== 'prompt' && (
        <Button variant="outline" size="sm" onClick={onRetry} busy={retrying}>
          {t('geo.retry')}
        </Button>
      )}
    </div>
  )
}
