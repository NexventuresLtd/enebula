import { keepPreviousData, useInfiniteQuery } from '@tanstack/react-query'
import { api } from '../../lib/api'
import { PAGE_SIZE, roundCoords, stationsQuery, type Filters } from './stationFilters'
import { normalizeStation } from './stationFormat'
import type { Coords, StationDto } from './stationTypes'

/** The list is refreshed this often (WebSocket updates only reach the detail page). */
export const POLL_MS = 30_000

interface Page {
  stations: StationDto[]
  total: number
}

/**
 * GET /stations as an infinite list ("load more" via limit/offset, `total`
 * from meta). `coords` is passed only while the browser has granted location;
 * without it no lat/lng/radius is sent and the API sorts by name.
 */
export function useStations(filters: Filters, coords: Coords | undefined, enabled = true) {
  const at = coords ? roundCoords(coords) : undefined
  const query = useInfiniteQuery({
    queryKey: ['stations', filters, at ?? null],
    enabled,
    initialPageParam: 0,
    queryFn: async ({ pageParam, signal }): Promise<Page> => {
      const page = await api.getPage<StationDto[]>(`/stations?${stationsQuery(filters, at, { limit: PAGE_SIZE, offset: pageParam })}`, { signal })
      const list = Array.isArray(page.data) ? page.data : []
      const total = typeof page.meta?.total === 'number' ? page.meta.total : list.length
      return { stations: list.map(normalizeStation), total }
    },
    getNextPageParam: (last, all) => {
      const loaded = all.reduce((n, p) => n + p.stations.length, 0)
      return last.stations.length > 0 && loaded < last.total ? loaded : undefined
    },
    placeholderData: keepPreviousData,
    refetchInterval: POLL_MS,
  })

  const pages = query.data?.pages ?? []
  // A station can move between pages while the list changes; show each once.
  const byId = new Map<string, StationDto>()
  for (const page of pages) for (const s of page.stations) if (!byId.has(s.id)) byId.set(s.id, s)
  const stations = [...byId.values()]
  const total = pages.length > 0 ? pages[pages.length - 1]!.total : 0

  return {
    stations,
    total,
    isPending: query.isPending,
    isError: query.isError,
    error: query.error,
    isFetching: query.isFetching,
    isPlaceholder: query.isPlaceholderData,
    /** A refresh failed while an earlier list is still on screen (not a failed "load more"). */
    isRefreshError: query.isRefetchError && !query.isFetchNextPageError,
    dataUpdatedAt: query.dataUpdatedAt,
    hasNextPage: query.hasNextPage,
    isFetchingNextPage: query.isFetchingNextPage,
    fetchNextPage: () => void query.fetchNextPage(),
    refetch: () => void query.refetch(),
  }
}
