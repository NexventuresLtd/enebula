/** The default country code for the phone input (Rwanda). */
export const DEFAULT_DIAL_CODE = '+250'

/**
 * Turns what a person typed into the international form the API expects.
 * The API normalises and validates again (it is the authority); this only
 * applies the +250 default: "0788 123 456" → "+250788123456",
 * "250788123456" → "+250788123456", "+33 6 12 34 56 78" stays international.
 * The trunk 0 typed after the prefilled +250 is dropped: "+250 0788…" →
 * "+250788…".
 */
export function toInternational(raw: string): string {
  const p = raw.replace(/[\s\-().]/g, '')
  if (p === '') return ''
  if (p.startsWith(`${DEFAULT_DIAL_CODE}0`)) return DEFAULT_DIAL_CODE + p.slice(DEFAULT_DIAL_CODE.length + 1)
  if (p.startsWith('+')) return p
  if (p.startsWith('00')) return `+${p.slice(2)}`
  if (p.startsWith('250')) return `+${p}`
  if (p.startsWith('0')) return `${DEFAULT_DIAL_CODE}${p.slice(1)}`
  return `${DEFAULT_DIAL_CODE}${p}`
}
