/** A sticker token: 32 random bytes as base64url, always 43 characters (backend/internal/qr). */
const TOKEN = /^[A-Za-z0-9_-]{43}$/

/**
 * The sticker token in what a camera read or a person typed: a link ending in
 * `/c/<token>`, or the token alone. Null for anything else. The link is never
 * opened: only its token is used, on this site, so a foreign code leads nowhere.
 */
export function tokenFromScan(text: string): string | null {
  const s = text.trim()
  if (TOKEN.test(s)) return s
  let url: URL
  try {
    url = new URL(/^https?:\/\//i.test(s) ? s : `https://${s}`)
  } catch {
    return null
  }
  const token = /^\/c\/([^/]+)\/?$/.exec(url.pathname)?.[1]
  return token && TOKEN.test(token) ? token : null
}
