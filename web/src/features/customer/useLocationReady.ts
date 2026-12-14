import { useEffect, useState } from 'react'
import type { GeoState } from './useGeolocation'

/** How long the first search waits for the person to answer the permission prompt. */
export const LOCATION_WAIT_MS = 2500

/**
 * Whether the first stations request may go out. It waits for the location
 * decision so the list is not fetched twice (once without distance, once
 * with), but never longer than LOCATION_WAIT_MS: a prompt that nobody answers
 * must not leave the map empty. Without a granted location nothing about the
 * person is sent.
 */
export function useLocationReady(state: GeoState, waitMs = LOCATION_WAIT_MS): boolean {
  const [waited, setWaited] = useState(false)
  useEffect(() => {
    const id = setTimeout(() => setWaited(true), waitMs)
    return () => clearTimeout(id)
  }, [waitMs])
  return waited || (state !== 'idle' && state !== 'prompt')
}
