import { useEffect, useState } from 'react'
import { MAX_QUERY_LENGTH } from './stationFilters'

/** How long typing pauses before a search goes out. */
export const SEARCH_DEBOUNCE_MS = 300

/**
 * A search box whose text reaches `commit` (the URL) only after typing has
 * paused for `delayMs`. `committed` is the value currently applied; the box
 * starts from it. To change the box from outside (Clear all), call the
 * returned setter.
 */
export function useSearchField(committed: string, commit: (q: string) => void, delayMs = SEARCH_DEBOUNCE_MS) {
  const [text, setText] = useState(committed)
  useEffect(() => {
    const q = text.trim().slice(0, MAX_QUERY_LENGTH)
    if (q === committed) return
    const id = setTimeout(() => commit(q), delayMs)
    return () => clearTimeout(id)
  }, [text, committed, commit, delayMs])
  return [text, setText] as const
}
