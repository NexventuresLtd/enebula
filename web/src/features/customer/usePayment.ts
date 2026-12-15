import { useEffect, useRef, useState } from 'react'
import { ApiError, api } from '../../lib/api'
import { useAuth } from '../../app/auth.store'
import type { PaymentDto } from './chargingTypes'
import { useLiveResource } from './useLiveResource'

export const paymentKey = (id: string) => ['payment', id] as const

/** A payment status the server will not change any more. Unknown statuses count as still open. */
const TERMINAL = new Set(['successful', 'failed', 'cancelled', 'expired', 'reversed', 'refunded'])
/** Pending this long: the screen says it is still waiting and stops reading by itself. */
export const STILL_PENDING_MS = 180_000
/**
 * Whether the payment has been open longer than STILL_PENDING_MS. The wait is counted on this
 * device's clock from `since`, the moment this screen first saw the payment pending: the
 * server's `created_at` is never compared with the phone's clock (a phone that is minutes
 * ahead would claim "still waiting" at once). Without a `since` (not seen yet) it is false.
 */
export const isStillPending = (p: PaymentDto | undefined, now = Date.now(), since: number | null = null) =>
  p !== undefined && !isSettledPayment(p) && since !== null && now - since > STILL_PENDING_MS

export const isSettledPayment = (p: PaymentDto | undefined) => p !== undefined && TERMINAL.has(p.status)

/**
 * One top-up, read from GET /payments/:id: the only thing that says whether it
 * worked. It is read again every few seconds while the status is open, and
 * whenever a `payment.updated` event for it arrives on `user:<id>` (the event
 * only prompts the read: the screen never shows a result the API did not give).
 */
export function usePayment(id: string) {
  const userId = useAuth((s) => s.user?.id)
  // When this screen first saw the payment open (this device's clock; see isStillPending).
  const seenRef = useRef<number | null>(null)
  const [pendingSince, setPendingSince] = useState<number | null>(null)
  const { query, live } = useLiveResource<PaymentDto>({
    queryKey: paymentKey(id),
    fetcher: (signal) => api.get<PaymentDto>(`/payments/${encodeURIComponent(id)}`, { signal }),
    topic: `user:${userId ?? ''}`,
    eventType: 'payment.updated',
    accept: (data) => (data as { id?: unknown } | null)?.id === id,
    settled: isSettledPayment,
    pollMs: (p) => (isStillPending(p, Date.now(), seenRef.current) ? false : undefined),
    enabled: userId !== undefined,
  })
  const open = query.data !== undefined && !isSettledPayment(query.data)
  useEffect(() => {
    if (!open || seenRef.current !== null) return
    seenRef.current = Date.now()
    setPendingSince(seenRef.current)
  }, [open])
  const notFound = query.error instanceof ApiError && query.error.status === 404
  return { query, live, notFound, pendingSince }
}
