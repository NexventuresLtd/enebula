import type { Coords } from './stationTypes'

/** Kigali: the map's centre when there is no location and no VITE_DEFAULT_MAP_CENTER. */
export const KIGALI_CENTER: Coords = { lat: -1.9441, lng: 30.0619 }

/** Parses "lat,lng"; anything else (missing, malformed, out of range) is Kigali. */
export function parseCenter(raw: string | undefined): Coords {
  if (!raw) return KIGALI_CENTER
  const parts = raw.split(',')
  if (parts.length !== 2) return KIGALI_CENTER
  const lat = Number(parts[0]!.trim())
  const lng = Number(parts[1]!.trim())
  if (!parts[0]!.trim() || !parts[1]!.trim() || !Number.isFinite(lat) || !Number.isFinite(lng)) return KIGALI_CENTER
  if (lat < -90 || lat > 90 || lng < -180 || lng > 180) return KIGALI_CENTER
  return { lat, lng }
}

/** The configured default centre (VITE_DEFAULT_MAP_CENTER="lat,lng"). */
export function defaultCenter(): Coords {
  return parseCenter(import.meta.env.VITE_DEFAULT_MAP_CENTER)
}
