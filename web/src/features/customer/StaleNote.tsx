import { formatClock } from './stationFormat'
import { useTranslation } from './i18n'

/**
 * Shown when a refresh failed but there is still data on screen: the last known
 * status stays, and this says so and when it was updated. The live region is
 * always present so a screen reader hears the note when it appears. Non-blocking.
 */
export function StaleNote({ updatedAt }: { updatedAt: number | null }) {
  const { t, i18n } = useTranslation()
  return (
    <div aria-live="polite">
      {updatedAt !== null && (
        <p className="rounded-xl border border-warning-600/30 bg-warning-50 px-3 py-2 text-xs text-warning-800 sm:text-sm">
          {t('station.staleNote', { time: formatClock(updatedAt, i18n.resolvedLanguage ?? i18n.language) })}
        </p>
      )}
    </div>
  )
}
