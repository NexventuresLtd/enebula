import { describe, expect, it, vi } from 'vitest'
import { http, HttpResponse } from 'msw'
import i18n from '../i18n'
import { server, apiError, apiOk } from '../test/server'
import { session } from '../test/fixtures'
import { useAuth } from '../app/auth.store'
import { api, apiTuning, ApiError, logout, setSessionExpiredHandler } from './api'
import { errorMessage } from './errors'

function signIn(token = 'old-token') {
  useAuth.getState().setSession(session('customer', token))
}

/** A promise the test resolves by hand. */
function gate() {
  let open!: () => void
  const p = new Promise<void>((r) => (open = r))
  return { p, open }
}

describe('sign-out wins over an in-flight refresh (finding 1)', () => {
  it('refresh in flight → logout → refresh resolves → still signed out', async () => {
    apiTuning.logoutRefreshWaitMs = 20
    signIn('old-token')
    const refreshGate = gate()
    let refreshStarted!: () => void
    const started = new Promise<void>((r) => (refreshStarted = r))
    server.use(
      http.get('*/api/v1/wallet', () => apiError(401, 'unauthorized')),
      http.post('*/api/v1/auth/refresh', async () => {
        refreshStarted()
        await refreshGate.p
        return apiOk(session('customer', 'resurrected'))
      }),
    )
    const tokensSeen: (string | null)[] = []

    const pending = api.get('/wallet').catch((e: unknown) => e)
    await started
    await logout() // must not wait for the slow refresh forever
    const unsubscribe = useAuth.subscribe((s) => tokensSeen.push(s.accessToken))
    refreshGate.open()
    await pending
    unsubscribe()

    expect(useAuth.getState().accessToken).toBeNull()
    expect(useAuth.getState().status).toBe('anonymous')
    expect(tokensSeen).not.toContain('resurrected')
  })

  it('logout does not hang behind a refresh that never answers', async () => {
    apiTuning.logoutRefreshWaitMs = 20
    signIn('old-token')
    const refreshGate = gate()
    let refreshStarted!: () => void
    const started = new Promise<void>((r) => (refreshStarted = r))
    let logoutCalls = 0
    server.use(
      http.get('*/api/v1/wallet', () => apiError(401, 'unauthorized')),
      http.post('*/api/v1/auth/refresh', async () => {
        refreshStarted()
        await refreshGate.p
        return apiOk(session('customer', 'late'))
      }),
      http.post('*/api/v1/auth/logout', () => {
        logoutCalls++
        return apiOk({ signed_out: true })
      }),
    )
    const pending = api.get('/wallet').catch((e: unknown) => e)
    await started

    const t0 = Date.now()
    await logout()
    expect(Date.now() - t0).toBeLessThan(1000)
    expect(logoutCalls).toBe(1)
    expect(useAuth.getState().accessToken).toBeNull()

    refreshGate.open() // let the stray refresh finish: it must be ignored
    await pending
    expect(useAuth.getState().accessToken).toBeNull()
  })
})

describe('refresh failures that are not a rejection keep the session (R88-3)', () => {
  it.each([
    ['503', () => apiError(503, 'temporarily_unavailable', 'try later'), 503, 'temporarily_unavailable'],
    ['429', () => apiError(429, 'rate_limited', 'slow down'), 429, 'rate_limited'],
    ['500 non-JSON', () => new HttpResponse('oops', { status: 500 }), 500, 'http_500'],
    ['network', () => HttpResponse.error(), 0, 'network_error'],
  ] as const)('refresh %s → retryable error, still signed in, no redirect', async (_n, reply, status, code) => {
    signIn('old-token')
    const expired = vi.fn()
    setSessionExpiredHandler(expired)
    server.use(
      http.get('*/api/v1/wallet', () => apiError(401, 'unauthorized')),
      http.post('*/api/v1/auth/refresh', reply),
    )
    const err = (await api.get('/wallet').catch((e: unknown) => e)) as ApiError
    expect(err).toBeInstanceOf(ApiError)
    expect(err.status).toBe(status)
    expect(err.code).toBe(code)
    expect(useAuth.getState().accessToken).toBe('old-token')
    expect(useAuth.getState().status).toBe('authenticated')
    expect(expired).not.toHaveBeenCalled()
  })

  it.each([
    [401, 'refresh_invalid'],
    [403, 'csrf_required'],
  ])('refresh %i %s → signed out', async (status, code) => {
    signIn('old-token')
    const expired = vi.fn()
    setSessionExpiredHandler(expired)
    server.use(
      http.get('*/api/v1/wallet', () => apiError(401, 'unauthorized')),
      http.post('*/api/v1/auth/refresh', () => apiError(status, code)),
    )
    await expect(api.get('/wallet')).rejects.toMatchObject({ code: 'unauthorized' })
    expect(useAuth.getState().accessToken).toBeNull()
    expect(expired).toHaveBeenCalledTimes(1)
  })
})

describe('replays after a refresh (R88-8)', () => {
  it('a POST replayed after a refresh resends the same Idempotency-Key and body', async () => {
    signIn('old-token')
    const seen: { key: string | null; auth: string | null; body: unknown }[] = []
    server.use(
      http.post('*/api/v1/payments/topups', async ({ request }) => {
        seen.push({ key: request.headers.get('idempotency-key'), auth: request.headers.get('authorization'), body: await request.json() })
        return request.headers.get('authorization') === 'Bearer new-token' ? apiOk({ id: 'p1' }, undefined, 201) : apiError(401, 'unauthorized')
      }),
      http.post('*/api/v1/auth/refresh', () => apiOk(session('customer', 'new-token'))),
    )
    await api.post('/payments/topups', { amount: 5000, channel: 'mtn_momo', phone: '+250780000001' }, { idempotencyKey: 'idem-42' })
    expect(seen).toHaveLength(2)
    expect(seen.map((s) => s.key)).toEqual(['idem-42', 'idem-42'])
    expect(seen[0]!.body).toEqual(seen[1]!.body)
    expect(seen.map((s) => s.auth)).toEqual(['Bearer old-token', 'Bearer new-token'])
  })
})

describe('error messages (R88-6)', () => {
  it('unmapped http_* codes show the generic message, never "Request failed (502)."', () => {
    const t = i18n.t.bind(i18n)
    expect(errorMessage(t, new ApiError(502, 'http_502', 'Request failed (502).'))).toBe('Something went wrong.')
    expect(errorMessage(t, new ApiError(0, 'network_error', 'x'))).toBe('Could not reach the server.')
    expect(errorMessage(t, new ApiError(422, 'some_new_code', 'Server says hi.'))).toBe('Server says hi.')
  })
})
