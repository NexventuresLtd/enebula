import { describe, expect, it } from 'vitest'
import { tokenFromScan } from './scanCode'

const T = 'AbC-_'.padEnd(43, 'x')

describe('tokenFromScan', () => {
  it.each([T, ` ${T}\n`, `https://charge.enebularw.com/c/${T}`, `http://localhost:5274/c/${T}/`, `charge.enebularw.com/c/${T}`, `https://charge.enebularw.com/c/${T}?utm=1`])('reads %s', (text) => {
    expect(tokenFromScan(text)).toBe(T)
  })
  it.each(['', 'DOVE-01', 'WIFI:S:hotel;P:secret;;', 'https://example.com/', `https://example.com/x/${T}`, `javascript:alert(1)//c/${T}`, `${T}x`, 'https://example.com/c/short'])('refuses %s', (text) => {
    expect(tokenFromScan(text)).toBeNull()
  })
})
