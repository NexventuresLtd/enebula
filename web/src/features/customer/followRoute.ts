import { useEffect, useState } from 'react'
import type { Coords } from './stationTypes'

/** Further than this from the line and the driver has left the route. */
export const OFF_ROUTE_M = 60
/** A fix rougher than this is not used: it would jump the dot and redraw the route for nothing. */
const MAX_ACCURACY_M = 100

const M_PER_DEG = 111_320

/** Metres east and north of `origin`: flat-earth, which is exact enough across a city. */
const flat = (lat: number, lng: number, origin: Coords) => [(lng - origin.lng) * M_PER_DEG * Math.cos((origin.lat * Math.PI) / 180), (lat - origin.lat) * M_PER_DEG] as const

export function distanceM(a: Coords, b: Coords): number {
  return Math.hypot(...flat(b.lat, b.lng, a))
}

/** Where `at` is on a route line: how far off it, and the share of the line still ahead (0 to 1). */
export function alongRoute(at: Coords, points: [number, number][]): { offM: number; remaining: number } {
  let offM = Infinity
  let done = 0
  let total = 0
  for (let i = 1; i < points.length; i++) {
    const [ax, ay] = flat(points[i - 1]![0], points[i - 1]![1], at)
    const [bx, by] = flat(points[i]![0], points[i]![1], at)
    const length = Math.hypot(bx - ax, by - ay)
    // The nearest point of this stretch to the driver, who is at (0, 0).
    const t = length === 0 ? 0 : Math.min(1, Math.max(0, -(ax * (bx - ax) + ay * (by - ay)) / (length * length)))
    const off = Math.hypot(ax + t * (bx - ax), ay + t * (by - ay))
    if (off < offM) {
      offM = off
      done = total + t * length
    }
    total += length
  }
  return { offM, remaining: total === 0 ? 0 : 1 - done / total }
}

/**
 * The position while driving: watched only while `active`, with the screen kept
 * awake (a locked phone stops reporting). Held in memory, like every position.
 */
export function useFollowPosition(active: boolean): Coords | undefined {
  const [position, setPosition] = useState<Coords>()

  useEffect(() => {
    if (!active || typeof navigator.geolocation?.watchPosition !== 'function') return
    const id = navigator.geolocation.watchPosition(
      ({ coords }) => {
        const { latitude: lat, longitude: lng, accuracy } = coords
        if (Number.isFinite(lat) && Number.isFinite(lng) && accuracy <= MAX_ACCURACY_M) setPosition({ lat, lng })
      },
      () => {}, // a lost signal keeps the last position
      { enableHighAccuracy: true, maximumAge: 2_000, timeout: 20_000 },
    )
    let lock: WakeLockSentinel | undefined
    let stopped = false
    // The browser drops the lock when the page is hidden, so it is taken again on return.
    const stayAwake = () => {
      if (document.visibilityState !== 'visible') return
      navigator.wakeLock
        ?.request('screen')
        .then((l) => (stopped ? void l.release() : (lock = l)))
        .catch(() => {}) // low battery or an old browser: following still works while the screen is on
    }
    stayAwake()
    document.addEventListener('visibilitychange', stayAwake)
    return () => {
      stopped = true
      navigator.geolocation.clearWatch(id)
      document.removeEventListener('visibilitychange', stayAwake)
      void lock?.release()
      setPosition(undefined)
    }
  }, [active])

  return position
}
