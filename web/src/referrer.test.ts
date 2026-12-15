import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, it } from 'vitest'

it('the page sends only its origin to other sites, so a QR token in the address never reaches a tile server (R103)', () => {
  const html = readFileSync(join(__dirname, '../index.html'), 'utf8')
  expect(html).toMatch(/<meta name="referrer" content="strict-origin-when-cross-origin"\s*\/?>/)
})
