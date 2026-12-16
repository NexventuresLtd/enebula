import 'maplibre-gl/dist/maplibre-gl.css'
import '@maplibre/maplibre-gl-leaflet'
import L from 'leaflet'
import type { StyleSpecification, SymbolLayerSpecification } from 'maplibre-gl'
import { POI_STYLE_URL } from './mapLayers'

/** Adds only the names of places of interest, in white, over the satellite picture. Returns how to remove them. */
export async function addPoiLayer(map: L.Map, pane: string): Promise<() => void> {
  const res = await fetch(POI_STYLE_URL, { referrerPolicy: 'strict-origin-when-cross-origin' })
  if (!res.ok) throw new Error('map labels unavailable')
  const style = (await res.json()) as StyleSpecification
  const layers = style.layers
    .filter((l): l is SymbolLayerSpecification => l.type === 'symbol' && l['source-layer'] === 'poi')
    .map((l) => ({ ...l, paint: { ...l.paint, 'text-color': '#ffffff', 'text-halo-color': '#0b1d3a', 'text-halo-width': 1.5 } }))
  const source = style.sources.openmaptiles
  if (!source) throw new Error('map labels unavailable')
  // `pane` is a Leaflet layer option the adapter's types leave out.
  const options = { style: { ...style, sources: { openmaptiles: source }, layers }, pane, interactive: false }
  const layer = L.maplibreGL(options)
  layer.addTo(map)
  // The adapter shows the style's own credit (OpenFreeMap, OpenMapTiles, OpenStreetMap).
  return () => void layer.remove()
}
