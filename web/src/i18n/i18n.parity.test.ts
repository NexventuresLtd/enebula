import { describe, expect, it } from 'vitest'
import en from './en.json'
import rw from './rw.json'
import fr from './fr.json'

function flatten(obj: unknown, prefix = ''): string[] {
  if (obj === null || typeof obj !== 'object') return [prefix]
  return Object.entries(obj as Record<string, unknown>).flatMap(([k, v]) => flatten(v, prefix ? `${prefix}.${k}` : k))
}

function leaves(obj: unknown, prefix = ''): [string, unknown][] {
  if (obj === null || typeof obj !== 'object') return [[prefix, obj]]
  return Object.entries(obj as Record<string, unknown>).flatMap(([k, v]) => leaves(v, prefix ? `${prefix}.${k}` : k))
}

describe('i18n parity', () => {
  const enKeys = flatten(en).sort()

  it('has a non-trivial English catalogue', () => {
    expect(enKeys.length).toBeGreaterThan(100)
  })

  it.each([
    ['rw', rw],
    ['fr', fr],
  ])('%s has exactly the English key set', (_lng, catalogue) => {
    const keys = flatten(catalogue).sort()
    expect(keys.filter((k) => !enKeys.includes(k))).toEqual([]) // extra keys
    expect(enKeys.filter((k) => !keys.includes(k))).toEqual([]) // missing keys
  })

  it.each([
    ['en', en],
    ['rw', rw],
    ['fr', fr],
  ])('%s has no empty strings', (_lng, catalogue) => {
    const empty = leaves(catalogue).filter(([, v]) => typeof v === 'string' && v.trim() === '')
    expect(empty).toEqual([])
  })

  it.each([
    ['en', en],
    ['rw', rw],
    ['fr', fr],
  ])('%s legal notice keeps the <terms> and <privacy> link tags', (_lng, catalogue) => {
    const s = catalogue.auth.legalNotice
    expect(s).toMatch(/<terms>[^<]+<\/terms>/)
    expect(s).toMatch(/<privacy>[^<]+<\/privacy>/)
  })

  it('marks Kinyarwanda and French as drafts needing native review', () => {
    expect(rw._meta.draft).toBe(true)
    expect(fr._meta.draft).toBe(true)
  })

  it('keeps interpolation placeholders identical across languages', () => {
    const ph = (s: unknown) => (typeof s === 'string' ? (s.match(/{{\s*\w+\s*}}/g) ?? []).sort().join(',') : '')
    const enMap = new Map(leaves(en))
    for (const cat of [rw, fr]) {
      for (const [k, v] of leaves(cat)) {
        if (k.startsWith('_meta')) continue
        expect([k, ph(v)]).toEqual([k, ph(enMap.get(k))])
      }
    }
  })
})
