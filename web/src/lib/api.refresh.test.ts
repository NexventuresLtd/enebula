import { describe, expect, it, vi } from 'vitest'
import { http, HttpResponse } from 'msw'
import { server, apiError, apiOk } from '../test/server'
import { session } from '../test/fixtures'
import { useAuth } from '../app/auth.store'
import { api, ApiError, logout, setSessionExpiredHandler } from './api'

function signIn(token = 'old-token') {
  useAuth.getState().setSession(session('customer', token))
}

describe('api client: refresh on 401', () => {
  it('401 unauthorized → one refresh → retries the request with the new token', async () => {
    signIn('old-token')
    const seen: (string | null)[] = []
    let refreshes = 0
    server.use(
      http.get('*/api/v1/wallet', ({ request }) => {
        const auth = request.headers.get('authorization')
        seen.push(auth)
        if (auth === 'Bearer new-token') return apiOk({ balance: { total: 7000 } })
        return apiError(401, 'unauthorized', 'Please sign in again.')
      }),
      http.post('*/api/v1/auth/refresh', () => {
        refreshes++
        return apiOk(session('customer', 'new-token'))
      }),
    )

    const data = await api.get<{ balance: { total: number } }>('/wallet')

    expect(data.balance.total).toBe(7000)
    expect(refreshes).toBe(1)
    expect(seen).toEqual(['Bearer old-token', 'Bearer new-token'])
    expect(useAuth.getState().accessToken).toBe('new-token')
  })

  it('also refreshes on 401 token_expired', async () => {
    signIn('old-token')
    let refreshes = 0
    server.use(
      http.get('*/api/v1/auth/me', ({ request }) =>
        request.headers.get('authorization') === 'Bearer new-token'
          ? apiOk({ id: 'x' })
          : apiError(401, 'token_expired'),
      ),
      http.post('*/api/v1/auth/refresh', () => {
        refreshes++
        return apiOk(session('customer', 'new-token'))
      }),
    )
    await expect(api.get('/auth/me')).resolves.toEqual({ id: 'x' })
    expect(refreshes).toBe(1)
  })

  it('single-flight: three concurrent 401s cause exactly one refresh call', async () => {
    signIn('old-token')
    let refreshes = 0
    server.use(
      http.get('*/api/v1/things/:n', ({ request, params }) =>
        request.headers.get('authorization') === 'Bearer new-token'
          ? apiOk({ n: Number(params.n) })
          : apiError(401, 'unauthorized'),
      ),
      http.post('*/api/v1/auth/refresh', async () => {
        refreshes++
        await new Promise((r) => setTimeout(r, 20))
        return apiOk(session('customer', 'new-token'))
      }),
    )

    const results = await Promise.all([api.get('/things/1'), api.get('/things/2'), api.get('/things/3')])

    expect(results).toEqual([{ n: 1 }, { n: 2 }, { n: 3 }])
    expect(refreshes).toBe(1)
  })

  it('a 401 that arrives after another request already refreshed retries without a second refresh', async () => {
    signIn('old-token')
    let refreshes = 0
    let releaseSlow!: () => void
    const slowGate = new Promise<void>((r) => (releaseSlow = r))
    server.use(
      http.get('*/api/v1/fast', ({ request }) =>
        request.headers.get('authorization') === 'Bearer new-token' ? apiOk('fast') : apiError(401, 'unauthorized'),
      ),
      http.get('*/api/v1/slow', async ({ request }) => {
        const auth = request.headers.get('authorization')
        if (auth === 'Bearer new-token') return apiOk('slow')
        await slowGate // answers 401 only after the fast request's refresh has finished
        return apiError(401, 'unauthorized')
      }),
      http.post('*/api/v1/auth/refresh', () => {
        refreshes++
        return apiOk(session('customer', 'new-token'))
      }),
    )
    const slow = api.get('/slow')
    await expect(api.get('/fast')).resolves.toBe('fast')
    releaseSlow()
    await expect(slow).resolves.toBe('slow')
    expect(refreshes).toBe(1)
  })

  it('wrong_pin 401 is a domain error: no refresh, no sign-out, error carries attempts_left', async () => {
    signIn('tok')
    const refresh = vi.fn(() => apiOk(session('customer', 'other')))
    const expired = vi.fn()
    setSessionExpiredHandler(expired)
    server.use(
      http.post('*/api/v1/wallet/pin/verify', () =>
        apiError(401, 'wrong_pin', 'That PIN is not correct.', { attempts_left: 2 }),
      ),
      http.post('*/api/v1/auth/refresh', refresh),
    )

    const err = await api.post('/wallet/pin/verify', { pin: '1111' }).catch((e: unknown) => e)

    expect(err).toBeInstanceOf(ApiError)
    expect((err as ApiError).code).toBe('wrong_pin')
    expect((err as ApiError).status).toBe(401)
    expect((err as ApiError).details.attempts_left).toBe(2)
    expect(refresh).not.toHaveBeenCalled()
    expect(expired).not.toHaveBeenCalled()
    expect(useAuth.getState().accessToken).toBe('tok')
  })

  it('otp_invalid 401 does not refresh either', async () => {
    const refresh = vi.fn(() => apiOk(session('customer')))
    server.use(
      http.post('*/api/v1/auth/otp/verify', () => apiError(401, 'otp_invalid')),
      http.post('*/api/v1/auth/refresh', refresh),
    )
    await expect(api.post('/auth/otp/verify', { phone: '+250788123456', code: '000000' })).rejects.toMatchObject({
      code: 'otp_invalid',
    })
    expect(refresh).not.toHaveBeenCalled()
  })

  it('refresh failure signs out (clears the token) and calls the session-expired handler once', async () => {
    signIn('old-token')
    const expired = vi.fn()
    setSessionExpiredHandler(expired)
    server.use(
      http.get('*/api/v1/wallet', () => apiError(401, 'unauthorized')),
      http.post('*/api/v1/auth/refresh', () => apiError(401, 'refresh_reuse_detected')),
    )

    await expect(api.get('/wallet')).rejects.toMatchObject({ status: 401, code: 'unauthorized' })

    expect(useAuth.getState().accessToken).toBeNull()
    expect(useAuth.getState().status).toBe('anonymous')
    expect(expired).toHaveBeenCalledTimes(1)
    expect(expired).toHaveBeenCalledWith({ role: 'customer' })
  })

  it('sends X-EBC-CSRF: 1 and includes credentials on refresh and logout', async () => {
    signIn('old-token')
    const csrf: Record<string, string | null> = {}
    server.use(
      http.get('*/api/v1/wallet', ({ request }) =>
        request.headers.get('authorization') === 'Bearer new-token' ? apiOk({}) : apiError(401, 'unauthorized'),
      ),
      http.post('*/api/v1/auth/refresh', ({ request }) => {
        csrf.refresh = request.headers.get('x-ebc-csrf')
        return apiOk(session('customer', 'new-token'))
      }),
      http.post('*/api/v1/auth/logout', ({ request }) => {
        csrf.logout = request.headers.get('x-ebc-csrf')
        return apiOk({ signed_out: true })
      }),
    )
    const fetchSpy = vi.spyOn(globalThis, 'fetch')

    await api.get('/wallet')
    await logout()

    expect(csrf).toEqual({ refresh: '1', logout: '1' })
    const authCalls = fetchSpy.mock.calls.filter(([input]) => String(input instanceof Request ? input.url : input).includes('/auth/'))
    expect(authCalls.length).toBe(2)
    for (const [, init] of authCalls) expect(init?.credentials).toBe('include')
    expect(useAuth.getState().accessToken).toBeNull()
  })

  it('never writes the access token to localStorage or sessionStorage', async () => {
    const setItem = vi.spyOn(Storage.prototype, 'setItem')
    server.use(http.post('*/api/v1/auth/otp/verify', () => apiOk(session('customer', 'secret-access-token'))))

    const data = await api.post<ReturnType<typeof session>>('/auth/otp/verify', { phone: '+250788123456', code: '123456' })
    useAuth.getState().setSession(data)

    expect(useAuth.getState().accessToken).toBe('secret-access-token')
    for (const call of setItem.mock.calls) expect(String(call[1])).not.toContain('secret-access-token')
    const dump = JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage })
    expect(dump).not.toContain('secret-access-token')
  })
})

