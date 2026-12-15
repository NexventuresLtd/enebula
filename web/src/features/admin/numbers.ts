/**
 * Reads a typed, non-negative decimal as a whole number of its smallest unit,
 * without floating point: parseScaled('1.234', 3) is 1234 (kWh to Wh),
 * parseScaled('18.5', 2) is 1850 (percent to basis points). A comma works as
 * the decimal mark. Null for anything else, including too many decimals.
 */
export function parseScaled(text: string, decimals: number): number | null {
  const m = /^(\d+)(?:[.,](\d+))?$/.exec(text.trim())
  if (!m) return null
  const frac = m[2] ?? ''
  if (frac.length > decimals) return null
  const n = Number(m[1] + frac.padEnd(decimals, '0'))
  return Number.isSafeInteger(n) ? n : null
}

/** The reverse, for filling a field: formatScaled(1234, 3) is "1.234". */
export function formatScaled(n: number, decimals: number): string {
  if (decimals === 0) return String(n)
  const s = String(n).padStart(decimals + 1, '0')
  const frac = s.slice(-decimals).replace(/0+$/, '')
  return s.slice(0, -decimals) + (frac ? `.${frac}` : '')
}
