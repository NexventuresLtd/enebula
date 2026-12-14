import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { http } from 'msw'
import { server, apiOk, apiError } from '../test/server'
import { session } from '../test/fixtures'
import { useAuth } from '../app/auth.store'
import { connectWs, backoffDelay } from './ws'

/** A WebSocket stand-in the test drives by hand. */
class FakeWebSocket {
  static OPEN = 1
  static instances: FakeWebSocket[] = []
  readonly url: string
  readyState = 0
  sent: string[] = []
  closedByClient = false
  onopen: ((ev: Event) => void) | null = null
  onmessage: ((ev: MessageEvent) => void) | null = null
  onclose: ((ev: CloseEvent) => void) | null = null
  onerror: ((ev: Event) => void) | null = null
  constructor(url: string) {
    this.url = url
    FakeWebSocket.instances.push(this)
  }
  send(data: string) {
    this.sent.push(data)
  }
  close() {
    this.closedByClient = true
    this.readyState = 3
    this.onclose?.({ code: 1000 } as CloseEvent)
  }
  // test controls
  serverOpen() {
    this.readyState = 1
    this.onopen?.(new Event('open'))
  }
  serverMessage(msg: unknown) {
    this.onmessage?.({ data: JSON.stringify(msg) } as MessageEvent)
  }
  serverDrop() {
    this.readyState = 3
    this.onclose?.({ code: 1006 } as CloseEvent)
  }
}

let tickets = 0
beforeEach(() => {
  FakeWebSocket.instances = []
  tickets = 0
  useAuth.getState().setSession(session('customer', 'tok'))
  server.use(
    http.post('*/api/v1/ws/ticket', ({ request }) => {
      if (request.headers.get('authorization') !== 'Bearer tok') return apiError(401, 'unauthorized')
      tickets++
      return apiOk({ ticket: `t${tickets}` })
    }),
  )
})
afterEach(() => {
  vi.useRealTimers()
})

async function flush() {
  // let the ticket fetch (MSW) settle
  for (let i = 0; i < 20; i++) await new Promise((r) => setTimeout(r, 0))
}

describe('connectWs', () => {
  it('gets a ticket, opens /api/v1/ws?ticket=, subscribes to the topic and delivers its events', async () => {
    const onEvent = vi.fn()
    const conn = connectWs('session:abc', onEvent, { WebSocketImpl: FakeWebSocket as never })
    await flush()

    const ws = FakeWebSocket.instances[0]!
    expect(ws.url).toBe('ws://localhost:3000/api/v1/ws?ticket=t1')
    ws.serverOpen()
    expect(JSON.parse(ws.sent[0]!)).toEqual({ op: 'subscribe', topic: 'session:abc' })

    ws.serverMessage({ topic: 'session:abc', type: 'session.updated', seq: 1, data: { id: 'abc' } })
    ws.serverMessage({ topic: 'session:other', type: 'session.updated', seq: 2, data: {} })
    expect(onEvent).toHaveBeenCalledTimes(1)
    expect(onEvent).toHaveBeenCalledWith({ topic: 'session:abc', type: 'session.updated', seq: 1, data: { id: 'abc' } })
    conn.close()
  })

  it('reconnects after a drop with a fresh ticket, resubscribes and calls onReconnect to re-fetch', async () => {
    const onReconnect = vi.fn()
    const conn = connectWs('session:abc', vi.fn(), {
      WebSocketImpl: FakeWebSocket as never,
      onReconnect,
      random: () => 0.5,
      baseDelayMs: 100,
    })
    await flush()
    FakeWebSocket.instances[0]!.serverOpen()
    expect(onReconnect).not.toHaveBeenCalled() // first connect is not a reconnect

    FakeWebSocket.instances[0]!.serverDrop()
    expect(FakeWebSocket.instances).toHaveLength(1) // waits for the backoff first
    await new Promise((r) => setTimeout(r, 80)) // delay = 0.5 * 100 = 50 ms
    await flush()

    expect(FakeWebSocket.instances).toHaveLength(2)
    const ws2 = FakeWebSocket.instances[1]!
    expect(ws2.url).toContain('ticket=t2')
    ws2.serverOpen()
    expect(JSON.parse(ws2.sent[0]!)).toEqual({ op: 'subscribe', topic: 'session:abc' })
    expect(onReconnect).toHaveBeenCalledTimes(1)
    conn.close()
  })

  it('close() stops reconnecting and closes the socket', async () => {
    const conn = connectWs('user:1', vi.fn(), { WebSocketImpl: FakeWebSocket as never, baseDelayMs: 10, random: () => 1 })
    await flush()
    const ws = FakeWebSocket.instances[0]!
    ws.serverOpen()
    conn.close()
    expect(ws.closedByClient).toBe(true)
    await new Promise((r) => setTimeout(r, 50))
    await flush()
    expect(FakeWebSocket.instances).toHaveLength(1)
  })

  it('close() while the ticket is still being fetched never opens a socket', async () => {
    const conn = connectWs('user:1', vi.fn(), { WebSocketImpl: FakeWebSocket as never })
    conn.close()
    await flush()
    expect(FakeWebSocket.instances).toHaveLength(0)
  })

  it('retries with backoff when the ticket request fails, then connects', async () => {
    let fail = 2
    server.use(
      http.post('*/api/v1/ws/ticket', () => {
        if (fail-- > 0) return apiError(503, 'temporarily_unavailable')
        return apiOk({ ticket: 'ok' })
      }),
    )
    const conn = connectWs('user:1', vi.fn(), { WebSocketImpl: FakeWebSocket as never, baseDelayMs: 5, random: () => 1 })
    await new Promise((r) => setTimeout(r, 60))
    await flush()
    expect(FakeWebSocket.instances).toHaveLength(1)
    expect(FakeWebSocket.instances[0]!.url).toContain('ticket=ok')
    conn.close()
  })

  it('stops reconnecting once the user is signed out', async () => {
    const conn = connectWs('user:1', vi.fn(), { WebSocketImpl: FakeWebSocket as never, baseDelayMs: 5, random: () => 1 })
    await flush()
    FakeWebSocket.instances[0]!.serverOpen()
    useAuth.getState().clear()
    FakeWebSocket.instances[0]!.serverDrop()
    await new Promise((r) => setTimeout(r, 40))
    await flush()
    expect(FakeWebSocket.instances).toHaveLength(1)
    conn.close()
  })
})

describe('backoffDelay', () => {
  it('is exponential with full jitter and capped', () => {
    expect(backoffDelay(0, { baseDelayMs: 500, maxDelayMs: 30_000, random: () => 1 })).toBe(500)
    expect(backoffDelay(3, { baseDelayMs: 500, maxDelayMs: 30_000, random: () => 1 })).toBe(4000)
    expect(backoffDelay(20, { baseDelayMs: 500, maxDelayMs: 30_000, random: () => 1 })).toBe(30_000)
    expect(backoffDelay(1000, { baseDelayMs: 500, maxDelayMs: 30_000, random: () => 1 })).toBe(30_000)
    expect(backoffDelay(3, { baseDelayMs: 500, maxDelayMs: 30_000, random: () => 0 })).toBe(0)
    expect(backoffDelay(3, { baseDelayMs: 500, maxDelayMs: 30_000, random: () => 0.25 })).toBe(1000)
  })
})
