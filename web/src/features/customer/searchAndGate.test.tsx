import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { useSearchField, SEARCH_DEBOUNCE_MS } from './useSearchField'
import { LOCATION_WAIT_MS, useLocationReady } from './useLocationReady'
import type { GeoState } from './useGeolocation'

beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

describe('useSearchField', () => {
  it('commits only after typing pauses, once, with the trimmed text', () => {
    const commit = vi.fn()
    const { result } = renderHook(() => useSearchField('', commit))
    act(() => result.current[1](' d'))
    act(() => vi.advanceTimersByTime(SEARCH_DEBOUNCE_MS - 1))
    act(() => result.current[1](' do'))
    act(() => vi.advanceTimersByTime(SEARCH_DEBOUNCE_MS - 1))
    expect(commit).not.toHaveBeenCalled()
    act(() => vi.advanceTimersByTime(1))
    expect(commit).toHaveBeenCalledTimes(1)
    expect(commit).toHaveBeenCalledWith('do')
  })

  it('starts from the committed value and does not commit it again', () => {
    const commit = vi.fn()
    const { result } = renderHook(() => useSearchField('kigali', commit))
    expect(result.current[0]).toBe('kigali')
    act(() => vi.advanceTimersByTime(SEARCH_DEBOUNCE_MS * 3))
    expect(commit).not.toHaveBeenCalled()
  })

  it('commits an emptied box, and cuts the text to 100 characters', () => {
    const commit = vi.fn()
    const { result } = renderHook(() => useSearchField('abc', commit))
    act(() => result.current[1](''))
    act(() => vi.advanceTimersByTime(SEARCH_DEBOUNCE_MS))
    expect(commit).toHaveBeenLastCalledWith('')
    act(() => result.current[1]('x'.repeat(130)))
    act(() => vi.advanceTimersByTime(SEARCH_DEBOUNCE_MS))
    expect(commit).toHaveBeenLastCalledWith('x'.repeat(100))
  })

  it('a pending commit is cancelled on unmount', () => {
    const commit = vi.fn()
    const { result, unmount } = renderHook(() => useSearchField('', commit))
    act(() => result.current[1]('abc'))
    unmount()
    act(() => vi.advanceTimersByTime(SEARCH_DEBOUNCE_MS * 2))
    expect(commit).not.toHaveBeenCalled()
  })
})

describe('useLocationReady', () => {
  const ready = (state: GeoState) => renderHook(({ s }) => useLocationReady(s), { initialProps: { s: state } })

  it.each<GeoState>(['granted', 'denied', 'unavailable', 'timeout'])('is ready at once when the location is settled (%s)', (state) => {
    expect(ready(state).result.current).toBe(true)
  })

  it.each<GeoState>(['idle', 'prompt'])('waits while the person has not answered (%s), but never longer than the limit', (state) => {
    const { result } = ready(state)
    expect(result.current).toBe(false)
    act(() => vi.advanceTimersByTime(LOCATION_WAIT_MS - 1))
    expect(result.current).toBe(false)
    act(() => vi.advanceTimersByTime(1))
    expect(result.current).toBe(true)
  })

  it('becomes ready as soon as the answer arrives', () => {
    const { result, rerender } = ready('prompt')
    expect(result.current).toBe(false)
    rerender({ s: 'granted' })
    expect(result.current).toBe(true)
  })
})
