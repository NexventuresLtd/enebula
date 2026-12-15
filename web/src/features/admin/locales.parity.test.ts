import { describe, expect, it } from 'vitest'
import mainEn from '../../i18n/en.json'
import en from './locales/en.json'
import rw from './locales/rw.json'
import fr from './locales/fr.json'

function leaves(obj: unknown, prefix = ''): [string, unknown][] {
  if (obj === null || typeof obj !== 'object') return [[prefix, obj]]
  return Object.entries(obj as Record<string, unknown>).flatMap(([k, v]) => leaves(v, prefix ? `${prefix}.${k}` : k))
}
const enKeys = leaves(en).map(([k]) => k).sort()

describe('admin catalogues', () => {
  it.each([
    ['rw', rw],
    ['fr', fr],
  ])('%s has exactly the English key set, no empty strings and the same placeholders', (_l, cat) => {
    const keys = leaves(cat).map(([k]) => k).sort()
    expect(keys).toEqual(enKeys)
    expect(leaves(cat).filter(([, v]) => typeof v !== 'string' || v.trim() === '')).toEqual([])
    const ph = (s: unknown) => (typeof s === 'string' ? (s.match(/{{\s*\w+\s*}}/g) ?? []).sort().join(',') : '')
    const enMap = new Map(leaves(en))
    for (const [k, v] of leaves(cat)) expect([k, ph(v)]).toEqual([k, ph(enMap.get(k))])
  })
  it('does not collide with the app-wide catalogue', () => {
    const main = new Set(leaves(mainEn).map(([k]) => k))
    expect(enKeys.filter((k) => main.has(k))).toEqual([])
  })
})
