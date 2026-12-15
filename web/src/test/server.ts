import { setupServer } from 'msw/node'
import { http, HttpResponse } from 'msw'

/** Error envelope as the API writes it. */
export function apiError(status: number, code: string, message = code, extra: Record<string, unknown> = {}) {
  return HttpResponse.json({ error: { code, message, request_id: 'req-test', ...extra } }, { status })
}

/** Success envelope as the API writes it. */
export function apiOk(data: unknown, meta?: unknown, status = 200) {
  return HttpResponse.json(meta === undefined ? { data } : { data, meta }, { status })
}

/** GET /config as the API answers it: password sign-in on, SMS codes off (no SMS provider). */
export function configReply(over: { min_topup_rwf?: number; auth?: { password?: boolean; otp?: boolean } } = {}) {
  return { min_topup_rwf: over.min_topup_rwf ?? 5000, currency: 'RWF', auth: { password: true, otp: false, ...over.auth } }
}

/** Overrides GET /config for one test. */
export function serveConfig(over: Parameters<typeof configReply>[0] = {}) {
  server.use(http.get('*/api/v1/config', () => apiOk(configReply(over))))
}

/**
 * Default handlers: nobody is signed in (the refresh cookie is missing), so
 * bootstrap ends anonymous. Tests override per case with server.use(...).
 */
export const defaultHandlers = [
  http.get('*/api/v1/config', () => apiOk(configReply())),
  // The map asks for stations as soon as it opens; tests that care override this.
  http.get('*/api/v1/stations', () => apiOk([], { total: 0, limit: 50, offset: 0 })),
  // The admin navigation counts open alerts on every admin page.
  http.get('*/api/v1/admin/alerts', () => apiOk([], { total: 0, limit: 20, offset: 0 })),
  http.post('*/api/v1/auth/refresh', () => apiError(401, 'refresh_invalid', 'Your session has ended. Please sign in again.')),
  http.post('*/api/v1/auth/logout', () => apiOk({ signed_out: true })),
  // No live socket unless a test installs a fake one: the ticket is refused, so screens fall back to polling.
  http.post('*/api/v1/ws/ticket', () => apiError(403, 'forbidden', 'Live updates are not available in this test.')),
]

export const server = setupServer(...defaultHandlers)
