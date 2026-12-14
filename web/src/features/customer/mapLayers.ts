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

/** The configured URL when it is an https template with {z}, {x} and {y}; otherwise the default. */
export function satelliteTileUrl(configured: string | undefined = import.meta.env.VITE_SATELLITE_TILE_URL): string {
  const url = configured?.trim()
  if (!url) return DEFAULT_SATELLITE_TILE_URL
  if (/^https:\/\/[^/\s]/i.test(url) && ['{z}', '{x}', '{y}'].every((p) => url.includes(p))) return url
  if (import.meta.env.DEV) console.warn('VITE_SATELLITE_TILE_URL must be an https URL with {z}, {x} and {y}; using the default satellite tiles.')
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
