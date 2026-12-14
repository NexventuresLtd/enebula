import { useCallback, useEffect, useRef, useState } from 'react'
import type { Coords } from './stationTypes'

/**
 * idle: not asked (yet). prompt: asked, waiting for the person or the device.
 * granted: `coords` is set. denied / unavailable / timeout: no location, the
 * map falls back to its default centre.
 */
export type GeoState = 'idle' | 'prompt' | 'granted' | 'denied' | 'unavailable' | 'timeout'

export interface GeolocationResult {
  state: GeoState
  /** Only when `state` is `granted`. Held in memory; never stored anywhere. */
  coords?: Coords
  /** Ask the device again (the "refresh location" button). */
  refresh: () => void
  /** A position request is in flight. */
  refreshing: boolean
}

export interface GeolocationOptions {
  /**
   * true (default): ask for the position on open, which shows the browser's
   * permission prompt. false: never prompt; read the position only when the
   * Permissions API says it was already granted (station detail page).
   */
  ask?: boolean
}

const POSITION_OPTIONS: PositionOptions = { enableHighAccuracy: false, timeout: 10_000, maximumAge: 0 }

const hasGeolocation = () => typeof navigator !== 'undefined' && !!navigator.geolocation

function validCoords(lat: number, lng: number): Coords | undefined {
  if (!Number.isFinite(lat) || !Number.isFinite(lng) || Math.abs(lat) > 90 || Math.abs(lng) > 180) return undefined
  return { lat, lng }
}

function stateForError(code: number): GeoState {
  if (code === 1) return 'denied' // PERMISSION_DENIED
  if (code === 3) return 'timeout' // TIMEOUT
  return 'unavailable' // POSITION_UNAVAILABLE and anything else
}

interface Result {
  state: GeoState
  coords?: Coords
}

/**
 * The device location, asked once on open and again on `refresh()`.
 *
 * Privacy: coordinates live only in this hook's React state. They are never
 * written to localStorage, sessionStorage, IndexedDB or a cookie, and the
 * caller sends them to the API only while `state` is `granted`.
 */
export function useGeolocation({ ask = true }: GeolocationOptions = {}): GeolocationResult {
  const [result, setResult] = useState<Result>(() => (!hasGeolocation() ? { state: 'unavailable' } : { state: ask ? 'prompt' : 'idle' }))
  const [refreshing, setRefreshing] = useState(() => ask && hasGeolocation())
  const alive = useRef(false)
  const latest = useRef(0)

  /** Starts a position request (the browser has geolocation); its answer is applied only if it is still the newest. */
  const request = useCallback(() => {
    const mine = ++latest.current
    const current = () => alive.current && mine === latest.current
    navigator.geolocation.getCurrentPosition(
      (pos) => {
        if (!current()) return
        const coords = validCoords(pos.coords.latitude, pos.coords.longitude)
        setRefreshing(false)
        setResult(coords ? { state: 'granted', coords } : { state: 'unavailable' })
      },
      (err) => {
        if (!current()) return
        setRefreshing(false)
        setResult({ state: stateForError(err.code) })
      },
      POSITION_OPTIONS,
    )
  }, [])

  useEffect(() => {
    alive.current = true
    if (ask) {
      if (hasGeolocation()) request() // no geolocation: the initial state already says unavailable
    } else if (hasGeolocation() && typeof navigator.permissions?.query === 'function') {
      navigator.permissions
        .query({ name: 'geolocation' })
        .then((status) => {
          if (!alive.current) return
          if (status.state === 'granted') {
            setRefreshing(true)
            request()
          } else if (status.state === 'denied') {
            setResult({ state: 'denied' })
          }
        })
        .catch(() => {})
    }
    return () => {
      alive.current = false // an answer that arrives after unmount is ignored
    }
  }, [ask, request])

  const refresh = useCallback(() => {
    if (!hasGeolocation()) {
      setResult({ state: 'unavailable' })
      return
    }
    // Keep the current position while the new one is pending; otherwise show that we are asking.
    setResult((prev) => (prev.state === 'granted' ? prev : { state: 'prompt' }))
    setRefreshing(true)
    request()
  }, [request])

  return { state: result.state, coords: result.coords, refresh, refreshing }
}
