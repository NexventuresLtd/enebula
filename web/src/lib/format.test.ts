import { describe, expect, it } from 'vitest'
import { formatBpsPercent, formatDateTime, formatDuration, formatKwh, formatPowerW, formatRwf, wattHoursToCentikwh } from './format'

describe('energy: kWh to 2 decimals from Wh, integer arithmetic', () => {
  it.each([
    [0, 0],
    [4, 0],
    [5, 1], // rounds half up at the 10 Wh step
    [14, 1],
    [15, 2],
    [1234, 123],
    [12_345, 1235],
    [999_999, 100_000],
  ])('%i Wh is %i hundredths of a kWh', (wh, centi) => {
    expect(wattHoursToCentikwh(wh)).toBe(centi)
  })

  it('never goes below zero and ignores nonsense', () => {
    expect(wattHoursToCentikwh(-5)).toBe(0)
    expect(wattHoursToCentikwh(Number.NaN)).toBe(0)
    expect(wattHoursToCentikwh(Number.POSITIVE_INFINITY)).toBe(0)
  })

  it('formats with exactly two decimals in the locale', () => {
    expect(formatKwh(12_345, 'en')).toBe('12.35 kWh')
    expect(formatKwh(0, 'en')).toBe('0.00 kWh')
    expect(formatKwh(1_000, 'en')).toBe('1.00 kWh')
    expect(formatKwh(1_234_567, 'en')).toBe('1,234.57 kWh')
    expect(formatKwh(12_345, 'fr')).toMatch(/^12,35\skWh$/)
  })
})

describe('power: kW from W', () => {
  it('one decimal at most, in the locale', () => {
    expect(formatPowerW(7_400, 'en')).toBe('7.4 kW')
    expect(formatPowerW(0, 'en')).toBe('0 kW')
    expect(formatPowerW(22_000, 'en')).toBe('22 kW')
    expect(formatPowerW(7_350, 'en')).toBe('7.4 kW')
    expect(formatPowerW(-3, 'en')).toBe('0 kW')
  })
})

describe('duration', () => {
  it.each([
    [0, '0:00'],
    [59, '0:59'],
    [60, '1:00'],
    [3_599, '59:59'],
    [3_600, '1:00:00'],
    [3_725, '1:02:05'],
    [90_061, '25:01:01'],
  ])('%i s is %s', (s, text) => {
    expect(formatDuration(s)).toBe(text)
  })

  it('bad values are 0:00', () => {
    expect(formatDuration(-4)).toBe('0:00')
    expect(formatDuration(Number.NaN)).toBe('0:00')
  })
})

describe('VAT rate from basis points', () => {
  it.each([
    [1800, 'en', '18%'],
    [1850, 'en', '18.5%'],
    [0, 'en', '0%'],
    [1800, 'fr', '18 %'],
  ])('%i bps in %s is %s', (bps, lng, text) => {
    expect(formatBpsPercent(bps, lng).replace(/\s/g, ' ')).toBe(text)
  })
})

describe('date and time are shown in Kigali time', () => {
  it('formats an ISO instant for the locale', () => {
    const text = formatDateTime('2026-12-14T21:30:00Z', 'en')
    expect(text).toContain('2026')
    expect(text).toContain('23:30') // UTC+2
  })
  it('returns an empty string for a missing or invalid value', () => {
    expect(formatDateTime(null, 'en')).toBe('')
    expect(formatDateTime('not a date', 'en')).toBe('')
  })
})

describe('money stays whole RWF', () => {
  it('formatRwf has no decimals', () => {
    expect(formatRwf(12_500, 'en')).toBe('12,500 RWF')
  })
})
