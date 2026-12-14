import { describe, expect, it } from 'vitest'
import { toInternational } from './phone'

describe('toInternational', () => {
  it.each([
    ['0788 123 456', '+250788123456'],
    ['788123456', '+250788123456'],
    ['250788123456', '+250788123456'],
    ['+250 788 123 456', '+250788123456'],
    // typed after the prefilled +250, with the trunk 0
    ['+2500788123456', '+250788123456'],
    ['+250 0788 123 456', '+250788123456'],
    ['+33 6 12 34 56 78', '+33612345678'],
    ['0033612345678', '+33612345678'],
    ['', ''],
  ])('%s → %s', (raw, expected) => {
    expect(toInternational(raw)).toBe(expected)
  })
})
