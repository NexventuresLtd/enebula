import { describe, expect, it } from 'vitest'
import { acceptSeq, rememberLive, reapplyLive, type LiveMap } from './liveStatus'
import { makeConnector, makeStation } from '../../test/stations'

const a = makeConnector({ number: 1, status: 'available' })
const b = makeConnector({ number: 2, status: 'available' })
const station = makeStation({ connectors: [a, b] })

describe('acceptSeq: per-connection event order', () => {
  it('accepts only a finite seq above the last one seen', () => {
    expect(acceptSeq(1, null)).toBe(true)
    expect(acceptSeq(0, null)).toBe(true)
    expect(acceptSeq(6, 5)).toBe(true)
    expect(acceptSeq(5, 5)).toBe(false)
    expect(acceptSeq(4, 5)).toBe(false)
    for (const bad of [undefined, null, 'x', Number.NaN, Number.POSITIVE_INFINITY, {}]) expect(acceptSeq(bad, null)).toBe(false)
  })
})

describe('rememberLive / reapplyLive', () => {
  it('re-applies only events received after the fetch started', () => {
    const live: LiveMap = new Map()
    rememberLive(live, station, a.id, 'occupied', 3)
    rememberLive(live, station, b.id, 'faulted', 7)
    // a fetch that started at tick 5: the event at 3 is already in its answer, the one at 7 is not
    const out = reapplyLive(station, live, 5)
    expect(out.connectors.map((c) => c.status)).toEqual(['available', 'faulted'])
    expect(out.available_connectors).toBe(1)
    // a fetch that started before both
    expect(reapplyLive(station, live, 1).connectors.map((c) => c.status)).toEqual(['occupied', 'faulted'])
    // a fetch that started after both: the server's answer stands
    expect(reapplyLive(station, live, 9)).toBe(station)
  })

  it('the latest event per connector wins; an unknown status is kept as unavailable', () => {
    const live: LiveMap = new Map()
    rememberLive(live, station, a.id, 'charging', 2)
    rememberLive(live, station, a.id, 'Plugged-in?', 4)
    expect(reapplyLive(station, live, 0).connectors[0]!.status).toBe('unavailable')
  })

  it('does not remember a connector the station does not have, and never grows without bound', () => {
    const live: LiveMap = new Map()
    rememberLive(live, station, 'ghost', 'offline', 1)
    expect(live.size).toBe(0)
    // before the station is known an event is kept (it may belong to a connector that is about to load) ...
    rememberLive(live, undefined, 'x1', 'offline', 2)
    expect(live.size).toBe(1)
    // ... but only up to a cap
    for (let i = 0; i < 1000; i++) rememberLive(live, undefined, `id${i}`, 'offline', 10 + i)
    expect(live.size).toBeLessThanOrEqual(500)
  })

  it('ignores a remembered connector that is no longer in the station', () => {
    const live: LiveMap = new Map()
    rememberLive(live, undefined, 'gone', 'offline', 5)
    expect(reapplyLive(station, live, 0)).toBe(station)
  })
})
