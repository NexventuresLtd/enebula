/** Locale tag for Intl, per app language. */
export function intlLocale(lng: string): string {
  if (lng === 'rw') return 'rw-RW'
  if (lng === 'fr') return 'fr-RW'
  return 'en-RW'
}

/** A calendar date (YYYY-MM-DD) in long form, e.g. "14 December 2026". */
export function formatDate(isoDate: string, lng: string): string {
  const d = new Date(`${isoDate}T12:00:00Z`)
  try {
    return new Intl.DateTimeFormat(intlLocale(lng), { dateStyle: 'long', timeZone: 'Africa/Kigali' }).format(d)
  } catch {
    return isoDate
  }
}

/** Whole RWF with grouping, e.g. "12,500 RWF". Money is integer RWF everywhere. */
export function formatRwf(amount: number, lng: string): string {
  return `${new Intl.NumberFormat(intlLocale(lng), { maximumFractionDigits: 0 }).format(amount)} RWF`
}

/** "+5,000 RWF" / "\u22124,320 RWF": the sign is always shown, so a credit is never mistaken for a debit. */
export function formatSignedRwf(amount: number, lng: string): string {
  return `${amount < 0 ? '\u2212' : '+'}${formatRwf(Math.abs(amount), lng)}`
}

/** The parts of an amount, for a big figure with its unit beside it: "12,500" and "RWF". */
export function formatRwfParts(amount: number, lng: string): { value: string; unit: string } {
  return { value: new Intl.NumberFormat(intlLocale(lng), { maximumFractionDigits: 0 }).format(amount), unit: 'RWF' }
}

/** Masks a phone the way the API does: "+250788123456" → "+25078*****56". */
export function maskPhone(e164: string): string {
  if (e164.length < 8) return '***'
  return e164.slice(0, 6) + '*'.repeat(e164.length - 8) + e164.slice(-2)
}

/** A non-negative whole number, or 0 for anything else (NaN, infinity, negatives, fractions truncated). */
function wholeOrZero(n: number): number {
  return Number.isFinite(n) && n > 0 ? Math.trunc(n) : 0
}

/** Hundredths of a kWh from Wh, rounded half up. Integer steps only: 12 345 Wh is 1235. */
export function wattHoursToCentikwh(wh: number): number {
  const w = wholeOrZero(wh)
  const whole = Math.trunc(w / 10)
  return whole + (w % 10 >= 5 ? 1 : 0)
}

/** The parts of an energy figure, for a big number with its unit beside it: "12.35" and "kWh". */
export function formatKwhParts(wh: number, lng: string): { value: string; unit: string } {
  const centi = wattHoursToCentikwh(wh)
  return { value: new Intl.NumberFormat(intlLocale(lng), { minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(centi / 100), unit: 'kWh' }
}

/** "12.35 kWh": energy always to 2 decimals, grouped for the locale. */
export function formatKwh(wh: number, lng: string): string {
  const { value, unit } = formatKwhParts(wh, lng)
  return `${value} ${unit}`
}

/** "7.4 kW": a power in W shown in kW with at most one decimal. */
export function formatPowerW(w: number, lng: string): string {
  const tenths = Math.trunc((wholeOrZero(w) + 50) / 100)
  return `${new Intl.NumberFormat(intlLocale(lng), { maximumFractionDigits: 1 }).format(tenths / 10)} kW`
}

/** "1:02:05" or "12:30": an elapsed time in whole seconds. */
export function formatDuration(totalSeconds: number): string {
  const s = wholeOrZero(totalSeconds)
  const h = Math.trunc(s / 3600)
  const m = Math.trunc((s % 3600) / 60)
  const sec = s % 60
  const two = (n: number) => String(n).padStart(2, '0')
  return h > 0 ? `${h}:${two(m)}:${two(sec)}` : `${m}:${two(sec)}`
}

/** A rate in basis points as a percentage: 1800 is "18%", 1850 is "18.5%". */
export function formatBpsPercent(bps: number, lng: string): string {
  const b = wholeOrZero(bps)
  return new Intl.NumberFormat(intlLocale(lng), { style: 'percent', maximumFractionDigits: 2 }).format(b / 10_000)
}

/** A date and time of day in Rwanda (Africa/Kigali), e.g. "14 Dec 2026, 23:30". Empty for a missing or invalid value. */
export function formatDateTime(iso: string | null | undefined, lng: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  try {
    return new Intl.DateTimeFormat(intlLocale(lng), { dateStyle: 'medium', timeStyle: 'short', hourCycle: 'h23', timeZone: 'Africa/Kigali' }).format(d)
  } catch {
    return iso
  }
}
