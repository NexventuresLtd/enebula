import { describe, expect, it } from 'vitest'
import { alongRoute, distanceM } from './followRoute'

// About 1.1 km due north, then about 1.1 km due east.
const line: [number, number][] = [[-1.96, 30.06], [-1.95, 30.06], [-1.95, 30.07]]

describe('followRoute', () => {
  it('measures metres between two points', () => {
    expect(distanceM({ lat: -1.96, lng: 30.06 }, { lat: -1.95, lng: 30.06 })).toBeGreaterThan(1090)
    expect(distanceM({ lat: -1.96, lng: 30.06 }, { lat: -1.95, lng: 30.06 })).toBeLessThan(1125)
  })

  it.each([
    ['at the start', { lat: -1.96, lng: 30.06 }, 0, 1],
    ['half way up the first leg', { lat: -1.955, lng: 30.06 }, 0, 0.75],
    ['at the corner', { lat: -1.95, lng: 30.06 }, 0, 0.5],
    ['at the end', { lat: -1.95, lng: 30.07 }, 0, 0],
    ['beside the first leg', { lat: -1.955, lng: 30.061 }, 111, 0.75],
  ])('%s: how far off the line and how much is left', (_name, at, off, left) => {
    const r = alongRoute(at, line)
    expect(Math.abs(r.offM - off)).toBeLessThan(5)
    expect(r.remaining).toBeCloseTo(left, 2)
  })
})
