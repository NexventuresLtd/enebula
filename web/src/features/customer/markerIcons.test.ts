import { describe, expect, it } from 'vitest'
import { clusterIcon, markerIcon, userIcon } from './markerIcons'
import type { StationState } from './stationFormat'

const STATES: StationState[] = ['available', 'busy', 'reserved', 'offline', 'unavailable', 'faulted', 'unverified']
const html = (state: StationState, selected = false) => String(markerIcon(state, selected).options.html)

describe('map markers', () => {
  it('only an available station gets the brand green; no other state does', () => {
    for (const state of STATES) {
      const green = /fill-brand|bg-brand|text-brand/.test(html(state))
      expect(green, state).toBe(state === 'available')
    }
  })

  it('every state has its own look, so no two states are told apart by colour alone', () => {
    const glyphs = STATES.map((s) => html(s).match(/<g [^>]*><path d="([^"]+)"/)?.[1])
    expect(new Set(glyphs).size).toBe(STATES.length)
    expect(glyphs.every(Boolean)).toBe(true)
  })

  it('every pin carries the charging bolt, and its colour tells the status: green free, yellow in use, red out of order, grey otherwise', () => {
    const fills: Record<StationState, string> = {
      available: 'fill-brand-600',
      busy: 'fill-warning-500',
      faulted: 'fill-danger-600',
      offline: 'fill-slate-500',
      unavailable: 'fill-slate-500',
      unverified: 'fill-slate-500',
      reserved: 'fill-navy-700',
    }
    for (const state of STATES) {
      const h = html(state)
      expect(h, state).toContain('M13 2 4.5 13.5H11L10 22l9-12h-6.5L13 2Z') // the bolt
      expect(h, state).toContain(fills[state])
    }
    expect(html('busy')).not.toMatch(/danger|brand/) // in use is never red or green
    expect(html('available')).not.toMatch(/danger|warning/)
  })

  it('the pins are decorative SVG (the card text and the list carry the meaning)', () => {
    for (const state of STATES) expect(html(state)).toContain('aria-hidden="true"')
  })

  it('every pin has a dark halo under its white outline, so it reads on satellite imagery as well as on pale tiles', () => {
    for (const state of STATES) {
      const h = html(state)
      const halo = h.indexOf('stroke-navy-950')
      const outline = h.indexOf('stroke-white')
      expect(halo, state).toBeGreaterThan(-1)
      expect(outline, state).toBeGreaterThan(halo) // the halo is drawn first, i.e. underneath
    }
    expect(String(clusterIcon(3).options.html)).toContain('ring-navy-950')
    expect(String(userIcon.options.html)).toContain('ring-navy-950')
  })

  it('the halo is not clipped at the pin\'s crown or tip: the svg draws outside its viewBox', () => {
    for (const state of STATES) expect(html(state)).toMatch(/<svg class="overflow-visible" viewBox="0 0 36 44"/)
  })

  it('the selected station is drawn larger, and icons are cached', () => {
    expect(html('available', true)).toContain('scale-125')
    expect(html('available', false)).not.toContain('scale-125')
    expect(markerIcon('offline', false)).toBe(markerIcon('offline', false))
  })

  it('clusters are neutral navy with the count, never a status colour', () => {
    const icon = clusterIcon(12)
    const h = String(icon.options.html)
    expect(h).toContain('>12<')
    expect(h).toContain('bg-navy-800')
    expect(h).not.toMatch(/brand|warning|danger/)
  })

  it('the person\'s own position is not a station colour either', () => {
    expect(String(userIcon.options.html)).not.toMatch(/brand|warning|danger/)
  })
})
