import { vi } from 'vitest'

/** A WebSocket stand-in the test drives by hand. No real socket is ever opened. */
export class FakeWebSocket {
  static instances: FakeWebSocket[] = []
  readonly url: string
  readyState = 0
  sent: string[] = []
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
    this.readyState = 3
    this.onclose?.({ code: 1000 } as CloseEvent)
  }
  /** The topics this socket subscribed to. */
  get topics(): string[] {
    return this.sent.map((s) => (JSON.parse(s) as { topic: string }).topic)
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
  static get last(): FakeWebSocket {
    return FakeWebSocket.instances[FakeWebSocket.instances.length - 1]!
  }
  /** Installs the fake as the global WebSocket for a test (vitest restores it with unstubAllGlobals). */
  static install() {
    FakeWebSocket.instances = []
    vi.stubGlobal('WebSocket', FakeWebSocket)
  }
}
