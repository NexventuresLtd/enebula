import { ApiError } from '../../lib/api'

/** A fresh random key for an Idempotency-Key header. */
export function newIdempotencyKey(): string {
  const c = globalThis.crypto
  if (c?.randomUUID) return c.randomUUID()
  const bytes = new Uint8Array(16)
  c.getRandomValues(bytes)
  return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
}

/**
 * One Idempotency-Key per user intent. The same key is sent again when the
 * intent is retried after an outcome the person cannot know (no answer, a
 * server error): the server then returns the first result instead of doing it
 * twice. The key is dropped when the server has answered (`settle`) or when
 * the request itself changes (a different `fingerprint`).
 */
export class IntentKey {
  private key: string | null = null
  private fingerprint = ''

  get(fingerprint = ''): string {
    if (this.key === null || this.fingerprint !== fingerprint) {
      this.key = newIdempotencyKey()
      this.fingerprint = fingerprint
    }
    return this.key
  }

  settle(): void {
    this.key = null
  }
}

/**
 * The server read the request and refused it (a 4xx answer): nothing was done,
 * so the next try is a new intent. No answer (network error) or a 5xx is NOT
 * definitive: the outcome is unknown and a retry must reuse the key.
 */
export function isDefinitiveRefusal(err: unknown): boolean {
  return err instanceof ApiError && err.status >= 400 && err.status < 500
}
