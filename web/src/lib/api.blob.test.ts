import { describe, expect, it } from 'vitest'
import { http, HttpResponse } from 'msw'
import { server, apiError, apiOk } from '../test/server'
import { session } from '../test/fixtures'
import { useAuth } from '../app/auth.store'
import { api, ApiError } from './api'

const PDF = new Uint8Array([0x25, 0x50, 0x44, 0x46, 0x2d, 0x31, 0x2e, 0x34]) // "%PDF-1.4"

describe('api.blob: a file fetched with the signed-in token', () => {
  it('sends the bearer token and returns the bytes as a Blob', async () => {
    useAuth.getState().setSession(session('customer', 'tok-1'))
    let auth: string | null = null
    server.use(
      http.get('*/api/v1/receipts/r1/pdf', ({ request }) => {
        auth = request.headers.get('authorization')
        return new HttpResponse(PDF, { headers: { 'Content-Type': 'application/pdf' } })
      }),
    )
    const blob = await api.blob('/receipts/r1/pdf')
    expect(auth).toBe('Bearer tok-1')
    expect(blob.type).toBe('application/pdf')
    expect(new Uint8Array(await blob.arrayBuffer())).toEqual(PDF)
  })

  it('refreshes once on an expired token, like every other request', async () => {
    useAuth.getState().setSession(session('customer', 'old'))
    const seen: (string | null)[] = []
    server.use(
      http.get('*/api/v1/receipts/r1/pdf', ({ request }) => {
        seen.push(request.headers.get('authorization'))
        return request.headers.get('authorization') === 'Bearer fresh' ? new HttpResponse(PDF, { headers: { 'Content-Type': 'application/pdf' } }) : apiError(401, 'token_expired')
      }),
      http.post('*/api/v1/auth/refresh', () => apiOk(session('customer', 'fresh'))),
    )
    await api.blob('/receipts/r1/pdf')
    expect(seen).toEqual(['Bearer old', 'Bearer fresh'])
  })

  it('an error answer is still the JSON error envelope', async () => {
    useAuth.getState().setSession(session('customer', 'tok-1'))
    server.use(http.get('*/api/v1/receipts/r9/pdf', () => apiError(404, 'not_found')))
    const err = (await api.blob('/receipts/r9/pdf').catch((e: unknown) => e)) as ApiError
    expect(err).toBeInstanceOf(ApiError)
    expect(err.code).toBe('not_found')
    expect(err.status).toBe(404)
  })
})
