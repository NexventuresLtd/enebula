import { describe, expect, it } from 'vitest'
import { safeImageUrl } from './safeUrl'

describe('safeImageUrl: only absolute https URLs or single-slash same-origin paths', () => {
  it.each([
    ['https://cdn.example.test/a.jpg', 'https://cdn.example.test/a.jpg'],
    ['HTTPS://CDN.EXAMPLE.TEST/a.jpg', 'HTTPS://CDN.EXAMPLE.TEST/a.jpg'],
    ['https://cdn.example.test:8443/a/b.png?x=1#y', 'https://cdn.example.test:8443/a/b.png?x=1#y'],
    ['/media/b.jpg', '/media/b.jpg'],
    ['/media/../b.jpg', '/media/../b.jpg'],
    ['/a', '/a'],
  ])('accepts %s', (input, out) => {
    expect(safeImageUrl(input)).toBe(out)
  })

  it.each([
    ['plain http', 'http://cdn.example.test/a.jpg'],
    ['protocol-relative', '//evil.example/a.jpg'],
    ['protocol-relative with backslashes', '\\\\evil.example\\a.jpg'],
    ['slash then backslash (browsers read it as //)', '/\\evil.example/a.jpg'],
    ['javascript:', 'javascript:alert(1)'],
    ['JavaScript: mixed case', 'JaVaScRiPt:alert(1)'],
    ['data:', 'data:image/png;base64,AAAA'],
    ['blob:', 'blob:https://cdn.example.test/1234'],
    ['file:', 'file:///etc/passwd'],
    ['ftp:', 'ftp://cdn.example.test/a.jpg'],
    ['relative path', 'media/b.jpg'],
    ['dot-relative path', './b.jpg'],
    ['a bare slash', '/'],
    ['empty', ''],
    ['whitespace only', '   '],
    ['leading space before https', ' https://cdn.example.test/a.jpg'],
    ['tab inside the scheme', 'ht\ttps://cdn.example.test/a.jpg'],
    ['leading tab before a protocol-relative URL', '\t//evil.example/a.jpg'],
    ['newline in a path', '/media/\nb.jpg'],
    ['https without a host', 'https:///a.jpg'],
    ['https with credentials', 'https://user:pass@cdn.example.test/a.jpg'],
    ['https with only a username', 'https://user@cdn.example.test/a.jpg'],
    ['https:/ one slash', 'https:/cdn.example.test/a.jpg'],
  ])('rejects %s', (_name, input) => {
    expect(safeImageUrl(input)).toBeNull()
  })

  it('rejects anything that is not a string', () => {
    for (const bad of [undefined, null, 5, {}, ['https://a.test/x.jpg']]) expect(safeImageUrl(bad as never)).toBeNull()
  })
})
