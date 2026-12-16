import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useNavigate, useSearchParams } from 'react-router'
import { useTranslation } from './i18n'
import { Button } from '../../components/Button'
import { MapIcon } from '../../components/icons'
import { inputClass } from '../../components/Field'
import { cn } from '../../lib/cn'
import { defaultCenter } from './defaultCenter'
import { FilterSheet } from './FilterSheet'
import { distanceM, useFollowPosition } from './followRoute'
import { FilterIcon, ListIcon, LocateIcon, SearchIcon } from './icons'
import { LocationBanner } from './LocationBanner'
import { MapSlot } from './MapSlot'
import { stationChargePath } from './paths'
import { RoutePanel } from './RoutePanel'
import { StaleNote } from './StaleNote'
import { StationCard } from './StationCard'
import { StationList } from './StationList'
import {
  DEFAULT_FILTERS,
  MAX_QUERY_LENGTH,
  activeFilterCount,
  filtersToSearchParams,
  parseFilters,
  type Filters,
} from './stationFilters'
import { useGeolocation } from './useGeolocation'
import { useLocationReady } from './useLocationReady'
import { useSearchField } from './useSearchField'
import { parseRouteTarget, useRoute } from './useRoute'
import { useStations } from './useStations'
import type { Coords } from './stationTypes'

/** The map (Leaflet) is its own chunk, fetched when the screen opens. */
const loadStationMap = () => import('./StationMap')

type View = 'map' | 'list'

/**
 * The customer app's home: stations on a map with a list beside it (a side
 * panel on a wide screen; a Map/List toggle and a bottom panel on a phone),
 * search by name or address, and filters in a bottom sheet. Filters live in the
 * URL so a link can be shared; the person's location never does.
 */
