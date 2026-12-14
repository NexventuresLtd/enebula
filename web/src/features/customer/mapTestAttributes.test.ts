import { afterEach, describe, expect, it, vi } from 'vitest'
import { mapTestAttributes } from './mapTestAttributes'

afterEach(() => vi.unstubAllEnvs())

describe('mapTestAttributes: the data-center hook exists only under test', () => {
  it('adds data-center in the test environment', () => {
    expect(mapTestAttributes({ lat: -1.9441, lng: 30.0619 })).toEqual({ 'data-center': '-1.9441,30.0619' })
  })

  it.each(['production', 'development'])('adds nothing in %s', (mode) => {
    vi.stubEnv('MODE', mode)
    expect(mapTestAttributes({ lat: -1.9441, lng: 30.0619 })).toEqual({})
  })
})
