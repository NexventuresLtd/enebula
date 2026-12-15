import { useEffect } from 'react'
import { useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '../../lib/api'
import { connectWs } from '../../lib/ws'

export const PAGE = 20

export type Params = Record<string, string | undefined>

export function withQuery(path: string, params: Params): string {
  const qs = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v) qs.set(k, v)
  const s = qs.toString()
  return s ? `${path}?${s}` : path
}

/** Every row of a paged list (the API gives at most 100 a page), for pickers and for filters it does not offer. */
export async function getAll<T>(path: string, params: Params = {}, signal?: AbortSignal): Promise<T[]> {
  const rows: T[] = []
  for (;;) {
    const page = await api.getPage<T[]>(withQuery(path, { ...params, limit: '100', offset: String(rows.length) }), { signal })
    const items = Array.isArray(page.data) ? page.data : []
    rows.push(...items)
    if (items.length === 0 || typeof page.meta?.total !== 'number' || rows.length >= page.meta.total) return rows
  }
}

/** A paged admin list (`limit`/`offset`, `meta.total`) with "load more". Keys all start with `admin`. */
export function usePaged<T>(name: string, path: string, params: Params = {}, refetchMs?: number) {
  const query = useInfiniteQuery({
    queryKey: ['admin', name, params],
    initialPageParam: 0,
    refetchInterval: refetchMs,
    queryFn: async ({ pageParam, signal }) => {
      const page = await api.getPage<T[]>(withQuery(path, { ...params, limit: String(PAGE), offset: String(pageParam) }), { signal })
      const items = Array.isArray(page.data) ? page.data : []
      return { items, total: typeof page.meta?.total === 'number' ? page.meta.total : items.length }
    },
    getNextPageParam: (last, all) => {
      const loaded = all.reduce((n, p) => n + p.items.length, 0)
      return last.items.length > 0 && loaded < last.total ? loaded : undefined
    },
  })
  const pages = query.data?.pages ?? []
  return { query, rows: pages.flatMap((p) => p.items), total: pages.length > 0 ? pages[pages.length - 1]!.total : 0 }
}

/**
 * Live refresh: a `station:<id>` subscription refetches the resource on every
 * connector event; the query's own polling stays the fallback (R85).
 */
export function useStationEvents(stationId: string | undefined, queryKey: readonly unknown[]) {
  const qc = useQueryClient()
  const keyJson = JSON.stringify(queryKey)
  useEffect(() => {
    if (!stationId) return
    const key = JSON.parse(keyJson) as unknown[]
    const conn = connectWs(`station:${stationId}`, (e) => {
      if (e.type === 'connector.status') void qc.invalidateQueries({ queryKey: key })
    })
    return () => conn.close()
  }, [stationId, keyJson, qc])
}
