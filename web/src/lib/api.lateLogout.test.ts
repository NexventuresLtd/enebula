import { describe, expect, it, vi } from 'vitest'
import { http } from 'msw'
import { server, apiError, apiOk } from '../test/server'
import { session } from '../test/fixtures'
import { useAuth } from '../app/auth.store'
import { api, ApiError, logout, setSessionExpiredHandler } from './api'

/** A promise the test resolves by hand. */
function gate() {
  let open!: () => void
  const p = new Promise<void>((r) => (open = r))
  return { p, open }
}

describe('a late 401 after sign-out is not a session event (R96)', () => {
  it('does not start a refresh, does not signal an expired session, and surfaces the 401 to its own caller', async () => {
    useAuth.getState().setSession(session('customer', 'old-token'))
    const expired = vi.fn()
    setSessionExpiredHandler(expired)
    const answer = gate()
    let requestSeen!: () => void
    const seen = new Promise<void>((r) => (requestSeen = r))
    let refreshCalls = 0
    server.use(
      http.get('*/api/v1/wallet', async () => {
        requestSeen()
        await answer.p
        return apiError(401, 'unauthorized')
      }),
      http.post('*/api/v1/auth/refresh', () => {
        refreshCalls++
        return apiOk(session('customer', 'resurrected'))
      }),
    )

    const pending = api.get('/wallet').catch((e: unknown) => e)
    await seen
    await logout() // the person signs out while the request is on its way
    answer.open() // …and the 401 arrives afterwards
    const err = await pending

    expect(err).toBeInstanceOf(ApiError)
    expect((err as ApiError).code).toBe('unauthorized')
    expect(refreshCalls).toBe(0)
    expect(expired).not.toHaveBeenCalled()
    expect(useAuth.getState().accessToken).toBeNull()
    expect(useAuth.getState().status).toBe('anonymous')
  })

  it("never replays a request under another session's token: sign-out then sign-in as someone else while it was in flight", async () => {
    useAuth.getState().setSession(session('customer', 'token-of-first-user'))
    const answer = gate()
    let requestSeen!: () => void
    const seen = new Promise<void>((r) => (requestSeen = r))
    const auths: (string | null)[] = []
    let first = true
    server.use(
      http.get('*/api/v1/wallet', async ({ request }) => {
        auths.push(request.headers.get('authorization'))
        if (first) {
          first = false
          requestSeen()
          await answer.p
          return apiError(401, 'unauthorized')
        }
        return apiOk({ balance: 1 })
      }),
    )

    const pending = api.get('/wallet').catch((e: unknown) => e)
    await seen
    await logout()
    useAuth.getState().setSession(session('customer', 'token-of-second-user', { id: 'someone-else' }))
    answer.open()
    const err = await pending

    expect((err as ApiError).code).toBe('unauthorized')
    expect(auths).toEqual(['Bearer token-of-first-user']) // one attempt only: never resent with the second user's token
    expect(useAuth.getState().accessToken).toBe('token-of-second-user') // and the new session is untouched
  })
})
