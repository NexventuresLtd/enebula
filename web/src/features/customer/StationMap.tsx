import 'leaflet/dist/leaflet.css'
import 'react-leaflet-cluster/dist/assets/MarkerCluster.css'
import './map.css'
import './leafletIcons'
import { memo, useEffect, useMemo } from 'react'
import L from 'leaflet'
import { AttributionControl, MapContainer, Marker, TileLayer, ZoomControl, useMap } from 'react-leaflet'
import MarkerClusterGroup from 'react-leaflet-cluster'
import { useTranslation } from './i18n'
import { useReducedMotion } from '../../lib/useReducedMotion'
import { mapTestAttributes } from './mapTestAttributes'
import { clusterIcon, markerIcon, userIcon } from './markerIcons'
import { stationState } from './stationFormat'
import type { Coords, StationDto } from './stationTypes'

/** OpenStreetMap standard tiles. Their usage policy requires this visible attribution. */
const TILE_URL = 'https://tile.openstreetmap.org/{z}/{x}/{y}.png'
const ATTRIBUTION =
  '&copy; <a href="https://www.openstreetmap.org/copyright" target="_blank" rel="noopener noreferrer">OpenStreetMap</a> contributors'

/** Leaflet's credit, with its tooltip in the person's language (the name itself is a name). */
const escapeAttr = (v: string) => v.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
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
}

/**
 * Keeps the map's view in step with the page: location, search results and
 * selection. Moves are instant (no decorative animation).
 */
function ViewportController({ center, stations, selectedId, fitToken, hasUser }: { center: Coords; stations: StationDto[]; selectedId: string | null; fitToken: string; hasUser: boolean }) {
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

  useEffect(() => {
    const s = stations.find((x) => x.id === selectedId)
    if (!s) return
    map.setView([s.lat, s.lng], Math.max(map.getZoom(), 14), { animate: false })
    // The view follows the selection, not later refreshes of the list.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [map, selectedId])

  return null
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
 * The Leaflet map: OpenStreetMap tiles with attribution, one status-coloured
 * pin per station (clustered when crowded), the person's own position. The
 * markers are not keyboard stops: the station list is the accessible
 * equivalent of the map and has every station and action.
 */
export default function StationMap({ stations, center, user, selectedId, onSelect, fitToken }: StationMapProps) {
  const { t, i18n } = useTranslation()
  const reduceMotion = useReducedMotion()
  const lng = i18n.resolvedLanguage ?? i18n.language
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
        <TileLayer url={TILE_URL} attribution={ATTRIBUTION} maxZoom={19} />
        <ZoomControl position="topleft" zoomInTitle={t('map.zoomIn')} zoomOutTitle={t('map.zoomOut')} />
        <AttributionControl position="bottomright" prefix={leafletCredit(t('map.leafletTitle'))} />
        <MarkerClusterGroup chunkedLoading showCoverageOnHover={false} maxClusterRadius={50} animate={!reduceMotion} iconCreateFunction={createClusterIcon}>
          {stations.map((s) => (
            <StationMarker key={s.id} station={s} selected={s.id === selectedId} onSelect={onSelect} />
          ))}
        </MarkerClusterGroup>
        {user && <UserMarker at={user} title={t('map.myLocation')} />}
        <ViewportController center={center} stations={stations} selectedId={selectedId} fitToken={fitToken} hasUser={!!user} />
      </MapContainer>
    </div>
  )
}
