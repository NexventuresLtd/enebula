import type { Coords } from './stationTypes'

/**
 * Attributes that exist only so tests can read the map's state (jsdom has no
 * layout to look at). They are left out of the production page.
 */
export function mapTestAttributes(center: Coords): Record<string, string> {
  return import.meta.env.MODE === 'test' ? { 'data-center': `${center.lat},${center.lng}` } : {}
}
