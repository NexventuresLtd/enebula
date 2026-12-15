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
  /** Whole seconds from a Retry-After header (429), or null. */
  readonly retryAfter: number | null

  constructor(status: number, code: string, message: string, requestId: string | null = null, details: Record<string, unknown> = {}, retryAfter: number | null = null) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.requestId = requestId
    this.details = details
    this.retryAfter = retryAfter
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
  /** `blob`: a successful answer is returned as a Blob (a file), not parsed as JSON. Errors are always JSON. */
  responseType?: 'json' | 'blob'
  /** Sees the successful answer before its body is read, for a header beside a file. */
  onResponse?: (res: Response) => void
}

/**
 * Only these 401 codes mean "the access token is no longer good" (R44). Any
 * other 401 — wrong_pin, otp_invalid, otp_expired, invalid_credentials — is a
 * normal answer for the caller to show.
 */
/** Any customer endpoint answers 403 with this while the account holds a temporary password. */
export const PASSWORD_CHANGE_REQUIRED = 'password_change_required'

const SESSION_CODES = new Set(['unauthorized', 'token_expired'])

/** Sign-in and cookie routes: a 401 there is never answered by a refresh. */
const CREDENTIAL_ROUTE = /^\/auth\/(otp|staff|login|register|refresh|logout)(\/|$)/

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

/** Retry-After as whole seconds (the API sends seconds, not a date); null when absent or not a positive number. */
function retryAfterSeconds(res: Response): number | null {
  const n = Number(res.headers.get('Retry-After')?.trim())
  return Number.isFinite(n) && n > 0 ? Math.ceil(n) : null
}

function toError(status: number, body: unknown, retryAfter: number | null = null): ApiError {
  const err = (body as { error?: Record<string, unknown> } | undefined)?.error
  if (err && typeof err === 'object' && typeof err.code === 'string') {
    const { code, message, request_id, ...details } = err
    return new ApiError(
      status,
      code,
      typeof message === 'string' ? message : code,
      typeof request_id === 'string' ? request_id : null,
      details,
      retryAfter,
    )
  }
  return new ApiError(status, `http_${status}`, `Request failed (${status}).`, null, {}, retryAfter)
}

type Envelope = { data: unknown; meta?: Record<string, unknown> } | undefined

async function send(method: string, path: string, body: unknown, token: string | null, opts: RequestOptions, auth: boolean): Promise<Envelope | Blob> {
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
  if (res.ok) opts.onResponse?.(res)
  if (res.ok && opts.responseType === 'blob') return await res.blob()
  const parsed = await parseBody(res)
  if (!res.ok) throw toError(res.status, parsed, retryAfterSeconds(res))
  return parsed as Envelope
}

// ── Refresh: single flight (R35) ────────────────────────────────────────────
//
// The API revokes the whole token family when one refresh token is used
// twice, so two refreshes racing would sign the user out. Every caller that
// needs a refresh shares the one in-flight promise.

/**
 * ok: a new session is in the store.
 * rejected: the API refused the refresh cookie (401/403) — the session is over.
 * unavailable: no decision (network, 429, 5xx, anything else) — keep the
 *   session and surface a retryable error.
 * stale: the user signed out while the refresh was in flight; its result was
 *   dropped.
 */
export type RefreshOutcome = 'ok' | 'rejected' | 'unavailable' | 'stale'
export interface RefreshResult {
  outcome: RefreshOutcome
  error?: ApiError
}
let inflight: Promise<RefreshResult> | null = null

/** Tunables (tests shorten them). */
export const apiTuning = {
  /** How long logout waits for an in-flight refresh before going ahead. */
  logoutRefreshWaitMs: 3000,
}
const DEFAULT_TUNING = { ...apiTuning }

async function doRefresh(): Promise<RefreshResult> {
  const generation = useAuth.getState().generation
  try {
    const env = (await send('POST', '/auth/refresh', undefined, null, { headers: { 'X-EBC-CSRF': '1' } }, true)) as Envelope
    // Signed out meanwhile: never bring the session back.
    if (useAuth.getState().generation !== generation) return { outcome: 'stale' }
    useAuth.getState().setSession(env?.data as SessionReply)
    return { outcome: 'ok' }
  } catch (e) {
    const err = e instanceof ApiError ? e : new ApiError(0, 'network_error', 'Could not reach the server.')
    if (err.status === 401 || err.status === 403) return { outcome: 'rejected', error: err }
    return { outcome: 'unavailable', error: err }
  }
}

function refreshOnce(): Promise<RefreshResult> {
  if (!inflight) {
    inflight = doRefresh().finally(() => {
      inflight = null
    })
  }
  return inflight
}

/**
 * Exchanges the refresh cookie for a new access token. Concurrent callers
 * share one request (R35).
 */
export async function refreshSession(): Promise<RefreshOutcome> {
  return (await refreshOnce()).outcome
}

/** As refreshSession, with the error when the outcome is rejected/unavailable. */
export function refreshSessionDetailed(): Promise<RefreshResult> {
  return refreshOnce()
}

