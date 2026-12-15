import L from 'leaflet'
import type { StationState } from './stationFormat'

/**
 * Map markers. Colour follows the live status and the pin also carries a
 * glyph, so the status is never colour alone. Green (brand) is used for
 * `available` and for nothing else.
 *
 * The pins are plain SVG in a Leaflet divIcon; the Tailwind classes below are
 * compiled from this file like any other, so colours stay theme tokens.
 */
const LOOK: Record<StationState, { fill: string; glyph: string }> = {
  available: { fill: 'fill-brand-700', glyph: 'M5 13l4 4L19 7' }, // check
  busy: { fill: 'fill-warning-600', glyph: 'M13 3 5 14h6l-1 7 8-11h-6l1-7Z' }, // bolt
  reserved: { fill: 'fill-navy-700', glyph: 'M12 7v5l3 2' }, // clock hands
  offline: { fill: 'fill-slate-500', glyph: 'M12 3v8M17.7 5.3a8 8 0 1 1-11.4 0' }, // power
  unavailable: { fill: 'fill-slate-500', glyph: 'M6 12h12' }, // minus
  faulted: { fill: 'fill-danger-600', glyph: 'M12 6v7m0 4h.01' }, // exclamation
  unverified: { fill: 'fill-slate-500', glyph: 'M9.5 9a2.6 2.6 0 1 1 3.6 2.4c-.7.4-1.1.9-1.1 1.8m0 3h.01' }, // question
}

const PIN = 'M18 43C18 43 33 28 33 16 33 7.7 26.3 1 18 1S3 7.7 3 16c0 12 15 27 15 27Z'

const cache = new Map<string, L.DivIcon>()

/** The pin for a station state; the selected station is larger. */
export function markerIcon(state: StationState, selected: boolean): L.DivIcon {
  const key = `${state}:${selected}`
  let icon = cache.get(key)
  if (!icon) {
    const { fill, glyph } = LOOK[state]
    icon = L.divIcon({
      className: 'ebc-marker',
      iconSize: [36, 44],
      iconAnchor: [18, 44],
      html:
        `<div class="${selected ? 'origin-bottom scale-125 drop-shadow-lg' : 'drop-shadow'}">` +
        `<svg class="overflow-visible" viewBox="0 0 36 44" width="36" height="44" aria-hidden="true" focusable="false">` +
        // a dark halo under the white outline, so the pin reads on pale tiles and on satellite imagery alike
        `<path d="${PIN}" class="fill-none stroke-navy-950/70" stroke-width="5" stroke-linejoin="round"/>` +
        `<path d="${PIN}" class="${fill} stroke-white" stroke-width="2"/>` +
        `<g transform="translate(9 7) scale(0.75)" class="fill-none stroke-white" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round">` +
        `<path d="${glyph}"/></g></svg></div>`,
    })
    cache.set(key, icon)
  }
  return icon
}

/** A cluster of stations: a neutral navy disc with the count (never a status colour). */
export function clusterIcon(count: number): L.DivIcon {
  return L.divIcon({
    className: 'ebc-cluster',
    iconSize: [40, 40],
    html: `<span class="tabular flex size-10 items-center justify-center rounded-full border-2 border-white bg-navy-800 text-sm font-semibold text-white shadow ring-2 ring-navy-950/50">${Number(count)}</span>`,
  })
}

/** The person's own position (shown only while location is granted). */
export const userIcon = L.divIcon({
  className: 'ebc-user',
  iconSize: [20, 20],
  html: '<span class="block size-5 rounded-full border-[3px] border-white bg-navy-900 shadow-md ring-2 ring-navy-950/50"></span>',
})
