import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { http } from 'msw'
import { waitFor } from '@testing-library/react'
import { server, apiOk } from '../test/server'
import { session } from '../test/fixtures'
import { useAuth } from '../app/auth.store'
import { ApiError } from './api'
import { connectWs, backoffDelay } from './ws'

/** A WebSocket stand-in the test drives by hand. */
class FakeWebSocket {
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

const last = () => FakeWebSocket.instances[FakeWebSocket.instances.length - 1]!

/** Settles pending promise callbacks without moving fake time. */
async function microtasks() {
  for (let i = 0; i < 10; i++) await Promise.resolve()
}

beforeEach(() => {
  FakeWebSocket.instances = []
  useAuth.getState().setSession(session('customer', 'tok'))
})
afterEach(() => {
  vi.useRealTimers()
})

describe('connectWs against the API (MSW, no timers involved)', () => {
  it('gets a ticket, opens /api/v1/ws?ticket=, subscribes and delivers only its topic', async () => {
    server.use(http.post('*/api/v1/ws/ticket', () => apiOk({ ticket: 't1' })))
    const onEvent = vi.fn()
    const onOpen = vi.fn()
    const conn = connectWs('session:abc', onEvent, { WebSocketImpl: FakeWebSocket as never, onOpen })
    await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1))

    const ws = last()
    expect(ws.url).toBe('ws://localhost:3000/api/v1/ws?ticket=t1')
    ws.serverOpen()
    expect(JSON.parse(ws.sent[0]!)).toEqual({ op: 'subscribe', topic: 'session:abc' })
    expect(onOpen).toHaveBeenCalledTimes(1)

    ws.serverMessage({ topic: 'session:abc', type: 'session.updated', seq: 1, data: { id: 'abc' } })
    ws.serverMessage({ topic: 'session:other', type: 'session.updated', seq: 2, data: {} })
    expect(onEvent).toHaveBeenCalledTimes(1)
    expect(onEvent).toHaveBeenCalledWith({ topic: 'session:abc', type: 'session.updated', seq: 1, data: { id: 'abc' } })
    conn.close()
  })
})