describe('api client: envelope parsing', () => {
  it('returns data on success and data+meta through getPage', async () => {
    server.use(
      http.get('*/api/v1/wallet/ledger', () => apiOk([{ id: 1 }], { total: 1, limit: 20, offset: 0 })),
    )
    await expect(api.getPage('/wallet/ledger?limit=20&offset=0')).resolves.toEqual({
      data: [{ id: 1 }],
      meta: { total: 1, limit: 20, offset: 0 },
    })
  })

  it('maps the error envelope to ApiError with code, message and request id', async () => {
    server.use(
      http.post('*/api/v1/payments/topups', () =>
        apiError(422, 'amount_too_low', 'The minimum top-up is 5000 RWF.'),
      ),
    )
    const err = (await api.post('/payments/topups', { amount: 1 }).catch((e: unknown) => e)) as ApiError
    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 422, code: 'amount_too_low', message: 'The minimum top-up is 5000 RWF.', requestId: 'req-test' })
  })

  it('a non-JSON error body becomes a generic http error, not a crash', async () => {
    server.use(http.get('*/api/v1/broken', () => new HttpResponse('<html>bad gateway</html>', { status: 502 })))
    await expect(api.get('/broken')).rejects.toMatchObject({ status: 502, code: 'http_502' })
  })

  it('a network failure becomes ApiError network_error', async () => {
    server.use(http.get('*/api/v1/offline', () => HttpResponse.error()))
    await expect(api.get('/offline')).rejects.toMatchObject({ status: 0, code: 'network_error' })
  })

  it('sends the Idempotency-Key header when given', async () => {
    let key: string | null = null
    server.use(
      http.post('*/api/v1/payments/topups', ({ request }) => {
        key = request.headers.get('idempotency-key')
        return apiOk({ id: 'p1' }, undefined, 201)
      }),
    )
    await api.post('/payments/topups', { amount: 5000 }, { idempotencyKey: 'k-123' })
    expect(key).toBe('k-123')
  })
})
