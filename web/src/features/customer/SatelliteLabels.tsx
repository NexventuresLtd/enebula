import { useEffect, useState } from 'react'
import { TileLayer, useMap } from 'react-leaflet'
import { ESRI_PLACES_URL, ESRI_ROADS_URL } from './mapLayers'

/** Above the pictures (200), below routes (400) and pins (600); clicks pass through. */
const PANE = 'ebc-labels'

/** Names on the satellite picture: roads, administrative areas, villages and places of interest. */
export function SatelliteLabels() {
  const map = useMap()
  // Made while rendering, once: the tile layers below need the pane to exist when they mount.
  useState(() => {
    const pane = map.getPane(PANE) ?? map.createPane(PANE)
    pane.style.zIndex = '250'
    pane.style.pointerEvents = 'none'
    return pane
  })

  // The points of interest are vector tiles: their library loads only here, and only with WebGL.
  useEffect(() => {
    if (typeof WebGL2RenderingContext === 'undefined') return
    let remove: (() => void) | undefined
    let gone = false
    void import('./poiLayer')
      .then((m) => m.addPoiLayer(map, PANE))
      .then((r) => {
        if (gone) r()
        else remove = r
      })
      .catch(() => {}) // the roads and place names stay; the map works without the extra points
    return () => {
      gone = true
      remove?.()
    }
  }, [map])

  return (
    <>
      <TileLayer url={ESRI_ROADS_URL} pane={PANE} maxZoom={19} maxNativeZoom={18} />
      <TileLayer url={ESRI_PLACES_URL} pane={PANE} maxZoom={19} maxNativeZoom={18} />
    </>
  )
}
