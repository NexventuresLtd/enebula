import { useAuth } from '../app/auth.store'
import { api, API_PREFIX, ApiError } from './api'

/** A server event (R85): `{topic, type, seq, data}`. */
export interface WsEvent<T = unknown> {
  topic: string
  type: string
  seq: number
  data: T
}

export interface WsOptions {
  /** Called on EVERY open, right after subscribing (fetch the current state here). */
  onOpen?: () => void
  /** Called after every successful RE-connect, so the caller re-fetches state it may have missed. */
  onReconnect?: () => void
  /** Connection state, for an optional "reconnecting…" indicator. */
  onStatus?: (status: 'connecting' | 'open' | 'reconnecting' | 'closed') => void
  /** Backoff base and cap (ms). Defaults 500 ms and 30 s. */
  baseDelayMs?: number
  maxDelayMs?: number
  /**
   * The backoff resets only once a connection proved healthy: on its first
   * server message, or after it stayed open this long (default 10 s). An
   * open that drops at once keeps backing off.
   */
  stableAfterMs?: number
  /** Injection points for tests. */
  random?: () => number
  WebSocketImpl?: typeof WebSocket
  /** Gets a one-time ticket; default POST /ws/ticket. */
  fetchTicket?: () => Promise<string>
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
 * and jitter; `onOpen` runs on every open and `onReconnect` after each
 * re-connect so the caller can re-fetch what it missed. Stops when closed,
 * when the user is signed out, or when the ticket request is refused with a
 * 4xx other than 401 (retrying cannot help).
 */
export function connectWs<T = unknown>(topic: string, onEvent: (e: WsEvent<T>) => void, opts: WsOptions = {}): WsConnection {
  const cfg = {
    baseDelayMs: opts.baseDelayMs ?? 500,
    maxDelayMs: opts.maxDelayMs ?? 30_000,
    random: opts.random ?? Math.random,
  }
  const stableAfterMs = opts.stableAfterMs ?? 10_000
  const WS = opts.WebSocketImpl ?? WebSocket
  const fetchTicket = opts.fetchTicket ?? (async () => (await api.post<{ ticket: string }>('/ws/ticket')).ticket)

  let closed = false
  let attempt = 0
  let everOpened = false
  let socket: WebSocket | null = null
  let timer: ReturnType<typeof setTimeout> | null = null
  let stableTimer: ReturnType<typeof setTimeout> | null = null

  function clearStable() {
    if (stableTimer) clearTimeout(stableTimer)
    stableTimer = null
  }

  function stop() {
    closed = true
    if (timer) clearTimeout(timer)
    timer = null
    clearStable()
    opts.onStatus?.('closed')
  }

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
      ticket = await fetchTicket()
    } catch (e) {
      if (closed) return
      // A refusal (403 forbidden, 404 …) will not change by retrying.
      if (e instanceof ApiError && e.status >= 400 && e.status < 500 && e.status !== 401 && e.status !== 429) {
        stop()
        return
      }
      schedule()
      return
    }
    if (closed) return

    const ws = new WS(socketUrl(ticket))
    socket = ws
    ws.onopen = () => {
      if (closed) return
      ws.send(JSON.stringify({ op: 'subscribe', topic }))
      clearStable()
      stableTimer = setTimeout(() => {
        stableTimer = null
        attempt = 0
      }, stableAfterMs)
      opts.onStatus?.('open')
      opts.onOpen?.()
      if (everOpened) opts.onReconnect?.()
      everOpened = true
    }
    ws.onmessage = (ev: MessageEvent) => {
      // The server answered: the connection is healthy.
      attempt = 0
      clearStable()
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
      clearStable()
      if (!closed) schedule()
    }
  }

  void open()

  return {
    close() {
      if (closed) return
      const ws = socket
      socket = null
      stop()
      ws?.close(1000)
    },
  }
}
