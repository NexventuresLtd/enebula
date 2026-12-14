import { useAuth, type SessionReply } from '../app/auth.store'
import type { Role } from '../app/roles'

/** Every API path is relative to this prefix. */
export const API_PREFIX = '/api/v1'

/**
 * An API failure. `code` is the envelope's machine-readable code
 * (`{"error":{"code","message","request_id"}}`); `network_error` when the
 * request never got an answer; `http_<status>` when the answer was not an
 * envelope. `details` keeps any extra fields of the error object (for example
 * `attempts_left` beside `wrong_pin`).
 */
export class ApiError extends Error {
  readonly status: number
  readonly code: string
  readonly requestId: string | null
  readonly details: Record<string, unknown>

  constructor(status: number, code: string, message: string, requestId: string | null = null, details: Record<string, unknown> = {}) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.requestId = requestId
    this.details = details
  }
}

export interface Page<T> {
  data: T
  meta: Record<string, unknown> | undefined
}

export interface RequestOptions {
  /** Sent as Idempotency-Key (money-moving POSTs). */
  idempotencyKey?: string
  signal?: AbortSignal
  headers?: Record<string, string>
}

/**
 * Only these 401 codes mean "the access token is no longer good" (R44). Any
 * other 401 — wrong_pin, otp_invalid, otp_expired, invalid_credentials — is a
 * normal answer for the caller to show.
 */
const SESSION_CODES = new Set(['unauthorized', 'token_expired'])

/** Sign-in and cookie routes: a 401 there is never answered by a refresh. */
const CREDENTIAL_ROUTE = /^\/auth\/(otp|staff|refresh|logout)(\/|$)/

type SessionExpiredHandler = (info: { role: Role | null }) => void
let onSessionExpired: SessionExpiredHandler = () => {}

/** The app registers navigation to the sign-in page here. */
export function setSessionExpiredHandler(fn: SessionExpiredHandler) {
  onSessionExpired = fn
}

function url(path: string): string {
  return `${window.location.origin}${API_PREFIX}${path}`
}

async function parseBody(res: Response): Promise<unknown> {
  const text = await res.text()
  if (!text) return undefined
  try {
    return JSON.parse(text)
  } catch {
    return undefined
  }
}

function toError(status: number, body: unknown): ApiError {
  const err = (body as { error?: Record<string, unknown> } | undefined)?.error
  if (err && typeof err === 'object' && typeof err.code === 'string') {
    const { code, message, request_id, ...details } = err
    return new ApiError(
      status,
      code,
      typeof message === 'string' ? message : code,
      typeof request_id === 'string' ? request_id : null,
      details,
    )
  }
  return new ApiError(status, `http_${status}`, `Request failed (${status}).`)
}

async function send(method: string, path: string, body: unknown, token: string | null, opts: RequestOptions, auth: boolean) {
  const headers: Record<string, string> = { Accept: 'application/json', ...opts.headers }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  if (token) headers.Authorization = `Bearer ${token}`
  if (opts.idempotencyKey) headers['Idempotency-Key'] = opts.idempotencyKey
  const init: RequestInit = {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
    // /auth/* sets or reads the HttpOnly refresh cookie.
    credentials: auth ? 'include' : 'same-origin',
    signal: opts.signal,
  }
  let res: Response
  try {
    res = await fetch(url(path), init)
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') throw e
    throw new ApiError(0, 'network_error', 'Could not reach the server.')
  }
  const parsed = await parseBody(res)
  if (!res.ok) throw toError(res.status, parsed)
  return parsed as { data: unknown; meta?: Record<string, unknown> } | undefined
}

// ── Refresh: single flight (R35) ────────────────────────────────────────────
//
// The API revokes the whole token family when one refresh token is used
// twice, so two refreshes racing would sign the user out. Every caller that
// needs a refresh shares the one in-flight promise.

type RefreshOutcome = 'ok' | 'rejected' | 'network'
let inflight: Promise<RefreshOutcome> | null = null

async function doRefresh(): Promise<RefreshOutcome> {
  try {
    const env = await send('POST', '/auth/refresh', undefined, null, { headers: { 'X-EBC-CSRF': '1' } }, true)
    useAuth.getState().setSession(env?.data as SessionReply)
    return 'ok'
  } catch (e) {
    if (e instanceof ApiError && e.status === 0) return 'network'
    return 'rejected'
  }
}

/**
 * Exchanges the refresh cookie for a new access token. Concurrent callers
 * share one request. Resolves true when a new session is in the store.
 */
export function refreshSession(): Promise<boolean> {
  return refreshOnce().then((o) => o === 'ok')
}

function refreshOnce(): Promise<RefreshOutcome> {
  if (!inflight) {
    inflight = doRefresh().finally(() => {
      inflight = null
    })
  }
  return inflight
}

async function request(method: string, path: string, body: unknown, opts: RequestOptions = {}) {
  const isAuthRoute = path.startsWith('/auth/')
  const token = useAuth.getState().accessToken
  try {
    return await send(method, path, body, token, opts, isAuthRoute)
  } catch (e) {
    if (!(e instanceof ApiError) || e.status !== 401 || !SESSION_CODES.has(e.code) || CREDENTIAL_ROUTE.test(path)) throw e
    // Another request may already have refreshed while this one was in
    // flight: retry with the newer token instead of refreshing again.
    const current = useAuth.getState().accessToken
    if (current && current !== token) return send(method, path, body, current, opts, false)
    if (!token) throw e // was never signed in: nothing to refresh
    const role = useAuth.getState().user?.role ?? null
    const outcome = await refreshOnce()
    if (outcome === 'network') throw new ApiError(0, 'network_error', 'Could not reach the server.')
    if (outcome !== 'ok') {
      // Only the first request to see the failure signs out; the others
      // find the store already cleared.
      if (useAuth.getState().accessToken === token) {
        useAuth.getState().clear()
        onSessionExpired({ role })
      }
      throw e
    }
    return send(method, path, body, useAuth.getState().accessToken, opts, false)
  }
}

export const api = {
  async get<T>(path: string, opts?: RequestOptions): Promise<T> {
    return (await request('GET', path, undefined, opts))?.data as T
  },
  async getPage<T>(path: string, opts?: RequestOptions): Promise<Page<T>> {
    const env = await request('GET', path, undefined, opts)
    return { data: env?.data as T, meta: env?.meta }
  },
  async post<T>(path: string, body?: unknown, opts?: RequestOptions): Promise<T> {
    return (await request('POST', path, body, opts))?.data as T
  },
  async put<T>(path: string, body?: unknown, opts?: RequestOptions): Promise<T> {
    return (await request('PUT', path, body, opts))?.data as T
  },
  async patch<T>(path: string, body?: unknown, opts?: RequestOptions): Promise<T> {
    return (await request('PATCH', path, body, opts))?.data as T
  },
  async delete<T>(path: string, opts?: RequestOptions): Promise<T> {
    return (await request('DELETE', path, undefined, opts))?.data as T
  },
}

/** Signs out on the server (revokes the refresh family) and locally. */
export async function logout(): Promise<void> {
  try {
    await send('POST', '/auth/logout', undefined, useAuth.getState().accessToken, { headers: { 'X-EBC-CSRF': '1' } }, true)
  } catch {
    // The local session ends regardless; the cookie expires on its own.
  } finally {
    useAuth.getState().clear()
  }
}

/** Test hook: forget any in-flight refresh and the expired handler. */
export function resetApiForTests() {
  inflight = null
  onSessionExpired = () => {}
}
