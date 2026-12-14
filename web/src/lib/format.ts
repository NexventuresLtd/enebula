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

/** Masks a phone the way the API does: "+250788123456" → "+25078*****56". */
export function maskPhone(e164: string): string {
  if (e164.length < 8) return '***'
  return e164.slice(0, 6) + '*'.repeat(e164.length - 8) + e164.slice(-2)
}
