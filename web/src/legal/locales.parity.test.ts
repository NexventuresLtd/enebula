import { describe, expect, it } from 'vitest'
import mainEn from '../i18n/en.json'
import en from './locales/en.json'
import rw from './locales/rw.json'
import fr from './locales/fr.json'

function leaves(obj: unknown, prefix = ''): [string, unknown][] {
  if (obj === null || typeof obj !== 'object') return [[prefix, obj]]
  return Object.entries(obj as Record<string, unknown>).flatMap(([k, v]) => leaves(v, prefix ? `${prefix}.${k}` : k))
}

const enKeys = leaves(en).map(([k]) => k).sort()

describe('legal catalogues (the Terms and Privacy texts, kept in src/legal/locales)', () => {
  it('has the whole Terms and Privacy texts', () => {
    expect(enKeys.length).toBeGreaterThan(60)
    expect(enKeys.some((k) => k.startsWith('legal.terms.sections.'))).toBe(true)
    expect(enKeys.some((k) => k.startsWith('legal.privacy.sections.recipients.'))).toBe(true)
  })

  it.each([
    ['rw', rw],
    ['fr', fr],
  ])('%s has exactly the English key set', (_lng, catalogue) => {
    const keys = leaves(catalogue).map(([k]) => k).sort()
    expect(keys.filter((k) => !enKeys.includes(k))).toEqual([])
    expect(enKeys.filter((k) => !keys.includes(k))).toEqual([])
  })

  it.each([
    ['en', en],
    ['rw', rw],
    ['fr', fr],
  ])('%s has no empty strings', (_lng, catalogue) => {
    expect(leaves(catalogue).filter(([, v]) => typeof v !== 'string' || v.trim() === '')).toEqual([])
  })

  it('keeps interpolation placeholders identical across languages', () => {
    const ph = (s: unknown) => (typeof s === 'string' ? (s.match(/{{\s*\w+\s*}}/g) ?? []).sort().join(',') : '')
    const enMap = new Map(leaves(en))
    for (const cat of [rw, fr]) for (const [k, v] of leaves(cat)) expect([k, ph(v)]).toEqual([k, ph(enMap.get(k))])
  })

  it('does not collide with the app-wide catalogue (merging must never overwrite a key)', () => {
    const main = new Set(leaves(mainEn).map(([k]) => k))
    expect(enKeys.filter((k) => main.has(k))).toEqual([])
  })
})
