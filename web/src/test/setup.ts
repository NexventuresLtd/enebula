import '@testing-library/jest-dom/vitest'
import './leaflet-shims'
import { afterAll, afterEach, beforeAll } from 'vitest'
import { cleanup, configure } from '@testing-library/react'
import { server } from './server'
import { useAuth } from '../app/auth.store'
import { resetApiForTests } from '../lib/api'
import i18n from '../i18n'
import { resetGeolocationMock } from './geolocation'

window.scrollTo = () => {} // jsdom has no scrolling
// Tests read the page at rest: as for someone who asked for less motion.
const media = window.matchMedia?.bind(window)
if (media) window.matchMedia = (q) => (q.includes('prefers-reduced-motion') ? ({ matches: true, media: q, addEventListener() {}, removeEventListener() {} } as unknown as MediaQueryList) : media(q))

// The first test of a worker also pays for transforming Leaflet; give async queries room on a busy machine.
configure({ asyncUtilTimeout: 6000 })

beforeAll(() => server.listen({ onUnhandledFrame: 'error' }))
afterEach(async () => {
  cleanup()
  server.resetHandlers()
  useAuth.getState().clear()
  useAuth.setState({ status: 'unknown' })
  resetApiForTests()
  resetGeolocationMock()
  localStorage.clear()
  sessionStorage.clear()
  await i18n.changeLanguage('en')
})
afterAll(() => server.close())
