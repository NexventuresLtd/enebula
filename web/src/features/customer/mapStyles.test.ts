import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'

// jsdom does not load CSS, so the touch-target override is checked as text; its real size was measured in a browser.
const css = readFileSync(join(__dirname, 'map.css'), 'utf8')

describe('map.css: Leaflet controls are touch targets of at least 44 px', () => {
  it('the zoom buttons are 44 x 44', () => {
    expect(css).toMatch(/\.ebc-map\s+\.leaflet-bar\s+a[^{]*\{[^}]*width:\s*44px/)
    expect(css).toMatch(/\.ebc-map\s+\.leaflet-bar\s+a[^{]*\{[^}]*height:\s*44px/)
    expect(css).toMatch(/line-height:\s*44px/)
  })

  it('the attribution links get a 44 px hit area without growing the bar', () => {
    expect(css).toMatch(/\.ebc-map\s+\.leaflet-control-attribution\s+a[^{]*\{[^}]*position:\s*relative/)
    expect(css).toMatch(/\.leaflet-control-attribution\s+a::before\s*\{[^}]*content:\s*''/)
    expect(css).toMatch(/\.leaflet-control-attribution\s+a::before\s*\{[^}]*min-height:\s*44px/)
    expect(css).toMatch(/\.leaflet-control-attribution\s+a::before\s*\{[^}]*min-width:\s*44px/)
  })
})
