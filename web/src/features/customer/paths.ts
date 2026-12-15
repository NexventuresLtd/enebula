/** Paths of the charging screens, built in one place so every link carries the same shape. */

/** The charge page for a connector. `qr` is the sticker's token (the API needs it to start); `station` names the station when there is no token. */
export function chargePath(connectorId: string, ctx: { qr?: string | null; station?: string | null } = {}): string {
  const q = new URLSearchParams()
  if (ctx.qr) q.set('qr', ctx.qr)
  else if (ctx.station) q.set('station', ctx.station)
  const search = q.toString()
  return `/charge/${encodeURIComponent(connectorId)}${search ? `?${search}` : ''}`
}

/** Choose a connector at a station and charge (what a pin on the map opens). */
export const stationChargePath = (stationId: string) => `/stations/${encodeURIComponent(stationId)}/charge`

export const stationPath = (stationId: string) => `/stations/${encodeURIComponent(stationId)}`
export const sessionPath = (sessionId: string) => `/session/${encodeURIComponent(sessionId)}`
export const receiptPath = (receiptId: string) => `/receipts/${encodeURIComponent(receiptId)}`
/** A top-up payment page; `next` is where to go on afterwards (the charge page the person came from). */
export const topupPaymentPath = (paymentId: string, next?: string | null) =>
  `/wallet/topup?payment=${encodeURIComponent(paymentId)}${next ? `&next=${encodeURIComponent(next)}` : ''}`

/** The top-up form, remembering the page to return to when the money has arrived. */
export const topupPath = (next?: string) => (next ? `/wallet/topup?next=${encodeURIComponent(next)}` : '/wallet/topup')
