import 'leaflet/dist/leaflet.css'
import 'react-leaflet-cluster/dist/assets/MarkerCluster.css'
import './leafletIcons'
import { useEffect } from 'react'
import L from 'leaflet'
import { MapContainer, Marker, TileLayer, useMap } from 'react-leaflet'
import MarkerClusterGroup from 'react-leaflet-cluster'
import { useTranslation } from './i18n'
import { useReducedMotion } from '../../lib/useReducedMotion'
import { clusterIcon, markerIcon, userIcon } from './markerIcons'
import { stationState } from './stationFormat'
import type { Coords, StationDto } from './stationTypes'

/** OpenStreetMap standard tiles. Their usage policy requires this visible attribution. */
const TILE_URL = 'https://tile.openstreetmap.org/{z}/{x}/{y}.png'
const ATTRIBUTION = '&copy; <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a> contributors'

const ZOOM_NEAR = 13 // around the person
const ZOOM_AREA = 12 // around the default centre

export interface StationMapProps {
  stations: StationDto[]
  /** Where the map is centred: the person's position when granted, else the default centre. */
  center: Coords
  /** The person's position, only while location is granted. */
  user?: Coords
  selectedId: string | null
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

/**
 * The Leaflet map: OpenStreetMap tiles with attribution, one status-coloured
 * pin per station (clustered when crowded), the person's own position. The
 * markers are not keyboard stops: the station list is the accessible
 * equivalent of the map and has every station and action.
 */
export default function StationMap({ stations, center, user, selectedId, onSelect, fitToken }: StationMapProps) {
  const { t } = useTranslation()
  const reduceMotion = useReducedMotion()
  return (
    <div role="region" aria-label={t('map.region')} data-center={`${center.lat},${center.lng}`} className="absolute inset-0 isolate">
      <MapContainer
        center={[center.lat, center.lng]}
        zoom={user ? ZOOM_NEAR : ZOOM_AREA}
        scrollWheelZoom
        zoomAnimation={!reduceMotion}
        fadeAnimation={!reduceMotion}
        markerZoomAnimation={!reduceMotion}
        className="size-full"
      >
        <TileLayer url={TILE_URL} attribution={ATTRIBUTION} maxZoom={19} />
        <MarkerClusterGroup
          chunkedLoading
          showCoverageOnHover={false}
          maxClusterRadius={50}
          animate={!reduceMotion}
          iconCreateFunction={(cluster: L.MarkerCluster) => clusterIcon(cluster.getChildCount())}
        >
          {stations.map((s) => (
            <Marker
              key={s.id}
              position={[s.lat, s.lng]}
              icon={markerIcon(stationState(s), s.id === selectedId)}
              title={s.name}
              keyboard={false}
              zIndexOffset={s.id === selectedId ? 1000 : 0}
              eventHandlers={{ click: () => onSelect(s.id) }}
            />
          ))}
        </MarkerClusterGroup>
        {user && <Marker position={[user.lat, user.lng]} icon={userIcon} interactive={false} keyboard={false} title={t('map.myLocation')} />}
        <ViewportController center={center} stations={stations} selectedId={selectedId} fitToken={fitToken} hasUser={!!user} />
      </MapContainer>
    </div>
  )
}
