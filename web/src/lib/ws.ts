import { useAuth } from '../app/auth.store'
import { api, API_PREFIX } from './api'

/** A server event (R85): `{topic, type, seq, data}`. */
export interface WsEvent<T = unknown> {
  topic: string
  type: string
  seq: number
  data: T
}

export interface WsOptions {
  /** Called after every successful RE-connect, so the caller re-fetches state it may have missed. */
  onReconnect?: () => void
  /** Connection state, for an optional "reconnecting…" indicator. */
  onStatus?: (status: 'connecting' | 'open' | 'reconnecting' | 'closed') => void
  /** Backoff base and cap (ms). Defaults 500 ms and 30 s. */
  baseDelayMs?: number
  maxDelayMs?: number
  /** Injection points for tests. */
  random?: () => number
  WebSocketImpl?: typeof WebSocket
}

export interface WsConnection {
  close: () => void
}

/**
 * Exponential backoff with full jitter: a random delay in
 * [0, min(max, base·2^attempt)].
 */
export function backoffDelay(attempt: number, o: { baseDelayMs: number; maxDelayMs: number; random: () => number }): number {
  const exp = Math.min(o.maxDelayMs, o.baseDelayMs * 2 ** Math.min(attempt, 30))
  return Math.round(o.random() * exp)
}

function socketUrl(ticket: string): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${window.location.host}${API_PREFIX}/ws?ticket=${encodeURIComponent(ticket)}`
}

/**
 * Opens a live subscription to `topic` (`session:<id>`, `user:<id>`,
 * `station:<id>`). Each (re)connect gets a fresh one-time ticket from
 * POST /ws/ticket, opens GET /ws?ticket=…, and sends
 * `{"op":"subscribe","topic"}`. Dropped connections reconnect with backoff
 * and jitter; after a reconnect `onReconnect` runs so the caller can re-fetch
 * what it missed. Stops when closed or when the user is signed out.
 */
export function connectWs<T = unknown>(topic: string, onEvent: (e: WsEvent<T>) => void, opts: WsOptions = {}): WsConnection {
  const cfg = {
    baseDelayMs: opts.baseDelayMs ?? 500,
    maxDelayMs: opts.maxDelayMs ?? 30_000,
    random: opts.random ?? Math.random,
  }
  const WS = opts.WebSocketImpl ?? WebSocket

  let closed = false
  let attempt = 0
  let everOpened = false
  let socket: WebSocket | null = null
  let timer: ReturnType<typeof setTimeout> | null = null

  const signedIn = () => useAuth.getState().accessToken !== null

  function schedule() {
    if (closed || !signedIn()) {
      opts.onStatus?.('closed')
      return
    }
    opts.onStatus?.('reconnecting')
    const delay = backoffDelay(attempt, cfg)
    attempt++
    timer = setTimeout(() => {
      timer = null
      void open()
    }, delay)
  }

  async function open() {
    if (closed) return
    opts.onStatus?.(everOpened ? 'reconnecting' : 'connecting')
    let ticket: string
    try {
      ticket = (await api.post<{ ticket: string }>('/ws/ticket')).ticket
    } catch {
      schedule()
      return
    }
    if (closed) return

    const ws = new WS(socketUrl(ticket))
    socket = ws
    ws.onopen = () => {
      if (closed) return
      attempt = 0
      ws.send(JSON.stringify({ op: 'subscribe', topic }))
      opts.onStatus?.('open')
      if (everOpened) opts.onReconnect?.()
      everOpened = true
    }
    ws.onmessage = (ev: MessageEvent) => {
      let msg: WsEvent<T>
      try {
        msg = JSON.parse(String(ev.data)) as WsEvent<T>
      } catch {
        return
      }
      if (msg && msg.topic === topic) onEvent(msg)
    }
    ws.onerror = () => {
      // onclose follows and decides about reconnecting.
    }
    ws.onclose = () => {
      if (socket === ws) socket = null
      if (!closed) schedule()
    }
  }

  void open()

  return {
    close() {
      if (closed) return
      closed = true
      if (timer) clearTimeout(timer)
      timer = null
      const ws = socket
      socket = null
      ws?.close(1000)
      opts.onStatus?.('closed')
    },
  }
}
