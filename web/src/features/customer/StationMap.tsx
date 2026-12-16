import 'leaflet/dist/leaflet.css'
import 'react-leaflet-cluster/dist/assets/MarkerCluster.css'
import './map.css'
import './leafletIcons'
import { Fragment, memo, useEffect, useMemo, useRef, useState } from 'react'
import type { TFunction } from 'i18next'
import L from 'leaflet'
import { AttributionControl, MapContainer, Marker, Polyline, TileLayer, ZoomControl, useMap } from 'react-leaflet'
import MarkerClusterGroup from 'react-leaflet-cluster'
import { Button } from '../../components/Button'
import { PoweredBy } from '../../components/PoweredBy'
import { useTranslation } from './i18n'
import { useReducedMotion } from '../../lib/useReducedMotion'
import { MapLayerSwitch } from './MapLayerSwitch'
import { SatelliteLabels } from './SatelliteLabels'
import { OSM_TILE_URL, TILE_ERROR_LIMIT, nextTileErrors, configuredSatelliteAttribution, readLayer, satelliteTileUrl, saveLayer, type MapLayer } from './mapLayers'
import { mapTestAttributes } from './mapTestAttributes'
import { clusterIcon, markerIcon, userIcon } from './markerIcons'
import { stationState } from './stationFormat'
import type { Route } from './routing'
import type { Coords, StationDto } from './stationTypes'

