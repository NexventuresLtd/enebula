import { describe, expect, it } from 'vitest'
import { useAuth } from './auth.store'
import { session } from '../test/fixtures'
import { areaForRole, homeFor } from './roles'

describe('auth store', () => {
  it('keeps the access token and user in memory and clears them', () => {
    useAuth.getState().setSession(session('customer', 'abc'))
    expect(useAuth.getState()).toMatchObject({ accessToken: 'abc', status: 'authenticated' })
    expect(useAuth.getState().user?.role).toBe('customer')
    useAuth.getState().clear()
    expect(useAuth.getState()).toMatchObject({ accessToken: null, user: null, status: 'anonymous' })
  })

  it('persists nothing to web storage', () => {
    useAuth.getState().setSession(session('super_admin', 'zzz'))
    expect(localStorage.length).toBe(0)
    expect(sessionStorage.length).toBe(0)
  })
})

describe('roles', () => {
  it('maps every backend role to one area and home', () => {
    expect(areaForRole('customer')).toBe('customer')
    for (const r of ['super_admin', 'enebula_admin', 'operations_manager', 'station_manager', 'support_agent'] as const) {
      expect(areaForRole(r)).toBe('admin')
      expect(homeFor(r)).toBe('/admin')
    }
    for (const r of ['partner_admin', 'partner_staff'] as const) {
      expect(areaForRole(r)).toBe('partner')
      expect(homeFor(r)).toBe('/partner')
    }
    expect(homeFor('customer')).toBe('/')
  })
})
