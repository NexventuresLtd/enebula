import { ApiError, api } from '../../lib/api'
import { useAuth } from '../../app/auth.store'
import type { PaymentDto } from './chargingTypes'
import { useLiveResource } from './useLiveResource'

export const paymentKey = (id: string) => ['payment', id] as const

/** A payment status the server will not change any more. Unknown statuses count as still open. */
const TERMINAL = new Set(['successful', 'failed', 'cancelled', 'expired', 'reversed', 'refunded'])
/** Pending this long: the screen says it is still waiting and stops reading by itself. */
export const STILL_PENDING_MS = 180_000
export const isStillPending = (p: PaymentDto | undefined, now = Date.now()) => p !== undefined && !isSettledPayment(p) && now - Date.parse(p.created_at) > STILL_PENDING_MS

export const isSettledPayment = (p: PaymentDto | undefined) => p !== undefined && TERMINAL.has(p.status)

/**
 * One top-up, read from GET /payments/:id: the only thing that says whether it
 * worked. It is read again every few seconds while the status is open, and
 * whenever a `payment.updated` event for it arrives on `user:<id>` (the event
 * only prompts the read: the screen never shows a result the API did not give).
 */
export function usePayment(id: string) {
  const userId = useAuth((s) => s.user?.id)
  const { query, live } = useLiveResource<PaymentDto>({
    queryKey: paymentKey(id),
    fetcher: (signal) => api.get<PaymentDto>(`/payments/${encodeURIComponent(id)}`, { signal }),
    topic: `user:${userId ?? ''}`,
    eventType: 'payment.updated',
    accept: (data) => (data as { id?: unknown } | null)?.id === id,
    settled: isSettledPayment,
    pollMs: (p) => (isStillPending(p) ? false : undefined),
    enabled: userId !== undefined,
  })
  const notFound = query.error instanceof ApiError && query.error.status === 404
  return { query, live, notFound }
}