export default function MapPage() {
  const { t } = useTranslation()
  const [searchParams, setSearchParams] = useSearchParams()
  const navigate = useNavigate()
  const filters = useMemo(() => parseFilters(searchParams), [searchParams])

  const geo = useGeolocation()
  const coords = geo.state === 'granted' ? geo.coords : undefined // sent to the API only when granted
  const list = useStations(filters, coords, useLocationReady(geo.state))
  const fallbackCenter = useMemo(() => defaultCenter(), [])

  // In-app directions: the Directions button navigates here with the station to draw a route to. The route
  // belongs to that navigation (its location key), so closing it is remembering which key was closed.
  const location = useLocation()
  const [closedKey, setClosedKey] = useState<string | null>(null)
  const routeTarget = closedKey === location.key ? null : parseRouteTarget(location.state)
  // While a route is open the position is watched, so the dot, the distance left and the line follow the drive.
  const live = useFollowPosition(!!routeTarget && geo.state === 'granted')
  const position = live ?? coords
  const routeResult = useRoute(routeTarget, position, geo.state, geo.refresh)
  const refreshPosition = geo.refresh
  const closeRoute = useCallback(() => {
    setClosedKey(location.key)
    refreshPosition()
  }, [location.key, refreshPosition])

  // The camera follows once the person has set off (or asked for it), until they drag the map away.
  const [camera, setCamera] = useState<{ key: string; mode: 'auto' | 'on' | 'off'; origin?: Coords }>({ key: '', mode: 'auto' })
  if (routeTarget && (camera.key !== location.key || (!camera.origin && position))) setCamera({ key: location.key, mode: 'auto', origin: position })
  const driving = !!live && !!camera.origin && distanceM(camera.origin, live) > 30
  const following = !!routeTarget && !!live && (camera.mode === 'on' || (camera.mode === 'auto' && driving))
  const stopFollowing = useCallback(() => setCamera((c) => ({ ...c, mode: 'off' })), [])

  const [view, setView] = useState<View>('map')
  const [sheetOpen, setSheetOpen] = useState(false)
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const listRef = useRef<HTMLElement>(null)

  const applyFilters = useCallback((next: Filters) => setSearchParams(filtersToSearchParams(next), { replace: true }), [setSearchParams])
  const commitQuery = useCallback(
    (q: string) => setSearchParams((prev) => filtersToSearchParams({ ...parseFilters(prev), q }), { replace: true }),
    [setSearchParams],
  )
  const [text, setText] = useSearchField(filters.q, commitQuery)

  const clearAll = useCallback(() => {
    setText('')
    applyFilters(DEFAULT_FILTERS)
    setSheetOpen(false)
  }, [setText, applyFilters])

  // R107: a tap on a pin goes straight to the charge flow for that station (Details is its own button).
  const openCharge = useCallback((id: string) => navigate(stationChargePath(id)), [navigate])

  const showOnMap = useCallback((id: string) => {
    setSelectedId(id)
    setView('map')
  }, [])

  // A marker chosen on the map brings its card into view in the side list.
  useEffect(() => {
    if (!selectedId) return
    const card = Array.from(listRef.current?.querySelectorAll<HTMLElement>('[data-station-id]') ?? []).find((el) => el.dataset.stationId === selectedId)
    card?.scrollIntoView?.({ block: 'nearest' })
  }, [selectedId])

  const selected = list.stations.find((s) => s.id === selectedId) ?? null
  const hasFilters = activeFilterCount(filters) > 0 || filters.q !== ''
  const filterCount = activeFilterCount(filters)
  const fitToken = filters.q && !list.isPlaceholder ? `${filters.q}|${list.stations.map((s) => s.id).join(',')}` : ''

  // A route is drawn on the map, so the map is what a phone shows while one is open.
  const shownView: View = routeTarget ? 'map' : view

  const toggle = (v: View, label: string, Icon: typeof MapIcon) => (
    <button
      type="button"
      aria-pressed={shownView === v}
      onClick={() => {
        setView(v)
        if (v === 'list') closeRoute()
      }}
      className={cn(
        'inline-flex min-h-11 items-center gap-1.5 rounded-full px-3.5 text-sm font-semibold transition-colors duration-200',
        shownView === v ? 'bg-navy-900 text-white' : 'text-slate-700 hover:bg-white',
        'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-brand-700',
      )}
    >
      <Icon className="size-5" />
      {label}
    </button>
  )

  return (
    <div className="grid min-h-0 flex-1 grid-rows-[auto_minmax(0,1fr)] gap-3 md:grid-cols-[25rem_minmax(0,1fr)] md:gap-x-4">
      <h1 className="sr-only">{t('pages.map')}</h1>

      {/* Search, filters and where-am-I */}
      <div className="space-y-2 glass-card rounded-tile p-4 md:col-start-1 md:row-start-1">
        <div className="flex gap-2">
          <div className="relative min-w-0 flex-1">
            <label htmlFor="station-search" className="sr-only">
              {t('map.searchLabel')}
            </label>
            <SearchIcon className="pointer-events-none absolute top-1/2 left-3 size-5 -translate-y-1/2 text-slate-500" />
            <input
              id="station-search"
              type="search"
              value={text}
              maxLength={MAX_QUERY_LENGTH}
              onChange={(e) => setText(e.target.value)}
              placeholder={t('map.searchPlaceholder')}
              autoComplete="off"
              className={cn(inputClass, 'rounded-full border-transparent bg-canvas pl-10')}
            />
          </div>
          <Button variant="outline" onClick={() => setSheetOpen(true)} aria-haspopup="dialog">
            <FilterIcon className="size-5" />
            {/* On a phone the icon (with the number of filters on) leaves the room to the search box. */}
            <span className="max-sm:sr-only">{filterCount > 0 ? t('map.filtersCount', { count: filterCount }) : t('map.filters')}</span>
            {filterCount > 0 && (
              <span aria-hidden="true" className="tabular sm:hidden">
                {filterCount}
              </span>
            )}
          </Button>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2">
          <p role="status" className="tabular min-h-5 text-sm text-slate-600">
            {!list.isPending && (
              <>
                {t('map.resultCount', { count: list.total })} · {coords ? t('map.nearestFirst') : t('map.byName')}
              </>
            )}
          </p>
          <div className="flex items-center gap-2">
            {/* With a position, refresh it here; without one the banner below explains why and offers the retry. */}
            {geo.state === 'granted' && (
              <Button variant="outline" size="sm" onClick={geo.refresh} busy={geo.refreshing}>
                <LocateIcon className="size-5" />
                <span className="max-sm:sr-only">{t('map.myLocation')}</span>
              </Button>
            )}
            <div role="group" aria-label={t('map.view')} className="inline-flex gap-1 rounded-full bg-canvas p-1 md:hidden">
              {toggle('map', t('map.viewMap'), MapIcon)}
              {toggle('list', t('map.viewList'), ListIcon)}
            </div>
          </div>
        </div>

        <LocationBanner state={geo.state} onRetry={geo.refresh} retrying={geo.refreshing} />
        <StaleNote updatedAt={list.isRefreshError ? list.dataUpdatedAt : null} />
      </div>

      {/* The list: the side panel on a wide screen, a full view on a phone. */}
      <section
        ref={listRef}
        aria-label={t('map.panel')}
        className={cn('min-h-0 overflow-y-auto rounded-tile md:col-start-1 md:row-start-2 md:block', shownView === 'list' ? 'block' : 'hidden')}
      >
        <StationList
          stations={list.stations}
          total={list.total}
          isPending={list.isPending}
          isError={list.isError}
          error={list.error}
          hasNextPage={list.hasNextPage}
          isFetchingNextPage={list.isFetchingNextPage}
          selectedId={selectedId}
          hasFilters={hasFilters}
          onRetry={list.refetch}
          onLoadMore={list.fetchNextPage}
          onClearAll={clearAll}
          onShowOnMap={showOnMap}
        />
      </section>

      {/* The map, with the selected station's card under it on a phone. */}
      <section className={cn('glass-card relative isolate min-h-0 flex-col overflow-hidden rounded-tile md:col-start-2 md:row-span-2 md:row-start-1 md:flex', shownView === 'map' ? 'flex' : 'hidden')}>
        <div className="relative min-h-0 flex-1 bg-slate-100">
          <MapSlot
            load={loadStationMap}
            stations={list.stations}
            center={coords ?? fallbackCenter}
            user={position}
            selectedId={selectedId}
            onSelect={openCharge}
            fitToken={fitToken}
            route={routeResult.route && routeTarget ? routeResult.route : null}
            routeKey={routeTarget?.id}
            follow={following ? live : undefined}
            onDrag={stopFollowing}
          />
          {routeTarget && (
            <div className="pointer-events-none absolute inset-x-3 bottom-10 z-[1100]">
              <RoutePanel
                target={routeTarget}
                result={routeResult}
                position={position}
                onFollow={live && !following ? () => setCamera((c) => ({ ...c, mode: 'on' })) : undefined}
                onClose={closeRoute}
              />
            </div>
          )}
        </div>
        <div className="max-h-[45%] shrink-0 overflow-y-auto border-t border-slate-200/70 p-3 md:hidden">
          {selected ? (
            <div aria-label={t('map.selectedStation')} role="group">
              <StationCard station={selected} variant="compact" selected headingLevel={2} />
            </div>
          ) : list.isPending ? (
            <p role="status" className="text-sm text-slate-600">
              {t('map.loadingStations')}
            </p>
          ) : list.isError && list.stations.length === 0 ? (
            <div role="alert" className="flex items-center justify-between gap-3">
              <p className="text-sm font-semibold text-danger-700">{t('map.loadFailed')}</p>
              <Button variant="outline" size="sm" onClick={list.refetch}>
                {t('common.tryAgain')}
              </Button>
            </div>
          ) : list.stations.length === 0 ? (
            <div className="flex items-center justify-between gap-3">
              <p className="text-sm font-semibold text-slate-800">{t('map.emptyTitle')}</p>
              {hasFilters && (
                <Button variant="outline" size="sm" onClick={clearAll}>
                  {t('filters.clearAll')}
                </Button>
              )}
            </div>
          ) : (
            <p className="text-sm text-slate-600">{t('map.tapAPin')}</p>
          )}
        </div>
      </section>

      <FilterSheet
        open={sheetOpen}
        filters={filters}
        hasLocation={coords !== undefined}
        onApply={applyFilters}
        onClearAll={clearAll}
        onClose={() => setSheetOpen(false)}
      />
    </div>
  )
}
