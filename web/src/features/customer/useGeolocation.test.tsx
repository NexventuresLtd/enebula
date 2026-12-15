import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook, waitFor } from '@testing-library/react'
import { useGeolocation } from './useGeolocation'
import { GEO, mockGeolocation, mockPermission, resetGeolocationMock } from '../../test/geolocation'

afterEach(() => resetGeolocationMock())

describe('useGeolocation', () => {
  it('asks on open: idle → prompt while the browser waits for the person', async () => {
    const geo = mockGeolocation()
    const { result } = renderHook(() => useGeolocation())
    await waitFor(() => expect(result.current.state).toBe('prompt'))
    expect(geo.getCurrentPosition).toHaveBeenCalledTimes(1)
    expect(result.current.coords).toBeUndefined()
  })

  it('granted: state and coordinates', async () => {
    const geo = mockGeolocation()
    const { result } = renderHook(() => useGeolocation())
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.grant(-1.95, 30.06))
    expect(result.current.state).toBe('granted')
    expect(result.current.coords).toEqual({ lat: -1.95, lng: 30.06 })
  })

  it.each([
    [GEO.PERMISSION_DENIED, 'denied'],
    [GEO.POSITION_UNAVAILABLE, 'unavailable'],
    [GEO.TIMEOUT, 'timeout'],
  ] as const)('error code %d → %s, and no coordinates', async (code, state) => {
    const geo = mockGeolocation()
    const { result } = renderHook(() => useGeolocation())
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.fail(code))
    expect(result.current.state).toBe(state)
    expect(result.current.coords).toBeUndefined()
  })

  it('a browser without geolocation is unavailable', async () => {
    const { result } = renderHook(() => useGeolocation())
    await waitFor(() => expect(result.current.state).toBe('unavailable'))
  })

  it('treats a position that is not a valid coordinate as unavailable', async () => {
    const geo = mockGeolocation()
    const { result } = renderHook(() => useGeolocation())
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.grant(Number.NaN, 30))
    expect(result.current.state).toBe('unavailable')
    expect(result.current.coords).toBeUndefined()
  })

  it('refresh asks again; a failed refresh drops the old coordinates', async () => {
    const geo = mockGeolocation()
    const { result } = renderHook(() => useGeolocation())
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.grant(-1.95, 30.06))
    act(() => result.current.refresh())
    expect(geo.getCurrentPosition).toHaveBeenCalledTimes(2)
    // while the new fix is pending the old one stays usable
    expect(result.current.state).toBe('granted')
    expect(result.current.refreshing).toBe(true)
    act(() => geo.grant(-1.96, 30.07))
    expect(result.current.coords).toEqual({ lat: -1.96, lng: 30.07 })
    expect(result.current.refreshing).toBe(false)
    act(() => result.current.refresh())
    act(() => geo.fail(GEO.TIMEOUT))
    expect(result.current.state).toBe('timeout')
    expect(result.current.coords).toBeUndefined()
  })

  it('ignores an answer that arrives after unmount', async () => {
    const geo = mockGeolocation()
    const spy = vi.spyOn(console, 'error')
    const { unmount } = renderHook(() => useGeolocation())
    await waitFor(() => expect(geo.pending()).toBe(1))
    unmount()
    act(() => geo.grant(-1.95, 30.06))
    expect(spy).not.toHaveBeenCalled()
  })

  it('never writes the coordinates to localStorage, sessionStorage or IndexedDB', async () => {
    const geo = mockGeolocation()
    const setItem = vi.spyOn(Storage.prototype, 'setItem')
    const idb = { open: vi.fn() }
    vi.stubGlobal('indexedDB', idb)
    const { result } = renderHook(() => useGeolocation())
    await waitFor(() => expect(geo.pending()).toBe(1))
    act(() => geo.grant(-1.95123, 30.06456))
    expect(result.current.state).toBe('granted')
    act(() => result.current.refresh())
    act(() => geo.grant(-1.95123, 30.06456))
    expect(setItem).not.toHaveBeenCalled()
    expect(idb.open).not.toHaveBeenCalled()
    const dump = JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }) + document.cookie
    expect(dump).not.toMatch(/1\.95|30\.06/)
    vi.unstubAllGlobals()
  })

  describe('ask: false (never prompts; used on the detail page)', () => {
    it('stays idle and does not ask when the permission is not already granted', async () => {
      const geo = mockGeolocation()
      mockPermission('prompt')
      const { result } = renderHook(() => useGeolocation({ ask: false }))
      await waitFor(() => expect(navigator.permissions.query).toHaveBeenCalled())
      expect(geo.getCurrentPosition).not.toHaveBeenCalled()
      expect(result.current.state).toBe('idle')
    })

    it('reads the position when the permission is already granted', async () => {
      const geo = mockGeolocation()
      mockPermission('granted')
      const { result } = renderHook(() => useGeolocation({ ask: false }))
      await waitFor(() => expect(geo.pending()).toBe(1))
      act(() => geo.grant(-1.95, 30.06))
      expect(result.current.state).toBe('granted')
    })

    it('reports denied when the permission is denied, without asking', async () => {
      const geo = mockGeolocation()
      mockPermission('denied')
      const { result } = renderHook(() => useGeolocation({ ask: false }))
      await waitFor(() => expect(result.current.state).toBe('denied'))
      expect(geo.getCurrentPosition).not.toHaveBeenCalled()
    })

    it('without the Permissions API it never asks', async () => {
      const geo = mockGeolocation()
      const { result } = renderHook(() => useGeolocation({ ask: false }))
      await act(async () => {})
      expect(geo.getCurrentPosition).not.toHaveBeenCalled()
      expect(result.current.state).toBe('idle')
    })
  })
})
