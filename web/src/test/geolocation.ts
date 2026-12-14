import { vi } from 'vitest'

/** GeolocationPositionError codes. */
export const GEO = { PERMISSION_DENIED: 1, POSITION_UNAVAILABLE: 2, TIMEOUT: 3 } as const

type Success = (pos: GeolocationPosition) => void
type Failure = (err: GeolocationPositionError) => void

export interface GeoMock {
  getCurrentPosition: ReturnType<typeof vi.fn>
  /** Answer the oldest unanswered request with a position. */
  grant: (lat: number, lng: number) => void
  /** Answer the oldest unanswered request with an error. */
  fail: (code: 1 | 2 | 3) => void
  pending: () => number
}

function position(lat: number, lng: number): GeolocationPosition {
  const coords = { latitude: lat, longitude: lng, accuracy: 20, altitude: null, altitudeAccuracy: null, heading: null, speed: null }
  return { coords: { ...coords, toJSON: () => coords }, timestamp: Date.now(), toJSON: () => ({}) } as unknown as GeolocationPosition
}

function positionError(code: 1 | 2 | 3): GeolocationPositionError {
  return { code, message: 'test', PERMISSION_DENIED: 1, POSITION_UNAVAILABLE: 2, TIMEOUT: 3 } as GeolocationPositionError
}

/**
 * Installs a fake `navigator.geolocation`. Requests stay pending until the
 * test answers them (grant / fail), like the browser's permission prompt.
 */
export function mockGeolocation(): GeoMock {
  const queue: { ok: Success; err: Failure }[] = []
  const getCurrentPosition = vi.fn((ok: Success, err?: Failure) => {
    queue.push({ ok, err: err ?? (() => {}) })
  })
  Object.defineProperty(navigator, 'geolocation', { configurable: true, value: { getCurrentPosition, watchPosition: vi.fn(), clearWatch: vi.fn() } })
  return {
    getCurrentPosition,
    grant: (lat, lng) => queue.shift()?.ok(position(lat, lng)),
    fail: (code) => queue.shift()?.err(positionError(code)),
    pending: () => queue.length,
  }
}

/** Fake Permissions API answering `state` for geolocation. */
export function mockPermission(state: PermissionState) {
  Object.defineProperty(navigator, 'permissions', {
    configurable: true,
    value: { query: vi.fn(async () => ({ state, addEventListener() {}, removeEventListener() {} })) },
  })
}

/** Removes the fakes (jsdom has neither API). */
export function resetGeolocationMock() {
  Reflect.deleteProperty(navigator, 'geolocation')
  Reflect.deleteProperty(navigator, 'permissions')
}