async function request(method: string, path: string, body: unknown, opts: RequestOptions = {}): Promise<Envelope | Blob> {
  const isAuthRoute = path.startsWith('/auth/')
  const token = useAuth.getState().accessToken
  // Which sign-in this request belongs to. Signing out bumps it, so an answer
  // that arrives after sign-out (or after someone else signed in) is never a
  // reason to refresh or to replay under another person's token (R96).
  const generation = useAuth.getState().generation
  const sameSession = () => useAuth.getState().generation === generation
  try {
    return await send(method, path, body, token, opts, isAuthRoute)
  } catch (e) {
    // The account must choose a new password first: the whole app routes there (guards.tsx).
    if (e instanceof ApiError && e.status === 403 && e.code === PASSWORD_CHANGE_REQUIRED && token && sameSession()) {
      useAuth.getState().requirePasswordChange()
    }
    if (!(e instanceof ApiError) || e.status !== 401 || !SESSION_CODES.has(e.code) || CREDENTIAL_ROUTE.test(path)) throw e
    // Late 401 after sign-out: the caller gets the error; nothing else happens.
    if (!sameSession() || useAuth.getState().accessToken === null) throw e
    // Another request may already have refreshed while this one was in
    // flight: retry with the newer token instead of refreshing again.
    const current = useAuth.getState().accessToken
    if (current && current !== token) return send(method, path, body, current, opts, false)
    if (!token) throw e // was never signed in: nothing to refresh
    const role = useAuth.getState().user?.role ?? null
    const { outcome, error } = await refreshOnce()
    if (outcome === 'unavailable') throw error ?? e // retryable; still signed in
    if (outcome !== 'ok') {
      // Only the first request to see the failure signs out; the others
      // (and a sign-out that already happened) find the store cleared.
      if (outcome === 'rejected' && sameSession() && useAuth.getState().accessToken === token) {
        useAuth.getState().clear()
        onSessionExpired({ role })
      }
      throw e
    }
    if (!sameSession()) throw e
    // Same method, body and options (so the same Idempotency-Key).
    return send(method, path, body, useAuth.getState().accessToken, opts, false)
  }
}

const envelope = (v: Envelope | Blob): Envelope => v as Envelope

export const api = {
  async get<T>(path: string, opts?: RequestOptions): Promise<T> {
    return envelope(await request('GET', path, undefined, opts))?.data as T
  },
  async getPage<T>(path: string, opts?: RequestOptions): Promise<Page<T>> {
    const env = envelope(await request('GET', path, undefined, opts))
    return { data: env?.data as T, meta: env?.meta }
  },
  /** A file (for example a PDF) fetched with the signed-in person's token: never a bare link. */
  async blob(path: string, opts?: RequestOptions): Promise<Blob> {
    return (await request('GET', path, undefined, { ...opts, responseType: 'blob', headers: { Accept: '*/*', ...opts?.headers } })) as Blob
  },
  /** A POST whose answer is a file (a QR sticker PNG). */
  async postBlob(path: string, body?: unknown, opts?: RequestOptions): Promise<Blob> {
    return (await request('POST', path, body, { ...opts, responseType: 'blob', headers: { Accept: '*/*', ...opts?.headers } })) as Blob
  },
  async post<T>(path: string, body?: unknown, opts?: RequestOptions): Promise<T> {
    return envelope(await request('POST', path, body, opts))?.data as T
  },
  async put<T>(path: string, body?: unknown, opts?: RequestOptions): Promise<T> {
    return envelope(await request('PUT', path, body, opts))?.data as T
  },
  async patch<T>(path: string, body?: unknown, opts?: RequestOptions): Promise<T> {
    return envelope(await request('PATCH', path, body, opts))?.data as T
  },
  async delete<T>(path: string, opts?: RequestOptions): Promise<T> {
    return envelope(await request('DELETE', path, undefined, opts))?.data as T
  },
}

/**
 * Signs out: locally first (so an in-flight refresh can no longer restore the
 * session), then on the server, which revokes the refresh family. A refresh
 * in flight may rotate the cookie, so logout waits briefly for it — never
 * longer than apiTuning.logoutRefreshWaitMs — and then revokes whatever
 * cookie the browser holds.
 */
export async function logout(): Promise<void> {
  const token = useAuth.getState().accessToken
  useAuth.getState().clear()
  const pending = inflight
  if (pending) {
    let timer: ReturnType<typeof setTimeout> | undefined
    await Promise.race([pending, new Promise((r) => (timer = setTimeout(r, apiTuning.logoutRefreshWaitMs)))])
    clearTimeout(timer)
  }
  try {
    await send('POST', '/auth/logout', undefined, token, { headers: { 'X-EBC-CSRF': '1' } }, true)
  } catch {
    // The local session has ended; the cookie expires on its own.
  }
}

/** Test hook: forget any in-flight refresh and the expired handler. */
export function resetApiForTests() {
  inflight = null
  onSessionExpired = () => {}
  Object.assign(apiTuning, DEFAULT_TUNING)
}
