/**
 * An image URL that is safe to put in `<img src>`: an absolute `https:` URL
 * with a host and no credentials, or a same-origin path that starts with a
 * single slash. Everything else (`http:`, protocol-relative `//host/…`,
 * `/\host`, `javascript:`, `data:`, `blob:`, relative paths, anything with
 * whitespace, control characters or backslashes) is refused with null.
 */
export function safeImageUrl(url: unknown): string | null {
  if (typeof url !== 'string' || url === '') return null
  // Browsers strip tabs and newlines inside URLs and read "\" as "/": never let either through
  // (nor spaces or other control characters; a URL with those is not one we show).
  for (let i = 0; i < url.length; i++) {
    const c = url.charCodeAt(i)
    if (c <= 0x20 || c === 0x7f || c === 0x5c) return null
  }
  if (/^\/[^/]/.test(url)) return url // "/media/a.jpg", not "//host/a.jpg"
  if (/^https:\/\/[^/]/i.test(url)) {
    try {
      const u = new URL(url)
      if (u.protocol === 'https:' && u.hostname !== '' && u.username === '' && u.password === '') return url
    } catch {
      return null
    }
  }
  return null
}
