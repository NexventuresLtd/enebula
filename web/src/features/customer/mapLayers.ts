/**
 * The two base layers of the station map and how they are configured.
 *
 *   map        OpenStreetMap standard tiles (always available)
 *   satellite  Esri World Imagery (tile URL and credit configurable)
 *
 * Environment (see web/.env.example), read when the map is built:
 *   VITE_SATELLITE_TILE_URL     https URL template with {z}, {x} and {y}
 *   VITE_SATELLITE_ATTRIBUTION  plain-text credit that replaces the default one
 */
export type MapLayer = 'map' | 'satellite'

/** localStorage key of the person's choice (a display preference only, never a location). */
export const MAP_LAYER_KEY = 'ebc.map.layer'

export const OSM_TILE_URL = 'https://tile.openstreetmap.org/{z}/{x}/{y}.png'
/** Esri's public World Imagery service. */
export const DEFAULT_SATELLITE_TILE_URL = 'https://server.arcgisonline.com/ArcGIS/rest/services/World_Imagery/MapServer/tile/{z}/{y}/{x}'

/*
 * Satellite pictures carry no names, so these go on top of them:
 *   - Esri reference tiles: roads, and provinces, districts, sectors, villages and landmarks;
 *   - OpenFreeMap (OpenStreetMap data): hotels, hospitals, fuel stations and other places.
 * The standard map draws its own names and needs neither.
 */
export const ESRI_ROADS_URL = 'https://server.arcgisonline.com/ArcGIS/rest/services/Reference/World_Transportation/MapServer/tile/{z}/{y}/{x}'
export const ESRI_PLACES_URL = 'https://server.arcgisonline.com/ArcGIS/rest/services/Reference/World_Boundaries_and_Places/MapServer/tile/{z}/{y}/{x}'
export const POI_STYLE_URL = 'https://tiles.openfreemap.org/styles/liberty'

/** Invalid values already warned about, so a bad setting is reported once, not on every render. */
const warned = new Set<string>()

/**
 * True for an https URL template with {z}, {x} and {y} (and optionally {s} and
 * the like) that has a host and no userinfo (`https://user:pw@host/…`).
 */
function isTileTemplate(url: string): boolean {
  if (!/^https:\/\/[^/\s]/i.test(url) || !['{z}', '{x}', '{y}'].every((p) => url.includes(p))) return false
  try {
    const parsed = new URL(url.replace(/\{[a-zA-Z]+\}/g, 'a')) // placeholders are not valid in a host
    return parsed.protocol === 'https:' && parsed.hostname !== '' && parsed.username === '' && parsed.password === ''
  } catch {
    return false
  }
}

/**
 * The configured URL when it is an https template with {z}, {x} and {y} and no
 * credentials in it; otherwise the default (a bad value is reported once, in development).
 */
export function satelliteTileUrl(configured: string | undefined = import.meta.env.VITE_SATELLITE_TILE_URL): string {
  const url = configured?.trim()
  if (!url) return DEFAULT_SATELLITE_TILE_URL
  if (isTileTemplate(url)) return url
  if (import.meta.env.DEV && !warned.has(url)) {
    warned.add(url)
    console.warn('VITE_SATELLITE_TILE_URL must be an https URL with {z}, {x} and {y} and no user name or password; using the default satellite tiles.')
  }
  return DEFAULT_SATELLITE_TILE_URL
}

/** The configured credit as plain text (or null when none is configured). */
export function configuredSatelliteAttribution(configured: string | undefined = import.meta.env.VITE_SATELLITE_ATTRIBUTION): string | null {
  const text = configured?.trim()
  return text ? text : null
}

export function isMapLayer(value: unknown): value is MapLayer {
  return value === 'map' || value === 'satellite'
}

/** The remembered layer; the standard map when nothing valid is remembered or storage is unavailable. */
export function readLayer(): MapLayer {
  try {
    const stored = localStorage.getItem(MAP_LAYER_KEY)
    return isMapLayer(stored) ? stored : 'map'
  } catch {
    return 'map'
  }
}

/** Remembers the layer on this device. The choice still applies for this visit if storage is refused. */
export function saveLayer(layer: MapLayer): void {
  try {
    localStorage.setItem(MAP_LAYER_KEY, layer)
  } catch {
    // private mode: the choice lasts until the page is closed
  }
}

/** Tile failures on the active base layer after which the person is told. */
export const TILE_ERROR_LIMIT = 3

/**
 * The failed-tile count after one more tile event. A load clears it (tiles are
 * arriving, so the notice has no reason to stay); failures stop counting at the
 * limit, so an endless run of errors changes nothing (and re-renders nothing).
 */
export function nextTileErrors(count: number, event: 'error' | 'load'): number {
  return event === 'load' ? 0 : Math.min(count + 1, TILE_ERROR_LIMIT)
}
