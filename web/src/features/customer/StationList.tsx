import { useTranslation } from './i18n'
import { Button } from '../../components/Button'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { Skeleton } from '../../components/Skeleton'
import { errorMessage } from '../../lib/errors'
import { StationCard } from './StationCard'
import type { StationDto } from './stationTypes'

export interface StationListProps {
  stations: StationDto[]
  total: number
  isPending: boolean
  isError: boolean
  error: unknown
  hasNextPage: boolean
  isFetchingNextPage: boolean
  selectedId: string | null
  /** Search or filters are on: the empty state offers "Clear all". */
  hasFilters: boolean
  onRetry: () => void
  onLoadMore: () => void
  onClearAll: () => void
  onShowOnMap: (id: string) => void
}

/** A placeholder in the shape of a station card. */
function CardSkeleton() {
  return (
    <div className="space-y-3 rounded-xl border border-slate-200 bg-white p-4">
      <Skeleton className="h-5 w-2/3" />
      <Skeleton className="h-4 w-1/2" />
      <Skeleton className="h-4 w-full" />
      <Skeleton className="h-4 w-3/4" />
    </div>
  )
}

/**
 * The stations as cards, in the three states the checklist asks for:
 * skeletons while loading, an error with Retry, and an empty state; plus
 * "Load more" with the count of what is shown.
 */
export function StationList(p: StationListProps) {
  const { t } = useTranslation()

  if (p.isPending) {
    return (
      <div role="status" aria-busy="true" className="space-y-3">
        <span className="sr-only">{t('map.loadingStations')}</span>
        <CardSkeleton />
        <CardSkeleton />
        <CardSkeleton />
      </div>
    )
  }
  if (p.isError && p.stations.length === 0) {
    return <ErrorState title={t('map.loadFailed')} message={errorMessage(t, p.error)} onRetry={p.onRetry} />
  }
  if (p.stations.length === 0) {
    return (
      <EmptyState
        title={t('map.emptyTitle')}
        description={t('map.emptyHint')}
        action={
          p.hasFilters ? (
            <Button variant="outline" onClick={p.onClearAll}>
              {t('filters.clearAll')}
            </Button>
          ) : undefined
        }
      />
    )
  }
  return (
    <div>
      <ul aria-label={t('map.panel')} className="space-y-3">
        {p.stations.map((s) => (
          <li key={s.id}>
            <StationCard station={s} headingLevel={2} selected={s.id === p.selectedId} onShowOnMap={p.onShowOnMap} />
          </li>
        ))}
      </ul>
      {p.hasNextPage && (
        <div className="mt-4 text-center">
          <p className="tabular mb-2 text-sm text-slate-600">{t('map.showing', { shown: p.stations.length, total: p.total })}</p>
          <Button variant="outline" block busy={p.isFetchingNextPage} onClick={p.onLoadMore}>
            {p.isFetchingNextPage ? t('common.loading') : t('map.loadMore')}
          </Button>
        </div>
      )}
    </div>
  )
}