describe('connectWs reconnection (fake timers)', () => {
  function setup(opts: { fetchTicket?: () => Promise<string>; stableAfterMs?: number } = {}) {
    vi.useFakeTimers()
    let n = 0
    const fetchTicket = opts.fetchTicket ?? (async () => `t${++n}`)
    const onReconnect = vi.fn()
    const onOpen = vi.fn()
    const conn = connectWs('session:abc', vi.fn(), {
      WebSocketImpl: FakeWebSocket as never,
      fetchTicket,
      onReconnect,
      onOpen,
      random: () => 1, // delay = full window, deterministic
      baseDelayMs: 100,
      maxDelayMs: 1000,
      stableAfterMs: opts.stableAfterMs ?? 10_000,
    })
    return { conn, onReconnect, onOpen }
  }

  it('reconnects after the backoff with a fresh ticket, resubscribes, calls onOpen every time and onReconnect after the first', async () => {
    const { conn, onReconnect, onOpen } = setup()
    await microtasks()
    last().serverOpen()
    expect(onOpen).toHaveBeenCalledTimes(1)
    expect(onReconnect).not.toHaveBeenCalled()

    last().serverDrop()
    await vi.advanceTimersByTimeAsync(99)
    expect(FakeWebSocket.instances).toHaveLength(1) // still waiting (delay 100 ms)
    await vi.advanceTimersByTimeAsync(1)
    await microtasks()
    expect(FakeWebSocket.instances).toHaveLength(2)
    expect(last().url).toContain('ticket=t2')
    last().serverOpen()
    expect(JSON.parse(last().sent[0]!)).toEqual({ op: 'subscribe', topic: 'session:abc' })
    expect(onOpen).toHaveBeenCalledTimes(2)
    expect(onReconnect).toHaveBeenCalledTimes(1)
    conn.close()
  })

  it('an open that drops before any message does not reset the backoff (no tight loop)', async () => {
    const { conn } = setup()
    await microtasks()
    // connect, open, drop immediately — three times
    const delays: number[] = []
    for (let i = 0; i < 3; i++) {
      last().serverOpen()
      last().serverDrop()
      const before = FakeWebSocket.instances.length
      let waited = 0
      while (FakeWebSocket.instances.length === before && waited < 5000) {
        await vi.advanceTimersByTimeAsync(10)
        await microtasks()
        waited += 10
      }
      delays.push(waited)
    }
    expect(delays).toEqual([100, 200, 400]) // grows: open alone is not success
    conn.close()
  })

  it('the first server message resets the backoff', async () => {
    const { conn } = setup()
    await microtasks()
    last().serverOpen()
    last().serverDrop()
    await vi.advanceTimersByTimeAsync(100) // attempt 0 → 100 ms
    await microtasks()
    last().serverOpen()
    last().serverMessage({ topic: 'session:abc', type: 'session.updated', seq: 1, data: {} })
    last().serverDrop()
    const before = FakeWebSocket.instances.length
    await vi.advanceTimersByTimeAsync(100) // reset → 100 ms again, not 200
    await microtasks()
    expect(FakeWebSocket.instances.length).toBe(before + 1)
    conn.close()
  })

  it('a connection that stays open for stableAfterMs also resets the backoff', async () => {
    const { conn } = setup({ stableAfterMs: 5000 })
    await microtasks()
    last().serverOpen()
    last().serverDrop()
    await vi.advanceTimersByTimeAsync(100)
    await microtasks()
    last().serverOpen()
    await vi.advanceTimersByTimeAsync(5000) // stable
    last().serverDrop()
    const before = FakeWebSocket.instances.length
    await vi.advanceTimersByTimeAsync(100)
    await microtasks()
    expect(FakeWebSocket.instances.length).toBe(before + 1)
    conn.close()
  })

  it('close() stops reconnecting and closes the socket', async () => {
    const { conn } = setup()
    await microtasks()
    const ws = last()
    ws.serverOpen()
    conn.close()
    expect(ws.closedByClient).toBe(true)
    await vi.advanceTimersByTimeAsync(10_000)
    await microtasks()
    expect(FakeWebSocket.instances).toHaveLength(1)
  })

  it('close() while the ticket is still being fetched never opens a socket', async () => {
    let release!: (t: string) => void
    const { conn } = setup({ fetchTicket: () => new Promise<string>((r) => (release = r)) })
    conn.close()
    release('late')
    await microtasks()
    expect(FakeWebSocket.instances).toHaveLength(0)
  })

  it('retries with backoff when the ticket request fails with 5xx/network, then connects', async () => {
    let calls = 0
    const { conn } = setup({
      fetchTicket: async () => {
        calls++
        if (calls === 1) throw new ApiError(503, 'temporarily_unavailable', 'x')
        if (calls === 2) throw new ApiError(0, 'network_error', 'x')
        return 'ok'
      },
    })
    await microtasks()
    await vi.advanceTimersByTimeAsync(100) // retry 1
    await microtasks()
    await vi.advanceTimersByTimeAsync(200) // retry 2
    await microtasks()
    expect(calls).toBe(3)
    expect(FakeWebSocket.instances).toHaveLength(1)
    expect(last().url).toContain('ticket=ok')
    conn.close()
  })

  it('gives up when the ticket request answers a 4xx other than 401', async () => {
    let calls = 0
    const onStatus = vi.fn()
    vi.useFakeTimers()
    connectWs('station:x', vi.fn(), {
      WebSocketImpl: FakeWebSocket as never,
      fetchTicket: async () => {
        calls++
        throw new ApiError(403, 'forbidden', 'no')
      },
      onStatus,
      random: () => 1,
      baseDelayMs: 100,
    })
    await microtasks()
    await vi.advanceTimersByTimeAsync(60_000)
    await microtasks()
    expect(calls).toBe(1)
    expect(FakeWebSocket.instances).toHaveLength(0)
    expect(onStatus).toHaveBeenLastCalledWith('closed')
  })

  it('keeps retrying after a ticket 401 (the API client refreshes; signed-out users stop anyway)', async () => {
    let calls = 0
    const { conn } = setup({
      fetchTicket: async () => {
        calls++
        if (calls === 1) throw new ApiError(401, 'unauthorized', 'x')
        return 'ok'
      },
    })
    await microtasks()
    await vi.advanceTimersByTimeAsync(100)
    await microtasks()
    expect(calls).toBe(2)
    expect(FakeWebSocket.instances).toHaveLength(1)
    conn.close()
  })

  it('stops reconnecting once the user is signed out', async () => {
    const { conn } = setup()
    await microtasks()
    last().serverOpen()
    useAuth.getState().clear()
    last().serverDrop()
    await vi.advanceTimersByTimeAsync(10_000)
    await microtasks()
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