const escapeText = (v: string) => v.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
const escapeAttr = (v: string) => escapeText(v).replace(/"/g, '&quot;')

/** OpenStreetMap standard tiles. Their usage policy requires this visible attribution. */
const OSM_CREDIT = '&copy; <a href="https://www.openstreetmap.org/copyright" target="_blank" rel="noopener noreferrer">OpenStreetMap</a> contributors'

const ESRI_LINK = '<a href="https://www.esri.com" target="_blank" rel="noopener noreferrer">Esri</a>'

/** The satellite credit: the configured plain text, or the translated provider credit with a link to Esri. */
function satelliteCredit(t: TFunction): string {
  const configured = configuredSatelliteAttribution()
  return configured ? escapeText(configured) : t('map.satelliteCredit', { esri: ESRI_LINK })
}

/** Leaflet's credit, with its tooltip in the person's language (the name itself is a name). */
const leafletCredit = (title: string) => `<a href="https://leafletjs.com" title="${escapeAttr(title)}" target="_blank" rel="noopener noreferrer">Leaflet</a>`

const ZOOM_NEAR = 13 // around the person
const ZOOM_AREA = 12 // around the default centre

export interface StationMapProps {
  stations: StationDto[]
  /** Where the map is centred: the person's position when granted, else the default centre. */
  center: Coords
  /** The person's position, only while location is granted. */
  user?: Coords
  selectedId: string | null
  /** Must be stable (a state setter, or memoised): it sits in every pin's click handler. */
  onSelect: (id: string) => void
  /** Changes when the view should fit the results (a name or address search); '' never fits. */
  fitToken: string
  /** A route to draw (the in-app directions); the view fits it when it arrives. */
  route?: Route | null
  /** Which station the route leads to: the view fits a new one, not a redraw of the same one. */
  routeKey?: string
  /** While driving: the position the view stays on. */
  follow?: Coords
  /** The person moved the map by hand. Must be stable. */
  onDrag?: () => void
}

/**
 * Keeps the map's view in step with the page: location, search results and
 * selection. Moves are instant (no decorative animation).
 */
function ViewportController({ center, stations, selectedId, fitToken, hasUser, route, routeKey, follow, onDrag }: { center: Coords; stations: StationDto[]; selectedId: string | null; fitToken: string; hasUser: boolean; route?: Route | null; routeKey?: string; follow?: Coords; onDrag?: () => void }) {
  const map = useMap()

  // The map sits in a pane that is hidden on the phone's List view and resized by the bottom panel:
  // tell Leaflet whenever its box changes, or it keeps drawing at the old size.
  useEffect(() => {
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(() => map.invalidateSize())
    observer.observe(map.getContainer())
    return () => observer.disconnect()
  }, [map])

  useEffect(() => {
    map.setView([center.lat, center.lng], hasUser ? ZOOM_NEAR : ZOOM_AREA, { animate: false })
  }, [map, center.lat, center.lng, hasUser])

  useEffect(() => {
    if (!fitToken || stations.length === 0) return
    const bounds = L.latLngBounds(stations.map((s) => [s.lat, s.lng] as [number, number]))
    map.fitBounds(bounds, { padding: [48, 48], maxZoom: 16, animate: false })
    // Only a new search refits; a refresh of the same results must not move the view.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [map, fitToken])

  // A new route brings the whole way into view; a redraw on the way leaves the camera where it is.
  const fitted = useRef<string | null>(null)
  useEffect(() => {
    if (!route) {
      fitted.current = null
      return
    }
    if (fitted.current === (routeKey ?? '')) return
    fitted.current = routeKey ?? ''
    map.fitBounds(L.latLngBounds(route.points), { padding: [56, 56], maxZoom: 17, animate: false })
  }, [map, route, routeKey])

  // Following: zoom in once, then keep the person in the middle at whatever zoom they choose.
  const wasFollowing = useRef(false)
  useEffect(() => {
    if (!follow) {
      wasFollowing.current = false
      return
    }
    if (wasFollowing.current) map.panTo([follow.lat, follow.lng])
    else map.setView([follow.lat, follow.lng], Math.max(map.getZoom(), 17), { animate: false })
    wasFollowing.current = true
  }, [map, follow])

  useEffect(() => {
    if (!onDrag) return
    map.on('dragstart', onDrag)
    return () => void map.off('dragstart', onDrag)
  }, [map, onDrag])

  useEffect(() => {
    const s = stations.find((x) => x.id === selectedId)
    if (!s) return
    map.setView([s.lat, s.lng], Math.max(map.getZoom(), 14), { animate: false })
    // The view follows the selection, not later refreshes of the list.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [map, selectedId])

  return null
}

/** What the pin colours mean, so the difference can be read at a glance (each pin also carries a glyph). */
function MapLegend() {
  const { t } = useTranslation()
  const rows = [
    ['bg-brand-600', t('map.legend.available')],
    ['bg-warning-500', t('map.legend.inUse')],
    ['bg-danger-600', t('map.legend.faulted')],
    ['bg-slate-500', t('map.legend.offline')],
  ] as const
  return (
    <ul aria-label={t('map.legend.title')} className="glass-card absolute top-28 left-3 z-[1100] space-y-1 rounded-xl px-2.5 py-2 text-xs font-medium text-slate-800 shadow-md">
      {rows.map(([dot, label]) => (
        <li key={label} className="flex items-center gap-2">
          <span aria-hidden="true" className={`size-3 shrink-0 rounded-full ring-2 ring-white ${dot}`} />
          {label}
        </li>
      ))}
    </ul>
  )
}

const createClusterIcon = (cluster: L.MarkerCluster) => clusterIcon(cluster.getChildCount())

/**
 * One station's pin. Memoised, with a position array that only changes when
 * the station really moves: react-leaflet compares `position` by reference and
 * a changed one moves the marker, which in a cluster group removes and re-adds
 * it and collapses a spiderfied (opened) cluster. So re-renders caused by
 * typing, selecting or a refresh with unchanged data leave the pins alone.
 */
const StationMarker = memo(function StationMarker({ station, selected, onSelect }: { station: StationDto; selected: boolean; onSelect: (id: string) => void }) {
  const position = useMemo<[number, number]>(() => [station.lat, station.lng], [station.lat, station.lng])
  const eventHandlers = useMemo(() => ({ click: () => onSelect(station.id) }), [onSelect, station.id])
  return (
    <Marker
      position={position}
      icon={markerIcon(stationState(station), selected)}
      title={station.name}
      keyboard={false}
      zIndexOffset={selected ? 1000 : 0}
      eventHandlers={eventHandlers}
    />
  )
})

/** The person's own position; the array is stable between renders for the same fix. */
function UserMarker({ at, title }: { at: Coords; title: string }) {
  const position = useMemo<[number, number]>(() => [at.lat, at.lng], [at.lat, at.lng])
  return <Marker position={position} icon={userIcon} interactive={false} keyboard={false} title={title} />
}

/**
 * The Leaflet map: the base layer's tiles (OpenStreetMap or satellite) with attribution, one status-coloured
 * pin per station (clustered when crowded), the person's own position. The
 * markers are not keyboard stops: the station list is the accessible
 * equivalent of the map and has every station and action.
 */
export default function StationMap({ stations, center, user, selectedId, onSelect, fitToken, route, routeKey, follow, onDrag }: StationMapProps) {
  const { t, i18n } = useTranslation()
  const reduceMotion = useReducedMotion()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const [layer, setLayer] = useState<MapLayer>(readLayer)
  // Resolved once: the build-time settings do not change while the map is open.
  const satelliteUrl = useMemo(() => satelliteTileUrl(), [])
  const credit = useMemo(() => satelliteCredit(t), [t])

  // Tile failures on the active layer. The count belongs to one layer session: choosing a layer starts it again.
  const [tileErrors, setTileErrors] = useState(0)
  const tileEvents = useMemo(
    () => ({ tileerror: () => setTileErrors((n) => nextTileErrors(n, 'error')), tileload: () => setTileErrors((n) => nextTileErrors(n, 'load')) }),
    [],
  )
  const mapRadio = useRef<HTMLInputElement>(null)
  const chooseLayer = (next: MapLayer) => {
    setLayer(next)
    setTileErrors(0)
    saveLayer(next)
  }
  return (
    <div role="region" aria-label={t('map.region')} {...mapTestAttributes(center)} className="ebc-map absolute inset-0 isolate">
      {/* Leaflet reads its options (control titles, credit) once, when it is created: a new language starts a new map. */}
      <MapContainer
        key={lng}
        center={[center.lat, center.lng]}
        zoom={user ? ZOOM_NEAR : ZOOM_AREA}
        scrollWheelZoom
        zoomControl={false}
        attributionControl={false}
        zoomAnimation={!reduceMotion}
        fadeAnimation={!reduceMotion}
        markerZoomAnimation={!reduceMotion}
        className="size-full"
      >
        <ZoomControl position="topleft" zoomInTitle={t('map.zoomIn')} zoomOutTitle={t('map.zoomOut')} />
        {/* The attribution control must exist before the base layer: it only follows (and later removes) the credit of layers added after it. */}
        <AttributionControl position="bottomright" prefix={leafletCredit(t('map.leafletTitle'))} />
        {/* One base layer at a time, keyed so its credit replaces the other's in the attribution control. */}
        {layer === 'satellite' ? (
          <Fragment key="satellite">
            <TileLayer url={satelliteUrl} attribution={credit} maxZoom={19} maxNativeZoom={18} eventHandlers={tileEvents} />
            <SatelliteLabels />
          </Fragment>
        ) : (
          <TileLayer key="map" url={OSM_TILE_URL} attribution={OSM_CREDIT} maxZoom={19} eventHandlers={tileEvents} />
        )}
        <MarkerClusterGroup chunkedLoading showCoverageOnHover={false} maxClusterRadius={50} animate={!reduceMotion} iconCreateFunction={createClusterIcon}>
          {stations.map((s) => (
            <StationMarker key={s.id} station={s} selected={s.id === selectedId} onSelect={onSelect} />
          ))}
        </MarkerClusterGroup>
        {route && (
          <>
            {/* A white casing under the line, so it reads on the busy streets of the base map and on satellite imagery. */}
            <Polyline positions={route.points} interactive={false} pathOptions={{ color: '#ffffff', weight: 10, opacity: 0.95, lineCap: 'round', lineJoin: 'round' }} />
            <Polyline positions={route.points} interactive={false} pathOptions={{ color: '#1d4ed8', weight: 6, opacity: 0.95, lineCap: 'round', lineJoin: 'round' }} />
          </>
        )}
        {user && <UserMarker at={user} title={t('map.myLocation')} />}
        <ViewportController center={center} stations={stations} selectedId={selectedId} fitToken={fitToken} hasUser={!!user} route={route} routeKey={routeKey} follow={follow} onDrag={onDrag} />
      </MapContainer>
      <MapLegend />
      <PoweredBy className="pointer-events-auto absolute bottom-1.5 left-2 z-[1100] rounded-full bg-white/85 px-2 py-0.5 shadow-xs" />
      {/* Above Leaflet's controls (z-index up to 1000), on the side away from the zoom buttons. */}
      <MapLayerSwitch radioRef={{ map: mapRadio }} value={layer} onChange={chooseLayer} className="absolute top-3 right-3 z-[1100]" />
      {/* Told, not forced: after a few failed tiles a polite notice offers the standard map; nothing switches by itself. */}
      <div role="status" aria-live="polite" className="pointer-events-none absolute inset-x-3 bottom-16 z-[1100]">
        {tileErrors >= TILE_ERROR_LIMIT && (
          <div className="pointer-events-auto flex flex-wrap items-center justify-between gap-x-3 gap-y-2 rounded-xl border border-warning-600/30 bg-warning-50 px-3 py-2 text-sm text-warning-800 shadow-md">
            <p className="min-w-0 flex-[1_1_12rem]">{t(layer === 'satellite' ? 'map.tilesFailedSatellite' : 'map.tilesFailedMap')}</p>
            {layer === 'satellite' && (
              <Button variant="outline" className="text-sm" onClick={() => {
                  // The button disappears with the notice: hand focus to the Map radio first.
                  mapRadio.current?.focus()
                  chooseLayer('map')
                }}
              >
                {t('map.useStandardMap')}
              </Button>
            )}
          </div>
        )}
      </div>
    </div>
  )
}
