import { Component, lazy, Suspense, useState, type ComponentType, type ReactNode } from 'react'
import { ErrorState } from '../../components/ErrorState'
import { useTranslation } from './i18n'
import type { StationMapProps } from './StationMap'

type MapModule = { default: ComponentType<StationMapProps> }

export interface MapSlotProps extends StationMapProps {
  /** Imports the map chunk (a function so a retry can import it again). */
  load: () => Promise<MapModule>
}

function MapFailed({ onRetry }: { onRetry: () => void }) {
  const { t } = useTranslation()
  return (
    <div className="absolute inset-0 flex items-center justify-center bg-slate-100 p-4">
      <div className="w-full max-w-sm">
        <ErrorState title={t('map.mapFailed')} message={t('map.mapFailedHint')} onRetry={onRetry} />
      </div>
    </div>
  )
}

/** Catches a failed chunk load or a crash inside the map, so the rest of the page keeps working. */
class MapBoundary extends Component<{ onRetry: () => void; children: ReactNode }, { failed: boolean }> {
  state = { failed: false }
  static getDerivedStateFromError() {
    return { failed: true }
  }
  render() {
    return this.state.failed ? <MapFailed onRetry={this.props.onRetry} /> : this.props.children
  }
}

function MapLoading() {
  const { t } = useTranslation()
  return (
    <div role="status" aria-busy="true" className="absolute inset-0 animate-pulse bg-slate-200">
      <span className="sr-only">{t('map.loadingMap')}</span>
    </div>
  )
}

/**
 * The map, loaded on demand. While the chunk loads there is a placeholder; if
 * it cannot load (offline, a stale deploy) or the map crashes, a message with
 * Try again replaces it and the station list beside it stays usable.
 *
 * React.lazy remembers a failed import for good, so each attempt gets a new
 * lazy component (held in state, so re-renders keep the same one).
 */
export function MapSlot({ load, ...mapProps }: MapSlotProps) {
  const [attempt, setAttempt] = useState(() => ({ n: 0, View: lazy(load) }))
  const { View } = attempt
  return (
    <MapBoundary key={attempt.n} onRetry={() => setAttempt((a) => ({ n: a.n + 1, View: lazy(load) }))}>
      <Suspense fallback={<MapLoading />}>
        <View {...mapProps} />
      </Suspense>
    </MapBoundary>
  )
}
